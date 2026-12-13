# pyright: strict
"""监听端口发现模型、`lsof` 输出解析与跨平台 `psutil` 进程树探测原语。"""

from __future__ import annotations

import asyncio
import contextlib
import ipaddress
import os
import re
import shutil
import sys
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Protocol

import psutil
from pydantic import BaseModel, ConfigDict, Field

DEFAULT_PORT_CACHE_TTL_SEC = 5.0
DEFAULT_PORT_SCAN_TIMEOUT_SEC = 3.0

_LSOF_HEX_ESCAPE_RE = re.compile(r"\\x([0-9a-fA-F]{2})")
_LISTEN_SUFFIX_RE = re.compile(r"\s*\(LISTEN\)\s*$", re.IGNORECASE)


class ListeningPort(BaseModel):
    """单个归属指定 Worktree 进程树的活跃 TCP 监听端口条目。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    port: int = Field(ge=1, le=65535)
    host: str = Field(min_length=1)
    pid: int = Field(ge=1)
    process_name: str
    url: str = Field(min_length=1)
    worktree_id: str = Field(min_length=1)
    terminal_id: str | None = None


class PortScanConfig(BaseModel):
    """活跃监听端口发现器不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    cache_ttl_sec: float = Field(default=DEFAULT_PORT_CACHE_TTL_SEC, ge=0.0)
    command_timeout_sec: float = Field(default=DEFAULT_PORT_SCAN_TIMEOUT_SEC, gt=0.0)
    lsof_binary: str = Field(default="lsof", min_length=1)
    pid_batch_size: int = Field(default=200, ge=1, le=1000)


@dataclass(frozen=True, slots=True)
class CommandOutput:
    """外部探测命令（`lsof`）执行结果，便于测试注入确定性输出。"""

    returncode: int
    stdout: str
    stderr: str = ""


@dataclass(frozen=True, slots=True)
class RawListeningSocket:
    """从 `lsof` 或 `psutil` 解析出的原始 TCP 监听套接字记录。"""

    pid: int
    process_name: str
    host: str
    port: int


class WorktreePidProvider(Protocol):
    """为指定 Worktree 提供根进程 `(terminal_id, pid)` 列表的协议。"""

    def get_worktree_root_pids(self, worktree_id: str) -> Sequence[tuple[str | None, int]]:
        """返回指定 Worktree 当前运行中的根进程列表。"""
        ...


type CommandRunner = Callable[[Sequence[str], float], Awaitable[CommandOutput]]
type PidTreeResolver = Callable[[Sequence[tuple[str | None, int]]], Awaitable[dict[int, str | None]]]
type FallbackScanner = Callable[[Mapping[int, str | None]], Awaitable[list[RawListeningSocket]]]
type MonotonicClockFn = Callable[[], float]


def _is_unspecified_host(host: str) -> bool:
    if host in ("", "*", "localhost"):
        return True
    try:
        return ipaddress.ip_address(host).is_unspecified
    except ValueError:
        return False


def build_port_url(host: str, port: int) -> str:
    """将监听地址与端口规范化为可直接打开的本地 HTTP/HTTPS URL。"""
    scheme = "https" if port == 443 else "http"
    stripped = host.strip()
    if stripped.startswith("[") and stripped.endswith("]"):
        stripped = stripped[1:-1]
    if "%" in stripped:
        stripped = stripped.split("%", 1)[0]

    if _is_unspecified_host(stripped):
        return f"{scheme}://localhost:{port}"
    if ":" in stripped:
        return f"{scheme}://[{stripped}]:{port}"
    return f"{scheme}://{stripped}:{port}"


def _unescape_lsof_command(name: str) -> str:
    return _LSOF_HEX_ESCAPE_RE.sub(lambda match: chr(int(match.group(1), 16)), name)


