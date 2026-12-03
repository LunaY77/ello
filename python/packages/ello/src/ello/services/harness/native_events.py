# pyright: strict
"""NativeHarness 工具审批门禁与流式事件转发辅助模块。"""

from __future__ import annotations

import time
from collections.abc import Callable
from typing import cast
from uuid import uuid4

from pydantic import JsonValue

from ello.services.realtime import SecretRedactor, SessionEventType, redact_tool_output
from ello_agent import Agent, AgentEvent, Message
from ello_agent.events import (
    ModelCompleted,
    ModelRetrying,
    ModelStream,
    ToolCalled,
    ToolFinished,
)
from ello_agent.messages import FunctionCallOutputItem, JsonObject, content_text
from ello_agent.tools import ToolContext, ToolGate

from ._tracing_bridge import HarnessSpanBridge, StreamLlmUsage
from .base import (
    ApprovalBridge,
    ApprovalRequest,
    ContextSnapshot,
    HarnessEvent,
    HarnessRunRequest,
)
from .native_context import compute_exact_context, parse_tool_arguments

type EmitEventFn = Callable[[HarnessEvent], None]


def build_native_tool_gate(
    bridge: ApprovalBridge | None,
    *,
    request: HarnessRunRequest,
    emit: EmitEventFn,
    redactor: SecretRedactor,
    span_bridge: HarnessSpanBridge,
) -> ToolGate | None:
    """将控制面注入的 `ApprovalBridge` 适配为 `ello_agent.tools.ToolGate`。"""
    if bridge is None:
        return None

    async def _gate(call: JsonObject, ctx: ToolContext) -> Message | None:
        call_id = str(call.get("call_id") or ctx.call_id or uuid4().hex)
        tool_name = str(call.get("name") or "unknown")
        args_dict = parse_tool_arguments(call.get("arguments"))
        approval_req = ApprovalRequest(
            request_id=f"apr_{uuid4().hex[:12]}",
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            harness="native",
            tool_name=tool_name,
            arguments=args_dict,
            summary=f"Execute tool {tool_name}",
            permission_mode=request.permission_mode,
        )
        emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_REQUESTED,
                session_id=request.session_id,
                harness="native",
                run_id=request.run_id,
                payload={
                    "request_id": approval_req.request_id,
                    "call_id": call_id,
                    "tool_name": tool_name,
                    "arguments": cast(JsonValue, redact_tool_output(tool_name, args_dict, redactor=redactor)),
                },
            )
        )
        wait_started = time.monotonic()
        span_bridge.record_approval("requested", approval_id=approval_req.request_id, tool_name=tool_name)
        decision = await bridge.request_approval(approval_req)
        span_bridge.record_approval(
            "answered",
            approval_id=approval_req.request_id,
            tool_name=tool_name,
            decision="approved" if decision.approved else "denied",
            wait_ms=(time.monotonic() - wait_started) * 1000.0,
        )
        emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_RESOLVED,
                session_id=request.session_id,
                harness="native",
                run_id=request.run_id,
                payload={
                    "request_id": approval_req.request_id,
                    "call_id": call_id,
                    "approved": decision.approved,
                    "reason": decision.reason,
                },
            )
        )
        if decision.approved:
            return None
        deny_reason = decision.reason or "Tool execution denied by approval policy."
        return Message.tool(
            call_id,
            f"Approval denied: {deny_reason}",
            outcome="failed",
            metadata={"code": "APPROVAL_DENIED", "approved": False, "reason": deny_reason},
        )

    return _gate


