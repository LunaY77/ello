# pyright: strict
"""进程级 Trace 导出健康统计：线程安全计数与脱敏错误记录。

本模块不导入 opentelemetry.sdk，供 tracing exporter 与 `/v1/observability/status` 共享。
"""

from __future__ import annotations

import threading
from dataclasses import dataclass
from datetime import UTC, datetime

from ello.services.realtime.redaction import SecretRedactor

_MAX_ERROR_CHARS = 512


def _utc_now_iso() -> str:
    return datetime.now(UTC).isoformat().replace("+00:00", "Z")


@dataclass(frozen=True, slots=True)
class TracingExportHealthSnapshot:
    """不可变的 Trace 导出健康指标快照。"""

    exported_spans: int = 0
    failed_exports: int = 0
    dropped_spans: int = 0
    last_error: str | None = None
    last_export_at: str | None = None
    last_error_at: str | None = None


class TracingExportHealth:
    """线程安全的本进程 Trace 导出健康计数器。"""

    def __init__(self, redactor: SecretRedactor | None = None) -> None:
        self._lock = threading.Lock()
        self._redactor = redactor if redactor is not None else SecretRedactor()
        self._exported_spans = 0
        self._failed_exports = 0
        self._dropped_spans = 0
        self._last_error: str | None = None
        self._last_export_at: str | None = None
        self._last_error_at: str | None = None

    def set_redactor(self, redactor: SecretRedactor) -> None:
        """更新用于清洗 `last_error` 的脱敏器（例如注册动态凭据后）。"""
        with self._lock:
            self._redactor = redactor
            if self._last_error is not None:
                self._last_error = self._sanitize_error(self._last_error)

    def record_success(self, span_count: int) -> None:
        """记录一次成功的 Span 批次导出。"""
        safe_count = max(0, span_count)
        now = _utc_now_iso()
        with self._lock:
            self._exported_spans += safe_count
            self._last_export_at = now

    def record_failure(self, span_count: int, error: str | None = None) -> None:
        """记录一次失败的 Span 批次导出，同时计入丢弃 Span 数量并脱敏错误消息。"""
        safe_count = max(0, span_count)
        now = _utc_now_iso()
        with self._lock:
            self._failed_exports += 1
            self._dropped_spans += safe_count
            self._last_error_at = now
            if error:
                self._last_error = self._sanitize_error(error)

    def record_dropped(self, span_count: int, error: str | None = None) -> None:
        """记录被主动丢弃的 Span 数量（如队列满或降级丢弃）。"""
        safe_count = max(0, span_count)
        now = _utc_now_iso()
        with self._lock:
            self._dropped_spans += safe_count
            if error:
                self._last_error_at = now
                self._last_error = self._sanitize_error(error)

    def snapshot(self) -> TracingExportHealthSnapshot:
        """返回当前计数与最近时间点的只读快照。"""
        with self._lock:
            return TracingExportHealthSnapshot(
                exported_spans=self._exported_spans,
                failed_exports=self._failed_exports,
                dropped_spans=self._dropped_spans,
                last_error=self._last_error,
                last_export_at=self._last_export_at,
                last_error_at=self._last_error_at,
            )

    def reset(self) -> None:
        """清零计数器与错误状态（主要供测试隔离使用）。"""
        with self._lock:
            self._exported_spans = 0
            self._failed_exports = 0
            self._dropped_spans = 0
            self._last_error = None
            self._last_export_at = None
            self._last_error_at = None

    def _sanitize_error(self, message: str) -> str:
        cleaned = self._redactor.redact_text(message).strip()
        if len(cleaned) > _MAX_ERROR_CHARS:
            return cleaned[: _MAX_ERROR_CHARS - 3] + "..."
        return cleaned


_PROCESS_EXPORT_HEALTH = TracingExportHealth()


def get_process_export_health() -> TracingExportHealth:
    """获取当前进程共享的 Trace 导出健康计数器实例。"""
    return _PROCESS_EXPORT_HEALTH


def reset_process_export_health() -> None:
    """重置进程共享的 Trace 导出健康计数器（供测试隔离）。"""
    _PROCESS_EXPORT_HEALTH.reset()


__all__ = [
    "TracingExportHealth",
    "TracingExportHealthSnapshot",
    "get_process_export_health",
    "reset_process_export_health",
]
