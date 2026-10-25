"""Tracing：一个进程的 trace 管线。TracerProvider 与 exporter、LiteLLM 的 OpenTelemetry callback（模型请求 span），
以及 Engine 的会话钩子（run、工具、compaction span）。导入 opentelemetry.sdk。
"""

import asyncio
import os

import litellm
from litellm.integrations.opentelemetry import OpenTelemetry, OpenTelemetryConfig
from opentelemetry.context import Context
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import ReadableSpan, Span, SpanProcessor, TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor, SimpleSpanProcessor, SpanExporter
from opentelemetry.trace import get_current_span

from ello import __version__
from ello.config import ContentPolicy
from ello_agent import AgentDefinition

from .ids import RunTraceIds
from .observer import _TraceObserver

_FLUSH_MILLIS = 5000
# LiteLLM 在已有当前 span 时缺省把请求属性写到那个 span 上（不建自己的 span）；打开它，模型请求才是 run 的子 span。
_REQUEST_SPAN_ENV = "USE_OTEL_LITELLM_REQUEST_SPAN"


class _InheritSessionId(SpanProcessor):
    """span 开始时从父 span 复制 `session.id`：LiteLLM 建的模型请求 span 不会自带它，Langfuse 按它聚合会话成本。"""

    def on_start(self, span: Span, parent_context: Context | None = None) -> None:
        parent = get_current_span(parent_context)
        attributes = getattr(parent, "attributes", None) or {}
        if "session.id" not in (span.attributes or {}) and (session := attributes.get("session.id")) is not None:
            span.set_attribute("session.id", session)

    def on_end(self, span: ReadableSpan) -> None:
        pass


class Tracing:
    """一个进程的 trace 管线；实现 Engine 的 SessionHook。只由 build_tracing 与测试构造。

    不设置全局 TracerProvider：宿主进程的其他 OpenTelemetry 用法不受影响。`batch=False` 时同步导出（测试）。
    """

    def __init__(self, exporter: SpanExporter, *, content: ContentPolicy, profile: str, batch: bool = True) -> None:
        self._content: ContentPolicy = content
        self._profile = profile
        resource = Resource(
            {"service.name": "ello-server", "service.version": __version__, "deployment.environment.name": profile}
        )
        self.provider = TracerProvider(resource=resource, id_generator=RunTraceIds(), shutdown_on_exit=False)
        self.provider.add_span_processor(_InheritSessionId())
        self.provider.add_span_processor(BatchSpanProcessor(exporter) if batch else SimpleSpanProcessor(exporter))
        self._tracer = self.provider.get_tracer("ello")
        os.environ[_REQUEST_SPAN_ENV] = "true"
        capture = "SPAN_ONLY" if content == "full" else "NO_CONTENT"
        self._callback = OpenTelemetry(
            config=OpenTelemetryConfig(exporter=exporter, capture_message_content=capture),
            tracer_provider=self.provider,
        )
        litellm.callbacks.append(self._callback)
        self._observers: dict[str, list[_TraceObserver]] = {}
        self._closed = False

    # SessionHook

    def attach(self, session_id: str, definition: AgentDefinition) -> _TraceObserver:
        observer = _TraceObserver(self._tracer, session_id, definition, content=self._content, profile=self._profile)
        self._observers.setdefault(session_id, []).append(observer)
        return observer

    def closed(self, session_id: str, *, deleted: bool) -> None:
        for observer in self._observers.pop(session_id, []):
            observer.close()

    async def aclose(self) -> None:
        """注销 LiteLLM callback，导出剩余 span（最多 5 秒）后关闭 provider；幂等。"""
        if self._closed:
            return
        self._closed = True
        litellm.logging_callback_manager.remove_callback_from_all_lists(self._callback)
        if self._callback in litellm.callbacks:
            litellm.callbacks.remove(self._callback)
        await asyncio.to_thread(self.provider.force_flush, _FLUSH_MILLIS)
        await asyncio.to_thread(self.provider.shutdown)
