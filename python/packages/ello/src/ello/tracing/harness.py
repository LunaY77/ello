# pyright: strict
"""统一多 Harness（native/claude/codex/agy）Span 追踪器：`harness.run`、`llm.request` 与 `harness.tool`。

支持精确单调时钟测算 `duration_ms` 与首 Token 延迟 `ttft_ms`、Token/缓存/成本估算、W3C `traceparent`
父子透传及子进程环境变量注入，所有 Span 属性与事件均经 `SpanAttributeRedactor` 脱敏。
"""

from __future__ import annotations

import json
import time
from collections.abc import Callable, Mapping
from contextvars import Token
from dataclasses import dataclass
from datetime import UTC, datetime
from types import TracebackType
from typing import Literal, Self

from opentelemetry import context, trace
from opentelemetry.context import Context
from opentelemetry.trace import (
    NonRecordingSpan,
    Span,
    SpanContext,
    Status,
    StatusCode,
    TraceFlags,
    Tracer,
)
from opentelemetry.trace.span import TraceState

from ello.core.logging import log
from ello.core.settings import ContentPolicy
from ello.services.realtime.session_bus import HARNESS_IDS, HarnessId

from .attributes import (
    ATTR_ELLO_BOT_ID,
    ATTR_ELLO_CANCELLED,
    ATTR_ELLO_DURATION_MS,
    ATTR_ELLO_HARNESS,
    ATTR_ELLO_RUN_ID,
    ATTR_ELLO_RUN_STATUS,
    ATTR_ELLO_SESSION_ID,
    ATTR_ELLO_TOOL_OUTCOME,
    ATTR_ELLO_WORKFLOW_ID,
    ATTR_ELLO_WORKFLOW_RUN_ID,
    ATTR_ERROR_TYPE,
    ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS,
    ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS,
    ATTR_GEN_AI_CACHE_WRITE_TOKENS,
    ATTR_GEN_AI_CACHED_TOKENS,
    ATTR_GEN_AI_CONVERSATION_ID,
    ATTR_GEN_AI_INPUT_TOKENS,
    ATTR_GEN_AI_OPERATION,
    ATTR_GEN_AI_OUTPUT_TOKENS,
    ATTR_GEN_AI_REASONING_TOKENS,
    ATTR_GEN_AI_REQUEST_MODEL,
    ATTR_GEN_AI_TOOL_ARGUMENTS,
    ATTR_GEN_AI_TOOL_CALL_ID,
    ATTR_GEN_AI_TOOL_NAME,
    ATTR_GEN_AI_TOOL_RESULT,
    ATTR_LANGFUSE_COMPLETION_START_TIME,
    ATTR_LANGFUSE_COST_DETAILS,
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
    ATTR_LANGFUSE_USAGE_DETAILS,
    ATTR_LLM_CACHE_HIT_RATIO,
    ATTR_LLM_CACHE_SAVINGS_USD_EST,
    ATTR_LLM_COST_USD_EST,
    ATTR_LLM_DURATION_MS,
    ATTR_LLM_RETRIES,
    ATTR_LLM_STREAM_KIND,
    ATTR_LLM_TTFT_MS,
    ATTR_SESSION_ID,
    EVENT_APPROVAL_ANSWERED,
    EVENT_APPROVAL_REQUESTED,
    EVENT_LLM_TTFT,
    EVENT_MAILBOX_RESUMED,
    EVENT_MAILBOX_WAITING,
    EVENT_MODEL_RETRY,
    EVENT_PROMPT_CACHE_BREAK,
    SPAN_HARNESS_RUN,
    SPAN_HARNESS_TOOL,
    SPAN_LLM_REQUEST,
    SPAN_WORKFLOW_RUN,
)
from .context import (
    W3CTraceContext,
    get_current_trace_context,
    inject_trace_env,
    is_valid_trace_id,
    parse_tracestate,
    reset_current_trace_context,
    set_current_trace_context,
)
from .ids import pending_trace_id
from .pricing import ModelPricing, compute_llm_metrics
from .redaction import SpanAttributeRedactor

type RunStatus = Literal["completed", "failed", "cancelled"]
type MonotonicClock = Callable[[], float]
type WallClockNs = Callable[[], int]

_NS_PER_SEC = 1_000_000_000
_NS_PER_MS = 1_000_000.0


def otel_parent_context(w3c: W3CTraceContext | None) -> Context | None:
    """将 W3C Trace Context 转换为可传入 `tracer.start_span(context=...)` 的 OTel 远程父上下文。"""
    if w3c is None:
        return None
    trace_state = TraceState(parse_tracestate(w3c.tracestate)) if w3c.tracestate else TraceState()
    span_ctx = SpanContext(
        trace_id=int(w3c.trace_id, 16),
        span_id=int(w3c.span_id, 16),
        is_remote=True,
        trace_flags=TraceFlags(w3c.trace_flags),
        trace_state=trace_state,
    )
    return trace.set_span_in_context(NonRecordingSpan(span_ctx))


def w3c_from_span(
    span: Span,
    *,
    parent_span_id: str | None = None,
    tracestate: str | None = None,
) -> W3CTraceContext | None:
    """从 OTel Span 提取当前激活的 W3C Trace Context。"""
    span_ctx = span.get_span_context()
    if not span_ctx.is_valid:
        return None
    return W3CTraceContext(
        trace_id=format(span_ctx.trace_id, "032x"),
        span_id=format(span_ctx.span_id, "016x"),
        trace_flags=int(span_ctx.trace_flags),
        tracestate=tracestate,
        parent_span_id=parent_span_id,
    )


