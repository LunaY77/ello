# pyright: strict
"""Span exporter：本地 JSONL 文件，以及 Langfuse 的 OTLP/HTTP 端点。导入 opentelemetry.sdk。"""

from __future__ import annotations

import base64
import threading
from collections.abc import Sequence
from datetime import UTC, datetime
from pathlib import Path

from loguru import logger
from opentelemetry.exporter.otlp.proto.http.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export import SpanExporter, SpanExportResult

from ello.core.settings import LangfuseExporter

OTLP_PATH = "/api/public/otel/v1/traces"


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
            logger.warning("Failed to export {} spans to {}: {}", len(spans), path, exc)
            return SpanExportResult.FAILURE
        return SpanExportResult.SUCCESS

    def shutdown(self) -> None:
        """无常驻句柄需要关闭。"""


def langfuse_exporter(settings: LangfuseExporter, secret: str) -> OTLPSpanExporter:
    """Langfuse 的 OTLP/HTTP（protobuf）exporter：Basic 认证为 `public_key:secret`。"""
    token = base64.b64encode(f"{settings.public_key}:{secret}".encode()).decode()
    return OTLPSpanExporter(
        endpoint=f"{str(settings.base_url).rstrip('/')}{OTLP_PATH}",
        headers={"Authorization": f"Basic {token}"},
        timeout=5,
    )


__all__ = ["OTLP_PATH", "JsonlSpanExporter", "langfuse_exporter"]
