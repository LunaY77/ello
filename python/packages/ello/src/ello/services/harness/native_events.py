# pyright: strict
"""NativeHarness 工具审批门禁与流式事件转发辅助模块。"""

from __future__ import annotations

import json
import time
from collections.abc import Callable
from typing import Any, Protocol, cast
from uuid import uuid4

from pydantic import JsonValue

from ello.services.realtime import SecretRedactor, SessionEventType, redact_tool_output
from ello_agent import Agent, AgentEvent, Message
from ello_agent.events import (
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ContextPruned,
    ModelCompleted,
    ModelRetrying,
    ModelStream,
    SubagentCompleted,
    SubagentProgress,
    SubagentStarted,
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


class _PermissionEngineLike(Protocol):
    async def decide(
        self,
        policy: object,
        mode: str,
        tool_name: str,
        arguments: dict[str, JsonValue],
        risk_meta: object,
        *,
        raise_on_l3: bool = True,
    ) -> object: ...


async def _precheck_permission(
    bridge: ApprovalBridge,
    *,
    request: HarnessRunRequest,
    tool_name: str,
    args_dict: dict[str, JsonValue],
) -> tuple[str | None, str]:
    """若审批桥挂载了权限引擎，以协议鸭子类型做纯内存预检（零反向 import permissions），确保仅 ASK 时发审批事件。"""
    engine: object = getattr(bridge, "_engine", None)
    policy: object = getattr(bridge, "_policy", None)
    if engine is None or policy is None or not callable(getattr(engine, "decide", None)):
        return None, ""
    raw_target = args_dict.get("file_path") or args_dict.get("path")
    target_paths = (raw_target,) if isinstance(raw_target, str) and raw_target else ()
    risk_meta = type(
        "_RiskMeta",
        (),
        {
            "url_origin": None,
            "app_bundle_id": None,
            "app_name": None,
            "requires_foreground": False,
            "target_paths": target_paths,
            "harness_supports_smart_auto": True,
            "is_write_action": None,
            "handoff_reason": None,
        },
    )()
    typed_engine = cast(_PermissionEngineLike, engine)
    decision: object = await typed_engine.decide(
        policy,
        request.permission_mode,
        tool_name,
        args_dict,
        risk_meta,
        raise_on_l3=False,
    )
    action_raw: object = getattr(decision, "action", None)
    action_str = str(getattr(action_raw, "value", action_raw)).lower() if action_raw is not None else None
    reason_raw: object = getattr(decision, "reason", "")
    reason_str = str(reason_raw) if reason_raw else ""
    return action_str, reason_str


def build_native_tool_gate(
    bridge: ApprovalBridge | None,
    *,
    request: HarnessRunRequest,
    emit: EmitEventFn,
    redactor: SecretRedactor,
    span_bridge: HarnessSpanBridge,
) -> ToolGate | None:
    """将控制面注入的 `ApprovalBridge` 适配为 `ello_agent.tools.ToolGate`。

    - 仅在 `PermissionEngine` 判定为 `ASK`（或自定义无引擎桥接器）时才发 `APPROVAL_REQUESTED`；
    - 补传 `risk_meta={"cwd": ...}`；
    - 审批通过且携带 `modified_arguments` 时，写回规范化调用参数供 `ToolScheduler` 生效。
    """
    if bridge is None:
        return None

    async def _gate(call: JsonObject, ctx: ToolContext) -> Message | None:
        call_id = str(call.get("call_id") or ctx.call_id or uuid4().hex)
        tool_name = str(call.get("name") or "unknown")
        args_dict = parse_tool_arguments(call.get("arguments"))
        cwd_str = str(request.boundary.cwd)

        pre_action, pre_reason = await _precheck_permission(
            bridge,
            request=request,
            tool_name=tool_name,
            args_dict=args_dict,
        )
        if pre_action == "allow":
            return None
        if pre_action is not None and pre_action != "ask":
            deny_reason = pre_reason or "Tool execution denied by permission policy."
            return Message.tool(
                call_id,
                f"Approval denied: {deny_reason}",
                outcome="failed",
                metadata={"code": "APPROVAL_DENIED", "approved": False, "reason": deny_reason},
            )

        risk_meta: dict[str, JsonValue] = {"cwd": cwd_str}
        if isinstance(target := args_dict.get("file_path") or args_dict.get("path"), str) and target:
            risk_meta["target_path"] = target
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
            risk_meta=risk_meta,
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
            if decision.modified_arguments is not None:
                call["arguments"] = json.dumps(decision.modified_arguments, ensure_ascii=False)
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
    """将 `ello_agent` 内部事件（含压缩与 Subagent 事件）翻译为统一 `HarnessEvent` 并同步更新 Tracing 与上下文水位。"""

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
            return
        if self._forward_compaction_event(event):
            return
        self._forward_subagent_event(event)

    def _forward_compaction_event(self, event: AgentEvent) -> bool:
        sid = self._request.session_id
        rid = self._request.run_id
        if isinstance(event, ContextPruned):
            self._emit(
                HarnessEvent(
                    event=SessionEventType.CONTEXT_UPDATED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "kind": "context_pruned",
                        "tokens_before": event.tokens_before,
                        "tokens_after": event.tokens_after,
                        "pruned": event.pruned,
                    },
                )
            )
            return True
        if isinstance(event, CompactionStarted):
            self._emit(
                HarnessEvent(
                    event=SessionEventType.RUN_STATE,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={"state": "compacting", "trigger": event.trigger},
                )
            )
            return True
        if isinstance(event, ContextCompacted):
            self._emit(
                HarnessEvent(
                    event=SessionEventType.CONTEXT_UPDATED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "kind": "context_compacted",
                        "trigger": event.trigger,
                        "tokens_before": event.tokens_before,
                        "tokens_after": event.tokens_after,
                    },
                )
            )
            return True
        if isinstance(event, CompactionFailed):
            self._emit(
                HarnessEvent(
                    event=SessionEventType.RUN_STATE,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "state": "compaction_failed",
                        "trigger": event.trigger,
                        "error_code": event.error.code.value,
                        "disabled": event.disabled,
                    },
                )
            )
            return True
        return False

    def _forward_subagent_event(self, event: AgentEvent) -> None:
        sid = self._request.session_id
        rid = self._request.run_id
        if isinstance(event, SubagentStarted):
            self._emit(
                HarnessEvent(
                    event=SessionEventType.SUBAGENT_STARTED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "subagent_id": event.subagent_id,
                        "role": event.role,
                        "prompt_preview": self._redactor.redact_text(event.prompt_preview),
                    },
                )
            )
            return
        if isinstance(event, SubagentProgress):
            self._emit(
                HarnessEvent(
                    event=SessionEventType.SUBAGENT_PROGRESS,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "subagent_id": event.subagent_id,
                        "role": event.role,
                        "turns": event.turns,
                        "tool_name": event.tool_name,
                        "message": self._redactor.redact_text(event.message),
                    },
                )
            )
            return
        if isinstance(event, SubagentCompleted):
            usage_payload: dict[str, Any] = event.usage.model_dump(mode="json")
            self._emit(
                HarnessEvent(
                    event=SessionEventType.SUBAGENT_COMPLETED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "subagent_id": event.subagent_id,
                        "role": event.role,
                        "status": event.status,
                        "turns": event.turns,
                        "summary": self._redactor.redact_text(event.summary),
                        "usage": cast(JsonValue, usage_payload),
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
