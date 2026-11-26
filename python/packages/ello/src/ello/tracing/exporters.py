"""Span exporter：本地 JSONL 文件，以及 Langfuse 的 OTLP/HTTP 端点。导入 opentelemetry.sdk。"""

import base64
import threading
from collections.abc import Sequence
from datetime import UTC, datetime
from pathlib import Path

from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export import SpanExporter, SpanExportResult

from ello.core.settings import LangfuseExporter

OTLP_PATH = "/api/public/otel/v1/traces"


class JsonlSpanExporter(SpanExporter):
    """每个 span 一行 JSON（`ReadableSpan.to_json(indent=None)`），写入 `<dir>/traces-<UTC 日期>.jsonl`。

    在 BatchSpanProcessor 的工作线程中同步追加；写入失败时这一批丢弃。不轮转、不清理：只用于本机开发。
    """

    def __init__(self, directory: Path) -> None:
        self._directory = directory
        self._lock = threading.Lock()

    def export(self, spans: Sequence[ReadableSpan]) -> SpanExportResult:
        lines = "".join(span.to_json(indent=None) + "\n" for span in spans)
        path = self._directory / f"traces-{datetime.now(UTC).date().isoformat()}.jsonl"
        try:
            with self._lock:
                self._directory.mkdir(parents=True, exist_ok=True)
                with path.open("a", encoding="utf-8") as handle:
                    handle.write(lines)
        except OSError:
            return SpanExportResult.FAILURE
        return SpanExportResult.SUCCESS

    def shutdown(self) -> None:
        pass


def langfuse_exporter(settings: LangfuseExporter, secret: str) -> OTLPSpanExporter:
    """Langfuse 的 OTLP/HTTP（protobuf）exporter：Basic 认证为 `public_key:secret`。"""
    token = base64.b64encode(f"{settings.public_key}:{secret}".encode()).decode()
    return OTLPSpanExporter(
        endpoint=f"{str(settings.base_url).rstrip('/')}{OTLP_PATH}",
        headers={"Authorization": f"Basic {token}"},
        timeout=5,
    )
