# pyright: strict
"""数据库时间与事务阈值共享原语：从 ``ello.core.database`` 重导出。"""

from __future__ import annotations

from ello.core.database import (
    DEFAULT_BUSY_TIMEOUT_MS,
    DEFAULT_SLOW_TX_THRESHOLD_MS,
    SlowTransactionError,
    utc,
)

__all__ = [
    "DEFAULT_BUSY_TIMEOUT_MS",
    "DEFAULT_SLOW_TX_THRESHOLD_MS",
    "SlowTransactionError",
    "utc",
]