def _parse_host_port(raw_name: str) -> tuple[str, int] | None:
    cleaned = _LISTEN_SUFFIX_RE.sub("", raw_name.strip()).strip()
    if not cleaned or "->" in cleaned:
        return None
    if cleaned.startswith("["):
        closing = cleaned.find("]:")
        if closing <= 1:
            return None
        host_part = cleaned[1:closing]
        port_part = cleaned[closing + 2 :]
    elif ":" in cleaned:
        host_part, port_part = cleaned.rsplit(":", 1)
    else:
        return None

    if not port_part.isdigit():
        return None
    port = int(port_part)
    if not (1 <= port <= 65535):
        return None
    normalized_host = host_part.strip() or "*"
    if any(ch in normalized_host for ch in ("/", "\\", " ", "\t")):
        return None
    if "%" in normalized_host:
        normalized_host = normalized_host.split("%", 1)[0]
    return normalized_host, port


def _parse_lsof_field_format(lines: Sequence[str]) -> list[RawListeningSocket]:
    results: list[RawListeningSocket] = []
    current_pid: int | None = None
    current_cmd = ""
    for line in lines:
        if not line:
            continue
        tag, value = line[0], line[1:]
        if tag == "p":
            current_pid = int(value) if value.isdigit() else None
            current_cmd = ""
        elif tag == "c":
            current_cmd = value.strip()
        elif tag == "n" and current_pid is not None and current_pid > 0:
            parsed = _parse_host_port(value)
            if parsed is not None:
                results.append(
                    RawListeningSocket(pid=current_pid, process_name=current_cmd, host=parsed[0], port=parsed[1])
                )
    return results


def _extract_table_addr_token(parts: Sequence[str]) -> str | None:
    for idx in range(len(parts) - 1, 1, -1):
        token = parts[idx]
        if token.upper() != "(LISTEN)" and ":" in token:
            return token
    return None


def _parse_lsof_table_line(line: str) -> RawListeningSocket | None:
    stripped = line.strip()
    if not stripped or stripped.startswith("COMMAND ") or "(LISTEN)" not in stripped.upper():
        return None
    parts = stripped.split()
    if len(parts) < 9 or not parts[1].isdigit():
        return None
    pid = int(parts[1])
    if pid < 1:
        return None
    addr_token = _extract_table_addr_token(parts)
    if addr_token is None:
        return None
    parsed = _parse_host_port(addr_token)
    if parsed is None:
        return None
    return RawListeningSocket(pid=pid, process_name=_unescape_lsof_command(parts[0]), host=parsed[0], port=parsed[1])


def parse_lsof_output(output: str) -> list[RawListeningSocket]:
    """解析 `lsof` 监听端口输出，同时兼容 `-F pcn` 机器可读格式与标准表格格式。"""
    lines = [line.rstrip("\r") for line in output.splitlines() if line.strip()]
    if not lines:
        return []
    first = lines[0]
    if len(first) >= 2 and first[0] == "p" and first[1:].isdigit():
        return _parse_lsof_field_format(lines)
    parsed: list[RawListeningSocket] = []
    for line in lines:
        item = _parse_lsof_table_line(line)
        if item is not None:
            parsed.append(item)
    return parsed


async def default_run_command(argv: Sequence[str], timeout_sec: float) -> CommandOutput:
    """使用 `asyncio.create_subprocess_exec` 异步执行外部命令并在超时/取消时彻底清理子进程。"""
    if not argv:
        raise ValueError("argv must not be empty")
    exe = argv[0]
    if "/" not in exe and "\\" not in exe:
        resolved = shutil.which(exe)
        if resolved is None:
            raise FileNotFoundError(exe)
        exe = resolved
    proc = await asyncio.create_subprocess_exec(
        exe,
        *argv[1:],
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    try:
        raw_out, raw_err = await asyncio.wait_for(proc.communicate(), timeout=timeout_sec)
    except (TimeoutError, asyncio.CancelledError):
        if proc.returncode is None:
            with contextlib.suppress(ProcessLookupError, OSError):
                proc.kill()
            with contextlib.suppress(OSError, asyncio.CancelledError):
                await proc.wait()
        raise
    return CommandOutput(
        returncode=proc.returncode if proc.returncode is not None else -1,
        stdout=raw_out.decode("utf-8", errors="replace"),
        stderr=raw_err.decode("utf-8", errors="replace"),
    )


def _record_children_sync(root_pid: int, terminal_id: str | None, pid_map: dict[int, str | None]) -> None:
    try:
        children = psutil.Process(root_pid).children(recursive=True)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return
    for child in children:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            if child.status() != psutil.STATUS_ZOMBIE:
                pid_map.setdefault(child.pid, terminal_id)


def _collect_sid_siblings_sync(root_sids: Mapping[int, str | None], pid_map: dict[int, str | None]) -> None:
    if sys.platform == "win32":
        return
    for proc in psutil.process_iter():
        pid = proc.pid
        if pid in pid_map or pid <= 1:
            continue
        try:
            sid = os.getsid(pid)
            if sid in root_sids and proc.status() != psutil.STATUS_ZOMBIE:
                pid_map[pid] = root_sids[sid]
        except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError):
            continue


