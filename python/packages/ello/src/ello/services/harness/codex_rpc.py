# pyright: strict
"""Codex `app-server` JSON-RPC 通知翻译、工具审批回调与错误事件封装。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import time
from collections.abc import Awaitable, Callable, Mapping
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from pydantic import JsonValue

from ello import __version__
from ello.core.errors import DomainError
from ello.services.realtime import SecretRedactor, SessionEventType, redact_tool_output

from ._tracing_bridge import HarnessSpanBridge
from .base import (
    ApprovalDecision,
    ApprovalRequest,
    HarnessEvent,
    HarnessProcessError,
    HarnessRunRequest,
    prepend_ello_bin_to_path,
)
from .changed_files import record_codex_file_change
from .codex_protocol import (
    AppServerHandshakeError,
    classify_codex_error,
    codex_thread_permission_params,
)
from .multimodal import build_codex_user_inputs
from .run_auth import ELLO_RUN_AUTH_FILE_ENV
from .subprocess_exec import SubprocessStreamState

if TYPE_CHECKING:
    from .codex import CodexHarness

type EmitEventFn = Callable[[HarnessEvent], None]
type SendJsonRpcFn = Callable[[Mapping[str, Any]], Awaitable[bool]]
type NextRpcIdFn = Callable[[], int]


async def read_json_line(stream: asyncio.StreamReader) -> dict[str, Any] | None:
    """从流中持续读取下一帧合法 JSON 字典行，到达 EOF 返回 None。"""
    while raw := await stream.readline():
        line = raw.decode("utf-8", errors="replace").strip()
        if not line:
            continue
        parsed = decode_json_dict(line)
        if parsed is not None:
            return parsed
    return None


async def await_rpc_response(stdout: asyncio.StreamReader, *, req_id: int, method: str) -> dict[str, Any]:
    """等待与 `req_id` 匹配的 JSON-RPC 响应帧，跳过握手期间穿插的无 id 通知。"""
    while (frame := await read_json_line(stdout)) is not None:
        if frame.get("id") is None and "method" in frame:
            continue
        if frame.get("id") != req_id:
            continue
        if "error" in frame:
            raise AppServerHandshakeError(f"app-server {method} rejected: {frame!r}", harness="codex")
        return frame
    raise AppServerHandshakeError(f"app-server closed stdout before {method} response", harness="codex")


async def rpc_call_handshake(
    stdout: asyncio.StreamReader,
    *,
    send_jsonrpc: SendJsonRpcFn,
    next_rpc_id: NextRpcIdFn,
    timeout_seconds: float,
    method: str,
    params: Mapping[str, Any],
) -> dict[str, Any]:
    """发送一条握手阶段 JSON-RPC 请求并在超时内等待应答。"""
    req_id = next_rpc_id()
    sent = await send_jsonrpc({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params})
    if not sent:
        raise AppServerHandshakeError(f"failed to write {method} request", harness="codex")
    try:
        async with asyncio.timeout(timeout_seconds):
            return await await_rpc_response(stdout, req_id=req_id, method=method)
    except TimeoutError as exc:
        raise AppServerHandshakeError(f"app-server {method} timed out", harness="codex") from exc


def build_codex_thread_config(
    request: HarnessRunRequest,
    *,
    auth_file_path: Path | None = None,
) -> dict[str, Any]:
    """构造 `codex app-server` `thread/start|resume` 的扁平点分 `config` 覆盖项。"""
    config: dict[str, Any] = {}
    if request.effort:
        config["model_reasoning_effort"] = request.effort
    if request.fast:
        config["service_tier"] = "fast"

    raw_path = request.boundary.env.get("PATH") if request.boundary.env else os.environ.get("PATH")
    config["shell_environment_policy.set.PATH"] = prepend_ello_bin_to_path(raw_path)
    config["shell_environment_policy.set.ELLO_RUN_ID"] = request.run_id
    config["shell_environment_policy.set.ELLO_SESSION_ID"] = request.session_id
    config["shell_environment_policy.set.ELLO_BOT_ID"] = request.bot_id
    if request.dispatch_id:
        config["shell_environment_policy.set.ELLO_DISPATCH_ID"] = request.dispatch_id
    if request.bridge_url:
        config["shell_environment_policy.set.ELLO_BRIDGE_URL"] = request.bridge_url
    if request.chat_scratch_dir is not None:
        config["shell_environment_policy.set.ELLO_CHAT_SCRATCH_DIR"] = str(request.chat_scratch_dir)
    effective_auth = (
        str(auth_file_path)
        if auth_file_path is not None
        else (request.boundary.env.get(ELLO_RUN_AUTH_FILE_ENV, "") if request.boundary.env else "")
    )
    if effective_auth:
        config[f"shell_environment_policy.set.{ELLO_RUN_AUTH_FILE_ENV}"] = effective_auth

    extra_writable = [str(root) for root in request.boundary.roots if root != request.boundary.cwd]
    if extra_writable:
        config["sandbox_workspace_write.writable_roots"] = [str(request.boundary.cwd), *extra_writable]
    _apply_codex_tools_policy_config(config, request)
    return config


def _apply_codex_tools_policy_config(config: dict[str, Any], request: HarnessRunRequest) -> None:
    if not request.tools_policy.web:
        config["web_search"] = "disabled"
    if not request.tools_policy.browser:
        config["features.browser_use"] = False
        config["features.browser_use_external"] = False
        config["features.browser_use_full_cdp_access"] = False
        config["features.in_app_browser"] = False
    if not request.tools_policy.terminal:
        config["features.shell_tool"] = False
        config["features.unified_exec"] = False
        config["features.unified_exec_tty"] = False


async def handshake_and_start_codex_turn(
    proc: asyncio.subprocess.Process,
    *,
    request: HarnessRunRequest,
    prompt_text: str,
    current_thread_id: str | None,
    timeout_seconds: float,
    send_jsonrpc: SendJsonRpcFn,
    next_rpc_id: NextRpcIdFn,
    span_bridge: HarnessSpanBridge,
    stream_state: SubprocessStreamState,
    auth_file_path: Path | None = None,
) -> tuple[asyncio.StreamReader, str | None]:
    """执行 `initialize -> initialized -> thread/start|resume -> turn/start` 完整握手流程。"""
    if proc.stdout is None or proc.stdin is None:
        raise AppServerHandshakeError("app-server stdio pipes unavailable", harness="codex")
    await rpc_call_handshake(
        proc.stdout,
        send_jsonrpc=send_jsonrpc,
        next_rpc_id=next_rpc_id,
        timeout_seconds=timeout_seconds,
        method="initialize",
        params={
            "protocolVersion": 1,
            "clientInfo": {"name": "ello", "title": "Ello", "version": __version__},
            "capabilities": {"experimentalApi": True},
        },
    )
    await send_jsonrpc({"jsonrpc": "2.0", "method": "initialized", "params": {}})
    if request.tools_policy.skill_mount_root is not None:
        skills_dir = request.tools_policy.skill_mount_root / ".agents" / "skills"
        with contextlib.suppress(AppServerHandshakeError):
            await rpc_call_handshake(
                proc.stdout,
                send_jsonrpc=send_jsonrpc,
                next_rpc_id=next_rpc_id,
                timeout_seconds=timeout_seconds,
                method="skills/extraRoots/set",
                params={"extraRoots": [str(skills_dir)]},
            )

    thread_method = "thread/resume" if request.harness_ref else "thread/start"
    thread_config = build_codex_thread_config(request, auth_file_path=auth_file_path)
    thread_params: dict[str, Any] = {
        "cwd": str(request.boundary.cwd),
        **codex_thread_permission_params(request.permission_mode),
        "config": thread_config,
    }
    if request.harness_ref:
        thread_params["threadId"] = request.harness_ref
    else:
        thread_params["threadSource"] = "user"
    if request.model and not request.harness_ref:
        thread_params["model"] = request.model
    thread_resp = await rpc_call_handshake(
        proc.stdout,
        send_jsonrpc=send_jsonrpc,
        next_rpc_id=next_rpc_id,
        timeout_seconds=timeout_seconds,
        method=thread_method,
        params=thread_params,
    )
    thread_id = current_thread_id
    result_obj = thread_resp.get("result")
    if isinstance(result_obj, Mapping):
        res_map = cast(Mapping[str, Any], result_obj)
        nested_thread = res_map.get("thread")
        nested_tid = cast(Mapping[str, Any], nested_thread).get("id") if isinstance(nested_thread, Mapping) else None
        tid = res_map.get("threadId") or res_map.get("thread_id") or nested_tid
        if isinstance(tid, str) and tid.strip():
            thread_id = tid.strip()
            stream_state.harness_ref = thread_id

    prefix_sections: list[str] = []
    system_prompt = request.agent_spec.prompt.strip()
    if system_prompt and not request.harness_ref:
        prefix_sections.append(f"<bot-context>\n{system_prompt}\n</bot-context>")
    if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
        prefix_sections.append(request.handoff_pack.summary_markdown)
    input_blocks = await asyncio.to_thread(
        build_codex_user_inputs,
        request.inputs,
        prefix_sections=prefix_sections,
        fallback_prompt_text=prompt_text,
        session_id=request.session_id,
        ello_home=request.ello_home,
    )
    span_bridge.start_turn_llm(model=request.model, input_payload=prompt_text)
    await send_jsonrpc(
        {
            "jsonrpc": "2.0",
            "id": next_rpc_id(),
            "method": "turn/start",
            "params": {
                "threadId": thread_id or request.session_id,
                "input": input_blocks,
            },
        }
    )
    return proc.stdout, thread_id


def decode_json_dict(line: str) -> dict[str, Any] | None:
    """将单行文本解析为 JSON 字典，非法或非对象时返回 None。"""
    try:
        parsed: object = json.loads(line)
    except json.JSONDecodeError:
        return None
    return cast(dict[str, Any], parsed) if isinstance(parsed, dict) else None


class CodexAppServerEventRouter:
    """负责处理 `codex app-server` 的服务端通知与工具审批回调。"""

    def __init__(
        self,
        *,
        harness: CodexHarness,
        request: HarnessRunRequest,
        stream_state: SubprocessStreamState,
        run_redactor: SecretRedactor,
        span_bridge: HarnessSpanBridge,
        emit: EmitEventFn,
        send_jsonrpc: SendJsonRpcFn,
    ) -> None:
        self._harness = harness
        self._request = request
        self._stream_state = stream_state
        self._run_redactor = run_redactor
        self._span_bridge = span_bridge
        self._emit = emit
        self._send_jsonrpc = send_jsonrpc

    async def handle_server_approval(self, msg: Mapping[str, Any]) -> None:
        """处理 `codex app-server` 发出的工具审批 RPC 请求并回写决议。"""
        rpc_id = msg.get("id")
        method = str(msg.get("method") or "")
        params_raw = msg.get("params")
        params: Mapping[str, Any] = cast(Mapping[str, Any], params_raw) if isinstance(params_raw, Mapping) else {}
        tool_name = str(params.get("tool") or params.get("tool_name") or method.split("/")[-2])
        raw_args = (
            params.get("arguments")
            or params.get("input")
            or {k: v for k, v in params.items() if k not in {"tool", "tool_name"}}
        )
        args_mapping: Mapping[object, object] = (
            cast(Mapping[object, object], raw_args) if isinstance(raw_args, Mapping) else {}
        )
        args: dict[str, JsonValue] = {str(k): cast(JsonValue, v) for k, v in args_mapping.items()}
        req_id = str(rpc_id)
        wait_started = time.monotonic()
        self._span_bridge.record_approval("requested", approval_id=req_id, tool_name=tool_name)
        self._emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_REQUESTED,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={
                    "request_id": req_id,
                    "tool_name": tool_name,
                    "arguments": redact_tool_output(tool_name, args, redactor=self._run_redactor),
                },
            )
        )
        decision = await self._resolve_approval_decision(req_id, tool_name, args)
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
                harness="codex",
                run_id=self._request.run_id,
                payload={"request_id": req_id, "approved": decision.approved, "reason": decision.reason},
            )
        )
        await self._send_jsonrpc(
            {
                "jsonrpc": "2.0",
                "id": rpc_id,
                "result": {
                    "decision": "accept" if decision.approved else "decline",
                    "approved": decision.approved,
                    "reason": decision.reason,
                },
            }
        )

    async def _resolve_approval_decision(
        self,
        req_id: str,
        tool_name: str,
        args: dict[str, JsonValue],
    ) -> ApprovalDecision:
        lowered_tool = tool_name.lower()
        if not self._request.tools_policy.terminal and (
            "command" in lowered_tool or lowered_tool in {"bash", "shell", "run_command", "exec_command"}
        ):
            return ApprovalDecision(approved=False, reason="Terminal tool is disabled for this bot.")
        if self._request.approval_bridge is not None:
            return await self._request.approval_bridge.request_approval(
                ApprovalRequest(
                    request_id=req_id,
                    run_id=self._request.run_id,
                    session_id=self._request.session_id,
                    bot_id=self._request.bot_id,
                    harness="codex",
                    tool_name=tool_name,
                    arguments=args,
                    summary=f"Codex app-server requests approval for {tool_name}",
                    permission_mode=self._request.permission_mode,
                )
            )
        return ApprovalDecision(
            approved=self._request.permission_mode == "full_access",
            reason=None if self._request.permission_mode == "full_access" else "No ApprovalBridge configured",
        )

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
                harness="codex",
                run_id=self._request.run_id,
                payload={"delta": delta},
            )
        )

    def _emit_tool(self, method: str, params: Mapping[str, Any]) -> None:
        if method == "item/toolCall/started":
            self._stream_state.tool_calls += 1
            call_id = str(params.get("callId") or params.get("id") or f"codex_call_{self._stream_state.tool_calls}")
            name = str(params.get("name") or params.get("tool") or "tool")
            raw_args = params.get("arguments") or params.get("input")
            self._stream_state.record_tool_call(call_id, name, raw_args)
            self._span_bridge.on_tool_started(call_id, name, arguments=raw_args)
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_STARTED,
                    session_id=self._request.session_id,
                    harness="codex",
                    run_id=self._request.run_id,
                    payload={"call_id": call_id, "name": name, "display_title": name},
                )
            )
            return
        call_id = str(params.get("callId") or params.get("id") or "")
        cached_name, cached_args = self._stream_state.pop_tool_call(call_id)
        name = str(params.get("name") or params.get("tool") or cached_name or "tool")
        safe_out = redact_tool_output(name, cast(JsonValue, params.get("output", "")), redactor=self._run_redactor)
        status_str = str(params.get("status") or "").strip().lower()
        failed = bool(params.get("isError")) or status_str in {"failed", "declined", "cancelled"}
        outcome = "failed" if failed else "ok"
        if not failed and name.lower() in {"file_change", "filechange", "apply_patch"}:
            merged_item = dict(params)
            if "arguments" not in merged_item and cached_args is not None:
                merged_item["arguments"] = cached_args
            record_codex_file_change(self._stream_state.changed_files, merged_item, cwd=self._request.boundary.cwd)
        self._span_bridge.on_tool_finished(call_id, outcome=outcome, result=safe_out)
        self._emit(
            HarnessEvent(
                event=SessionEventType.TOOL_FINISHED,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={"call_id": call_id, "name": name, "outcome": outcome, "output": safe_out},
            )
        )

    def _handle_item_completed(self, params: Mapping[str, Any]) -> None:
        """捕获 Codex `app-server` 终态 `item/completed` 中的成功 `fileChange` 记录。"""
        raw_item = params.get("item")
        item_map = cast(Mapping[str, Any], raw_item) if isinstance(raw_item, Mapping) else params
        itype = str(item_map.get("type") or "").strip()
        if itype not in {"fileChange", "file_change"}:
            return
        status_str = str(item_map.get("status") or "").strip().lower()
        if status_str in {"failed", "declined", "cancelled", "error"}:
            return
        record_codex_file_change(self._stream_state.changed_files, item_map, cwd=self._request.boundary.cwd)

    def _record_usage(self, usage_map: Mapping[str, Any]) -> None:
        self._emit(self._harness.record_codex_usage(usage_map, self._request, self._stream_state))
        for usage in self._stream_state.drain_llm_usages():
            self._span_bridge.on_llm_usage(usage)

    def handle_notification(self, method: str, params: Mapping[str, Any]) -> bool:
        """分发 `codex app-server` 通知；返回 True 表示当前 turn 已结束。"""
        if method in {"item/agentMessage/delta", "agent/messageDelta"}:
            self._emit_delta(
                SessionEventType.TEXT_DELTA, str(params.get("delta") or params.get("text") or ""), record_text=True
            )
            return False
        if method in {"item/reasoning/delta", "agent/reasoningDelta"}:
            self._emit_delta(
                SessionEventType.THINKING_DELTA, str(params.get("delta") or params.get("text") or ""), record_text=False
            )
            return False
        if method in {"item/toolCall/started", "item/toolCall/completed"}:
            self._emit_tool(method, params)
            return False
        if method in {"item/completed", "item/fileChange/completed"}:
            self._handle_item_completed(params)
            return False
        if method == "turn/usage":
            self._record_usage(params)
            return False
        if method == "turn/completed":
            return self._finish_turn_completed(params)
        if method == "turn/failed":
            err_msg = self._run_redactor.redact_text(str(params.get("message") or "Codex app-server turn failed"))
            classified = classify_codex_error(err_msg, fallback_model=self._request.fallback_model)
            self._stream_state.terminal_error = classified or HarnessProcessError(err_msg, harness="codex")
            return True
        return False

    def _finish_turn_completed(self, params: Mapping[str, Any]) -> bool:
        self._stream_state.turn_completed = True
        raw_usage = params.get("usage")
        if isinstance(raw_usage, Mapping):
            self._record_usage(cast(Mapping[str, Any], raw_usage))
        final_text = params.get("output")
        if isinstance(final_text, str) and final_text and not self._stream_state.text_chunks:
            self._stream_state.text_chunks.append(final_text)
        return True

    def emit_error_event(self, error: BaseException) -> None:
        """构造并发布脱敏后的 `SessionEventType.ERROR` 事件。"""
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
                harness="codex",
                run_id=self._request.run_id,
                payload=payload,
            )
        )


__all__ = [
    "CodexAppServerEventRouter",
    "await_rpc_response",
    "build_codex_thread_config",
    "decode_json_dict",
    "handshake_and_start_codex_turn",
    "read_json_line",
    "rpc_call_handshake",
]
