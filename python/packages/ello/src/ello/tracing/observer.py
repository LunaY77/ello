# pyright: strict
"""_TraceObserver：一个会话的 run、llm.request、工具与 compaction Span。

回调在产生事件的 task 内同步执行：run span 在 producer task 内 attach 为当前 span 并同步绑定
W3C `traceparent` 到 `contextvars`；`llm.request` 记录精确单调启动时刻与首分片 `ttft_ms`；
工具 span 在各自的调用子 task 内 attach 与 detach；所有属性与事件均经 `SpanAttributeRedactor` 脱敏。
"""

from __future__ import annotations

import time
from collections.abc import Mapping
from contextvars import Token
from dataclasses import dataclass
from typing import Literal, cast

from opentelemetry import context, trace
from opentelemetry.context import Context
from opentelemetry.trace import Span, Status, StatusCode, Tracer

from ello.core.logging import log
from ello.core.settings import ContentPolicy
from ello_agent import AgentDefinition, AgentEvent
from ello_agent.events import (
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ContextPruned,
    ModelCompleted,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    ToolCalled,
    ToolFinished,
)
from ello_agent.messages import FunctionCallItem, Message, ResponseUsage
from ello_agent.session import MessageRecord, SessionRecord

from .attributes import (
    ATTR_ELLO_BOT_ID,
    ATTR_ELLO_CANCELLED,
    ATTR_ELLO_DURATION_MS,
    ATTR_ELLO_HARNESS,
    ATTR_ELLO_RUN_ID,
    ATTR_ELLO_RUN_STATUS,
    ATTR_ELLO_SESSION_ID,
    ATTR_ELLO_TOOL_OUTCOME,
    ATTR_ERROR_TYPE,
    ATTR_GEN_AI_AGENT_NAME,
    ATTR_GEN_AI_CONVERSATION_ID,
    ATTR_GEN_AI_OPERATION,
    ATTR_GEN_AI_TOOL_ARGUMENTS,
    ATTR_GEN_AI_TOOL_CALL_ID,
    ATTR_GEN_AI_TOOL_NAME,
    ATTR_GEN_AI_TOOL_RESULT,
    ATTR_LANGFUSE_INPUT,
    ATTR_LANGFUSE_LEVEL,
    ATTR_LANGFUSE_METADATA_BOT_ID,
    ATTR_LANGFUSE_METADATA_DISPATCH_ID,
    ATTR_LANGFUSE_METADATA_HARNESS,
    ATTR_LANGFUSE_METADATA_SWARM_ID,
    ATTR_LANGFUSE_METADATA_WORKTREE_ID,
    ATTR_LANGFUSE_OBSERVATION_TYPE,
    ATTR_LANGFUSE_OUTPUT,
    ATTR_LANGFUSE_SESSION_ID,
    ATTR_LANGFUSE_TAGS,
    ATTR_LANGFUSE_TRACE_NAME,
    ATTR_SESSION_ID,
    EVENT_CONTEXT_PRUNED,
    EVENT_MODEL_RETRY,
)
from .context import (
    W3CTraceContext,
    get_current_trace_context,
    is_valid_trace_id,
    reset_current_trace_context,
    set_current_trace_context,
)
from .harness import (
    LlmRequestSpan,
    MonotonicClock,
    WallClockNs,
    add_approval_span_event,
    add_mailbox_span_event,
    add_prompt_cache_break_span_event,
    resolve_parent_span_context,
    w3c_from_span,
)
from .ids import pending_trace_id
from .pricing import ModelPricing
from .redaction import SpanAttributeRedactor

type _Attached = tuple[Span, Token[Context]]

_NS_PER_SEC = 1_000_000_000
_NS_PER_MS = 1_000_000.0


@dataclass(frozen=True, slots=True)
class _PendingLlmTiming:
    start_mono: float
    start_ns: int


@dataclass(frozen=True, slots=True)
class _ActiveTool:
    name: str
    span: Span
    token: Token[Context]
    w3c_token: Token[W3CTraceContext | None] | None
    start_mono: float
    start_ns: int


