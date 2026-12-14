# pyright: strict
"""`agent-browser` 子进程执行器、进程组终止原语与输出脱敏解析辅助。"""

from __future__ import annotations

import asyncio
import json
import os
import signal
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Any, Protocol, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.logging import log
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output

from .errors import BrowserDriverError, BrowserDriverUnavailableError
from .snapshot import normalize_password_masks

SIGKILL_GRACE_SEC = 2.0


class SubprocessResult(BaseModel):
    """子进程执行原始输出（用于可注入测试替身与真实执行器统一契约）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    returncode: int
    stdout: str = ""
    stderr: str = ""
    pid: int | None = None


class CommandRunner(Protocol):
    """可注入异步子进程命令执行协议（离线单测可替换为内存替身）。"""

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        """异步执行子进程命令并返回退出码与标准输出/错误。"""
        ...

    async def close(self) -> None:
        """优雅终止本执行器托管的全部活跃子进程组（绝不使用 pkill/killall）。"""
        ...


class DriverOutput(BaseModel):
    """驱动层解析并脱敏后的单步动作结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool
    output: str = ""
    url: str = ""
    title: str = ""
    navigated: bool = False
    snapshot: str | None = None
    console_errors: tuple[str, ...] = ()
    dialogs: tuple[str, ...] = ()
    downloads: tuple[str, ...] = ()
    new_tab_ids: tuple[str, ...] = ()
    blocked_print: bool = False
    signals: dict[str, JsonValue] = Field(default_factory=dict)
    error_code: str | None = None
    error_message: str | None = None


