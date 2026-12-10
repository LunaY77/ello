# pyright: strict
"""一次性 SSE/WebSocket 鉴权短票据存储（有界容量 + 单调时钟 TTL）。"""

from __future__ import annotations

import secrets
import threading
import time
from collections import OrderedDict
from collections.abc import Callable
from datetime import UTC, datetime, timedelta

from .database import utc

DEFAULT_STREAM_TICKET_TTL_SEC = 30.0
DEFAULT_MAX_STREAM_TICKETS = 1024


class StreamTicketStore:
    """线程安全、有界容量的 30 秒一次性 SSE/WebSocket 鉴权票据存储。"""

    def __init__(
        self,
        *,
        ttl_sec: float = DEFAULT_STREAM_TICKET_TTL_SEC,
        max_tickets: int = DEFAULT_MAX_STREAM_TICKETS,
        monotonic: Callable[[], float] = time.monotonic,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
    ) -> None:
        if ttl_sec <= 0:
            raise ValueError("ttl_sec must be > 0")
        if max_tickets < 1:
            raise ValueError("max_tickets must be >= 1")
        self._ttl_sec = float(ttl_sec)
        self._max_tickets = max_tickets
        self._monotonic = monotonic
        self._clock = clock
        self._lock = threading.Lock()
        self._tickets: OrderedDict[str, float] = OrderedDict()

    @property
    def ttl_sec(self) -> float:
        """票据有效期（秒）。"""
        return self._ttl_sec

    def _evict_expired_locked(self, now_mono: float) -> None:
        expired = [tok for tok, exp in self._tickets.items() if exp <= now_mono]
        for tok in expired:
            self._tickets.pop(tok, None)

    def issue(self) -> tuple[str, str]:
        """签发一条一次性短票据并返回 ``(ticket, expires_at_utc_iso)``。"""
        now_mono = self._monotonic()
        expires_at = utc(self._clock() + timedelta(seconds=self._ttl_sec))
        ticket = f"stk_{secrets.token_urlsafe(32)}"
        with self._lock:
            # 先按单调时钟驱逐过期票据再按 FIFO 裁切容量，避免系统时间回拨导致票据永不过期或内存泄漏
            self._evict_expired_locked(now_mono)
            while len(self._tickets) >= self._max_tickets:
                self._tickets.popitem(last=False)
            self._tickets[ticket] = now_mono + self._ttl_sec
        return ticket, expires_at

    def consume(self, ticket: str) -> bool:
        """原子校验并销毁一次性票据；有效返回 True，过期或不存在返回 False。"""
        if not ticket:
            return False
        now_mono = self._monotonic()
        with self._lock:
            self._evict_expired_locked(now_mono)
            exp = self._tickets.pop(ticket, None)
            return exp is not None and exp > now_mono

    def clear(self) -> None:
        """清空所有未消费票据。"""
        with self._lock:
            self._tickets.clear()


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "StreamTicketStore",
]
