# pyright: strict
"""一次性 SSE/WebSocket 鉴权短票据存储（有界容量、单调时钟 TTL、通道隔离与设备吊销清理）。"""

from __future__ import annotations

import secrets
import threading
import time
from collections import OrderedDict
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

from .database import utc

DEFAULT_STREAM_TICKET_TTL_SEC = 30.0
DEFAULT_MAX_STREAM_TICKETS = 1024


@dataclass(frozen=True, slots=True)
class StreamTicketRecord:
    """一次性流短票据元数据：记录过期时间、允许通道集合与签发主体设备/角色。"""

    expires_mono: float
    allowed_channels: frozenset[str] | None = None
    device_id: str | None = None
    role: str | None = None

    def allows_channel(self, channel: str | None) -> bool:
        """判断当前票据是否允许访问指定通道；`allowed_channels` 为 None 时放行全部通道。"""
        if channel is None or self.allowed_channels is None:
            return True
        return channel in self.allowed_channels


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
        self._tickets: OrderedDict[str, StreamTicketRecord] = OrderedDict()

    @property
    def ttl_sec(self) -> float:
        """票据有效期（秒）。"""
        return self._ttl_sec

    def _evict_expired_locked(self, now_mono: float) -> None:
        expired = [tok for tok, rec in self._tickets.items() if rec.expires_mono <= now_mono]
        for tok in expired:
            self._tickets.pop(tok, None)

    def issue(
        self,
        *,
        allowed_channels: frozenset[str] | None = None,
        device_id: str | None = None,
        role: str | None = None,
    ) -> tuple[str, str]:
        """签发一条一次性短票据并返回 ``(ticket, expires_at_utc_iso)``。"""
        now_mono = self._monotonic()
        expires_at = utc(self._clock() + timedelta(seconds=self._ttl_sec))
        ticket = f"stk_{secrets.token_urlsafe(32)}"
        record = StreamTicketRecord(
            expires_mono=now_mono + self._ttl_sec,
            allowed_channels=allowed_channels,
            device_id=device_id,
            role=role,
        )
        with self._lock:
            # 先按单调时钟驱逐过期票据再按 FIFO 裁切容量，避免系统时间回拨导致票据永不过期或内存泄漏
            self._evict_expired_locked(now_mono)
            while len(self._tickets) >= self._max_tickets:
                self._tickets.popitem(last=False)
            self._tickets[ticket] = record
        return ticket, expires_at

    def consume_record(
        self,
        ticket: str,
        *,
        channel: str | None = None,
    ) -> tuple[StreamTicketRecord | None, bool]:
        """原子消费一次性票据并校验通道权限，返回 ``(record_or_none, channel_allowed)``。"""
        if not ticket:
            return None, False
        now_mono = self._monotonic()
        with self._lock:
            self._evict_expired_locked(now_mono)
            record = self._tickets.get(ticket)
            if record is None or record.expires_mono <= now_mono:
                self._tickets.pop(ticket, None)
                return None, False
            if not record.allows_channel(channel):
                # 通道不匹配时不签发访问权，但返回原记录供调用方区分 403 Forbidden 与 401 Unauthorized
                return record, False
            self._tickets.pop(ticket, None)
            return record, True

    def consume(self, ticket: str, *, channel: str | None = None) -> bool:
        """原子校验并销毁一次性票据；有效且通道允许返回 True，否则返回 False。"""
        record, allowed = self.consume_record(ticket, channel=channel)
        return record is not None and allowed

    def revoke_device(self, device_id: str) -> int:
        """吊销指定设备尚未消费的全部短票据，返回清理数量。"""
        if not device_id:
            return 0
        with self._lock:
            stale = [tok for tok, rec in self._tickets.items() if rec.device_id == device_id]
            for tok in stale:
                self._tickets.pop(tok, None)
            return len(stale)

    def clear(self) -> None:
        """清空所有未消费票据。"""
        with self._lock:
            self._tickets.clear()


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "StreamTicketRecord",
    "StreamTicketStore",
]