def resolve_parent_span_context(
    explicit_parent: W3CTraceContext | None = None,
) -> tuple[Context | None, bool, str | None, str | None]:
    """解析新 Span 的父上下文，返回 `(otel_parent, is_root, parent_span_id, tracestate)`。

    优先级：
    1. 调用方显式传入的 `explicit_parent` 始终最高优（无视外层活跃 OTel Span）；
    2. 存在活跃本地 OTel Span 且环境 `W3CTraceContext` 为空或与其 `trace_id`/`span_id` 一致时，
       沿用本地 OTel Span（保留 `_InheritSessionId` 等本地父子语义）；
    3. 环境 `W3CTraceContext` 已被 `child_trace_scope()`/`trace_context_scope()` 切换为不同
       `trace_id`/`span_id` 时，尊重切换后的 W3C 上下文；
    4. 均不存在时作为根 Span 启动。
    """
    if explicit_parent is not None:
        return (
            otel_parent_context(explicit_parent),
            False,
            explicit_parent.span_id,
            explicit_parent.tracestate,
        )

    current_otel = trace.get_current_span().get_span_context()
    ambient_w3c = get_current_trace_context()

    if current_otel.is_valid:
        otel_tid = format(current_otel.trace_id, "032x")
        otel_sid = format(current_otel.span_id, "016x")
        if ambient_w3c is None or (ambient_w3c.trace_id == otel_tid and ambient_w3c.span_id == otel_sid):
            state = ambient_w3c.tracestate if ambient_w3c is not None else None
            return None, False, otel_sid, state
        return otel_parent_context(ambient_w3c), False, ambient_w3c.span_id, ambient_w3c.tracestate

    if ambient_w3c is not None:
        return otel_parent_context(ambient_w3c), False, ambient_w3c.span_id, ambient_w3c.tracestate
    return None, True, None, None


def _elapsed_ns(start_mono: float, end_mono: float, *, min_ns: int = 1) -> int:
    delta = max(0.0, end_mono - start_mono)
    return max(min_ns, round(delta * _NS_PER_SEC))


def _ns_to_iso8601_utc(timestamp_ns: int) -> str:
    """将纳秒 UTC 时间戳格式化为 Langfuse v4 原生 ISO-8601 UTC 字符串。"""
    seconds = timestamp_ns / _NS_PER_SEC
    return datetime.fromtimestamp(seconds, tz=UTC).isoformat().replace("+00:00", "Z")


def add_approval_span_event(
    span: Span,
    redactor: SpanAttributeRedactor,
    status: Literal["requested", "answered"],
    *,
    approval_id: str,
    tool_name: str | None = None,
    decision: str | None = None,
    wait_ms: float | None = None,
    attributes: Mapping[str, object] | None = None,
    timestamp_ns: int | None = None,
) -> None:
    """在指定 Span 上追加脱敏后的审批等待/响应结构化事件。"""
    event_name = EVENT_APPROVAL_REQUESTED if status == "requested" else EVENT_APPROVAL_ANSWERED
    payload: dict[str, object] = {
        "ello.approval.id": approval_id,
        "ello.approval.status": status,
    }
    if tool_name:
        payload[ATTR_GEN_AI_TOOL_NAME] = tool_name
    if decision is not None:
        payload["ello.approval.decision"] = decision
    if wait_ms is not None:
        payload["ello.approval.wait_ms"] = max(0.0, wait_ms)
    if attributes:
        payload.update(attributes)
    span.add_event(event_name, redactor.redact_attributes(payload), timestamp=timestamp_ns)


def add_mailbox_span_event(
    span: Span,
    redactor: SpanAttributeRedactor,
    status: Literal["waiting", "resumed"],
    *,
    mailbox_id: str | None = None,
    sender: str | None = None,
    message_count: int | None = None,
    wait_ms: float | None = None,
    attributes: Mapping[str, object] | None = None,
    timestamp_ns: int | None = None,
) -> None:
    """在指定 Span 上追加脱敏后的 Mailbox 等待/唤醒结构化事件。"""
    event_name = EVENT_MAILBOX_WAITING if status == "waiting" else EVENT_MAILBOX_RESUMED
    payload: dict[str, object] = {"ello.mailbox.status": status}
    if mailbox_id:
        payload["ello.mailbox.id"] = mailbox_id
    if sender:
        payload["ello.mailbox.sender"] = sender
    if message_count is not None:
        payload["ello.mailbox.message_count"] = max(0, message_count)
    if wait_ms is not None:
        payload["ello.mailbox.wait_ms"] = max(0.0, wait_ms)
    if attributes:
        payload.update(attributes)
    span.add_event(event_name, redactor.redact_attributes(payload), timestamp=timestamp_ns)


def add_prompt_cache_break_span_event(
    span: Span,
    redactor: SpanAttributeRedactor,
    *,
    reason: str,
    expected_prefix_hash: str | None = None,
    actual_prefix_hash: str | None = None,
    cached_tokens_before: int | None = None,
    cached_tokens_after: int | None = None,
    attributes: Mapping[str, object] | None = None,
    timestamp_ns: int | None = None,
) -> None:
    """在指定 Span 上追加脱敏后的 `PromptCacheBreak` 结构化事件。"""
    payload: dict[str, object] = {
        "ello.cache_break.event_type": "PromptCacheBreak",
        "ello.cache_break.reason": reason,
    }
    if expected_prefix_hash:
        payload["ello.cache_break.expected_prefix_hash"] = expected_prefix_hash
    if actual_prefix_hash:
        payload["ello.cache_break.actual_prefix_hash"] = actual_prefix_hash
    if cached_tokens_before is not None:
        payload["ello.cache_break.cached_tokens_before"] = max(0, cached_tokens_before)
    if cached_tokens_after is not None:
        payload["ello.cache_break.cached_tokens_after"] = max(0, cached_tokens_after)
    if attributes:
        payload.update(attributes)
    span.add_event(EVENT_PROMPT_CACHE_BREAK, redactor.redact_attributes(payload), timestamp=timestamp_ns)


