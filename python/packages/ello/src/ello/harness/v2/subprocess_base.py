# pyright: strict
"""外部 CLI Harness 公共子进程基类。

统一收口：
- 强制经 `stdin` 管道发送提示词（严格禁止 `-p=` / `--prompt=` 命令行参数泄漏）；
- `asyncio.create_subprocess_exec` + `start_new_session=True` 独立进程组管理与 `SIGTERM -> SIGKILL` 清理；
- 显式生命周期状态机（`pending -> starting -> streaming -> closing`，零 `started.wait()` 死锁）；
- `CredentialFilter` 环境变量清洗与 `redact_tool_output` 输出脱敏钩子；
- 有界 4KB `stderr` 环形缓冲、可选 `.raw.jsonl` 调试归档与 Per-Harness 并发错峰门禁。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import re
import shutil
from abc import ABC, abstractmethod
from asyncio.subprocess import PIPE
from collections import deque
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from loguru import logger
from pydantic import JsonValue

from ello.core.errors import DomainError
from ello.realtime import (
    SecretRedactor,
    SessionEventType,
    redact_tool_output,
)
from ello.tracing.context import W3CTraceContext, inject_trace_env
from ello_agent.environment import stop_process_group

from ._tracing_bridge import HarnessSpanBridge, StreamLlmUsage, to_bridge_run_status
from .base import (
    DEFAULT_DENIED_ENV_NAMES,
    RUN_SCOPED_ENV_NAMES,
    ContextSnapshot,
    CredentialFilter,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessFullAccessForbiddenError,
    HarnessId,
    HarnessProcessError,
    HarnessRunHandle,
    HarnessRunRequest,
    HarnessRunResult,
    RunInput,
    RunLifecycleState,
    RunTerminalStatus,
    UsageSnapshot,
    build_run_scoped_env,
    redact_harness_event,
    render_run_inputs,
    resolve_w3c_trace_context,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

DEFAULT_STOP_GRACE_SECONDS = 5.0
STDERR_RING_LIMIT_BYTES = 4096
STDOUT_STREAM_LIMIT_BYTES = 4 * 1024 * 1024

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


@dataclass
class SubprocessStreamState:
    """单次子进程运行期累积的流式状态对象。"""

    text_chunks: list[str] = field(default_factory=_empty_str_list)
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

    def record_llm_usage(self, usage: StreamLlmUsage) -> None:
        """登记单轮模型请求用量，供 `SubprocessRunHandle` 写入 `llm.request` Span。"""
        self.pending_llm_usages.append(usage)

    def drain_llm_usages(self) -> list[StreamLlmUsage]:
        """原子取出并清空已登记的模型请求用量列表。"""
        items = list(self.pending_llm_usages)
        self.pending_llm_usages.clear()
        return items

    def record_tool_arguments(self, call_id: str, arguments: object) -> None:
        """暂存工具调用参数以供 `HarnessToolSpan` 按 `call_id` 关联脱敏记录。"""
        if call_id and arguments is not None:
            self.tool_arguments[call_id] = arguments

    def pop_tool_arguments(self, call_id: str) -> object:
        """取出指定 `call_id` 的工具调用参数。"""
        return self.tool_arguments.pop(call_id, None)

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
    proc: asyncio.subprocess.Process | None = None
    try:
        proc = await asyncio.create_subprocess_exec(
            resolved,
            *args,
            stdin=asyncio.subprocess.DEVNULL,
            stdout=PIPE,
            stderr=PIPE,
            env=dict(env) if env is not None else None,
            start_new_session=True,
        )
        stdout_b, stderr_b = await asyncio.wait_for(proc.communicate(), timeout=timeout)
    except TimeoutError:
        if proc is not None and proc.returncode is None:
            await stop_process_group(proc.pid, 2.0)
            with contextlib.suppress(ProcessLookupError):
                await proc.wait()
        return True, None
    except OSError:
        return False, None

    combined = f"{stdout_b.decode('utf-8', errors='replace')}\n{stderr_b.decode('utf-8', errors='replace')}".strip()
    if proc.returncode != 0 and not combined:
        return True, None
    match = _VERSION_RE.search(combined)
    if match is not None:
        return True, match.group(1)
    first_line = combined.splitlines()[0].strip() if combined else None
    return True, first_line or None


def resolve_executable(binary: str, *, env: Mapping[str, str] | None = None) -> str | None:
    """定位可执行文件路径；支持绝对路径与 PATH 查找。"""
    candidate = Path(binary)
    if candidate.is_absolute() or os.sep in binary:
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
        return None
    search_path = env.get("PATH") if env is not None else None
    return shutil.which(binary, path=search_path)


def _append_raw_line(path: Path, line: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("a", encoding="utf-8") as fp:
        fp.write(line)
        if not line.endswith("\n"):
            fp.write("\n")


class SubprocessHarness(ABC):
    """外部 CLI Harness 抽象基类（Claude / Codex / Agy 共用）。

    子类仅需专注协议钩子：
    - `build_argv(request)`：生成不含提示词的参数数组；
    - `format_stdin_message(request, prompt_text)`：生成写入 `stdin` 的首轮载荷；
    - `translate_ndjson_event(frame, request, state)`：将原生 JSON 行翻译为统一 `HarnessEvent`；
    - `handle_control_request(frame, request, state)`：将交互审批回调桥接至 `ApprovalBridge`。
    """

    id: HarnessId

    def __init__(
        self,
        *,
        binary: str,
        credential_filter: CredentialFilter | None = None,
        redactor: SecretRedactor | None = None,
        concurrency_gate: HarnessConcurrencyGate | None = None,
        stop_grace_seconds: float = DEFAULT_STOP_GRACE_SECONDS,
        default_timeout_seconds: float | None = None,
        extra_env_pass: Sequence[str] = (),
        tracing: Tracing | None = None,
    ) -> None:
        self._binary = binary
        self._credential_filter = credential_filter or CredentialFilter()
        self._redactor = self._credential_filter.build_redactor(redactor)
        self._concurrency_gate = concurrency_gate or HarnessConcurrencyGate(self.id)
        self._stop_grace_seconds = stop_grace_seconds
        self._default_timeout_seconds = default_timeout_seconds
        self._extra_env_pass = tuple(extra_env_pass)
        self._tracing = tracing

    @property
    def tracing(self) -> Tracing | None:
        """可选绑定的 Tracing 管线（未配置时为 None，零开销降级）。"""
        return self._tracing

    @property
    def binary(self) -> str:
        """当前配置的 CLI 可执行文件名或路径。"""
        return self._binary

    @property
    def concurrency_gate(self) -> HarnessConcurrencyGate:
        """当前 Harness 的并发与启动错峰门禁。"""
        return self._concurrency_gate

    @property
    def redactor(self) -> SecretRedactor:
        """当前 Harness 绑定的统一输出脱敏器。"""
        return self._redactor

    @property
    def stop_grace_seconds(self) -> float:
        """优雅终止进程组时的 `SIGTERM -> SIGKILL` 宽限秒数。"""
        return self._stop_grace_seconds

    @property
    def default_timeout_seconds(self) -> float | None:
        """单次子进程运行的默认超时上限（秒）。"""
        return self._default_timeout_seconds

    def enforce_permission_baseline(self, request: HarnessRunRequest) -> None:
        """校验宿主安全基线：未显式开启 `allow_full_access` 时拒绝 `full_access` 模式。"""
        if request.permission_mode == "full_access" and not request.boundary.allow_full_access:
            raise HarnessFullAccessForbiddenError(
                "full_access mode requires ExecutionBoundary.allow_full_access=True.",
                harness=self.id,
            )

    def resolve_binary(self, env: Mapping[str, str] | None = None) -> str:
        """解析待启动的可执行文件路径；找不到时保留原名交由 exec 报告。"""
        return resolve_executable(self._binary, env=env) or self._binary

    def build_env(
        self,
        request: HarnessRunRequest,
        *,
        active_trace: W3CTraceContext | None = None,
    ) -> dict[str, str]:
        """构造经过 `CredentialFilter` 清洗的子进程环境，并经 `inject_trace_env()` 注入 W3C 追踪变量。"""
        base_env = dict(request.boundary.env) if request.boundary.env else dict(os.environ)
        resolved_trace = resolve_w3c_trace_context(request, active_override=active_trace)
        overrides: dict[str, str] = inject_trace_env(build_run_scoped_env(request), resolved_trace)
        overrides.update(self.extra_env(request))
        return self._credential_filter.sanitize(
            base_env,
            extra_pass=self._extra_env_pass,
            explicit_overrides=overrides,
        )

    def redactor_for_request(self, request: HarnessRunRequest) -> SecretRedactor:
        """构造包含当前 Run 临时 `run_token` 的输出脱敏器，防止临时令牌泄漏到日志或事件。"""
        if not request.run_token:
            return self._redactor
        return self._credential_filter.build_redactor(self._redactor, extra_secrets=(request.run_token,))

    def extra_env(self, request: HarnessRunRequest) -> Mapping[str, str]:
        """子类附加的受控环境变量覆盖（如 `AGY_CLI_DISABLE_AUTO_UPDATE=true`）。"""
        return {}

    def keep_stdin_open_for_turn(self, request: HarnessRunRequest) -> bool:
        """首轮提示词写入后是否保持 `stdin` 开启以接收交互审批回复或运行中 Steer。"""
        return True

    def format_steer_message(self, item: RunInput, request: HarnessRunRequest) -> bytes | None:
        """将运行中 Steer 输入编码为写入子进程 `stdin` 的字节帧；不支持时返回 None。"""
        return None

    def cli_resume_command(self, harness_ref: str | None) -> str | None:
        """根据外部 CLI 原生会话 ID 构造 `Continue in terminal` 接力命令。"""
        return None

    def transport_mode(self) -> str:
        """当前适配器使用的传输模式标识。"""
        return "stream_json"

    def redact_output(
        self,
        tool: str,
        content: JsonValue | Mapping[str, JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> JsonValue:
        """统一工具输出脱敏钩子，委托 `ello.realtime.redact_tool_output` 执行清洗。"""
        return redact_tool_output(tool, content, meta, redactor=self._redactor)

    def redact_text(self, text: str) -> str:
        """对纯文本输出或错误尾部执行敏感凭据脱敏。"""
        return self._redactor.redact_text(text)

    async def before_start(self, request: HarnessRunRequest) -> None:
        """启动子进程前的前置守卫钩子（如 AGY 熔断器前置校验）。"""
        self.enforce_permission_baseline(request)

    async def on_run_error(
        self,
        error: BaseException,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> BaseException:
        """运行发生结构化错误时的后置钩子（例如 AGY 触发熔断并推送高优 Inbox 告警）。"""
        return error

    def classify_process_error(
        self,
        returncode: int,
        stderr_text: str,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> DomainError:
        """将子进程非零退出码与 stderr 文本分类为结构化异常（含单 Run 令牌脱敏）。"""
        safe_stderr = self.redactor_for_request(request).redact_text(stderr_text).strip()
        summary = safe_stderr.splitlines()[-1] if safe_stderr else f"exit code {returncode}"
        return HarnessProcessError(
            f"{self.id} subprocess failed (exit={returncode}): {summary}",
            harness=self.id,
            details={"exit_code": returncode, "stderr_tail": safe_stderr[-512:]},
        )

    @abstractmethod
    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造不含提示词的子进程参数数组。"""

    @abstractmethod
    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        """构造经 `stdin` 管道发送的首轮提示词字节载荷。"""

    @abstractmethod
    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将单行原生 NDJSON 帧翻译为零条或多条规范化 `HarnessEvent`。"""

    async def handle_control_request(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> bytes | None:
        """处理子进程发出的交互式审批/控制请求，返回需回写给 `stdin` 的字节帧。"""
        return None

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """校验前置门禁并启动托管子进程运行，立即返回显式状态机句柄。"""
        await self.before_start(request)
        return SubprocessRunHandle(self, request)


class SubprocessRunHandle:
    """外部 CLI 子进程运行句柄。

    状态机严格单调推进：`pending -> starting -> streaming -> closing`。
    取消在任意阶段均可立即生效，完全杜绝旧版 `started.wait()` 阻塞死锁。
    """

    def __init__(self, harness: SubprocessHarness, request: HarnessRunRequest) -> None:
        self._harness = harness
        self._request = request
        self._state: RunLifecycleState = "pending"
        self._cancelled = False
        self._proc: asyncio.subprocess.Process | None = None
        self._stdin_lock = asyncio.Lock()
        self._stdin_closed = False
        self._stop_task: asyncio.Task[None] | None = None
        self._stream_state = SubprocessStreamState(harness_ref=request.harness_ref)
        self._stderr_buf = BoundedStderrBuffer()
        self._run_redactor = harness.redactor_for_request(request)
        self._span_bridge = HarnessSpanBridge(
            harness=harness.id,
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            model=request.model,
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            worktree_id=request.worktree_id,
            input_text=render_run_inputs(request.inputs) or None,
            parent_context=resolve_w3c_trace_context(request),
            borrowed_run_span=request.run_span,
            tracing=harness.tracing,
        )
        self._driver: asyncio.Task[HarnessRunResult] = asyncio.create_task(self._drive())

    @property
    def run_id(self) -> str:
        """当前运行 ID。"""
        return self._request.run_id

    @property
    def state(self) -> RunLifecycleState:
        """当前显式生命周期状态。"""
        return self._state

    def _transition(self, target: RunLifecycleState, *, reason: str | None = None) -> None:
        if self._state == target:
            return
        self._state = target
        payload: dict[str, JsonValue] = {"state": target}
        if reason is not None:
            payload["reason"] = reason
        self._emit(
            HarnessEvent(
                event=SessionEventType.RUN_STATE,
                session_id=self._request.session_id,
                harness=self._harness.id,
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    def _emit(self, event: HarnessEvent) -> None:
        sink = self._request.event_sink
        if sink is not None:
            sink.emit(redact_harness_event(event, self._run_redactor))

    async def _write_stdin(self, data: bytes) -> bool:
        proc = self._proc
        if proc is None or proc.stdin is None or self._stdin_closed or proc.returncode is not None:
            return False
        async with self._stdin_lock:
            if self._stdin_closed or proc.stdin.is_closing() or proc.returncode is not None:
                return False
            try:
                proc.stdin.write(data)
                await proc.stdin.drain()
            except (BrokenPipeError, ConnectionResetError, OSError):
                self._stdin_closed = True
                return False
            return True

    async def _close_stdin(self) -> None:
        proc = self._proc
        if proc is None or proc.stdin is None:
            return
        async with self._stdin_lock:
            if self._stdin_closed:
                return
            self._stdin_closed = True
            with contextlib.suppress(OSError):
                proc.stdin.close()

    async def steer(self, item: RunInput) -> bool:
        """在 `streaming` 阶段向保持开启的 `stdin` 管道实时注入 Steer 帧。"""
        if self._state != "streaming" or self._cancelled or self._stdin_closed:
            return False
        payload = self._harness.format_steer_message(item, self._request)
        if payload is None:
            return False
        return await self._write_stdin(payload)

    async def _stop_process_group_once(self) -> None:
        proc = self._proc
        if proc is None or proc.returncode is not None:
            return
        if self._stop_task is None:
            self._stop_task = asyncio.create_task(stop_process_group(proc.pid, self._harness.stop_grace_seconds))
        await asyncio.shield(self._stop_task)
        with contextlib.suppress(ProcessLookupError, OSError):
            await proc.wait()

    async def cancel(self) -> None:
        """在任意状态（含 `pending`/`starting`）立即取消运行并回收进程组，零阻塞死锁。"""
        if self._driver.done():
            return
        self._cancelled = True
        self._transition("closing", reason="cancelled")
        await self._close_stdin()
        if self._proc is not None and self._proc.returncode is None:
            await self._stop_process_group_once()
        if not self._driver.done():
            self._driver.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._driver

    async def wait(self) -> HarnessRunResult:
        """等待运行结束并返回规范化结果；若触发 ToS 熔断等致命异常则向上抛出。"""
        return await self._driver

    def _compose_prompt_text(self) -> str:
        parts: list[str] = []
        if self._request.handoff_pack is not None and self._request.handoff_pack.summary_markdown:
            parts.append(self._request.handoff_pack.summary_markdown)
        user_text = render_run_inputs(self._request.inputs)
        if user_text:
            parts.append(user_text)
        return "\n\n".join(parts)

    async def _spawn_process(self) -> asyncio.subprocess.Process:
        env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        executable = self._harness.resolve_binary(env)
        argv = self._harness.build_argv(self._request, executable=executable)
        assert_no_prompt_cli_args(argv)
        creating = asyncio.ensure_future(
            asyncio.create_subprocess_exec(
                *argv,
                cwd=str(self._request.boundary.cwd),
                env=env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=PIPE,
                start_new_session=True,
                limit=STDOUT_STREAM_LIMIT_BYTES,
            )
        )
        try:
            proc = await asyncio.shield(creating)
        except asyncio.CancelledError:
            with contextlib.suppress(Exception):
                spawned = await creating
                await stop_process_group(spawned.pid, self._harness.stop_grace_seconds)
                await spawned.wait()
            raise
        return proc

    async def _drain_stderr(self, stream: asyncio.StreamReader) -> None:
        while chunk := await stream.read(4096):
            self._stderr_buf.append(chunk)

    def _record_event_to_span(self, event: HarnessEvent) -> None:
        if event.event == SessionEventType.TEXT_DELTA:
            self._span_bridge.on_first_chunk("text")
            return
        if event.event == SessionEventType.THINKING_DELTA:
            self._span_bridge.on_first_chunk("reasoning")
            return
        if event.event == SessionEventType.TOOL_STARTED:
            call_id = str(event.payload.get("call_id") or "")
            tool_name = str(event.payload.get("name") or "tool")
            arguments = self._stream_state.pop_tool_arguments(call_id)
            self._span_bridge.on_tool_started(call_id, tool_name, arguments=arguments)
            return
        if event.event == SessionEventType.TOOL_FINISHED:
            call_id = str(event.payload.get("call_id") or "")
            outcome = str(event.payload.get("outcome") or "success")
            self._span_bridge.on_tool_finished(
                call_id,
                outcome=outcome,
                result=event.payload.get("output"),
            )

    async def _handle_stdout_frame(self, frame: dict[str, Any]) -> bool:
        """处理单帧子进程 NDJSON，返回 True 表示应提前结束读取循环。"""
        reply = await self._harness.handle_control_request(frame, self._request, self._stream_state)
        if reply is not None:
            await self._write_stdin(reply)
            return False
        events = self._harness.translate_ndjson_event(frame, self._request, self._stream_state)
        for event in events:
            self._record_event_to_span(event)
            self._emit(event)
        for usage in self._stream_state.drain_llm_usages():
            self._span_bridge.on_llm_usage(usage)
        if self._stream_state.terminal_error is not None:
            await self._close_stdin()
            return True
        if self._stream_state.turn_completed:
            await self._close_stdin()
        return False

    async def _consume_stdout(self, stream: asyncio.StreamReader) -> None:
        raw_path = self._request.raw_log_path
        while raw_line := await stream.readline():
            line = raw_line.decode("utf-8", errors="replace").strip()
            if not line:
                continue
            if raw_path is not None:
                safe_raw = self._run_redactor.redact_text(line)
                await asyncio.to_thread(_append_raw_line, raw_path, safe_raw)
            try:
                parsed: object = json.loads(line)
            except json.JSONDecodeError:
                logger.debug(
                    "跳过非 JSON 子进程输出行 ({}): {}",
                    self._harness.id,
                    self._run_redactor.redact_text(line[:160]),
                )
                continue
            if isinstance(parsed, dict) and await self._handle_stdout_frame(cast(dict[str, Any], parsed)):
                break

    def _build_result(
        self,
        status: RunTerminalStatus,
        *,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> HarnessRunResult:
        ref = self._stream_state.harness_ref
        safe_output = self._run_redactor.redact_text(self._stream_state.output_text())
        raw_suggestion = self._stream_state.suggestion
        safe_suggestion = self._run_redactor.redact_text(raw_suggestion) if raw_suggestion is not None else None
        safe_error_message = self._run_redactor.redact_text(error_message) if error_message is not None else None
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness=self._harness.id,
            status=status,
            output=safe_output,
            harness_ref=ref,
            cli_resume_command=self._harness.cli_resume_command(ref),
            usage=self._stream_state.usage_snapshot(),
            context=self._stream_state.context,
            suggestion=safe_suggestion,
            error_code=error_code,
            error_message=safe_error_message,
            transport_mode=self._harness.transport_mode(),
        )

    async def _execute_with_process(self, proc: asyncio.subprocess.Process) -> HarnessRunResult:
        prompt_text = self._compose_prompt_text()
        stdin_payload = self._harness.format_stdin_message(self._request, prompt_text)
        self._span_bridge.start_turn_llm(model=self._request.model, input_payload=prompt_text)
        await self._write_stdin(stdin_payload)
        if not self._harness.keep_stdin_open_for_turn(self._request):
            await self._close_stdin()

        self._transition("streaming")
        if proc.stdout is None or proc.stderr is None:
            raise HarnessProcessError("Subprocess pipes are unavailable", harness=self._harness.id)

        stderr_task = asyncio.create_task(self._drain_stderr(proc.stderr))
        try:
            await self._consume_stdout(proc.stdout)
            if self._stream_state.terminal_error is not None:
                await self._close_stdin()
                await self._stop_process_group_once()
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(stderr_task, timeout=1.0)
                returncode = proc.returncode if proc.returncode is not None else -1
            else:
                await stderr_task
                returncode = await proc.wait()
        finally:
            if not stderr_task.done():
                stderr_task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await stderr_task

        if self._stream_state.terminal_error is not None:
            processed = await self._harness.on_run_error(
                self._stream_state.terminal_error, self._request, self._stream_state
            )
            self._emit_error_event(processed)
            raise processed

        if self._cancelled:
            return self._build_result("cancelled")

        if returncode != 0:
            safe_stderr = self._run_redactor.redact_text(self._stderr_buf.text())
            err = self._harness.classify_process_error(
                returncode,
                safe_stderr,
                self._request,
                self._stream_state,
            )
            processed = await self._harness.on_run_error(err, self._request, self._stream_state)
            self._emit_error_event(processed)
            raise processed

        return self._build_result("completed")

    def _emit_error_event(self, error: BaseException) -> None:
        code = error.code.value if isinstance(error, DomainError) else type(error).__name__
        payload: dict[str, JsonValue] = {
            "code": code,
            "message": self._run_redactor.redact_text(str(error)),
        }
        if isinstance(error, DomainError) and error.details:
            payload["details"] = redact_tool_output("harness_error", error.details, redactor=self._run_redactor)
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness=self._harness.id,
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    async def _drive(self) -> HarnessRunResult:
        timeout = (
            self._request.timeout_seconds
            if self._request.timeout_seconds is not None
            else self._harness.default_timeout_seconds
        )
        try:
            if self._cancelled:
                self._transition("closing", reason="cancelled")
                self._span_bridge.finish_run(status="cancelled")
                return self._build_result("cancelled")
            async with self._harness.concurrency_gate.acquire():
                if self._cancelled:
                    self._transition("closing", reason="cancelled")
                    self._span_bridge.finish_run(status="cancelled")
                    return self._build_result("cancelled")
                self._transition("starting")
                self._proc = await self._spawn_process()
                if timeout is not None and timeout > 0:
                    async with asyncio.timeout(timeout):
                        result = await self._execute_with_process(self._proc)
                else:
                    result = await self._execute_with_process(self._proc)
                self._span_bridge.finish_run(
                    status=to_bridge_run_status(result.status),
                    output=result.output or None,
                    error_type=result.error_code,
                    error_message=result.error_message,
                )
                self._transition("closing", reason=result.status)
                return result
        except TimeoutError:
            self._transition("closing", reason="timeout")
            await self._stop_process_group_once()
            self._span_bridge.finish_run(
                status="failed",
                error_type="RUN_TIMEOUT",
                error_message=f"{self._harness.id} run timed out",
            )
            self._emit(
                HarnessEvent(
                    event=SessionEventType.ERROR,
                    session_id=self._request.session_id,
                    harness=self._harness.id,
                    run_id=self._request.run_id,
                    payload={"code": "RUN_TIMEOUT", "message": f"{self._harness.id} run timed out"},
                )
            )
            return self._build_result("timeout", error_code="RUN_TIMEOUT", error_message="Harness run timed out")
        except asyncio.CancelledError:
            self._cancelled = True
            self._transition("closing", reason="cancelled")
            await self._stop_process_group_once()
            self._span_bridge.finish_run(status="cancelled")
            return self._build_result("cancelled")
        except OSError as exc:
            self._transition("closing", reason="failed")
            err = HarnessProcessError(
                f"Failed to launch {self._harness.id} subprocess: {exc}",
                harness=self._harness.id,
            )
            self._span_bridge.finish_run(status="failed", error_type=err.harness_code.value, error_message=err.message)
            self._emit_error_event(err)
            raise err from exc
        except BaseException as exc:
            err_code = exc.code.value if isinstance(exc, DomainError) else type(exc).__name__
            self._span_bridge.finish_run(status="failed", error_type=err_code, error_message=str(exc))
            raise
        finally:
            await self._close_stdin()
            if self._proc is not None and self._proc.returncode is None:
                await self._stop_process_group_once()
            self._span_bridge.finish_run(status="cancelled")
            if self._state != "closing":
                self._transition("closing")


__all__ = [
    "DEFAULT_DENIED_ENV_NAMES",
    "DEFAULT_STOP_GRACE_SECONDS",
    "RUN_SCOPED_ENV_NAMES",
    "STDERR_RING_LIMIT_BYTES",
    "BoundedStderrBuffer",
    "CredentialFilter",
    "SubprocessHarness",
    "SubprocessRunHandle",
    "SubprocessStreamState",
    "assert_no_prompt_cli_args",
    "parse_semver_tuple",
    "probe_cli_version",
    "resolve_executable",
    "version_is_below",
]
