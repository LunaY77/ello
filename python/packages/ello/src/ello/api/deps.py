# pyright: strict
"""FastAPI v2 依赖注入：Bearer 鉴权、一次性 SSE/WS 票据存储、停机写排水门禁与控制面状态读取。"""

from __future__ import annotations

import hmac
import secrets
import threading
import time
from collections import OrderedDict
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from typing import Annotated

from fastapi import Depends, Query, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from ello.core.errors import ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.db.uow import utc
from ello.db.v2_database import V2Database

from .errors import Fault

DEFAULT_STREAM_TICKET_TTL_SEC = 30.0
DEFAULT_MAX_STREAM_TICKETS = 1024

bearer_scheme = HTTPBearer(auto_error=False)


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
        """签发一条一次性短票据并返回 `(ticket, expires_at_utc_iso)`。"""
        now_mono = self._monotonic()
        expires_at = utc(self._clock() + timedelta(seconds=self._ttl_sec))
        ticket = f"stk_{secrets.token_urlsafe(32)}"
        with self._lock:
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


def _expected_token_bytes(request: Request) -> bytes:
    raw = getattr(request.app.state, "token", None)
    if isinstance(raw, (bytes, bytearray)):
        return bytes(raw)
    if isinstance(raw, str):
        return raw.encode("utf-8")
    return b""


def _assert_not_draining_for_write(request: Request) -> None:
    if request.method in ("GET", "HEAD", "OPTIONS"):
        return
    lifespan = getattr(request.app.state, "lifespan", None)
    if isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining:
        raise ServerDrainingError()
    if bool(getattr(request.app.state, "draining", False)):
        raise ServerDrainingError()


def _verify_bearer(request: Request, credentials: HTTPAuthorizationCredentials | None) -> bool:
    expected = _expected_token_bytes(request)
    if not expected or credentials is None or credentials.scheme.lower() != "bearer":
        return False
    return hmac.compare_digest(credentials.credentials.encode("utf-8"), expected)


def get_v2_db(request: Request) -> V2Database:
    """从应用状态获取 v2 异步数据库引擎实例。"""
    db = getattr(request.app.state, "v2_db", None)
    if isinstance(db, V2Database):
        return db
    raise Fault(503, "SERVICE_UNAVAILABLE", "V2Database is not configured on app.state.")


def get_lifespan(request: Request) -> LifespanCoordinator | None:
    """从应用状态获取可选的 `LifespanCoordinator`。"""
    lifespan = getattr(request.app.state, "lifespan", None)
    return lifespan if isinstance(lifespan, LifespanCoordinator) else None


def require_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> None:
    """校验 fail-closed Bearer Token 与停机写排水门禁。"""
    if request.method == "OPTIONS":
        return
    if not _verify_bearer(request, credentials):
        raw_auth = request.headers.get("authorization", "")
        raise Fault(401, "UNAUTHORIZED" if raw_auth else "MISSING_AUTH", "Unauthorized")
    _assert_not_draining_for_write(request)


def require_stream_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
    ticket: Annotated[str | None, Query()] = None,
) -> None:
    """校验流式 SSE 入口：支持 Bearer Header 或经 `/v1/auth/stream-ticket` 签发的一次性短票据。"""
    if request.method == "OPTIONS":
        return
    if _verify_bearer(request, credentials):
        return
    store = getattr(request.app.state, "stream_tickets", None)
    if ticket and isinstance(store, StreamTicketStore) and store.consume(ticket):
        return
    raise Fault(401, "UNAUTHORIZED", "Unauthorized")


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "StreamTicketStore",
    "bearer_scheme",
    "get_lifespan",
    "get_v2_db",
    "require_auth",
    "require_stream_auth",
]
