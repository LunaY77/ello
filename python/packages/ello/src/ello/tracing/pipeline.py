# pyright: strict
"""会话、多 Harness、工具和压缩的 OpenTelemetry 追踪管线。"""

from __future__ import annotations

import asyncio
import time
from collections.abc import Mapping
from typing import cast

from opentelemetry.context import Context
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import ReadableSpan, Span, SpanProcessor, TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor, SimpleSpanProcessor, SpanExporter
from opentelemetry.trace import get_current_span

from ello import __version__
from ello.core.settings import ContentPolicy
from ello.services.realtime.redaction import SecretRedactor
from ello.services.realtime.session_bus import HarnessId
from ello_agent import AgentDefinition

from .attributes import ATTR_LANGFUSE_SESSION_ID, ATTR_SESSION_ID
from .context import W3CTraceContext
from .exporters import InstrumentedSpanExporter
from .harness import HarnessRunSpan, LlmRequestSpan, MonotonicClock, WallClockNs, WorkflowRunSpan
from .health import TracingExportHealth, get_process_export_health
from .ids import RunTraceIds
from .observer import _TraceObserver
from .pricing import ModelPricing
from .redaction import SpanAttributeRedactor

_FLUSH_MILLIS = 5000


class _InheritSessionId(SpanProcessor):
    """span 开始时从父 span 复制 `session.id` 与 `langfuse.session.id`：Langfuse 按它聚合会话成本。"""

    def on_start(self, span: Span, parent_context: Context | None = None) -> None:
        """从父 Span 继承 `session.id` 与 `langfuse.session.id`。"""
        parent = get_current_span(parent_context)
        raw_parent_attrs = getattr(parent, "attributes", None)
        parent_attrs: Mapping[str, object] = (
            cast(Mapping[str, object], raw_parent_attrs) if isinstance(raw_parent_attrs, Mapping) else {}
        )
        span_attrs = span.attributes or {}
        session = parent_attrs.get(ATTR_SESSION_ID) or parent_attrs.get(ATTR_LANGFUSE_SESSION_ID)
        if not isinstance(session, str) or not session:
            return
        if ATTR_SESSION_ID not in span_attrs:
            span.set_attribute(ATTR_SESSION_ID, session)
        if ATTR_LANGFUSE_SESSION_ID not in span_attrs:
            span.set_attribute(ATTR_LANGFUSE_SESSION_ID, session)

    def on_end(self, span: ReadableSpan) -> None:
        """无需在结束阶段处理。"""


class _SanitizeSpanAttributes(SpanProcessor):
    """兜底脱敏处理器：在 Span 启动瞬间对全部初始属性执行 `SpanAttributeRedactor` 清洗。"""

    def __init__(self, redactor: SpanAttributeRedactor) -> None:
        self._redactor = redactor

    def on_start(self, span: Span, parent_context: Context | None = None) -> None:
        """清洗传入 `start_span(attributes=...)` 的所有初始属性，杜绝凭据泄漏。"""
        attrs = span.attributes
        if not attrs:
            return
        for key, value in list(attrs.items()):
            cleaned = self._redactor.redact_attribute(key, value)
            if cleaned is not None and cleaned != value:
                span.set_attribute(key, cleaned)

    def on_end(self, span: ReadableSpan) -> None:
        """无需在结束阶段处理。"""