class NativeEventForwarder:
    """将 `ello_agent` 内部事件翻译为统一 `HarnessEvent` 并同步更新 Tracing 与上下文水位。"""

    def __init__(
        self,
        *,
        request: HarnessRunRequest,
        effective_model: str,
        redactor: SecretRedactor,
        span_bridge: HarnessSpanBridge,
        emit: EmitEventFn,
    ) -> None:
        self._request = request
        self._effective_model = effective_model
        self._redactor = redactor
        self._span_bridge = span_bridge
        self._emit = emit
        self.prev_context_tokens: int = 0
        self.latest_context: ContextSnapshot | None = None

    def forward(
        self,
        event: AgentEvent,
        agent: Agent,
        *,
        skills_tokens: int,
        memory_tokens: int,
    ) -> None:
        """转发单条 `ello_agent` 事件至统一事件槽。"""
        sid = self._request.session_id
        rid = self._request.run_id
        if isinstance(event, ModelStream):
            self._span_bridge.on_first_chunk("text" if event.kind == "text" else "reasoning")
            ev_type = SessionEventType.TEXT_DELTA if event.kind == "text" else SessionEventType.THINKING_DELTA
            self._emit(
                HarnessEvent(
                    event=ev_type,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={"delta": event.text, "item_index": event.item_index},
                )
            )
            return
        if isinstance(event, ToolCalled):
            self._span_bridge.on_tool_started(event.call.call_id, event.call.name, arguments=event.call.arguments)
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_STARTED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "call_id": event.call.call_id,
                        "name": event.call.name,
                        "display_title": event.display.title,
                        "display_subtitle": event.display.summary,
                    },
                )
            )
            return
        if isinstance(event, ToolFinished):
            self._forward_tool_finished(event)
            return
        if isinstance(event, ModelCompleted):
            self._forward_model_completed(agent, skills_tokens=skills_tokens, memory_tokens=memory_tokens)
            return
        if isinstance(event, ModelRetrying):
            self._span_bridge.on_llm_retry(attempt=event.attempt, delay=event.delay, error_type=event.error.code.value)
            self._emit(
                HarnessEvent(
                    event=SessionEventType.RUN_STATE,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "state": "retrying",
                        "attempt": event.attempt,
                        "delay": event.delay,
                        "error_code": event.error.code.value,
                    },
                )
            )

    def _forward_tool_finished(self, event: ToolFinished) -> None:
        raw_content = content_text(event.result.content)
        tool_call_id = event.result.item.call_id if isinstance(event.result.item, FunctionCallOutputItem) else ""
        safe_content = redact_tool_output(tool_call_id or "tool", raw_content, redactor=self._redactor)
        outcome = event.result.meta.outcome or "ok"
        self._span_bridge.on_tool_finished(tool_call_id, outcome=outcome, result=safe_content)
        self._emit(
            HarnessEvent(
                event=SessionEventType.TOOL_FINISHED,
                session_id=self._request.session_id,
                harness="native",
                run_id=self._request.run_id,
                payload={
                    "call_id": tool_call_id,
                    "outcome": outcome,
                    "summary": self._redactor.redact_text(event.summary) if event.summary else None,
                    "output": safe_content,
                },
            )
        )

    def _forward_model_completed(self, agent: Agent, *, skills_tokens: int, memory_tokens: int) -> None:
        provider_input: int | None = None
        latest_usage_msg: Message | None = None
        for msg in reversed(agent.context.history):
            if msg.meta.usage is not None:
                provider_input = msg.meta.usage.input_tokens
                latest_usage_msg = msg
                break
        if latest_usage_msg is not None and latest_usage_msg.meta.usage is not None:
            usage = latest_usage_msg.meta.usage
            self._span_bridge.on_llm_usage(
                StreamLlmUsage(
                    model=latest_usage_msg.meta.model or self._effective_model,
                    input_tokens=usage.input_tokens,
                    output_tokens=usage.output_tokens,
                    cached_tokens=usage.cached_tokens,
                    reasoning_tokens=usage.reasoning_tokens,
                    input_includes_cached=True,
                ),
                output_payload=content_text(latest_usage_msg.content) or None,
            )
        snapshot = compute_exact_context(
            agent,
            prev_tokens=self.prev_context_tokens,
            memory_tokens=memory_tokens,
            skills_tokens=skills_tokens,
            provider_input_tokens=provider_input,
        )
        self.prev_context_tokens = snapshot.tokens
        self.latest_context = snapshot
        self._emit(
            HarnessEvent(
                event=SessionEventType.CONTEXT_UPDATED,
                session_id=self._request.session_id,
                harness="native",
                run_id=self._request.run_id,
                payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
            )
        )


__all__ = [
    "NativeEventForwarder",
    "build_native_tool_gate",
]
