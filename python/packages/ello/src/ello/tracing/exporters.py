# pyright: strict
"""Span exporter：本地 JSONL 文件，以及 Langfuse v4 OTLP/HTTP 端点与健康包装器。导入 opentelemetry.sdk。"""

from __future__ import annotations

import base64
import threading
from collections.abc import Sequence
from datetime import UTC, datetime
from pathlib import Path

from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export import SpanExporter, SpanExportResult

from ello.core.logging import log
from ello.core.settings import LangfuseExporter
from ello.services.realtime.redaction import SecretRedactor

from .health import TracingExportHealth, get_process_export_health

OTLP_PATH = "/api/public/otel/v1/traces"
LANGFUSE_INGESTION_HEADER = "x-langfuse-ingestion-version"
LANGFUSE_INGESTION_VERSION = "4"
OTLP_TIMEOUT_SECONDS = 5


class JsonlSpanExporter(SpanExporter):
    """每个 span 一行 JSON（`ReadableSpan.to_json(indent=None)`），写入 `<dir>/traces-<UTC 日期>.jsonl`。

    在 BatchSpanProcessor 的工作线程中同步追加；写入失败时记录告警并丢弃该批。不轮转、不清理：只用于本机开发。
    """

    def __init__(self, directory: Path) -> None:
        self._directory = directory
        self._lock = threading.Lock()

    def export(self, spans: Sequence[ReadableSpan]) -> SpanExportResult:
        """将一批已结束的 Span 逐行追加到当日 UTC JSONL 文件。"""
        lines = "".join(span.to_json(indent=None) + "\n" for span in spans)
        path = self._directory / f"traces-{datetime.now(UTC).date().isoformat()}.jsonl"
        try:
            with self._lock:
                self._directory.mkdir(parents=True, exist_ok=True)
                with path.open("a", encoding="utf-8") as handle:
                    handle.write(lines)
        except OSError as exc:
            log.warning(
                f"导出 {len(spans)} 条 Span 到 {path} 失败",
                event_name="tracing_file_export_failed",
                span_count=len(spans),
                path=str(path),
                error=str(exc),
            )
            return SpanExportResult.FAILURE
        return SpanExportResult.SUCCESS

    def shutdown(self) -> None:
        """无常驻句柄需要关闭。"""


class InstrumentedSpanExporter(SpanExporter):
    """包装任意 `SpanExporter`，线程安全地记录导出成功、失败、丢弃计数与脱敏错误，并保证故障安全降级。"""

    def __init__(
        self,
        inner: SpanExporter,
        *,
        health: TracingExportHealth | None = None,
        redactor: SecretRedactor | None = None,
        name: str = "span_exporter",
    ) -> None:
        self._inner = inner
        self._health = health if health is not None else get_process_export_health()
        self._redactor = redactor if redactor is not None else SecretRedactor()
        if redactor is not None:
            self._health.set_redactor(redactor)
        self._name = name

    @property
    def inner(self) -> SpanExporter:
        """被包装的底层 `SpanExporter`。"""
        return self._inner

    @property
    def health(self) -> TracingExportHealth:
        """当前 exporter 绑定的导出健康计数器。"""
        return self._health

    def export(self, spans: Sequence[ReadableSpan]) -> SpanExportResult:
        """执行导出并更新导出健康统计；任何底层故障均记录脱敏告警并返回 FAILURE，不抛出异常。"""
        span_count = len(spans)
        if span_count == 0:
            return SpanExportResult.SUCCESS
        try:
            result = self._inner.export(spans)
        except (OSError, RuntimeError, ValueError) as exc:
            safe_err = self._redactor.redact_text(f"{type(exc).__name__}: {exc}")
            self._health.record_failure(span_count, safe_err)
            log.warning(
                f"经由 {self._name} 导出 {span_count} 条 Span 失败",
                event_name="tracing_span_export_failed",
                exporter=self._name,
                span_count=span_count,
                error=safe_err,
            )
            return SpanExportResult.FAILURE

        if result == SpanExportResult.SUCCESS:
            self._health.record_success(span_count)
            return result

        failure_msg = f"{self._name} returned {result.name}"
        self._health.record_failure(span_count, failure_msg)
        log.warning(
            f"经由 {self._name} 导出时丢弃 {span_count} 条 Span",
            event_name="tracing_span_export_dropped",
            exporter=self._name,
            span_count=span_count,
            export_result=result.name,
        )
        return result

    def force_flush(self, timeout_millis: int = 30000) -> bool:
        """转发 `force_flush` 到被包装的 exporter。"""
        return self._inner.force_flush(timeout_millis)

    def shutdown(self) -> None:
        """转发 `shutdown` 到被包装的 exporter。"""
        self._inner.shutdown()


def langfuse_exporter(
    settings: LangfuseExporter,
    secret: str,
    *,
    health: TracingExportHealth | None = None,
    redactor: SecretRedactor | None = None,
    timeout: int = OTLP_TIMEOUT_SECONDS,
) -> InstrumentedSpanExporter:
    """Langfuse v4 OTLP/HTTP（protobuf）exporter：Basic 认证 + `x-langfuse-ingestion-version: 4` + 健康统计。"""
    token = base64.b64encode(f"{settings.public_key}:{secret}".encode()).decode()
    otlp = OTLPSpanExporter(
        endpoint=f"{str(settings.base_url).rstrip('/')}{OTLP_PATH}",
        headers={
            "Authorization": f"Basic {token}",
            LANGFUSE_INGESTION_HEADER: LANGFUSE_INGESTION_VERSION,
        },
        timeout=timeout,
    )
    return InstrumentedSpanExporter(
        otlp,
        health=health,
        redactor=redactor,
        name="langfuse_otlp",
    )


__all__ = [
    "LANGFUSE_INGESTION_HEADER",
    "LANGFUSE_INGESTION_VERSION",
    "OTLP_PATH",
    "OTLP_TIMEOUT_SECONDS",
    "InstrumentedSpanExporter",
    "JsonlSpanExporter",
    "langfuse_exporter",
]
