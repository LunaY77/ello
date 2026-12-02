# pyright: strict
"""数据库时间与事务阈值共享原语（供 `V2Database` 与全仓服务复用）。"""

from __future__ import annotations

from datetime import UTC, datetime

DEFAULT_BUSY_TIMEOUT_MS = 5000
DEFAULT_SLOW_TX_THRESHOLD_MS = 100.0


class SlowTransactionError(RuntimeError):
    """写事务持有 SQLite 写锁时间超过阈值时在严格断言模式下抛出的异常。"""

    def __init__(self, duration_ms: float, threshold_ms: float) -> None:
        super().__init__(f"Write transaction held lock for {duration_ms:.1f}ms (threshold {threshold_ms:.1f}ms)")
        self.duration_ms = duration_ms
        self.threshold_ms = threshold_ms


def utc(value: datetime) -> str:
    """将时间格式化为控制面统一的 UTC 毫秒 ISO 8601 字符串。"""
    return value.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


__all__ = [
    "DEFAULT_BUSY_TIMEOUT_MS",
    "DEFAULT_SLOW_TX_THRESHOLD_MS",
    "SlowTransactionError",
    "utc",
]
