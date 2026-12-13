# pyright: strict
"""外部 CLI Harness 子进程辅助设施：参数校验、版本探测、有界 stderr 缓冲与流状态对象。"""

from __future__ import annotations

import asyncio
import contextlib
import re
from asyncio.subprocess import PIPE
from collections import deque
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from ello_agent.environment import (
    WinJobObject,
    attach_process_to_job,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    resolve_executable_path,
    stop_process_group,
)
from ello_agent.session import ChangedFileEntry

from ._tracing_bridge import StreamLlmUsage
from .base import ContextSnapshot, UsageSnapshot
from .changed_files import ChangedFilesTracker

DEFAULT_STOP_GRACE_SECONDS = 5.0
STDERR_RING_LIMIT_BYTES = 4096
STDOUT_STREAM_LIMIT_BYTES = 4 * 1024 * 1024
# 防止超长推理流无限驻留内存导致 OOM；超限后仅截断并附加一次标记，后续分片直接丢弃
MAX_THINKING_CHARS = 256_000
THINKING_TRUNCATED_MARKER = "\n… [thinking truncated]"

_FORBIDDEN_PROMPT_FLAG_PREFIXES: tuple[str, ...] = ("-p=", "--prompt=")
_VERSION_RE = re.compile(r"(\d+\.\d+\.\d+(?:[-+][A-Za-z0-9.-]+)?)")


def assert_no_prompt_cli_args(argv: Sequence[str]) -> None:
    """强制校验启动参数数组不包含 `-p=` / `--prompt=` 等通过 argv 传递提示词的危险参数。"""
    for arg in argv:
        if arg.startswith(_FORBIDDEN_PROMPT_FLAG_PREFIXES):
            raise ValueError(f"Forbidden CLI prompt argument detected ({arg[:12]!r}); prompts must use stdin pipe.")


def parse_semver_tuple(version: str | None) -> tuple[int, int, int] | None:
    """提取版本号中的 `(major, minor, patch)` 三元组用于最低版本比较。"""
    if not version:
        return None
    match = _VERSION_RE.search(version)
    if match is None:
        return None
    core = match.group(1).split("-", maxsplit=1)[0].split("+", maxsplit=1)[0]
    parts = core.split(".")
    if len(parts) < 3:
        return None
    try:
        return (int(parts[0]), int(parts[1]), int(parts[2]))
    except ValueError:
        return None


def version_is_below(installed: str | None, minimum: str) -> bool:
    """判断已安装版本是否低于最低要求版本；版本号无法解析时返回 False。"""
    cur = parse_semver_tuple(installed)
    req = parse_semver_tuple(minimum)
    if cur is None or req is None:
        return False
    return cur < req


class BoundedStderrBuffer:
    """有界字节环形缓冲（默认 4KB），防止失控子进程刷爆宿主内存。"""

    def __init__(self, max_bytes: int = STDERR_RING_LIMIT_BYTES) -> None:
        if max_bytes < 64:
            raise ValueError("max_bytes must be >= 64")
        self._max_bytes = max_bytes
        self._chunks: deque[bytes] = deque()
        self._total = 0

    def append(self, chunk: bytes) -> None:
        """追加原始字节块并淘汰超出容量上限的头部字节。"""
        if not chunk:
            return
        if len(chunk) >= self._max_bytes:
            self._chunks.clear()
            self._chunks.append(chunk[-self._max_bytes :])
            self._total = self._max_bytes
            return
        self._chunks.append(chunk)
        self._total += len(chunk)
        while self._total > self._max_bytes and self._chunks:
            excess = self._total - self._max_bytes
            head = self._chunks.popleft()
            if len(head) > excess:
                self._chunks.appendleft(head[excess:])
                self._total -= excess
            else:
                self._total -= len(head)

    def text(self) -> str:
        """将当前环形缓冲按 UTF-8（容错替换）解码为文本。"""
        return b"".join(self._chunks).decode("utf-8", errors="replace")


def _empty_str_list() -> list[str]:
    return []


def _empty_any_dict() -> dict[str, Any]:
    return {}


def _empty_usage_list() -> list[StreamLlmUsage]:
    return []


def _empty_obj_dict() -> dict[str, object]:
    return {}


def _empty_str_dict() -> dict[str, str]:
    return {}