class DriverBatchStepOutput(BaseModel):
    """驱动层 `batch` 命令解析后的单步结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    index: int
    ok: bool
    output: str = ""
    url: str = ""
    title: str = ""
    navigated: bool = False
    snapshot: str | None = None
    console_errors: tuple[str, ...] = ()
    dialogs: tuple[str, ...] = ()
    downloads: tuple[str, ...] = ()
    blocked_print: bool = False
    signals: dict[str, JsonValue] = Field(default_factory=dict)
    error_code: str | None = None
    error_message: str | None = None


def _signal_process_or_group(proc: asyncio.subprocess.Process, sig: int) -> bool:
    try:
        if os.name == "posix":
            pgid = os.getpgid(proc.pid)
            os.killpg(pgid, sig)
        elif sig == signal.SIGTERM:
            proc.terminate()
        else:
            proc.kill()
    except ProcessLookupError:
        return False
    return True


async def _wait_for_process_exit(proc: asyncio.subprocess.Process, timeout: float) -> bool:
    try:
        await asyncio.wait_for(proc.wait(), timeout=timeout)
    except TimeoutError:
        return False
    return True


async def terminate_process_group(
    proc: asyncio.subprocess.Process,
    *,
    grace_sec: float = SIGKILL_GRACE_SEC,
) -> None:
    """按精确 PID/PGID 优雅终止子进程组（SIGTERM → 超时升级 SIGKILL），严禁 pkill/killall。"""
    if proc.returncode is not None:
        return
    if not _signal_process_or_group(proc, signal.SIGTERM):
        return

    if await _wait_for_process_exit(proc, grace_sec):
        return

    log.warning(
        "子进程组优雅退出超时，升级发送 SIGKILL",
        event_name="browser_driver_sigkill_escalation",
        pid=proc.pid,
        grace_sec=grace_sec,
    )
    if not _signal_process_or_group(proc, signal.SIGKILL):
        return
    await proc.wait()


class AsyncSubprocessCommandRunner:
    """基于 `asyncio.create_subprocess_exec` + 独立进程组（`start_new_session=True`）的安全命令执行器。"""

    def __init__(self) -> None:
        self._active: dict[int, asyncio.subprocess.Process] = {}

    @property
    def active_process_count(self) -> int:
        """当前运行中的托管子进程数量。"""
        return len(self._active)

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        """在独立进程组中执行 `argv`（严禁 shell=True），超时或取消时按精确 PGID 清理。"""
        if not argv:
            raise ValueError("argv must not be empty")
        merged_env: dict[str, str] | None = None
        if env is not None:
            merged_env = dict(os.environ)
            merged_env.update(env)

        try:
            proc = await asyncio.create_subprocess_exec(
                *argv,
                stdin=asyncio.subprocess.PIPE,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.PIPE,
                env=merged_env,
                cwd=str(cwd) if cwd is not None else None,
                start_new_session=(os.name == "posix"),
            )
        except FileNotFoundError as exc:
            raise BrowserDriverUnavailableError(
                f"Browser driver executable '{argv[0]}' was not found on PATH.",
                details={"binary": argv[0]},
            ) from exc
        self._active[proc.pid] = proc
        try:
            stdout_bytes, stderr_bytes = await asyncio.wait_for(
                proc.communicate(input=stdin_data),
                timeout=timeout,
            )
            return SubprocessResult(
                returncode=proc.returncode if proc.returncode is not None else 1,
                stdout=stdout_bytes.decode("utf-8", errors="replace"),
                stderr=stderr_bytes.decode("utf-8", errors="replace"),
                pid=proc.pid,
            )
        except TimeoutError as exc:
            await terminate_process_group(proc)
            raise BrowserDriverError(
                f"agent-browser command timed out after {timeout:.1f}s.",
                details={"timeout_sec": timeout},
            ) from exc
        except asyncio.CancelledError:
            await terminate_process_group(proc)
            raise
        finally:
            self._active.pop(proc.pid, None)

    async def close(self) -> None:
        """有序终止本执行器托管的全部活跃子进程组。"""
        procs = list(self._active.values())
        self._active.clear()
        if procs:
            await asyncio.gather(*(terminate_process_group(p) for p in procs), return_exceptions=True)


def str_tuple(raw: object) -> tuple[str, ...]:
    """将 JSON 列表安全转换为非空字符串元组。"""
    if isinstance(raw, list):
        return tuple(str(item) for item in cast(list[object], raw) if item is not None)
    return ()


def parse_json_payload(stdout: str) -> dict[str, Any] | None:
    """将驱动标准输出解析为 JSON 对象字典，非 JSON 对象时返回 None。"""
    stripped = stdout.strip()
    if not stripped:
        return None
    try:
        loaded = json.loads(stripped)
    except json.JSONDecodeError:
        return None
    if isinstance(loaded, dict):
        return cast(dict[str, Any], loaded)
    return None


def sanitize_text(
    text: str,
    *,
    tool: str,
    redactor: SecretRedactor | None,
    extra_secrets: Sequence[str],
) -> str:
    """对驱动输出文本执行敏感信息脱敏与定长密码遮罩。"""
    meta: dict[str, object] | None = {"extra_secrets": list(extra_secrets)} if extra_secrets else None
    cleaned = redact_tool_output(tool, text, meta, redactor=redactor)
    return normalize_password_masks(cleaned)


def sanitize_str_tuple(
    items: Sequence[str],
    *,
    tool: str,
    redactor: SecretRedactor | None,
    extra_secrets: Sequence[str],
) -> tuple[str, ...]:
    """对字符串元组逐项执行敏感信息脱敏。"""
    return tuple(sanitize_text(item, tool=tool, redactor=redactor, extra_secrets=extra_secrets) for item in items)


_SIGNAL_KEYS = (
    "passkey_request",
    "passkeyRequest",
    "file_chooser_opened",
    "fileChooserOpened",
    "permission_prompt",
    "permissionPrompt",
    "blocked_print",
    "blockedPrint",
    "external_protocol",
    "client_cert_prompt",
    "manual_takeover",
    "password_manager_dialog",
    "handoff_category",
)


def extract_signals(parsed: Mapping[str, Any]) -> dict[str, JsonValue]:
    """从驱动返回字典中提取人工接管与浏览器边界信号集合。"""
    raw_signals = parsed.get("signals")
    signals: dict[str, JsonValue] = (
        dict(cast(Mapping[str, JsonValue], raw_signals)) if isinstance(raw_signals, Mapping) else {}
    )
    for key in _SIGNAL_KEYS:
        val = parsed.get(key)
        if val and isinstance(val, (str, int, float, bool)):
            signals[key] = val
    return signals