class Tracing:
    """一个进程的 trace 管线；实现 SessionHook 并提供四大 Harness 与 `llm.request` 统一 Span 入口。

    不设置全局 TracerProvider：宿主进程的其他 OpenTelemetry 用法不受影响。`batch=False` 时同步导出（测试）。
    """

    def __init__(
        self,
        exporter: SpanExporter,
        *,
        content: ContentPolicy,
        batch: bool = True,
        redactor: SecretRedactor | None = None,
        export_health: TracingExportHealth | None = None,
        pricing: Mapping[str, ModelPricing | Mapping[str, float]] | None = None,
        clock: MonotonicClock | None = None,
        wall_clock_ns: WallClockNs | None = None,
    ) -> None:
        self._content: ContentPolicy = content
        self._redactor = SpanAttributeRedactor(redactor)
        self._export_health = (
            export_health
            if export_health is not None
            else (exporter.health if isinstance(exporter, InstrumentedSpanExporter) else get_process_export_health())
        )
        self._pricing = dict(pricing) if pricing is not None else None
        self._clock: MonotonicClock = clock if clock is not None else time.perf_counter
        self._wall_clock_ns: WallClockNs = wall_clock_ns if wall_clock_ns is not None else time.time_ns

        resource = Resource({"service.name": "ello", "service.version": __version__})
        self.provider = TracerProvider(resource=resource, id_generator=RunTraceIds(), shutdown_on_exit=False)
        self.provider.add_span_processor(_InheritSessionId())
        self.provider.add_span_processor(_SanitizeSpanAttributes(self._redactor))
        self.provider.add_span_processor(BatchSpanProcessor(exporter) if batch else SimpleSpanProcessor(exporter))
        self._tracer = self.provider.get_tracer("ello")
        self._observers: dict[str, list[_TraceObserver]] = {}
        self._closed = False

    @property
    def redactor(self) -> SpanAttributeRedactor:
        """当前管线绑定的 Span 属性脱敏器。"""
        return self._redactor

    @property
    def export_health(self) -> TracingExportHealth:
        """当前管线绑定的导出健康计数器。"""
        return self._export_health

    # SessionHook

    def attach(
        self,
        session_id: str,
        definition: AgentDefinition,
        *,
        bot_id: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        parent_context: W3CTraceContext | None = None,
    ) -> _TraceObserver:
        """为 native 会话创建并登记 `_TraceObserver`。"""
        observer = _TraceObserver(
            self._tracer,
            session_id,
            definition,
            content=self._content,
            redactor=self._redactor,
            pricing_catalog=self._pricing,
            bot_id=bot_id,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            worktree_id=worktree_id,
            parent_context=parent_context,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
        )
        self._observers.setdefault(session_id, []).append(observer)
        return observer

    def closed(self, session_id: str, *, deleted: bool) -> None:
        """会话关闭或删除时结束该会话下所有未收口的观察者 Span。"""
        for observer in self._observers.pop(session_id, []):
            observer.close()

    # Unified Multi-Harness & Direct LLM Tracing API

    def start_harness_run(
        self,
        *,
        harness: HarnessId,
        run_id: str,
        session_id: str,
        bot_id: str | None = None,
        model: str | None = None,
        trace_name: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        input_text: str | None = None,
        parent_context: W3CTraceContext | None = None,
        pricing: ModelPricing | Mapping[str, float] | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> HarnessRunSpan:
        """为任意 Harness（`native`/`claude`/`codex`/`agy`）开启统一的 `harness.run` Span 追踪器。"""
        return HarnessRunSpan(
            self._tracer,
            harness=harness,
            run_id=run_id,
            session_id=session_id,
            content=self._content,
            redactor=self._redactor,
            bot_id=bot_id,
            model=model,
            trace_name=trace_name,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            worktree_id=worktree_id,
            input_text=input_text,
            parent_context=parent_context,
            pricing=pricing,
            pricing_catalog=self._pricing,
            attributes=attributes,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
        )

    def start_workflow_run(
        self,
        *,
        workflow_id: str,
        workflow_run_id: str,
        bot_id: str,
        trigger_source: str,
        parent_context: W3CTraceContext | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> WorkflowRunSpan:
        """为工作流单次执行开启 `workflow.run` 根/子 Span，用于关联下游 `RunScheduler` Bot Run。"""
        return WorkflowRunSpan(
            self._tracer,
            workflow_id=workflow_id,
            workflow_run_id=workflow_run_id,
            bot_id=bot_id,
            trigger_source=trigger_source,
            redactor=self._redactor,
            parent_context=parent_context,
            attributes=attributes,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
        )

    def start_llm_request(
        self,
        *,
        model: str | None = None,
        harness: HarnessId | None = None,
        input_payload: object = None,
        parent_context: Context | None = None,
        pricing: ModelPricing | Mapping[str, float] | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> LlmRequestSpan:
        """直接开启单个 `llm.request` Span，用于记录精确启动耗时、首分片 TTFT 与费用估算。"""
        return LlmRequestSpan(
            self._tracer,
            redactor=self._redactor,
            parent_context=parent_context,
            model=model,
            harness=harness,
            content=self._content,
            input_payload=input_payload,
            pricing=pricing,
            pricing_catalog=self._pricing,
            clock=self._clock,
            wall_clock_ns=self._wall_clock_ns,
            attributes=attributes,
        )

    async def aclose(self) -> None:
        """导出剩余 span（最多 5 秒）后关闭 provider；幂等。"""
        if self._closed:
            return
        self._closed = True
        await asyncio.to_thread(self.provider.force_flush, _FLUSH_MILLIS)
        await asyncio.to_thread(self.provider.shutdown)


__all__ = ["Tracing"]
