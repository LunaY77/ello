# pyright: strict
"""工作区活跃监听 TCP 端口发现器：按 PTY 与后代进程树聚合 `lsof` 监听端口并提供 5s TTL 缓存。"""

from __future__ import annotations

import asyncio
import contextlib
import ipaddress
import os
import re
import time
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Protocol

import psutil
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import ResourceNotFoundError
from ello.repositories.v2.projects import WorktreeRepository

DEFAULT_PORT_CACHE_TTL_SEC = 5.0
DEFAULT_PORT_SCAN_TIMEOUT_SEC = 3.0
_MAX_CACHE_ENTRIES = 256
_MAX_LOCK_ENTRIES = 256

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


@dataclass(frozen=True, slots=True)
class _PortCacheEntry:
    expires_at: float
    items: tuple[ListeningPort, ...]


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

    host_part: str
    port_part: str
    if cleaned.startswith("["):
        closing = cleaned.find("]:")
        if closing <= 1:
            return None
        host_part = cleaned[1:closing]
        port_part = cleaned[closing + 2 :]
    else:
        if ":" not in cleaned:
            return None
        host_part, port_part = cleaned.rsplit(":", 1)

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
        tag = line[0]
        value = line[1:]
        if tag == "p":
            current_pid = int(value) if value.isdigit() else None
            current_cmd = ""
        elif tag == "c":
            current_cmd = value.strip()
        elif tag == "n" and current_pid is not None and current_pid > 0:
            parsed = _parse_host_port(value)
            if parsed is not None:
                host, port = parsed
                results.append(RawListeningSocket(pid=current_pid, process_name=current_cmd, host=host, port=port))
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
    host, port = parsed
    return RawListeningSocket(pid=pid, process_name=_unescape_lsof_command(parts[0]), host=host, port=port)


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


