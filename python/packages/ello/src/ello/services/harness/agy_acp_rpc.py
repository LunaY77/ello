# pyright: strict
"""Antigravity 官方 `agy acp` NDJSON JSON-RPC 2.0 传输、握手校验、事件翻译与审批回调。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import time
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Any, Final, cast

from pydantic import JsonValue

from ello import __version__
from ello.core.errors import DomainError, TosViolationError
from ello.core.logging import log
from ello.services.realtime import SecretRedactor, SessionEventType, redact_tool_output
from ello_agent.environment import WinJobObject, attach_process_to_job, stop_process_group

from ._tracing_bridge import HarnessSpanBridge
from .agy_guard import (
    ACP_AUTH_REQUIRED_CODE,
    MIN_AGY_VERSION,
    OUTDATED_ACP_VERSION,
    build_agy_client_info,
    classify_agy_error,
    detect_tos_violation,
    int_value,
)
from .agy_parser import accumulate_agy_usage
from .base import (
    ApprovalDecision,
    ApprovalRequest,
    HarnessAuthRequiredError,
    HarnessEvent,
    HarnessProcessError,
    HarnessRunRequest,
)
from .changed_files import record_agy_tool_change
from .subprocess_exec import BoundedStderrBuffer, SubprocessStreamState, version_is_below

ACP_PROTOCOL_VERSION: Final[int] = 1
ACP_MAX_LINE_BYTES: Final[int] = 31 * 1024 * 1024
ACP_MAX_PENDING_REQUESTS: Final[int] = 128
ACP_EXPECTED_SERVER_NAME: Final[str] = "Antigravity ACP Server"
ACP_STOP_GRACE_SECONDS: Final[float] = 4.0
ACP_OPTION_TIMEOUT_SECONDS: Final[float] = 30.0
ACP_SESSION_CLOSE_TIMEOUT_SECONDS: Final[float] = 5.0

_POISONED_SESSION_MARKERS: tuple[str, ...] = (
    "session not found",
    "failed to rebuild agent:",
    "corrupted thought signature",
)

type EmitEventFn = Callable[[HarnessEvent], None]
type NotificationCallback = Callable[[str, Mapping[str, Any]], None]
type ServerRequestCallback = Callable[[Any, str, Mapping[str, Any]], Awaitable[None]]
type RespondFn = Callable[[Any, Mapping[str, Any] | None, Mapping[str, Any] | None], Awaitable[bool]]


class AgyAcpHandshakeError(HarnessProcessError):
    """`agy acp` 协议握手或能力硬校验失败，触发自动降级至 `--print` 旧轨。"""

    def __init__(self, message: str, *, details: dict[str, Any] | None = None) -> None:
        super().__init__(message, harness="agy", details=details)


class AgyAcpRpcError(HarnessProcessError):
    """`agy acp` 服务端返回结构化 JSON-RPC 错误。"""

    def __init__(
        self,
        message: str,
        *,
        rpc_code: int,
        is_poisoned_session: bool = False,
        details: dict[str, Any] | None = None,
    ) -> None:
        merged = dict(details) if details else {}
        merged["rpc_code"] = rpc_code
        if is_poisoned_session:
            merged["poisoned_session"] = True
        super().__init__(message, harness="agy", details=merged)
        self.rpc_code = rpc_code
        self.is_poisoned_session = is_poisoned_session


@dataclass(frozen=True, slots=True)
class AgyInitializeInfo:
    """`agy acp` 握手通过后的服务端元信息与能力快照。"""

    protocol_version: int
    server_name: str
    server_version: str
    supports_load_session: bool
    supports_resume: bool
    supports_list: bool
    supports_system_prompt_append: bool
    supports_image_prompt: bool = False
    outdated_hint: str | None = None


def is_poisoned_session_message(message: str) -> bool:
    """判定错误文案是否命中需要淘汰旧 `sessionId` 的中毒会话特征。"""
    lowered = message.lower()
    return any(marker in lowered for marker in _POISONED_SESSION_MARKERS)


def classify_acp_rpc_error(
    code: int,
    message: str,
    *,
    fallback_model: str | None = None,
) -> DomainError:
    """将 ACP JSON-RPC 错误码与文案归类为统一领域错误（含 `-32000` 未登录与 ToS 熔断）。"""
    if code == ACP_AUTH_REQUIRED_CODE:
        return HarnessAuthRequiredError(
            "Antigravity 需要登录 Google 账号，请在 Ello 内点击「使用 Google 登录」完成授权。",
            harness="agy",
            details={"harness": "agy", "rpc_code": code, "harness_error_code": "HARNESS_AUTH_REQUIRED"},
        )
    if detect_tos_violation(message):
        classified_tos = classify_agy_error(message, status_code=403, fallback_model=fallback_model)
        if classified_tos is not None:
            return classified_tos
    classified = classify_agy_error(message, status_code=code, fallback_model=fallback_model)
    if classified is not None:
        return classified
    return AgyAcpRpcError(
        message or f"agy acp RPC error (code={code})",
        rpc_code=code,
        is_poisoned_session=is_poisoned_session_message(message),
    )


def _mapping_field(data: Mapping[str, Any], *keys: str) -> Mapping[str, Any]:
    for key in keys:
        value = data.get(key)
        if isinstance(value, Mapping):
            return cast(Mapping[str, Any], value)
    return {}


def validate_initialize_result(result: Mapping[str, Any]) -> AgyInitializeInfo:
    """对 `agy acp` 的 `initialize` 响应执行严格版本与能力硬校验（RFC-1C §1.1.2）。"""
    protocol_version = result.get("protocolVersion")
    if protocol_version != ACP_PROTOCOL_VERSION:
        raise AgyAcpHandshakeError(
            f"Unsupported ACP protocolVersion: expected {ACP_PROTOCOL_VERSION}, got {protocol_version!r}",
            details={"rpc_code": -32602},
        )
    agent_info = _mapping_field(result, "agentInfo", "agent_info")
    server_name = str(agent_info.get("name") or "")
    server_version = str(agent_info.get("version") or "")
    if server_name != ACP_EXPECTED_SERVER_NAME:
        raise AgyAcpHandshakeError(
            f"Unexpected ACP agentInfo.name: expected {ACP_EXPECTED_SERVER_NAME!r}, got {server_name!r}"
        )
    if not server_version or version_is_below(server_version, MIN_AGY_VERSION):
        raise AgyAcpHandshakeError(
            f"Antigravity ACP Server version {server_version or 'unknown'} is below minimum {MIN_AGY_VERSION}"
        )

    caps = _mapping_field(result, "agentCapabilities", "agent_capabilities")
    load_session = bool(caps.get("loadSession") or caps.get("load_session"))
    session_caps = _mapping_field(caps, "sessionCapabilities", "session_capabilities")
    has_resume = session_caps.get("resume") is not None and session_caps.get("resume") is not False
    has_list = session_caps.get("list") is not None and session_caps.get("list") is not False

    prompt_caps = _mapping_field(caps, "promptCapabilities", "prompt_capabilities")
    has_image_prompt = prompt_caps.get("image") is True

    meta = _mapping_field(caps, "_meta")
    ag_meta = _mapping_field(meta, "antigravity")
    sp_meta = _mapping_field(ag_meta, "systemPrompt", "system_prompt")
    has_sp_append = sp_meta.get("append") is True

    missing: list[str] = []
    if not load_session:
        missing.append("loadSession")
    if not has_resume:
        missing.append("sessionCapabilities.resume")
    if not has_list:
        missing.append("sessionCapabilities.list")
    if not has_sp_append:
        missing.append("_meta.antigravity.systemPrompt.append")
    if missing:
        raise AgyAcpHandshakeError(
            f"Antigravity ACP Server missing required capabilities: {', '.join(missing)}",
            details={"missing_capabilities": missing, "server_version": server_version},
        )

    outdated_hint: str | None = None
    if version_is_below(server_version, OUTDATED_ACP_VERSION):
        outdated_hint = (
            f"Antigravity CLI {server_version} 低于推荐版本 {OUTDATED_ACP_VERSION}，"
            "子代理运行期间可能提前结束 turn，建议升级官方 agy。"
        )
    return AgyInitializeInfo(
        protocol_version=ACP_PROTOCOL_VERSION,
        server_name=server_name,
        server_version=server_version,
        supports_load_session=load_session,
        supports_resume=has_resume,
        supports_list=has_list,
        supports_system_prompt_append=has_sp_append,
        supports_image_prompt=has_image_prompt,
        outdated_hint=outdated_hint,
    )


def build_initialize_params() -> dict[str, Any]:
    """构造诚实声明 `ello` 身份的 ACP `initialize` 请求参数。"""
    return {
        "protocolVersion": ACP_PROTOCOL_VERSION,
        "clientCapabilities": {
            "fs": {"readTextFile": False, "writeTextFile": False},
            "terminal": False,
            "elicitation": {"form": {}, "url": {}},
        },
        "clientInfo": build_agy_client_info(version=__version__),
    }


def _decode_json_dict(raw_line: bytes) -> dict[str, Any] | None:
    text = raw_line.decode("utf-8", errors="replace").strip()
    if not text:
        return None
    try:
        parsed: object = json.loads(text)
    except json.JSONDecodeError:
        return None
    return cast(dict[str, Any], parsed) if isinstance(parsed, dict) else None


class AgyAcpClient:
    """全双工 UTF-8 NDJSON over stdio JSON-RPC 2.0 客户端。"""

    def __init__(
        self,
        proc: asyncio.subprocess.Process,
        *,
        stop_grace_seconds: float = ACP_STOP_GRACE_SECONDS,
        on_notification: NotificationCallback | None = None,
        on_server_request: ServerRequestCallback | None = None,
    ) -> None:
        self._proc = proc
        self._job: WinJobObject | None = attach_process_to_job(proc.pid)
        self._stop_grace_seconds = stop_grace_seconds
        self._on_notification = on_notification
        self._on_server_request = on_server_request
        self._stdin_lock = asyncio.Lock()
        self._next_id = 0
        self._pending: dict[int, asyncio.Future[dict[str, Any]]] = {}
        self._server_request_tasks: set[asyncio.Task[None]] = set()
        self._stderr_buf = BoundedStderrBuffer()
        self._closed = False
        self._initialized = False
        self._init_info: AgyInitializeInfo | None = None
        self._stdout_task: asyncio.Task[None] | None = (
            asyncio.create_task(self._read_stdout_loop()) if proc.stdout is not None else None
        )
        self._stderr_task: asyncio.Task[None] | None = (
            asyncio.create_task(self._read_stderr_loop()) if proc.stderr is not None else None
        )

    @property
    def pid(self) -> int:
        return self._proc.pid

    @property
    def is_alive(self) -> bool:
        return not self._closed and self._proc.returncode is None

    @property
    def initialize_info(self) -> AgyInitializeInfo | None:
        return self._init_info

    @property
    def stderr_tail(self) -> str:
        return self._stderr_buf.text()

    def set_handlers(
        self,
        *,
        on_notification: NotificationCallback | None = None,
        on_server_request: ServerRequestCallback | None = None,
    ) -> None:
        """动态更新通知与服务端请求回调。"""
        self._on_notification = on_notification
        self._on_server_request = on_server_request

    def _allocate_id(self) -> int:
        self._next_id += 1
        return self._next_id

    async def _write_frame(self, payload: Mapping[str, Any]) -> bool:
        if self._closed or self._proc.stdin is None or self._proc.returncode is not None:
            return False
        raw = (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")
        if len(raw) > ACP_MAX_LINE_BYTES:
            raise ValueError(f"ACP frame exceeds {ACP_MAX_LINE_BYTES} bytes limit")
        async with self._stdin_lock:
            if self._closed or self._proc.stdin.is_closing() or self._proc.returncode is not None:
                return False
            try:
                self._proc.stdin.write(raw)
                await self._proc.stdin.drain()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return False
            return True

    async def notify(self, method: str, params: Mapping[str, Any] | None = None) -> bool:
        """发送无响应 JSON-RPC 2.0 通知帧。"""
        frame: dict[str, Any] = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            frame["params"] = dict(params)
        return await self._write_frame(frame)

    async def respond(
        self,
        rpc_id: Any,
        result: Mapping[str, Any] | None = None,
        error: Mapping[str, Any] | None = None,
    ) -> bool:
        """回复服务端发起的 JSON-RPC 请求（如 `session/request_permission`）。"""
        frame: dict[str, Any] = {"jsonrpc": "2.0", "id": rpc_id}
        if error is not None:
            frame["error"] = dict(error)
        else:
            frame["result"] = dict(result) if result is not None else {}
        return await self._write_frame(frame)

    async def request(
        self,
        method: str,
        params: Mapping[str, Any] | None = None,
        *,
        timeout: float | None = None,
        fallback_model: str | None = None,
    ) -> dict[str, Any]:
        """发送 JSON-RPC 请求并等待匹配响应；超时时发送 `$/cancel_request` 通知。"""
        if not self.is_alive:
            raise AgyAcpHandshakeError("agy acp process is not running")
        if len(self._pending) >= ACP_MAX_PENDING_REQUESTS:
            raise HarnessProcessError(
                f"agy acp pending request limit ({ACP_MAX_PENDING_REQUESTS}) exceeded",
                harness="agy",
            )
        req_id = self._allocate_id()
        loop = asyncio.get_running_loop()
        fut: asyncio.Future[dict[str, Any]] = loop.create_future()
        self._pending[req_id] = fut
        frame: dict[str, Any] = {"jsonrpc": "2.0", "id": req_id, "method": method}
        if params is not None:
            frame["params"] = dict(params)
        sent = await self._write_frame(frame)
        if not sent:
            self._pending.pop(req_id, None)
            raise AgyAcpHandshakeError(f"Failed to write ACP request {method!r}")

        try:
            if timeout is not None and timeout > 0:
                async with asyncio.timeout(timeout):
                    response = await fut
            else:
                response = await fut
        except TimeoutError:
            self._pending.pop(req_id, None)
            with contextlib.suppress(OSError, RuntimeError):
                await self.notify("$/cancel_request", {"id": req_id})
            raise
        except asyncio.CancelledError:
            self._pending.pop(req_id, None)
            raise

        if "error" in response:
            err_raw = response["error"]
            err_map: Mapping[str, Any] = cast(Mapping[str, Any], err_raw) if isinstance(err_raw, Mapping) else {}
            raw_code = err_map.get("code", -32603)
            code = int(raw_code) if isinstance(raw_code, int) and not isinstance(raw_code, bool) else -32603
            msg = str(err_map.get("message") or f"ACP {method} failed")
            raise classify_acp_rpc_error(code, msg, fallback_model=fallback_model)

        res_raw = response.get("result")
        return cast(dict[str, Any], res_raw) if isinstance(res_raw, dict) else {}

    async def initialize(self, *, timeout: float = 10.0) -> AgyInitializeInfo:
        """执行 `initialize` 握手与版本/能力硬校验。"""
        try:
            result = await self.request("initialize", build_initialize_params(), timeout=timeout)
        except (TimeoutError, HarnessProcessError) as exc:
            if isinstance(exc, (HarnessAuthRequiredError, TosViolationError, AgyAcpHandshakeError)):
                raise
            raise AgyAcpHandshakeError(f"agy acp initialize failed: {exc}") from exc
        info = validate_initialize_result(result)
        self._init_info = info
        self._initialized = True
        return info

    def _fail_all_pending(self, exc: BaseException) -> None:
        pending = list(self._pending.values())
        self._pending.clear()
        for fut in pending:
            if not fut.done():
                fut.set_exception(exc)

    def _dispatch_message(self, msg: dict[str, Any]) -> None:
        if not self._initialized and "jsonrpc" not in msg and "event" in msg:
            self._fail_all_pending(
                AgyAcpHandshakeError("Received legacy stream-json frame instead of JSON-RPC 2.0 during handshake")
            )
            return
        has_id = "id" in msg and msg["id"] is not None
        has_method = isinstance(msg.get("method"), str)
        if has_id and not has_method:
            raw_id = msg["id"]
            if isinstance(raw_id, int):
                fut = self._pending.pop(raw_id, None)
                if fut is not None and not fut.done():
                    fut.set_result(msg)
            return
        if has_method and has_id:
            self._spawn_server_request(msg["id"], str(msg["method"]), _mapping_field(msg, "params"))
            return
        if has_method and self._on_notification is not None:
            self._on_notification(str(msg["method"]), _mapping_field(msg, "params"))

    def _spawn_server_request(self, rpc_id: Any, method: str, params: Mapping[str, Any]) -> None:
        handler = self._on_server_request
        if handler is None:
            task = asyncio.create_task(
                self._reject_unhandled_request(rpc_id, method),
                name=f"agy-acp-unhandled-{rpc_id}",
            )
        else:
            task = asyncio.create_task(
                self._run_server_request(handler, rpc_id, method, params),
                name=f"agy-acp-req-{rpc_id}",
            )
        self._server_request_tasks.add(task)
        task.add_done_callback(self._server_request_tasks.discard)

    async def _reject_unhandled_request(self, rpc_id: Any, method: str) -> None:
        await self.respond(rpc_id, error={"code": -32601, "message": f"Unhandled ACP request: {method}"})

    async def _run_server_request(
        self,
        handler: ServerRequestCallback,
        rpc_id: Any,
        method: str,
        params: Mapping[str, Any],
    ) -> None:
        try:
            await handler(rpc_id, method, params)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001
            log.warning("harness.agy.acp_server_request_error", method=method, error=str(exc))
            await self.respond(rpc_id, error={"code": -32603, "message": str(exc)})

    async def _read_stdout_loop(self) -> None:
        stdout = self._proc.stdout
        if stdout is None:
            return
        try:
            while True:
                raw_line = await stdout.readline()
                if not raw_line:
                    break
                msg = _decode_json_dict(raw_line)
                if msg is not None:
                    self._dispatch_message(msg)
        except ValueError as exc:
            log.warning("harness.agy.acp_line_too_long", error=str(exc))
            self._fail_all_pending(HarnessProcessError(f"agy acp frame exceeded limit: {exc}", harness="agy"))
        except asyncio.CancelledError:
            raise
        finally:
            if self._stderr_task is not None and not self._stderr_task.done():
                with contextlib.suppress(TimeoutError, asyncio.CancelledError):
                    await asyncio.wait_for(asyncio.shield(self._stderr_task), timeout=0.2)
            stderr_tail = self._stderr_buf.text().strip()
            classified = classify_agy_error(stderr_tail) if stderr_tail else None
            if isinstance(classified, (TosViolationError, HarnessAuthRequiredError)):
                exc: BaseException = classified
            elif not self._initialized:
                exc = AgyAcpHandshakeError(f"agy acp stdout closed during handshake: {stderr_tail[-256:]}")
            else:
                exc = classified or HarnessProcessError(
                    f"agy acp process exited unexpectedly: {stderr_tail[-256:]}",
                    harness="agy",
                )
            self._fail_all_pending(exc)

    async def _read_stderr_loop(self) -> None:
        stderr = self._proc.stderr
        if stderr is None:
            return
        while chunk := await stderr.read(4096):
            self._stderr_buf.append(chunk)

    async def aclose(self) -> None:
        """幂等关闭客户端、取消所有挂起请求并优雅回收子进程组。"""
        if self._closed:
            return
        self._closed = True
        self._fail_all_pending(HarnessProcessError("agy acp client closed", harness="agy"))
        if self._proc.stdin is not None and not self._proc.stdin.is_closing():
            with contextlib.suppress(OSError):
                self._proc.stdin.close()
        for task in list(self._server_request_tasks):
            if not task.done():
                task.cancel()
        if self._proc.returncode is None:
            with contextlib.suppress(ProcessLookupError, OSError):
                await stop_process_group(self._proc.pid, self._stop_grace_seconds, job_handle=self._job)
            with contextlib.suppress(ProcessLookupError, OSError, TimeoutError):
                await asyncio.wait_for(self._proc.wait(), timeout=2.0)
        if self._job is not None:
            self._job.close()
            self._job = None
        for task in (self._stdout_task, self._stderr_task):
            if task is not None and not task.done():
                task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await task


def _extract_chunk_text(update: Mapping[str, Any]) -> str:
    content = update.get("content")
    if isinstance(content, str):
        return content
    if isinstance(content, Mapping):
        c_map = cast(Mapping[str, Any], content)
        text = c_map.get("text")
        if isinstance(text, str):
            return text
    for key in ("text", "delta"):
        val = update.get(key)
        if isinstance(val, str):
            return val
    return ""


def _has_security_warning(options: Sequence[Mapping[str, Any]]) -> bool:
    for option in options:
        meta = _mapping_field(option, "_meta")
        if meta.get("agy.security.warning"):
            return True
    return False


def _find_allow_once_option_id(options: Sequence[Mapping[str, Any]]) -> str | None:
    for option in options:
        if str(option.get("kind") or "") == "allow_once":
            opt_id = option.get("optionId") or option.get("id")
            if isinstance(opt_id, str) and opt_id:
                return opt_id
    for option in options:
        if str(option.get("kind") or "") in {"allow_always", "allow"}:
            opt_id = option.get("optionId") or option.get("id")
            if isinstance(opt_id, str) and opt_id:
                return opt_id
    return None


def _normalize_tool_payload(
    update: Mapping[str, Any],
    *,
    redactor: SecretRedactor,
    tool_name: str,
) -> dict[str, JsonValue]:
    raw_input = _mapping_field(update, "rawInput", "raw_input", "arguments", "input")
    raw_output = update.get("rawOutput")
    if raw_output is None:
        raw_output = update.get("raw_output") or update.get("output") or update.get("content")
    normalized: dict[str, JsonValue] = {}
    if raw_input:
        cmd = raw_input.get("CommandLine") or raw_input.get("command") or raw_input.get("cmd")
        cwd = raw_input.get("Cwd") or raw_input.get("cwd")
        if isinstance(cmd, str):
            normalized["command"] = redactor.redact_text(cmd)
        if isinstance(cwd, str):
            normalized["cwd"] = cwd
    if isinstance(raw_output, Mapping):
        out_map = cast(Mapping[str, Any], raw_output)
        combined = out_map.get("combinedOutput") or out_map.get("output") or out_map.get("stdout")
        exit_code = out_map.get("exitCode")
        if isinstance(combined, str):
            normalized["output"] = redact_tool_output(tool_name, combined, redactor=redactor)
        if isinstance(exit_code, int) and not isinstance(exit_code, bool):
            normalized["exit_code"] = exit_code
    elif raw_output is not None:
        normalized["output"] = redact_tool_output(tool_name, cast(JsonValue, raw_output), redactor=redactor)
    return normalized


class AgyAcpEventRouter:
    """将 `agy acp` 的 `session/update`、子代理通知与审批请求翻译为 Ello 统一事件。"""

    def __init__(
        self,
        *,
        request: HarnessRunRequest,
        stream_state: SubprocessStreamState,
        run_redactor: SecretRedactor,
        span_bridge: HarnessSpanBridge,
        emit: EmitEventFn,
        respond: RespondFn,
        default_context_window: int = 1_000_000,
    ) -> None:
        self._request = request
        self._stream_state = stream_state
        self._run_redactor = run_redactor
        self._span_bridge = span_bridge
        self._emit = emit
        self._respond = respond
        self._default_context_window = default_context_window
        self._started_tools: set[str] = set()
        self._tool_inputs: dict[str, object] = {}
        self._tool_kinds: dict[str, str] = {}
        self._tool_diffs: dict[str, dict[str, Mapping[str, Any]]] = {}
        self._auto_call_seq = 0
        self._pending_approval_tasks: set[asyncio.Task[ApprovalDecision]] = set()
        self._available_commands: list[dict[str, Any]] = []
        self._poisoned_detected = False

    @property
    def poisoned_detected(self) -> bool:
        """是否在流式通知中检测到需要淘汰旧 `sessionId` 的中毒特征。"""
        return self._poisoned_detected

    @property
    def available_commands(self) -> list[dict[str, Any]]:
        """最近一次收到的可用斜杠命令（已屏蔽 `logout`）。"""
        return list(self._available_commands)

    def cancel_pending_approvals(self) -> None:
        """在取消 turn 时立即撤回所有挂起的人工审批等待。"""
        for task in list(self._pending_approval_tasks):
            if not task.done():
                task.cancel()

    def handle_notification(self, method: str, params: Mapping[str, Any]) -> None:
        """分发单会话范围内的 ACP 通知。"""
        if method == "antigravity/session/child_update":
            self._handle_child_update(params)
            return
        if method != "session/update":
            return
        update = _mapping_field(params, "update")
        kind = str(update.get("sessionUpdate") or update.get("type") or "")
        if kind == "agent_thought_chunk":
            self._emit_delta(SessionEventType.THINKING_DELTA, _extract_chunk_text(update), record_text=False)
            return
        if kind == "agent_message_chunk":
            text = _extract_chunk_text(update)
            if is_poisoned_session_message(text):
                self._poisoned_detected = True
            self._emit_delta(SessionEventType.TEXT_DELTA, text, record_text=True)
            return
        if kind in {"tool_call", "tool_call_update"}:
            self._handle_tool_update(kind, update)
            return
        if kind == "usage_update":
            self._handle_usage_update(update)
            return
        if kind == "available_commands_update":
            self._handle_available_commands(update)

    def _emit_delta(self, event_type: SessionEventType, delta: str, *, record_text: bool) -> None:
        if not delta:
            return
        self._span_bridge.on_first_chunk("text" if record_text else "reasoning")
        if record_text:
            self._stream_state.text_chunks.append(delta)
        else:
            self._stream_state.append_thinking(delta)
        self._emit(
            HarnessEvent(
                event=event_type,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload={"delta": delta},
            )
        )

    def _cache_tool_state(self, call_id: str, update: Mapping[str, Any]) -> None:
        """缓存单次工具调用的 kind、rawInput 及 `content[type == 'diff']` 块，待 completed 时落盘。

        按 `(call_id, normalized_path)` 幂等覆盖同一工具调用在 `in_progress` 与 `completed`
        阶段重复上报的 diff 块，防止增删行数翻倍。
        """
        tool_kind = str(update.get("kind") or "")
        if tool_kind:
            self._tool_kinds[call_id] = tool_kind
        raw_input = update.get("rawInput")
        if raw_input is not None:
            self._tool_inputs[call_id] = raw_input
        raw_content = update.get("content")
        if not isinstance(raw_content, Sequence) or isinstance(raw_content, (str, bytes)):
            return
        bucket = self._tool_diffs.setdefault(call_id, {})
        for idx, entry in enumerate(cast(Sequence[object], raw_content)):
            if isinstance(entry, Mapping):
                entry_map = cast(Mapping[str, Any], entry)
                if str(entry_map.get("type") or "").strip().lower() == "diff":
                    raw_path = entry_map.get("path") or entry_map.get("filePath") or entry_map.get("file_path")
                    diff_key = raw_path.strip() if isinstance(raw_path, str) and raw_path.strip() else f"__idx_{idx}"
                    bucket[diff_key] = entry_map

    def _finalize_tool_change(self, call_id: str, tool_name: str, *, succeeded: bool) -> None:
        """终态清理工具缓存；仅当调用成功完成时写入本轮文件变更快照。"""
        cached_input = self._tool_inputs.pop(call_id, None)
        cached_kind = self._tool_kinds.pop(call_id, "")
        cached_diffs = list(self._tool_diffs.pop(call_id, {}).values())
        if succeeded:
            record_agy_tool_change(
                self._stream_state.changed_files,
                tool_name=tool_name,
                tool_kind=cached_kind,
                raw_input=cached_input,
                diff_blocks=cached_diffs,
                cwd=self._request.boundary.cwd,
            )

    def _handle_tool_update(self, kind: str, update: Mapping[str, Any]) -> None:
        call_id = str(update.get("toolCallId") or update.get("callId") or update.get("id") or "")
        if not call_id:
            self._auto_call_seq += 1
            call_id = f"agy_call_{self._auto_call_seq}"
        tool_name = str(update.get("title") or update.get("name") or update.get("kind") or "tool")
        self._cache_tool_state(call_id, update)
        status = str(update.get("status") or "").lower()
        normalized = _normalize_tool_payload(update, redactor=self._run_redactor, tool_name=tool_name)

        if call_id not in self._started_tools:
            self._started_tools.add(call_id)
            self._stream_state.tool_calls += 1
            self._span_bridge.on_tool_started(call_id, tool_name, arguments=update.get("rawInput"))
            start_payload: dict[str, JsonValue] = {
                "call_id": call_id,
                "name": tool_name,
                "display_title": tool_name,
            }
            if "command" in normalized:
                start_payload["command"] = normalized["command"]
            if "cwd" in normalized:
                start_payload["cwd"] = normalized["cwd"]
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_STARTED,
                    session_id=self._request.session_id,
                    harness="agy",
                    run_id=self._request.run_id,
                    payload=start_payload,
                )
            )
            if status not in {"completed", "failed", "error", "cancelled"}:
                return

        if status in {"completed", "failed", "error", "cancelled"}:
            outcome = "ok" if status == "completed" else "failed"
            self._finalize_tool_change(call_id, tool_name, succeeded=outcome == "ok")
            safe_out = normalized.get("output", "")
            self._span_bridge.on_tool_finished(call_id, outcome=outcome, result=safe_out)
            fin_payload: dict[str, JsonValue] = {
                "call_id": call_id,
                "name": tool_name,
                "outcome": outcome,
                "output": safe_out,
            }
            if "exit_code" in normalized:
                fin_payload["exit_code"] = normalized["exit_code"]
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_FINISHED,
                    session_id=self._request.session_id,
                    harness="agy",
                    run_id=self._request.run_id,
                    payload=fin_payload,
                )
            )
            return

        if "output" in normalized:
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_DELTA,
                    session_id=self._request.session_id,
                    harness="agy",
                    run_id=self._request.run_id,
                    payload={"call_id": call_id, "name": tool_name, "delta": normalized["output"]},
                )
            )

    def _handle_usage_update(self, update: Mapping[str, Any]) -> None:
        size = int_value(update, "size") or int_value(update, "window") or self._default_context_window
        used = int_value(update, "used")
        usage_map: dict[str, Any] = (
            {"input_tokens": used} if used > 0 else dict(_mapping_field(update, "usage") or update)
        )
        event = accumulate_agy_usage(
            usage_map,
            self._request,
            self._stream_state,
            default_context_window=size,
        )
        for usage in self._stream_state.drain_llm_usages():
            self._span_bridge.on_llm_usage(usage)
        self._emit(event)

    def _handle_available_commands(self, update: Mapping[str, Any]) -> None:
        raw_cmds = update.get("availableCommands") or update.get("commands")
        if not isinstance(raw_cmds, Sequence):
            return
        filtered: list[dict[str, Any]] = []
        for entry in cast(Sequence[object], raw_cmds):
            if not isinstance(entry, Mapping):
                continue
            entry_map = cast(Mapping[str, Any], entry)
            cmd_name = str(entry_map.get("name") or "").strip().lstrip("/").lower()
            if cmd_name == "logout":
                continue
            filtered.append(dict(entry_map))
        self._available_commands = filtered

    def _handle_child_update(self, params: Mapping[str, Any]) -> None:
        child_id = str(params.get("childSessionId") or params.get("sessionId") or "subagent")
        safe_payload = redact_tool_output("subagent", cast(JsonValue, dict(params)), redactor=self._run_redactor)
        self._emit(
            HarnessEvent(
                event=SessionEventType.TOOL_DELTA,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload={"call_id": child_id, "name": "subagent", "delta": safe_payload},
            )
        )

    async def handle_permission_request(self, rpc_id: Any, params: Mapping[str, Any]) -> None:
        """桥接 `session/request_permission` 至 `ApprovalBridge`，硬锁 `interaction_*` 与安全警告项。"""
        tool_call = _mapping_field(params, "toolCall", "tool_call")
        tool_call_id = str(tool_call.get("toolCallId") or params.get("toolCallId") or f"perm_{rpc_id}")
        raw_input = _mapping_field(tool_call, "rawInput", "raw_input")
        call_kind = str(tool_call.get("kind") or "").strip().lower()
        has_cmd_input = any(
            key in raw_input for key in ("CommandLine", "commandLine", "command_line", "command", "cmd")
        )
        if call_kind == "execute" or has_cmd_input:
            tool_name = "run_command"
        else:
            tool_name = str(tool_call.get("title") or tool_call.get("kind") or "tool")
        if tool_name == "run_command" and not self._request.tools_policy.terminal:
            await self._respond(rpc_id, {"outcome": {"outcome": "cancelled"}}, None)
            return
        raw_options = params.get("options")
        options: list[Mapping[str, Any]] = (
            [cast(Mapping[str, Any], opt) for opt in cast(Sequence[object], raw_options) if isinstance(opt, Mapping)]
            if isinstance(raw_options, Sequence)
            else []
        )

        is_interaction = tool_call_id.startswith("interaction_")
        has_sec_warning = _has_security_warning(options)
        allow_once_id = _find_allow_once_option_id(options)
        # 仅在未装配 ApprovalBridge 时才允许 full_access 本地放行；只要存在 ApprovalBridge，
        # 所有审批请求必须经由 PermissionEngine（确保 L3 不可绕过红线永不穿透）。
        can_auto_approve = (
            self._request.approval_bridge is None
            and self._request.permission_mode == "full_access"
            and self._request.boundary.allow_full_access
            and not is_interaction
            and not has_sec_warning
            and allow_once_id is not None
        )
        if can_auto_approve and allow_once_id is not None:
            await self._respond(
                rpc_id,
                {"outcome": {"outcome": "selected", "optionId": allow_once_id}},
                None,
            )
            return

        req_id = str(rpc_id)
        args: dict[str, JsonValue] = {str(k): cast(JsonValue, v) for k, v in raw_input.items()}
        risk_meta: dict[str, JsonValue] = {
            "tool_call_id": tool_call_id,
            "cwd": str(self._request.boundary.cwd),
            "is_interaction": is_interaction,
            "security_warning": has_sec_warning,
            "options": [
                {
                    "option_id": str(opt.get("optionId") or opt.get("id") or ""),
                    "name": str(opt.get("name") or ""),
                    "kind": str(opt.get("kind") or ""),
                }
                for opt in options
            ],
        }
        wait_started = time.monotonic()
        self._span_bridge.record_approval("requested", approval_id=req_id, tool_name=tool_name)
        self._emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_REQUESTED,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload={
                    "request_id": req_id,
                    "tool_name": tool_name,
                    "arguments": redact_tool_output(tool_name, args, redactor=self._run_redactor),
                    "risk_meta": risk_meta,
                },
            )
        )

        # interaction_* 与 agy.security.warning 永不自动放行：强制降级为 ask 保证经 Inbox 人工确认
        effective_mode = "ask" if (is_interaction or has_sec_warning) else self._request.permission_mode
        decision = await self._await_bridge_decision(
            req_id,
            tool_name,
            args,
            is_interaction,
            risk_meta,
            permission_mode=effective_mode,
        )
        self._span_bridge.record_approval(
            "answered",
            approval_id=req_id,
            tool_name=tool_name,
            decision="approved" if decision.approved else "denied",
            wait_ms=(time.monotonic() - wait_started) * 1000.0,
        )
        self._emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_RESOLVED,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload={"request_id": req_id, "approved": decision.approved, "reason": decision.reason},
            )
        )
        chosen_id = decision.choice_value or allow_once_id
        if decision.approved and chosen_id:
            await self._respond(rpc_id, {"outcome": {"outcome": "selected", "optionId": chosen_id}}, None)
        else:
            await self._respond(rpc_id, {"outcome": {"outcome": "cancelled"}}, None)

    async def _await_bridge_decision(
        self,
        req_id: str,
        tool_name: str,
        args: dict[str, JsonValue],
        is_interaction: bool,
        risk_meta: dict[str, JsonValue],
        *,
        permission_mode: Any,
    ) -> ApprovalDecision:
        bridge = self._request.approval_bridge
        if bridge is None:
            return ApprovalDecision(approved=False, reason="No ApprovalBridge configured")
        approval_req = ApprovalRequest(
            request_id=req_id,
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            bot_id=self._request.bot_id,
            harness="agy",
            tool_name=tool_name,
            arguments=args,
            kind="choice" if is_interaction else "cmd",
            summary=f"Antigravity ACP requests approval for {tool_name}",
            permission_mode=permission_mode,
            risk_meta=risk_meta,
        )
        task = asyncio.create_task(bridge.request_approval(approval_req))
        self._pending_approval_tasks.add(task)
        try:
            return await task
        except asyncio.CancelledError:
            return ApprovalDecision(approved=False, reason="Run cancelled")
        finally:
            self._pending_approval_tasks.discard(task)

    def emit_error_event(self, error: BaseException) -> None:
        """发布脱敏后的 `SessionEventType.ERROR` 事件。"""
        code = error.public_code if isinstance(error, DomainError) else type(error).__name__
        payload: dict[str, JsonValue] = {
            "code": code,
            "harness_id": "agy",
            "message": self._run_redactor.redact_text(str(error)),
        }
        if isinstance(error, DomainError) and error.details:
            payload["details"] = redact_tool_output("harness_error", error.details, redactor=self._run_redactor)
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness="agy",
                run_id=self._request.run_id,
                payload=payload,
            )
        )


__all__ = [
    "ACP_EXPECTED_SERVER_NAME",
    "ACP_MAX_LINE_BYTES",
    "ACP_MAX_PENDING_REQUESTS",
    "ACP_OPTION_TIMEOUT_SECONDS",
    "ACP_PROTOCOL_VERSION",
    "ACP_SESSION_CLOSE_TIMEOUT_SECONDS",
    "ACP_STOP_GRACE_SECONDS",
    "AgyAcpClient",
    "AgyAcpEventRouter",
    "AgyAcpHandshakeError",
    "AgyAcpRpcError",
    "AgyInitializeInfo",
    "build_initialize_params",
    "classify_acp_rpc_error",
    "is_poisoned_session_message",
    "validate_initialize_result",
]
