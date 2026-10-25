"""Trace：run、工具、compaction 与模型请求的 OpenTelemetry span，导出到本地 JSONL 或 Langfuse。

本模块不导入 opentelemetry.sdk；`build_tracing` 只在 exporter 不为 none 时导入管线。
"""

from .build import build_tracing

__all__ = ["build_tracing"]