async def _default_run_command(argv: Sequence[str], timeout_sec: float) -> CommandOutput:
    """使用 `asyncio.create_subprocess_exec` 异步执行外部命令并在超时/取消时彻底清理子进程。"""
    proc = await asyncio.create_subprocess_exec(
        *argv,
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


def _collect_descendant_pid_map_sync(roots: Sequence[tuple[str | None, int]]) -> dict[int, str | None]:
    """展开每个根进程的所有后代与同 POSIX 会话子进程，映射 `pid -> terminal_id`。"""
    pid_map: dict[int, str | None] = {}
    root_sids: dict[int, str | None] = {}

    for terminal_id, root_pid in roots:
        if root_pid < 1:
            continue
        pid_map.setdefault(root_pid, terminal_id)
        root_sids.setdefault(root_pid, terminal_id)
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            proc = psutil.Process(root_pid)
            for child in proc.children(recursive=True):
                with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
                    if child.status() != psutil.STATUS_ZOMBIE:
                        pid_map.setdefault(child.pid, terminal_id)

    if root_sids:
        for proc in psutil.process_iter():
            with contextlib.suppress(
                psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError
            ):
                pid = proc.pid
                if pid in pid_map or pid <= 1:
                    continue
                sid = os.getsid(pid)
                if sid in root_sids and proc.status() != psutil.STATUS_ZOMBIE:
                    pid_map[pid] = root_sids[sid]

    return pid_map


async def _default_resolve_pid_tree(roots: Sequence[tuple[str | None, int]]) -> dict[int, str | None]:
    if not roots:
        return {}
    return await asyncio.to_thread(_collect_descendant_pid_map_sync, roots)


def _scan_via_psutil_sync(pid_to_terminal: Mapping[int, str | None]) -> list[RawListeningSocket]:
    """跨平台降级扫描器：在无 `lsof` 环境通过 `psutil` 读取指定 PID 集合的 TCP LISTEN 端口。"""
    results: list[RawListeningSocket] = []
    for pid in sorted(pid_to_terminal):
        try:
            proc = psutil.Process(pid)
            proc_name = proc.name()
            conns = proc.net_connections(kind="tcp")
        except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            continue
        for conn in conns:
            if conn.status != psutil.CONN_LISTEN or not conn.laddr:
                continue
            host = conn.laddr.ip or "*"
            port = conn.laddr.port
            if 1 <= port <= 65535:
                results.append(RawListeningSocket(pid=pid, process_name=proc_name, host=host, port=port))
    return results


async def _default_psutil_fallback(pid_to_terminal: Mapping[int, str | None]) -> list[RawListeningSocket]:
    if not pid_to_terminal:
        return []
    return await asyncio.to_thread(_scan_via_psutil_sync, pid_to_terminal)


def _chunk_pids(pids: Sequence[int], batch_size: int) -> list[list[int]]:
    return [list(pids[idx : idx + batch_size]) for idx in range(0, len(pids), batch_size)]


class PortScanner:
    """Worktree 级活跃监听 TCP 端口发现器，基于异步 `lsof`、跨平台降级与 5s TTL 缓存。"""

    def __init__(
        self,
        *,
        pid_providers: Sequence[WorktreePidProvider] = (),
        worktree_repo: WorktreeRepository | None = None,
        config: PortScanConfig | None = None,
        command_runner: CommandRunner | None = None,
        pid_tree_resolver: PidTreeResolver | None = None,
        fallback_scanner: FallbackScanner | None = None,
        monotonic_clock: MonotonicClockFn = time.monotonic,
    ) -> None:
        self._pid_providers: list[WorktreePidProvider] = list(pid_providers)
        self._worktree_repo = worktree_repo
        self._config = config or PortScanConfig()
        self._command_runner: CommandRunner = command_runner or _default_run_command
        self._pid_tree_resolver: PidTreeResolver = pid_tree_resolver or _default_resolve_pid_tree
        self._fallback_scanner: FallbackScanner = fallback_scanner or _default_psutil_fallback
        self._monotonic = monotonic_clock

        self._cache: dict[str, _PortCacheEntry] = {}
        self._locks: dict[str, asyncio.Lock] = {}

    @property
    def config(self) -> PortScanConfig:
        """当前端口发现器配置。"""
        return self._config

    def add_pid_provider(self, provider: WorktreePidProvider) -> None:
        """注册额外的 Worktree 进程树来源（如 PtyManager 或 Dev Server 进程管理器）。"""
        self._pid_providers.append(provider)

    def invalidate(self, worktree_id: str | None = None) -> None:
        """失效单个 Worktree 或全部缓存条目。"""
        if worktree_id is None:
            self._cache.clear()
        else:
            self._cache.pop(worktree_id, None)

    def _get_lock(self, worktree_id: str) -> asyncio.Lock:
        lock = self._locks.get(worktree_id)
        if lock is not None:
            return lock
        if len(self._locks) >= _MAX_LOCK_ENTRIES:
            unlocked = [wid for wid, item in self._locks.items() if not item.locked()]
            for wid in unlocked[: len(unlocked) // 2 + 1]:
                self._locks.pop(wid, None)
        lock = asyncio.Lock()
        self._locks[worktree_id] = lock
        return lock

    def _prune_cache(self, now: float) -> None:
        if len(self._cache) < _MAX_CACHE_ENTRIES:
            return
        expired = [wid for wid, entry in self._cache.items() if entry.expires_at <= now]
        for wid in expired:
            self._cache.pop(wid, None)
        if len(self._cache) >= _MAX_CACHE_ENTRIES:
            oldest = sorted(self._cache.items(), key=lambda pair: pair[1].expires_at)
            for wid, _ in oldest[: len(oldest) // 2 + 1]:
                self._cache.pop(wid, None)

    def _collect_root_pids(self, worktree_id: str) -> list[tuple[str | None, int]]:
        roots: list[tuple[str | None, int]] = []
        seen: set[int] = set()
        for provider in self._pid_providers:
            for terminal_id, pid in provider.get_worktree_root_pids(worktree_id):
                if pid > 0 and pid not in seen:
                    seen.add(pid)
                    roots.append((terminal_id, pid))
        return roots

    async def _scan_with_lsof_or_fallback(self, pid_to_terminal: Mapping[int, str | None]) -> list[RawListeningSocket]:
        sorted_pids = sorted(pid_to_terminal)
        batches = _chunk_pids(sorted_pids, self._config.pid_batch_size)
        raw_sockets: list[RawListeningSocket] = []

        for batch in batches:
            pid_csv = ",".join(str(pid) for pid in batch)
            argv = [
                self._config.lsof_binary,
                "-nP",
                "-iTCP",
                "-sTCP:LISTEN",
                "-a",
                "-p",
                pid_csv,
                "-F",
                "pcn",
            ]
            try:
                result = await self._command_runner(argv, self._config.command_timeout_sec)
            except (FileNotFoundError, PermissionError, OSError, TimeoutError) as exc:
                logger.debug("lsof 端口扫描不可用，降级为 psutil 探测: {}", exc)
                return await self._fallback_scanner(pid_to_terminal)

            if result.returncode == 0 or (result.returncode == 1 and result.stdout.strip()):
                raw_sockets.extend(parse_lsof_output(result.stdout))
            elif result.returncode == 1 and not result.stdout.strip():
                continue
            else:
                logger.debug("lsof 退出异常 code={} stderr={}，降级为 psutil 探测", result.returncode, result.stderr)
                return await self._fallback_scanner(pid_to_terminal)

        return raw_sockets

    def _build_listening_ports(
        self,
        worktree_id: str,
        raw_sockets: Sequence[RawListeningSocket],
        pid_to_terminal: Mapping[int, str | None],
    ) -> tuple[ListeningPort, ...]:
        dedup: dict[tuple[int, str, int], ListeningPort] = {}
        for item in raw_sockets:
            if item.pid not in pid_to_terminal:
                continue
            key = (item.pid, item.host, item.port)
            if key in dedup:
                continue
            dedup[key] = ListeningPort(
                port=item.port,
                host=item.host,
                pid=item.pid,
                process_name=item.process_name,
                url=build_port_url(item.host, item.port),
                worktree_id=worktree_id,
                terminal_id=pid_to_terminal[item.pid],
            )
        ordered = sorted(dedup.values(), key=lambda entry: (entry.port, entry.host, entry.pid))
        return tuple(ordered)

    async def scan_worktree(
        self,
        worktree_id: str,
        *,
        force_refresh: bool = False,
    ) -> list[ListeningPort]:
        """扫描指定 Worktree 进程树的活跃 TCP 监听端口，默认命中 5s TTL 缓存。"""
        if self._worktree_repo is not None:
            row = await self._worktree_repo.get(worktree_id)
            if row is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)

        if not force_refresh and self._config.cache_ttl_sec > 0:
            cached = self._cache.get(worktree_id)
            if cached is not None and cached.expires_at > self._monotonic():
                return list(cached.items)

        async with self._get_lock(worktree_id):
            if not force_refresh and self._config.cache_ttl_sec > 0:
                cached = self._cache.get(worktree_id)
                if cached is not None and cached.expires_at > self._monotonic():
                    return list(cached.items)

            roots = self._collect_root_pids(worktree_id)
            pid_to_terminal = await self._pid_tree_resolver(roots)
            if not pid_to_terminal:
                items: tuple[ListeningPort, ...] = ()
            else:
                raw_sockets = await self._scan_with_lsof_or_fallback(pid_to_terminal)
                items = self._build_listening_ports(worktree_id, raw_sockets, pid_to_terminal)

            if self._config.cache_ttl_sec > 0:
                now = self._monotonic()
                self._prune_cache(now)
                self._cache[worktree_id] = _PortCacheEntry(
                    expires_at=now + self._config.cache_ttl_sec,
                    items=items,
                )
            return list(items)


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
    "PortScanner",
    "RawListeningSocket",
    "WorktreePidProvider",
    "build_port_url",
    "parse_lsof_output",
]
