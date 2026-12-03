# pyright: strict
"""线程安全、有界容量的本地 Run 评分审计事件缓冲区。"""

from __future__ import annotations

import threading
from collections import deque
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from ello.schemas.observability import RunScoreAuditEvent

DEFAULT_AUDIT_CAPACITY = 1000


class RunScoreAuditStore:
    """线程安全、有界容量的本地评分审计事件缓冲区。"""

    def __init__(self, *, max_entries: int = DEFAULT_AUDIT_CAPACITY) -> None:
        if max_entries < 1:
            raise ValueError("max_entries must be >= 1")
        self._lock = threading.Lock()
        self._entries: deque[RunScoreAuditEvent] = deque(maxlen=max_entries)

    def append(self, event: RunScoreAuditEvent) -> None:
        """追加一条已脱敏的评分审计事件。"""
        with self._lock:
            self._entries.append(event)

    def list_recent(self, *, run_id: str | None = None) -> tuple[RunScoreAuditEvent, ...]:
        """返回最近记录的审计事件快照，可按 `run_id` 过滤。"""
        with self._lock:
            if run_id is None:
                return tuple(self._entries)
            return tuple(item for item in self._entries if item.run_id == run_id)

    def clear(self) -> None:
        """清空缓冲区（供测试隔离）。"""
        with self._lock:
            self._entries.clear()


__all__ = ["DEFAULT_AUDIT_CAPACITY", "RunScoreAuditStore"]