def _collect_descendant_pid_map_sync(roots: Sequence[tuple[str | None, int]]) -> dict[int, str | None]:
    """展开每个根进程的所有后代与同 POSIX 会话子进程，映射 `pid -> terminal_id`。"""
    pid_map: dict[int, str | None] = {}
    root_sids: dict[int, str | None] = {}
    for terminal_id, root_pid in roots:
        if root_pid < 1:
            continue
        pid_map.setdefault(root_pid, terminal_id)
        root_sids.setdefault(root_pid, terminal_id)
        _record_children_sync(root_pid, terminal_id, pid_map)
    if root_sids:
        _collect_sid_siblings_sync(root_sids, pid_map)
    return pid_map


async def default_resolve_pid_tree(roots: Sequence[tuple[str | None, int]]) -> dict[int, str | None]:
    """异步展开指定根进程列表的全部后代与同会话子进程。"""
    if not roots:
        return {}
    return await asyncio.to_thread(_collect_descendant_pid_map_sync, roots)


def _scan_single_pid_sync(pid: int) -> list[RawListeningSocket]:
    try:
        proc = psutil.Process(pid)
        proc_name = proc.name()
        conns = proc.net_connections(kind="tcp")
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return []
    found: list[RawListeningSocket] = []
    for conn in conns:
        if conn.status != psutil.CONN_LISTEN or not conn.laddr:
            continue
        host = conn.laddr.ip or "*"
        port = conn.laddr.port
        if 1 <= port <= 65535:
            found.append(RawListeningSocket(pid=pid, process_name=proc_name, host=host, port=port))
    return found


def _scan_via_psutil_sync(pid_to_terminal: Mapping[int, str | None]) -> list[RawListeningSocket]:
    results: list[RawListeningSocket] = []
    for pid in sorted(pid_to_terminal):
        results.extend(_scan_single_pid_sync(pid))
    return results


async def default_psutil_fallback(pid_to_terminal: Mapping[int, str | None]) -> list[RawListeningSocket]:
    """跨平台降级扫描器：在无 `lsof` 环境通过 `psutil` 读取指定 PID 集合的 TCP LISTEN 端口。"""
    if not pid_to_terminal:
        return []
    return await asyncio.to_thread(_scan_via_psutil_sync, pid_to_terminal)


def chunk_pids(pids: Sequence[int], batch_size: int) -> list[list[int]]:
    """按固定批次切分 PID 列表，控制单次 `lsof -p` 参数长度。"""
    return [list(pids[idx : idx + batch_size]) for idx in range(0, len(pids), batch_size)]


__all__ = [
    "DEFAULT_PORT_CACHE_TTL_SEC",
    "DEFAULT_PORT_SCAN_TIMEOUT_SEC",
    "CommandOutput",
    "CommandRunner",
    "FallbackScanner",
    "ListeningPort",
    "MonotonicClockFn",
    "PidTreeResolver",
    "PortScanConfig",
    "RawListeningSocket",
    "WorktreePidProvider",
    "build_port_url",
    "chunk_pids",
    "default_psutil_fallback",
    "default_resolve_pid_tree",
    "default_run_command",
    "parse_lsof_output",
]