@dataclass(frozen=True, slots=True)
class _ActiveRun:
    span: Span
    otel_ctx: Context
    otel_token: Token[Context]
    w3c_token: Token[W3CTraceContext | None] | None
    start_mono: float
    start_ns: int


class _TraceObserver:
    """一个会话的 Span 观察者；`close` 结束全部未结束的 Span（会话注销时）。"""

    def __init__(
        self,
        tracer: Tracer,
        session_id: str,
        definition: AgentDefinition,
        *,
        content: ContentPolicy,
        redactor: SpanAttributeRedactor | None = None,
        pricing_catalog: Mapping[str, ModelPricing | Mapping[str, float]] | None = None,
        bot_id: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        parent_context: W3CTraceContext | None = None,
        clock: MonotonicClock = time.perf_counter,
        wall_clock_ns: WallClockNs = time.time_ns,
    ) -> None:
        self._tracer = tracer
        self._session_id = session_id
        self._definition = definition
        self._content: ContentPolicy = content
        self._full = content == "full"
        self._redactor = redactor if redactor is not None else SpanAttributeRedactor()
        self._pricing_catalog = pricing_catalog
        self._bot_id = bot_id
        self._swarm_id = swarm_id
        self._dispatch_id = dispatch_id
        self._worktree_id = worktree_id
        self._parent_context = parent_context
        self._clock = clock
        self._wall_clock_ns = wall_clock_ns
        self._run: _ActiveRun | None = None
        self._llm: LlmRequestSpan | None = None
        self._pending_llm: _PendingLlmTiming | None = None
        self._tools: dict[str, _ActiveTool] = {}
        self._compaction: _Attached | None = None
        self._awaiting_input = False

    def record_approval_event(
        self,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """在当前活跃 Run Span 上记录 `approval.requested` / `approval.answered` 事件。"""
        if self._run is None:
            return
        add_approval_span_event(
            self._run.span,
            self._redactor,
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
            timestamp_ns=self._wall_clock_ns(),
        )

    def record_mailbox_event(
        self,
        status: Literal["waiting", "resumed"],
        *,
        mailbox_id: str | None = None,
        sender: str | None = None,
        message_count: int | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """在当前活跃 Run Span 上记录 `mailbox.waiting` / `mailbox.resumed` 事件。"""
        if self._run is None:
            return
        add_mailbox_span_event(
            self._run.span,
            self._redactor,
            status,
            mailbox_id=mailbox_id,
            sender=sender,
            message_count=message_count,
            wait_ms=wait_ms,
            attributes=attributes,
            timestamp_ns=self._wall_clock_ns(),
        )

    def record_prompt_cache_break(
        self,
        *,
        reason: str,
        expected_prefix_hash: str | None = None,
        actual_prefix_hash: str | None = None,
        cached_tokens_before: int | None = None,
        cached_tokens_after: int | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        """在当前活跃 Run Span 上记录 `PromptCacheBreak`（`prompt.cache_break`）事件。"""
        if self._run is None:
            return
        add_prompt_cache_break_span_event(
            self._run.span,
            self._redactor,
            reason=reason,
            expected_prefix_hash=expected_prefix_hash,
            actual_prefix_hash=actual_prefix_hash,
            cached_tokens_before=cached_tokens_before,
            cached_tokens_after=cached_tokens_after,
            attributes=attributes,
            timestamp_ns=self._wall_clock_ns(),
        )

    def record(self, record: SessionRecord) -> None:
        """在会话记录落盘后更新输入摘录、开启下一轮 LLM 计时或收口 `llm.request` Span。"""
        if not isinstance(record, MessageRecord) or self._run is None:
            return
        message = record.data
        if message.usage is not None:
            self._finish_llm_request(message.model, message.usage)
            return
        if message.role in ("user", "tool"):
            if self._full and self._awaiting_input:
                self._awaiting_input = False
                self._run.span.set_attribute(ATTR_LANGFUSE_INPUT, self._redactor.redact_text(message.text))
            if self._llm is None and not self._tools:
                self._mark_llm_pending()

    def emit(self, event: AgentEvent) -> None:
        """分发 Agent 运行事件并维护对应的 OTel Span 树与精确计时。"""
        if self._emit_run_lifecycle(event):
            return
        if self._emit_model_or_tool(event):
            return
        self._emit_context_event(event)

    def _emit_run_lifecycle(self, event: AgentEvent) -> bool:
        match event:
            case RunStarted(run_id=run_id):
                self._start_run(run_id)
            case RunCompleted(result=result):
                self._end_run("completed", output=result.output)
            case RunFailed(error=error, aborted_usage=aborted):
                self._end_run("failed", error=error.code.value, message=error.message, aborted_usage=aborted)
            case RunCancelled(aborted_usage=aborted):
                self._end_run("cancelled", aborted_usage=aborted)
            case _:
                return False
        return True

    def _emit_model_or_tool(self, event: AgentEvent) -> bool:
        match event:
            case ModelStream(kind=kind):
                self._on_model_stream(kind)
            case ModelCompleted():
                self._on_model_completed()
            case ModelRetrying(attempt=attempt, delay=delay, error=error):
                self._on_model_retrying(attempt, delay, error.code.value)
            case ToolCalled(call=call):
                self._start_tool(call)
            case ToolFinished(result=result):
                self._finish_tool(result)
            case _:
                return False
        return True

    def _emit_context_event(self, event: AgentEvent) -> None:
        match event:
            case CompactionStarted(trigger=trigger):
                self._start_compaction(trigger)
            case ContextCompacted(tokens_before=before, tokens_after=after):
                self._on_context_compacted(before, after)
            case CompactionFailed(error=error, disabled=disabled):
                self._on_compaction_failed(error.code.value, disabled)
            case ContextPruned(tokens_before=before, tokens_after=after, pruned=pruned):
                self._on_context_pruned(before, after, pruned)
            case _:
                return

    def close(self) -> None:
        """会话注销：以 cancelled 结束仍未结束的 Span，不 detach（避免跨 task 清理异常）。"""
        for active_tool in self._tools.values():
            _cancel(active_tool.span)
        self._tools.clear()
        self._pending_llm = None
        if self._llm is not None and not self._llm.closed:
            self._llm.finish(status="cancelled")
        self._llm = None
        if self._compaction is not None:
            _cancel(self._compaction[0])
            self._compaction = None
        if self._run is not None:
            self._run.span.set_attribute(ATTR_ELLO_RUN_STATUS, "cancelled")
            _cancel(self._run.span)
            self._run = None

    def _start_run(self, run_id: str) -> None:
        if self._run is not None:
            self._end_run("cancelled")
        else:
            self._end_compaction(cancelled=True, detach=True)

        start_mono = self._clock()
        start_ns = self._wall_clock_ns()
        otel_parent, is_root, parent_span_id, inherited_state = resolve_parent_span_context(self._parent_context)

        token = pending_trace_id.set(int(run_id, 16) if is_root and is_valid_trace_id(run_id) else None)
        try:
            span = self._tracer.start_span(
                f"invoke_agent {self._definition.name}",
                context=otel_parent,
                start_time=start_ns,
            )
        finally:
            pending_trace_id.reset(token)

        attrs: dict[str, object] = {
            ATTR_GEN_AI_OPERATION: "invoke_agent",
            ATTR_GEN_AI_AGENT_NAME: self._definition.name,
            ATTR_GEN_AI_CONVERSATION_ID: self._session_id,
            ATTR_ELLO_HARNESS: "native",
            ATTR_ELLO_RUN_ID: run_id,
            ATTR_ELLO_SESSION_ID: self._session_id,
            ATTR_LANGFUSE_OBSERVATION_TYPE: "agent",
            ATTR_LANGFUSE_SESSION_ID: self._session_id,
            ATTR_LANGFUSE_METADATA_HARNESS: "native",
        }
        if self._bot_id:
            attrs[ATTR_ELLO_BOT_ID] = self._bot_id
            attrs[ATTR_LANGFUSE_METADATA_BOT_ID] = self._bot_id
        if self._swarm_id:
            attrs[ATTR_LANGFUSE_METADATA_SWARM_ID] = self._swarm_id
        if self._dispatch_id:
            attrs[ATTR_LANGFUSE_METADATA_DISPATCH_ID] = self._dispatch_id
        if self._worktree_id:
            attrs[ATTR_LANGFUSE_METADATA_WORKTREE_ID] = self._worktree_id
        if is_root:
            attrs[ATTR_LANGFUSE_TRACE_NAME] = f"invoke_agent {self._definition.name}"
        span.set_attributes(self._redactor.redact_attributes(attrs))
        if is_root:
            extra_tags = (f"swarm:{self._swarm_id}",) if self._swarm_id else ()
            self._root_attributes(span, extra=extra_tags)
        else:
            span.set_attribute(ATTR_SESSION_ID, self._session_id)
            if self._swarm_id:
                span.set_attribute(ATTR_LANGFUSE_TAGS, (self._definition.name, f"swarm:{self._swarm_id}"))

        otel_ctx = trace.set_span_in_context(span)
        otel_token = context.attach(otel_ctx)
        span_w3c = w3c_from_span(span, parent_span_id=parent_span_id, tracestate=inherited_state)
        w3c_token = set_current_trace_context(span_w3c) if span_w3c is not None else None

        self._run = _ActiveRun(
            span=span,
            otel_ctx=otel_ctx,
            otel_token=otel_token,
            w3c_token=w3c_token,
            start_mono=start_mono,
            start_ns=start_ns,
        )
        self._awaiting_input = True
        self._pending_llm = _PendingLlmTiming(start_mono=start_mono, start_ns=start_ns)

    def _mark_llm_pending(self) -> None:
        self._pending_llm = _PendingLlmTiming(start_mono=self._clock(), start_ns=self._wall_clock_ns())

    def _ensure_llm_span(self, *, model: str | None = None) -> LlmRequestSpan | None:
        if self._run is None:
            return None
        if self._llm is not None and not self._llm.closed:
            return self._llm
        timing = self._pending_llm or _PendingLlmTiming(start_mono=self._run.start_mono, start_ns=self._run.start_ns)
        self._pending_llm = None
        self._llm = LlmRequestSpan(
            self._tracer,
            redactor=self._redactor,
            parent_context=self._run.otel_ctx,
            model=model if model is not None else self._definition.model,
            harness="native",
            content=self._content,
            pricing_catalog=self._pricing_catalog,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
            start_mono=timing.start_mono,
            start_ns=timing.start_ns,
        )
        return self._llm

    def _on_model_stream(self, kind: str) -> None:
        llm = self._ensure_llm_span()
        if llm is not None:
            llm.record_first_token(kind=kind)

    def _on_model_completed(self) -> None:
        if self._llm is not None and not self._llm.closed:
            self._llm.finish()
            self._llm = None

    def _on_model_retrying(self, attempt: int, delay: float, error_code: str) -> None:
        if self._run is None:
            return
        retry_attrs = self._redactor.redact_attributes(
            {"ello.attempt": attempt, "ello.delay": delay, ATTR_ERROR_TYPE: error_code}
        )
        self._run.span.add_event(EVENT_MODEL_RETRY, retry_attrs)
        llm = self._ensure_llm_span()
        if llm is not None:
            llm.record_retry(attempt=attempt, delay=delay, error_type=error_code)

    def _finish_llm_request(self, model: str | None, usage: ResponseUsage) -> None:
        llm = self._ensure_llm_span(model=model)
        if llm is None:
            return
        llm.finish(
            model=model,
            input_tokens=usage.input_tokens,
            output_tokens=usage.output_tokens,
            cached_tokens=usage.cached_tokens,
            reasoning_tokens=usage.reasoning_tokens,
        )
        self._llm = None
        self._pending_llm = None

    def _start_tool(self, call: FunctionCallItem) -> None:
        name = call.name
        call_id = call.call_id
        previous = self._tools.pop(call_id, None)
        if previous is not None:
            _reset_w3c_safely(previous.w3c_token)
            context.detach(previous.token)
            _cancel(previous.span)
        start_mono = self._clock()
        start_ns = self._wall_clock_ns()
        span = self._tracer.start_span(f"execute_tool {name}", start_time=start_ns)
        attrs: dict[str, object] = {
            ATTR_GEN_AI_OPERATION: "execute_tool",
            ATTR_GEN_AI_TOOL_NAME: name,
            ATTR_GEN_AI_TOOL_CALL_ID: call_id,
            ATTR_ELLO_HARNESS: "native",
            ATTR_LANGFUSE_OBSERVATION_TYPE: "tool",
        }
        if self._full:
            safe_args = self._redactor.redact_tool_arguments(call.arguments)
            attrs[ATTR_GEN_AI_TOOL_ARGUMENTS] = safe_args
            attrs[ATTR_LANGFUSE_INPUT] = safe_args
        span.set_attributes(self._redactor.redact_attributes(attrs))
        ambient = get_current_trace_context()
        tool_w3c = w3c_from_span(
            span,
            parent_span_id=ambient.span_id if ambient is not None else None,
            tracestate=ambient.tracestate if ambient is not None else None,
        )
        self._tools[call_id] = _ActiveTool(
            name=name,
            span=span,
            token=context.attach(trace.set_span_in_context(span)),
            w3c_token=set_current_trace_context(tool_w3c) if tool_w3c is not None else None,
            start_mono=start_mono,
            start_ns=start_ns,
        )

    def _finish_tool(self, result: Message) -> None:
        active = self._tools.pop(result.tool_call_id or "", None)
        if active is None:
            return
        elapsed_ns = max(1, round(max(0.0, self._clock() - active.start_mono) * _NS_PER_SEC))
        end_ns = active.start_ns + elapsed_ns
        duration_ms = elapsed_ns / _NS_PER_MS
        outcome = result.outcome or "success"
        active.span.set_attributes(
            self._redactor.redact_attributes({ATTR_ELLO_TOOL_OUTCOME: outcome, ATTR_ELLO_DURATION_MS: duration_ms})
        )
        meta = cast(Mapping[str, object], result.metadata) if isinstance(result.metadata, Mapping) else None
        if outcome == "failed":
            code = meta.get("code") if meta is not None else None
            active.span.set_status(Status(StatusCode.ERROR))
            active.span.set_attribute(ATTR_ERROR_TYPE, self._redactor.redact_text(str(code or "failed")))
        if self._full:
            safe_result = self._redactor.redact_tool_result(active.name, result.text, meta)
            active.span.set_attribute(ATTR_GEN_AI_TOOL_RESULT, safe_result)
            active.span.set_attribute(ATTR_LANGFUSE_OUTPUT, safe_result)
        _reset_w3c_safely(active.w3c_token)
        context.detach(active.token)
        active.span.end(end_time=end_ns)

    def _start_compaction(self, trigger: str) -> None:
        self._pending_llm = None
        if self._llm is not None and not self._llm.closed:
            self._llm.finish(status="failed", error_type="context_overflow")
            self._llm = None
        self._end_compaction(cancelled=True, detach=True)
        parent = None if trigger == "manual" else context.get_current()
        span = self._tracer.start_span(f"compaction {trigger}", context=parent)
        span.set_attribute("ello.compaction.trigger", trigger)
        if trigger == "manual":
            self._root_attributes(span, extra=("compaction",))
        self._compaction = (span, context.attach(trace.set_span_in_context(span)))

    def _on_context_compacted(self, tokens_before: int, tokens_after: int) -> None:
        if self._compaction is not None:
            self._compaction[0].set_attributes({"ello.tokens_before": tokens_before, "ello.tokens_after": tokens_after})
        self._end_compaction(cancelled=False, detach=True)
        if self._run is not None:
            self._mark_llm_pending()

    def _on_compaction_failed(self, error_code: str, disabled: bool) -> None:
        if self._compaction is not None:
            span = self._compaction[0]
            span.set_status(Status(StatusCode.ERROR))
            span.set_attributes(
                self._redactor.redact_attributes({ATTR_ERROR_TYPE: error_code, "ello.compaction.disabled": disabled})
            )
        self._end_compaction(cancelled=False, detach=True)
        if self._run is not None:
            self._mark_llm_pending()

    def _on_context_pruned(self, tokens_before: int, tokens_after: int, pruned: int) -> None:
        if self._run is not None:
            attributes = {"ello.tokens_before": tokens_before, "ello.tokens_after": tokens_after, "ello.pruned": pruned}
            self._run.span.add_event(EVENT_CONTEXT_PRUNED, attributes)

    def _end_run(
        self,
        status: Literal["completed", "failed", "cancelled"],
        *,
        output: str | None = None,
        error: str | None = None,
        message: str | None = None,
        aborted_usage: ResponseUsage | None = None,
    ) -> None:
        for active_tool in self._tools.values():
            _cancel(active_tool.span)
        self._tools.clear()
        self._end_compaction(cancelled=True, detach=True)

        if self._llm is not None or aborted_usage is not None:
            llm = self._ensure_llm_span()
            if llm is not None:
                llm.finish(
                    input_tokens=aborted_usage.input_tokens if aborted_usage else 0,
                    output_tokens=aborted_usage.output_tokens if aborted_usage else 0,
                    cached_tokens=aborted_usage.cached_tokens if aborted_usage else 0,
                    reasoning_tokens=aborted_usage.reasoning_tokens if aborted_usage else 0,
                    status=status,
                    error_type=error,
                    error_message=message,
                    expose_error_message=self._full,
                )
            self._llm = None
        self._pending_llm = None

        if self._run is None:
            return
        active_run = self._run
        self._run = None

        elapsed_ns = max(1, round(max(0.0, self._clock() - active_run.start_mono) * _NS_PER_SEC))
        end_ns = active_run.start_ns + elapsed_ns
        duration_ms = elapsed_ns / _NS_PER_MS

        active_run.span.set_attributes(
            self._redactor.redact_attributes({ATTR_ELLO_RUN_STATUS: status, ATTR_ELLO_DURATION_MS: duration_ms})
        )
        if status == "failed":
            safe_msg = self._redactor.redact_text(message) if (self._full and message) else None
            active_run.span.set_status(Status(StatusCode.ERROR, safe_msg))
            active_run.span.set_attribute(ATTR_ERROR_TYPE, self._redactor.redact_text(error or "failed"))
        elif status == "cancelled":
            active_run.span.set_attribute(ATTR_LANGFUSE_LEVEL, "WARNING")
        if self._full and output is not None:
            active_run.span.set_attribute(ATTR_LANGFUSE_OUTPUT, self._redactor.redact_text(output))

        _reset_w3c_safely(active_run.w3c_token)
        context.detach(active_run.otel_token)
        active_run.span.end(end_time=end_ns)

    def _end_compaction(self, *, cancelled: bool, detach: bool) -> None:
        if self._compaction is None:
            return
        span, token = self._compaction
        self._compaction = None
        if detach:
            context.detach(token)
        if cancelled:
            _cancel(span)
        else:
            span.end()

    def _root_attributes(self, span: Span, extra: tuple[str, ...] = ()) -> None:
        span.set_attribute(ATTR_SESSION_ID, self._session_id)
        span.set_attribute(ATTR_LANGFUSE_TAGS, (self._definition.name, *extra))


def _reset_w3c_safely(token: Token[W3CTraceContext | None] | None) -> None:
    if token is None:
        return
    try:
        reset_current_trace_context(token)
    except ValueError as exc:
        log.debug(
            "跨协程跳过重置 W3C Trace 上下文",
            event_name="tracing_w3c_context_reset_skipped",
            error=str(exc),
        )


def _cancel(span: Span) -> None:
    span.set_attribute(ATTR_ELLO_CANCELLED, True)
    span.end()


__all__ = ["_TraceObserver"]