@dataclass
class SubprocessStreamState:
    """单次子进程运行期累积的流式状态对象。"""

    text_chunks: list[str] = field(default_factory=_empty_str_list)
    thinking_chunks: list[str] = field(default_factory=_empty_str_list)
    max_thinking_chars: int = field(default=MAX_THINKING_CHARS, repr=False)
    _thinking_chars: int = field(default=0, init=False, repr=False)
    _thinking_truncated: bool = field(default=False, init=False, repr=False)
    harness_ref: str | None = None
    requests: int = 0
    tool_calls: int = 0
    prompt_tokens: int = 0
    completion_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0
    reasoning_tokens: int = 0
    context: ContextSnapshot | None = None
    suggestion: str | None = None
    turn_completed: bool = False
    terminal_error: BaseException | None = None
    extra: dict[str, Any] = field(default_factory=_empty_any_dict)
    pending_llm_usages: list[StreamLlmUsage] = field(default_factory=_empty_usage_list)
    tool_arguments: dict[str, object] = field(default_factory=_empty_obj_dict)
    tool_names: dict[str, str] = field(default_factory=_empty_str_dict)
    changed_files: ChangedFilesTracker = field(default_factory=ChangedFilesTracker)

    def record_llm_usage(self, usage: StreamLlmUsage) -> None:
        """登记单轮模型请求用量，供 `SubprocessRunHandle` 写入 `llm.request` Span。"""
        self.pending_llm_usages.append(usage)

    def drain_llm_usages(self) -> list[StreamLlmUsage]:
        """原子取出并清空已登记的模型请求用量列表。"""
        items = list(self.pending_llm_usages)
        self.pending_llm_usages.clear()
        return items

    def record_tool_arguments(self, call_id: str, arguments: object) -> None:
        """暂存工具调用参数以供 `HarnessToolSpan` 与终态文件变更提取按 `call_id` 关联。"""
        if call_id and arguments is not None:
            self.tool_arguments[call_id] = arguments

    def record_tool_call(self, call_id: str, tool_name: str, arguments: object) -> None:
        """同时暂存工具名与参数，供 `TOOL_STARTED` 追踪与 `TOOL_FINISHED` 文件变更提取复用。"""
        if not call_id:
            return
        if tool_name:
            self.tool_names[call_id] = tool_name
        if arguments is not None:
            self.tool_arguments[call_id] = arguments

    def peek_tool_arguments(self, call_id: str) -> object:
        """只读查看指定 `call_id` 的工具调用参数，避免在 `TOOL_STARTED` 阶段过早销毁导致终态提取丢失。"""
        return self.tool_arguments.get(call_id)

    def peek_tool_name(self, call_id: str) -> str:
        """只读查看指定 `call_id` 对应的工具名称。"""
        return self.tool_names.get(call_id, "")

    def pop_tool_arguments(self, call_id: str) -> object:
        """取出指定 `call_id` 的工具调用参数。"""
        return self.tool_arguments.pop(call_id, None)

    def pop_tool_call(self, call_id: str) -> tuple[str, object]:
        """终态清理并取出指定 `call_id` 关联的工具名称与参数。"""
        return self.tool_names.pop(call_id, ""), self.tool_arguments.pop(call_id, None)

    def changed_files_snapshot(self) -> tuple[ChangedFileEntry, ...]:
        """导出本轮成功完成的文件变更快照元组。"""
        return self.changed_files.snapshot()

    def usage_snapshot(self) -> UsageSnapshot:
        """构造当前累计精确整型用量快照。"""
        return UsageSnapshot(
            requests=self.requests,
            tool_calls=self.tool_calls,
            prompt_tokens=self.prompt_tokens,
            completion_tokens=self.completion_tokens,
            cache_read_tokens=self.cache_read_tokens,
            cache_write_tokens=self.cache_write_tokens,
            reasoning_tokens=self.reasoning_tokens,
        )

    def output_text(self) -> str:
        """返回拼接后的完整文本输出。"""
        return "".join(self.text_chunks)

    @property
    def has_thinking(self) -> bool:
        """是否已累积至少一段推理思考内容（含截断后状态）。"""
        return bool(self.thinking_chunks)

    def append_thinking(self, chunk: str, *, separator: str = "") -> None:
        """有界追加推理思考分片；超过 `max_thinking_chars` 后截断并仅附加一次截断标记，后续分片不再驻留内存。"""
        if not chunk or self._thinking_truncated:
            return
        piece = f"{separator}{chunk}" if (separator and self.thinking_chunks) else chunk
        remaining = self.max_thinking_chars - self._thinking_chars
        if len(piece) <= remaining:
            self.thinking_chunks.append(piece)
            self._thinking_chars += len(piece)
            return
        if remaining > 0:
            self.thinking_chunks.append(piece[:remaining])
            self._thinking_chars += remaining
        self.thinking_chunks.append(THINKING_TRUNCATED_MARKER)
        self._thinking_truncated = True

    def thinking_text(self) -> str:
        """返回拼接后的完整推理思考文本。"""
        return "".join(self.thinking_chunks)