@dataclass(frozen=True, slots=True)
class LlmSpanSummary:
    """一次 `llm.request` Span 结束时产出的强类型耗时与计费摘要。"""

    model: str
    duration_ms: float
    ttft_ms: float | None
    input_tokens: int
    output_tokens: int
    cached_tokens: int
    cache_write_tokens: int
    reasoning_tokens: int
    cache_hit_ratio: float
    cost_usd_est: float
    cache_savings_usd_est: float
    retries: int


class LlmRequestSpan:
    """单次 `llm.request` Span 生命周期管理器：记录精确启动时间、首 Token TTFT、用量与费用。"""

    def __init__(
        self,
        tracer: Tracer,
        *,
        redactor: SpanAttributeRedactor,
        parent_context: Context | None = None,
        model: str | None = None,
        harness: HarnessId | None = None,
        content: ContentPolicy = "metadata",
        input_payload: object = None,
        pricing: ModelPricing | Mapping[str, float] | None = None,
        pricing_catalog: Mapping[str, ModelPricing | Mapping[str, float]] | None = None,
        clock: MonotonicClock = time.perf_counter,
        wall_clock_ns: WallClockNs = time.time_ns,
        start_mono: float | None = None,
        start_ns: int | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        self._redactor = redactor
        self._model = model or ""
        self._full = content == "full"
        self._pricing = pricing
        self._pricing_catalog = pricing_catalog
        self._clock = clock
        self._wall_clock_ns = wall_clock_ns
        self._start_mono = start_mono if start_mono is not None else clock()
        self._start_ns = start_ns if start_ns is not None else wall_clock_ns()
        self._ttft_ms: float | None = None
        self._first_token_ns: int | None = None
        self._completion_start_time: str | None = None
        self._retries = 0
        self._closed = False

        initial: dict[str, object] = {
            ATTR_GEN_AI_OPERATION: "chat",
            ATTR_LANGFUSE_OBSERVATION_TYPE: "generation",
        }
        if self._model:
            initial[ATTR_GEN_AI_REQUEST_MODEL] = self._model
        if harness is not None:
            initial[ATTR_ELLO_HARNESS] = harness
        if self._full and input_payload is not None:
            initial[ATTR_LANGFUSE_INPUT] = redactor.redact_tool_arguments(input_payload)
        if attributes:
            initial.update(attributes)

        self._span = tracer.start_span(
            SPAN_LLM_REQUEST,
            context=parent_context,
            attributes=redactor.redact_attributes(initial),
            start_time=self._start_ns,
        )

    @property
    def span(self) -> Span:
        """底层 OTel Span 实例。"""
        return self._span

    @property
    def ttft_ms(self) -> float | None:
        """已记录的首 Token 延迟（毫秒）；未收到流式分片时为 None。"""
        return self._ttft_ms

    @property
    def completion_start_time(self) -> str | None:
        """首 Token 到达的 ISO-8601 UTC 时间戳（支撑 Langfuse 原生 TTFT 视图）。"""
        return self._completion_start_time

    @property
    def closed(self) -> bool:
        """当前 Span 是否已关闭。"""
        return self._closed

    def record_first_token(self, kind: str = "text") -> float:
        """在收到首个内容/推理/工具分片时记录精确 `ttft_ms` 与 `completion_start_time`（幂等）。"""
        if self._ttft_ms is not None:
            return self._ttft_ms
        if self._closed:
            return 0.0
        elapsed_ns = _elapsed_ns(self._start_mono, self._clock(), min_ns=1)
        ttft_ms = elapsed_ns / _NS_PER_MS
        event_ts = self._start_ns + elapsed_ns
        completion_start_iso = _ns_to_iso8601_utc(event_ts)
        self._ttft_ms = ttft_ms
        self._first_token_ns = event_ts
        self._completion_start_time = completion_start_iso
        self._span.set_attribute(ATTR_LLM_TTFT_MS, ttft_ms)
        self._span.set_attribute(ATTR_LANGFUSE_COMPLETION_START_TIME, completion_start_iso)
        self._span.add_event(
            EVENT_LLM_TTFT,
            self._redactor.redact_attributes({"ttft_ms": ttft_ms, ATTR_LLM_STREAM_KIND: kind}),
            timestamp=event_ts,
        )
        return ttft_ms

    def record_retry(self, *, attempt: int, delay: float, error_type: str) -> None:
        """记录本次模型请求的重试事件并重置首 Token 计时标记，等待重试成功后的首分片。"""
        if self._closed:
            return
        self._retries += 1
        self._ttft_ms = None
        self._first_token_ns = None
        self._completion_start_time = None
        self._span.add_event(
            EVENT_MODEL_RETRY,
            self._redactor.redact_attributes(
                {"ello.attempt": attempt, "ello.delay": delay, ATTR_ERROR_TYPE: error_type}
            ),
            timestamp=self._wall_clock_ns(),
        )

    def finish(
        self,
        *,
        model: str | None = None,
        input_tokens: int = 0,
        output_tokens: int = 0,
        cached_tokens: int = 0,
        cache_write_tokens: int = 0,
        reasoning_tokens: int = 0,
        output_payload: object = None,
        pricing: ModelPricing | Mapping[str, float] | None = None,
        input_includes_cached: bool = True,
        status: RunStatus = "completed",
        error_type: str | None = None,
        error_message: str | None = None,
        expose_error_message: bool = False,
    ) -> LlmSpanSummary:
        """写入真实 `duration_ms`、Token、缓存命中率、Langfuse 拆解与费用估算并关闭 `llm.request` Span（幂等）。"""
        resolved_model = model if model else self._model
        metrics = compute_llm_metrics(
            input_tokens=input_tokens,
            output_tokens=output_tokens,
            cached_tokens=cached_tokens,
            cache_write_tokens=cache_write_tokens,
            reasoning_tokens=reasoning_tokens,
            model=resolved_model,
            pricing=pricing if pricing is not None else self._pricing,
            catalog=self._pricing_catalog,
            input_includes_cached=input_includes_cached,
        )
        if self._closed:
            return LlmSpanSummary(
                model=resolved_model,
                duration_ms=0.0,
                ttft_ms=self._ttft_ms,
                input_tokens=metrics.input_tokens,
                output_tokens=metrics.output_tokens,
                cached_tokens=metrics.cached_tokens,
                cache_write_tokens=metrics.cache_write_tokens,
                reasoning_tokens=metrics.reasoning_tokens,
                cache_hit_ratio=metrics.cache_hit_ratio,
                cost_usd_est=metrics.cost_usd_est,
                cache_savings_usd_est=metrics.cache_savings_usd_est,
                retries=self._retries,
            )

        self._closed = True
        elapsed_ns = _elapsed_ns(self._start_mono, self._clock(), min_ns=1)
        end_ns = self._start_ns + elapsed_ns
        if self._first_token_ns is not None and end_ns <= self._first_token_ns:
            end_ns = self._first_token_ns + 1
            elapsed_ns = end_ns - self._start_ns
        duration_ms = elapsed_ns / _NS_PER_MS

        attrs: dict[str, object] = {
            ATTR_LANGFUSE_OBSERVATION_TYPE: "generation",
            ATTR_GEN_AI_REQUEST_MODEL: resolved_model,
            ATTR_GEN_AI_INPUT_TOKENS: metrics.input_tokens,
            ATTR_GEN_AI_OUTPUT_TOKENS: metrics.output_tokens,
            ATTR_GEN_AI_CACHED_TOKENS: metrics.cached_tokens,
            ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS: metrics.cached_tokens,
            ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS: metrics.cache_write_tokens,
            ATTR_GEN_AI_REASONING_TOKENS: metrics.reasoning_tokens,
            ATTR_LANGFUSE_USAGE_DETAILS: json.dumps(metrics.to_usage_details(), ensure_ascii=False),
            ATTR_LANGFUSE_COST_DETAILS: json.dumps(metrics.to_cost_details(), ensure_ascii=False),
            ATTR_LLM_DURATION_MS: duration_ms,
            ATTR_ELLO_DURATION_MS: duration_ms,
            ATTR_LLM_CACHE_HIT_RATIO: metrics.cache_hit_ratio,
            ATTR_LLM_COST_USD_EST: metrics.cost_usd_est,
            ATTR_LLM_CACHE_SAVINGS_USD_EST: metrics.cache_savings_usd_est,
        }
        if metrics.cache_write_tokens > 0:
            attrs[ATTR_GEN_AI_CACHE_WRITE_TOKENS] = metrics.cache_write_tokens
        if self._ttft_ms is not None:
            attrs[ATTR_LLM_TTFT_MS] = self._ttft_ms
        if self._completion_start_time is not None:
            attrs[ATTR_LANGFUSE_COMPLETION_START_TIME] = self._completion_start_time
        if self._retries > 0:
            attrs[ATTR_LLM_RETRIES] = self._retries
        if self._full and output_payload is not None:
            attrs[ATTR_LANGFUSE_OUTPUT] = (
                self._redactor.redact_text(output_payload)
                if isinstance(output_payload, str)
                else self._redactor.redact_tool_arguments(output_payload)
            )

        self._span.set_attributes(self._redactor.redact_attributes(attrs))
        self._apply_terminal_status(
            status=status,
            error_type=error_type,
            error_message=error_message,
            expose_error_message=expose_error_message,
        )
        self._span.end(end_time=end_ns)
        return LlmSpanSummary(
            model=resolved_model,
            duration_ms=duration_ms,
            ttft_ms=self._ttft_ms,
            input_tokens=metrics.input_tokens,
            output_tokens=metrics.output_tokens,
            cached_tokens=metrics.cached_tokens,
            cache_write_tokens=metrics.cache_write_tokens,
            reasoning_tokens=metrics.reasoning_tokens,
            cache_hit_ratio=metrics.cache_hit_ratio,
            cost_usd_est=metrics.cost_usd_est,
            cache_savings_usd_est=metrics.cache_savings_usd_est,
            retries=self._retries,
        )

    def _apply_terminal_status(
        self,
        *,
        status: RunStatus,
        error_type: str | None,
        error_message: str | None,
        expose_error_message: bool,
    ) -> None:
        if status == "failed":
            safe_msg = self._redactor.redact_text(error_message) if (expose_error_message and error_message) else None
            self._span.set_status(Status(StatusCode.ERROR, safe_msg))
            self._span.set_attribute(ATTR_ERROR_TYPE, self._redactor.redact_text(error_type or "failed"))
        elif status == "cancelled":
            self._span.set_attribute(ATTR_ELLO_CANCELLED, True)
            self._span.set_attribute(ATTR_LANGFUSE_LEVEL, "WARNING")


class HarnessToolSpan:
    """统一 `harness.tool` Span 生命周期管理器，覆盖四大 Harness 工具调用耗时与脱敏记录。"""

    def __init__(
        self,
        tracer: Tracer,
        *,
        harness: HarnessId,
        call_id: str,
        tool_name: str,
        parent_context: Context,
        content: ContentPolicy,
        redactor: SpanAttributeRedactor,
        arguments: object = None,
        attributes: Mapping[str, object] | None = None,
        clock: MonotonicClock = time.perf_counter,
        wall_clock_ns: WallClockNs = time.time_ns,
    ) -> None:
        self._tool_name = tool_name
        self._full = content == "full"
        self._redactor = redactor
        self._clock = clock
        self._start_mono = clock()
        self._start_ns = wall_clock_ns()
        self._closed = False

        initial: dict[str, object] = {
            ATTR_ELLO_HARNESS: harness,
            ATTR_GEN_AI_OPERATION: "execute_tool",
            ATTR_GEN_AI_TOOL_NAME: tool_name,
            ATTR_GEN_AI_TOOL_CALL_ID: call_id,
            ATTR_LANGFUSE_OBSERVATION_TYPE: "tool",
        }
        if self._full and arguments is not None:
            safe_args = redactor.redact_tool_arguments(arguments)
            initial[ATTR_GEN_AI_TOOL_ARGUMENTS] = safe_args
            initial[ATTR_LANGFUSE_INPUT] = safe_args
        if attributes:
            initial.update(attributes)

        self._span = tracer.start_span(
            SPAN_HARNESS_TOOL,
            context=parent_context,
            attributes=redactor.redact_attributes(initial),
            start_time=self._start_ns,
        )

    @property
    def span(self) -> Span:
        """底层 OTel Span 实例。"""
        return self._span

    @property
    def closed(self) -> bool:
        """当前工具 Span 是否已关闭。"""
        return self._closed

    def finish(
        self,
        *,
        outcome: str = "success",
        result: object = None,
        error_type: str | None = None,
        error_message: str | None = None,
        meta: Mapping[str, object] | None = None,
    ) -> float:
        """记录真实耗时、执行结果（经 `redact_tool_output` 脱敏）并关闭 `harness.tool` Span（幂等）。"""
        if self._closed:
            return 0.0
        self._closed = True
        elapsed_ns = _elapsed_ns(self._start_mono, self._clock(), min_ns=1)
        end_ns = self._start_ns + elapsed_ns
        duration_ms = elapsed_ns / _NS_PER_MS

        attrs: dict[str, object] = {
            ATTR_ELLO_TOOL_OUTCOME: outcome,
            ATTR_ELLO_DURATION_MS: duration_ms,
        }
        if self._full and result is not None:
            safe_result = self._redactor.redact_tool_result(self._tool_name, result, meta)
            attrs[ATTR_GEN_AI_TOOL_RESULT] = safe_result
            attrs[ATTR_LANGFUSE_OUTPUT] = safe_result
        self._span.set_attributes(self._redactor.redact_attributes(attrs))

        if outcome == "failed":
            safe_msg = self._redactor.redact_text(error_message) if (self._full and error_message) else None
            self._span.set_status(Status(StatusCode.ERROR, safe_msg))
            self._span.set_attribute(ATTR_ERROR_TYPE, self._redactor.redact_text(error_type or "failed"))
        elif outcome == "cancelled":
            self._span.set_attribute(ATTR_ELLO_CANCELLED, True)

        self._span.end(end_time=end_ns)
        return duration_ms


def _build_harness_run_initial_attributes(
    *,
    harness: HarnessId,
    run_id: str,
    session_id: str,
    bot_id: str | None,
    model: str | None,
    trace_name: str | None,
    swarm_id: str | None,
    dispatch_id: str | None,
    worktree_id: str | None,
    input_text: str | None,
    is_root: bool,
    attributes: Mapping[str, object] | None,
) -> dict[str, object]:
    initial: dict[str, object] = {
        ATTR_ELLO_HARNESS: harness,
        ATTR_ELLO_RUN_ID: run_id,
        ATTR_ELLO_SESSION_ID: session_id,
        ATTR_SESSION_ID: session_id,
        ATTR_GEN_AI_CONVERSATION_ID: session_id,
        ATTR_GEN_AI_OPERATION: "invoke_agent",
        ATTR_LANGFUSE_OBSERVATION_TYPE: "agent",
        ATTR_LANGFUSE_SESSION_ID: session_id,
        ATTR_LANGFUSE_METADATA_HARNESS: harness,
    }
    optional_pairs: tuple[tuple[str, str | None], ...] = (
        (ATTR_ELLO_BOT_ID, bot_id),
        (ATTR_LANGFUSE_METADATA_BOT_ID, bot_id),
        (ATTR_LANGFUSE_METADATA_SWARM_ID, swarm_id),
        (ATTR_LANGFUSE_METADATA_DISPATCH_ID, dispatch_id),
        (ATTR_LANGFUSE_METADATA_WORKTREE_ID, worktree_id),
        (ATTR_GEN_AI_REQUEST_MODEL, model),
    )
    initial.update({key: val for key, val in optional_pairs if val})
    if is_root or trace_name:
        initial[ATTR_LANGFUSE_TRACE_NAME] = trace_name or (f"invoke_agent {bot_id}" if bot_id else f"harness.{harness}")
    if is_root or swarm_id:
        tags = (f"harness:{harness}", f"swarm:{swarm_id}") if swarm_id else (f"harness:{harness}",)
        initial[ATTR_LANGFUSE_TAGS] = tags
    if input_text is not None:
        initial[ATTR_LANGFUSE_INPUT] = input_text
    if attributes:
        initial.update(attributes)
    return initial


class HarnessRunSpan:
    """统一四大 Harness（`native`/`claude`/`codex`/`agy`）的 `harness.run` 根/子 Span 协调器。"""

    def __init__(
        self,
        tracer: Tracer,
        *,
        harness: HarnessId,
        run_id: str,
        session_id: str,
        content: ContentPolicy,
        redactor: SpanAttributeRedactor,
        bot_id: str | None = None,
        model: str | None = None,
        trace_name: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        input_text: str | None = None,
        parent_context: W3CTraceContext | None = None,
        pricing: ModelPricing | Mapping[str, float] | None = None,
        pricing_catalog: Mapping[str, ModelPricing | Mapping[str, float]] | None = None,
        attributes: Mapping[str, object] | None = None,
        clock: MonotonicClock = time.perf_counter,
        wall_clock_ns: WallClockNs = time.time_ns,
    ) -> None:
        if harness not in HARNESS_IDS:
            raise ValueError(f"Unsupported harness: {harness!r}")

        self._tracer = tracer
        self._harness: HarnessId = harness
        self._run_id = run_id
        self._session_id = session_id
        self._content: ContentPolicy = content
        self._full = content == "full"
        self._redactor = redactor
        self._model = model
        self._swarm_id = swarm_id
        self._pricing = pricing
        self._pricing_catalog = pricing_catalog
        self._clock = clock
        self._wall_clock_ns = wall_clock_ns
        self._start_mono = clock()
        self._start_ns = wall_clock_ns()
        self._closed = False
        self._active_llm: LlmRequestSpan | None = None
        self._llm_count = 0
        self._tools: dict[str, HarnessToolSpan] = {}

        otel_parent, is_root, parent_span_id, inherited_state = resolve_parent_span_context(parent_context)
        initial = _build_harness_run_initial_attributes(
            harness=harness,
            run_id=run_id,
            session_id=session_id,
            bot_id=bot_id,
            model=model,
            trace_name=trace_name,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            worktree_id=worktree_id,
            input_text=input_text if self._full else None,
            is_root=is_root,
            attributes=attributes,
        )

        token = pending_trace_id.set(int(run_id, 16) if (is_root and is_valid_trace_id(run_id)) else None)
        try:
            self._span = tracer.start_span(
                SPAN_HARNESS_RUN,
                context=otel_parent,
                attributes=redactor.redact_attributes(initial),
                start_time=self._start_ns,
            )
        finally:
            pending_trace_id.reset(token)

        self._otel_ctx = trace.set_span_in_context(self._span)
        self._otel_token: Token[Context] | None = context.attach(self._otel_ctx)
        span_w3c = w3c_from_span(self._span, parent_span_id=parent_span_id, tracestate=inherited_state)
        self._trace_context = span_w3c
        self._w3c_token: Token[W3CTraceContext | None] | None = (
            set_current_trace_context(span_w3c) if span_w3c is not None else None
        )
        log.debug(
            "已启动 harness.run Span",
            event_name="tracing_harness_run_span_started",
            harness=harness,
            run_id=run_id,
            session_id=session_id,
            trace_id=span_w3c.trace_id if span_w3c is not None else "",
        )

    @property
    def span(self) -> Span:
        """底层 `harness.run` OTel Span 实例。"""
        return self._span

    @property
    def trace_context(self) -> W3CTraceContext | None:
        """当前 `harness.run` Span 对应的 W3C Trace Context。"""
        return self._trace_context

    @property
    def active_llm(self) -> LlmRequestSpan | None:
        """当前处于开启状态的 `llm.request` 子 Span（无或已关闭时返回 None）。"""
        if self._active_llm is not None and not self._active_llm.closed:
            return self._active_llm
        return None

    @property
    def recorded_llm_count(self) -> int:
        """当前 Run 已开启过的 `llm.request` 子 Span 数量。"""
        return self._llm_count

    @property
    def closed(self) -> bool:
        """当前 `harness.run` Span 是否已关闭。"""
        return self._closed

    def trace_identity(self) -> tuple[str, str, str]:
        """返回 `(trace_id, span_id, traceparent)` 供写入 `runs.trace_id`/`parent_span_id` 与 Langfuse 关联。"""
        if self._trace_context is None:
            raise RuntimeError("Active harness.run span has no valid W3C trace context")
        return self._trace_context.to_identity_tuple()

    def subprocess_env(self, base_env: Mapping[str, str] | None = None) -> dict[str, str]:
        """生成注入 `TRACEPARENT` / `TRACESTATE` 的子进程环境变量字典，供 `SubprocessHarness` 使用。"""
        return inject_trace_env(base_env, self._trace_context)

    def start_llm_request(
        self,
        *,
        model: str | None = None,
        input_payload: object = None,
        pricing: ModelPricing | Mapping[str, float] | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> LlmRequestSpan:
        """在当前 `harness.run` 下开启一个新的 `llm.request` 子 Span。"""
        if self._active_llm is not None and not self._active_llm.closed:
            self._active_llm.finish(status="cancelled")
        llm_span = LlmRequestSpan(
            self._tracer,
            redactor=self._redactor,
            parent_context=self._otel_ctx,
            model=model if model is not None else self._model,
            harness=self._harness,
            content=self._content,
            input_payload=input_payload,
            pricing=pricing if pricing is not None else self._pricing,
            pricing_catalog=self._pricing_catalog,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
            attributes=attributes,
        )
        self._active_llm = llm_span
        self._llm_count += 1
        return llm_span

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
        """记录 `approval.requested` / `approval.answered` 结构化 Span 事件。"""
        if self._closed:
            return
        add_approval_span_event(
            self._span,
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
        """记录 `mailbox.waiting` / `mailbox.resumed` 结构化 Span 事件。"""
        if self._closed:
            return
        add_mailbox_span_event(
            self._span,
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
        """记录 `PromptCacheBreak`（`prompt.cache_break`）结构化 Span 事件。"""
        if self._closed:
            return
        add_prompt_cache_break_span_event(
            self._span,
            self._redactor,
            reason=reason,
            expected_prefix_hash=expected_prefix_hash,
            actual_prefix_hash=actual_prefix_hash,
            cached_tokens_before=cached_tokens_before,
            cached_tokens_after=cached_tokens_after,
            attributes=attributes,
            timestamp_ns=self._wall_clock_ns(),
        )

    def start_tool(
        self,
        call_id: str,
        tool_name: str,
        *,
        arguments: object = None,
        attributes: Mapping[str, object] | None = None,
    ) -> HarnessToolSpan:
        """在当前 `harness.run` 下开启一个 `harness.tool` 子 Span。"""
        previous = self._tools.pop(call_id, None)
        if previous is not None and not previous.closed:
            previous.finish(outcome="cancelled")
        tool_attrs: dict[str, object] = {}
        if self._swarm_id:
            tool_attrs[ATTR_LANGFUSE_METADATA_SWARM_ID] = self._swarm_id
            tool_attrs[ATTR_LANGFUSE_TAGS] = (f"harness:{self._harness}", f"swarm:{self._swarm_id}")
        if attributes:
            tool_attrs.update(attributes)
        tool_span = HarnessToolSpan(
            self._tracer,
            harness=self._harness,
            call_id=call_id,
            tool_name=tool_name,
            parent_context=self._otel_ctx,
            content=self._content,
            redactor=self._redactor,
            arguments=arguments,
            attributes=tool_attrs or None,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
        )
        self._tools[call_id] = tool_span
        return tool_span

    def finish_tool(
        self,
        call_id: str,
        *,
        outcome: str = "success",
        result: object = None,
        error_type: str | None = None,
        error_message: str | None = None,
        meta: Mapping[str, object] | None = None,
    ) -> float | None:
        """按 `call_id` 结束对应的 `harness.tool` Span 并返回耗时（毫秒）。"""
        tool_span = self._tools.pop(call_id, None)
        if tool_span is None:
            return None
        return tool_span.finish(
            outcome=outcome,
            result=result,
            error_type=error_type,
            error_message=error_message,
            meta=meta,
        )

    def on_event(self, event_type: str, payload: Mapping[str, object] | None = None) -> None:
        """消费规范化 `SessionEventType` 事件（`text.delta`/`thinking.delta`/`tool.*`/`error`）。"""
        if self._closed:
            return
        data = payload or {}
        if event_type in ("text.delta", "thinking.delta"):
            self._record_stream_chunk(event_type)
            return
        if event_type == "tool.started":
            self._handle_tool_started(data)
            return
        if event_type == "tool.finished":
            self._handle_tool_finished(data)
            return
        if event_type == "error":
            self._handle_error_event(data)

    def finish(
        self,
        *,
        status: RunStatus = "completed",
        output: str | None = None,
        error_type: str | None = None,
        error_message: str | None = None,
        detach: bool = True,
    ) -> float:
        """关闭全部未结束子 Span，写入真实 `duration_ms` 并结束 `harness.run` Span（幂等）。"""
        if self._closed:
            return 0.0
        self._closed = True

        for tool_span in list(self._tools.values()):
            if not tool_span.closed:
                tool_span.finish(outcome="cancelled")
        self._tools.clear()

        if self._active_llm is not None and not self._active_llm.closed:
            self._active_llm.finish(
                status=status if status != "completed" else "cancelled",
                error_type=error_type,
                error_message=error_message,
                expose_error_message=self._full,
            )
        self._active_llm = None

        elapsed_ns = _elapsed_ns(self._start_mono, self._clock(), min_ns=1)
        end_ns = self._start_ns + elapsed_ns
        duration_ms = elapsed_ns / _NS_PER_MS

        attrs: dict[str, object] = {
            ATTR_ELLO_RUN_STATUS: status,
            ATTR_ELLO_DURATION_MS: duration_ms,
        }
        if self._full and output is not None:
            attrs[ATTR_LANGFUSE_OUTPUT] = output
        self._span.set_attributes(self._redactor.redact_attributes(attrs))

        if status == "failed":
            safe_msg = self._redactor.redact_text(error_message) if (self._full and error_message) else None
            self._span.set_status(Status(StatusCode.ERROR, safe_msg))
            self._span.set_attribute(ATTR_ERROR_TYPE, self._redactor.redact_text(error_type or "failed"))
        elif status == "cancelled":
            self._span.set_attribute(ATTR_LANGFUSE_LEVEL, "WARNING")

        if detach:
            self._detach_contexts()
        self._span.end(end_time=end_ns)
        return duration_ms

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        if self._closed:
            return
        if exc is not None:
            self.finish(status="failed", error_type=type(exc).__name__, error_message=str(exc))
        else:
            self.finish(status="completed")

    def _record_stream_chunk(self, kind: str) -> None:
        if self._active_llm is None or self._active_llm.closed:
            self.start_llm_request()
        if self._active_llm is not None:
            self._active_llm.record_first_token(kind=kind)

    def _handle_tool_started(self, data: Mapping[str, object]) -> None:
        if self._active_llm is not None and not self._active_llm.closed and self._active_llm.ttft_ms is None:
            self._active_llm.record_first_token(kind="tool_call")
        call_id = str(data.get("call_id") or "")
        tool_name = str(data.get("name") or data.get("tool_name") or "unknown")
        if call_id:
            self.start_tool(call_id, tool_name, arguments=data.get("arguments"))

    def _handle_tool_finished(self, data: Mapping[str, object]) -> None:
        call_id = str(data.get("call_id") or "")
        if not call_id:
            return
        outcome = str(data.get("outcome") or "success")
        error_type = str(data["error_type"]) if data.get("error_type") is not None else None
        error_message = str(data["error_message"]) if data.get("error_message") is not None else None
        self.finish_tool(
            call_id,
            outcome=outcome,
            result=data.get("result") if "result" in data else data.get("summary"),
            error_type=error_type,
            error_message=error_message,
        )

    def _handle_error_event(self, data: Mapping[str, object]) -> None:
        self._span.add_event(
            "harness.error",
            self._redactor.redact_attributes(data),
            timestamp=self._wall_clock_ns(),
        )

    def _detach_contexts(self) -> None:
        if self._w3c_token is not None:
            try:
                reset_current_trace_context(self._w3c_token)
            except ValueError as exc:
                log.debug(
                    "跨协程跳过重置 harness W3C Trace 上下文",
                    event_name="tracing_harness_w3c_reset_skipped",
                    error=str(exc),
                )
            self._w3c_token = None
        if self._otel_token is not None:
            context.detach(self._otel_token)
            self._otel_token = None


class WorkflowRunSpan:
    """工作流单次执行根/子 Span（`workflow.run`），向上承接 HTTP/事件上下文并向下透传给 Bot Run。"""

    def __init__(
        self,
        tracer: Tracer,
        *,
        workflow_id: str,
        workflow_run_id: str,
        bot_id: str,
        trigger_source: str,
        redactor: SpanAttributeRedactor,
        parent_context: W3CTraceContext | None = None,
        attributes: Mapping[str, object] | None = None,
        clock: MonotonicClock = time.perf_counter,
        wall_clock_ns: WallClockNs = time.time_ns,
    ) -> None:
        self._redactor = redactor
        self._clock = clock
        self._start_mono = clock()
        self._start_ns = wall_clock_ns()
        self._closed = False

        otel_parent, is_root, parent_span_id, inherited_state = resolve_parent_span_context(parent_context)
        initial: dict[str, object] = {
            ATTR_ELLO_WORKFLOW_ID: workflow_id,
            ATTR_ELLO_WORKFLOW_RUN_ID: workflow_run_id,
            ATTR_ELLO_BOT_ID: bot_id,
            ATTR_LANGFUSE_METADATA_BOT_ID: bot_id,
            ATTR_LANGFUSE_OBSERVATION_TYPE: "chain",
            "ello.workflow.trigger_source": trigger_source,
            ATTR_LANGFUSE_TAGS: ("workflow", f"workflow:{workflow_id}"),
        }
        if is_root:
            initial[ATTR_LANGFUSE_TRACE_NAME] = f"workflow.{workflow_id}"
        if attributes:
            initial.update(attributes)

        self._span = tracer.start_span(
            SPAN_WORKFLOW_RUN,
            context=otel_parent,
            attributes=redactor.redact_attributes(initial),
            start_time=self._start_ns,
        )
        self._otel_ctx = trace.set_span_in_context(self._span)
        self._otel_token: Token[Context] | None = context.attach(self._otel_ctx)
        span_w3c = w3c_from_span(self._span, parent_span_id=parent_span_id, tracestate=inherited_state)
        self._trace_context = span_w3c
        self._w3c_token: Token[W3CTraceContext | None] | None = (
            set_current_trace_context(span_w3c) if span_w3c is not None else None
        )

    @property
    def span(self) -> Span:
        """底层 `workflow.run` OTel Span 实例。"""
        return self._span

    @property
    def trace_context(self) -> W3CTraceContext | None:
        """当前 `workflow.run` Span 对应的 W3C Trace Context。"""
        return self._trace_context

    def finish(
        self,
        *,
        status: RunStatus = "completed",
        error_type: str | None = None,
        error_message: str | None = None,
        detach: bool = True,
    ) -> float:
        """写入执行状态与真实耗时并关闭 `workflow.run` Span（幂等）。"""
        if self._closed:
            return 0.0
        self._closed = True
        elapsed_ns = _elapsed_ns(self._start_mono, self._clock(), min_ns=1)
        end_ns = self._start_ns + elapsed_ns
        duration_ms = elapsed_ns / _NS_PER_MS
        self._span.set_attributes(
            self._redactor.redact_attributes({ATTR_ELLO_RUN_STATUS: status, ATTR_ELLO_DURATION_MS: duration_ms})
        )
        if status == "failed":
            safe_msg = self._redactor.redact_text(error_message) if error_message else None
            self._span.set_status(Status(StatusCode.ERROR, safe_msg))
            self._span.set_attribute(ATTR_ERROR_TYPE, self._redactor.redact_text(error_type or "failed"))
        elif status == "cancelled":
            self._span.set_attribute(ATTR_LANGFUSE_LEVEL, "WARNING")
        if detach:
            self._detach_contexts()
        self._span.end(end_time=end_ns)
        return duration_ms

    def _detach_contexts(self) -> None:
        if self._w3c_token is not None:
            try:
                reset_current_trace_context(self._w3c_token)
            except ValueError as exc:
                log.debug(
                    "跨协程跳过重置 workflow W3C Trace 上下文",
                    event_name="tracing_workflow_w3c_reset_skipped",
                    error=str(exc),
                )
            self._w3c_token = None
        if self._otel_token is not None:
            context.detach(self._otel_token)
            self._otel_token = None

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        if self._closed:
            return
        if exc is not None:
            self.finish(status="failed", error_type=type(exc).__name__, error_message=str(exc))
        else:
            self.finish(status="completed")


__all__ = [
    "HarnessRunSpan",
    "HarnessToolSpan",
    "LlmRequestSpan",
    "LlmSpanSummary",
    "MonotonicClock",
    "RunStatus",
    "WallClockNs",
    "WorkflowRunSpan",
    "add_approval_span_event",
    "add_mailbox_span_event",
    "add_prompt_cache_break_span_event",
    "otel_parent_context",
    "resolve_parent_span_context",
    "w3c_from_span",
]