def resolve_executable(binary: str, *, env: Mapping[str, str] | None = None) -> str | None:
    """跨平台定位可执行文件路径；Windows 下补齐 `PATHEXT` 默认值，支持 `.cmd`/`.bat`/`.exe` 并过滤 `.ps1`。"""
    return resolve_executable_path(binary, env=env)


async def probe_cli_version(
    binary: str,
    *,
    args: Sequence[str] = ("--version",),
    env: Mapping[str, str] | None = None,
    timeout: float = 5.0,
) -> tuple[bool, str | None]:
    """安全探测本机 CLI 可执行文件是否安装及其版本号（严格使用 `create_subprocess_exec`）。"""
    resolved = resolve_executable(binary, env=env)
    if resolved is None:
        return False, None
    argv = resolve_argv_executable((resolved, *args), env=env)
    proc: asyncio.subprocess.Process | None = None
    job: WinJobObject | None = None
    creating = asyncio.ensure_future(
        asyncio.create_subprocess_exec(
            *argv,
            stdin=asyncio.subprocess.DEVNULL,
            stdout=PIPE,
            stderr=PIPE,
            env=dict(env) if env is not None else None,
            **process_group_spawn_kwargs(),
        )
    )
    try:
        spawned = await asyncio.shield(creating)
        proc = spawned
        job = attach_process_to_job(spawned.pid)
        stdout_b, stderr_b = await asyncio.wait_for(spawned.communicate(), timeout=timeout)
    except asyncio.CancelledError:
        await _cleanup_cancelled_probe(creating, proc, job=job)
        raise
    except TimeoutError:
        await _cleanup_probe_process(proc, job=job)
        return True, None
    except OSError:
        return False, None
    finally:
        if job is not None:
            job.close()

    combined = f"{stdout_b.decode('utf-8', errors='replace')}\n{stderr_b.decode('utf-8', errors='replace')}".strip()
    if spawned.returncode != 0 and not combined:
        return True, None
    match = _VERSION_RE.search(combined)
    if match is not None:
        return True, match.group(1)
    first_line = combined.splitlines()[0].strip() if combined else None
    return True, first_line or None


async def _cleanup_cancelled_probe(
    creating: asyncio.Future[asyncio.subprocess.Process],
    proc: asyncio.subprocess.Process | None,
    *,
    job: WinJobObject | None = None,
) -> None:
    spawned = proc
    if spawned is None:
        with contextlib.suppress(OSError, RuntimeError, asyncio.CancelledError):
            spawned = await creating
    if spawned is not None:
        if job is None:
            job = attach_process_to_job(spawned.pid)
        try:
            await _cleanup_probe_process(spawned, job=job)
        finally:
            if job is not None:
                job.close()


async def _cleanup_probe_process(
    proc: asyncio.subprocess.Process | None,
    *,
    job: WinJobObject | None = None,
) -> None:
    if proc is None or proc.returncode is not None:
        return
    await stop_process_group(proc.pid, 2.0, job_handle=job)
    with contextlib.suppress(ProcessLookupError):
        await proc.wait()


def append_raw_line(path: Path, line: str) -> None:
    """将脱敏后的原始 NDJSON 行追加写入调试日志文件。"""
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a", encoding="utf-8") as fp:
        fp.write(line)
        if not line.endswith("\n"):
            fp.write("\n")


__all__ = [
    "DEFAULT_STOP_GRACE_SECONDS",
    "MAX_THINKING_CHARS",
    "STDERR_RING_LIMIT_BYTES",
    "STDOUT_STREAM_LIMIT_BYTES",
    "THINKING_TRUNCATED_MARKER",
    "BoundedStderrBuffer",
    "SubprocessStreamState",
    "append_raw_line",
    "assert_no_prompt_cli_args",
    "parse_semver_tuple",
    "probe_cli_version",
    "resolve_executable",
    "version_is_below",
]
