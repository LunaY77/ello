# pyright: strict
"""通道二单会话事件流的内部通道缓冲与订阅句柄。"""

from __future__ import annotations

from collections import deque
from collections.abc import AsyncIterator, Callable
from types import TracebackType
from typing import Protocol, Self

from ._sse import BoundedSubscriber, DisconnectSignal, stream_sse_items
from .redaction import SecretRedactor
from .session_models import SessionStreamEvent, SessionStreamItem


class _ClosableSessionBus(Protocol):
    """会话总线只读状态视图协议。"""

    @property
    def is_closed(self) -> bool:
        """总线是否已关闭。"""
        ...


class SessionChannel:
    """单个会话的环形重放缓冲与活跃订阅表。"""

    __slots__ = ("latest_seq", "ring", "subscribers")

    def __init__(self, *, max_replay: int) -> None:
        self.latest_seq: int = 0
        self.ring: deque[SessionStreamEvent] = deque(maxlen=max_replay)
        self.subscribers: dict[str, BoundedSubscriber[SessionStreamEvent]] = {}


class SessionSubscription:
    """单会话事件流订阅句柄：支持背压隔离、有序重放衔接与上下文自动注销。"""

    def __init__(
        self,
        bus: _ClosableSessionBus,
        session_id: str,
        subscriber: BoundedSubscriber[SessionStreamEvent],
        backlog: deque[SessionStreamItem],
        *,
        last_replayed_seq: int,
        on_close: Callable[[str, str], None],
    ) -> None:
        self._bus = bus
        self._session_id = session_id
        self._subscriber = subscriber
        self._backlog = backlog
        self._last_emitted_seq = last_replayed_seq
        self._on_close = on_close
        self._exhausted = False
        self._unsubscribed = False

    @property
    def session_id(self) -> str:
        """订阅绑定的会话 ID。"""
        return self._session_id

    @property
    def subscriber_id(self) -> str:
        """订阅唯一标识。"""
        return self._subscriber.subscriber_id

    @property
    def evicted(self) -> bool:
        """是否因慢消费者队列满被驱逐。"""
        return self._subscriber.evicted

    @property
    def closed(self) -> bool:
        """订阅是否已关闭。"""
        return self._subscriber.closed or self._exhausted

    @property
    def disconnect_reason(self) -> str | None:
        """断开原因（`slow_consumer` / `hub_closed` / `session_cleared` / `client_closed`）。"""
        return self._subscriber.disconnect_reason

    def close(self, reason: str = "client_closed") -> None:
        """幂等关闭并从会话订阅表中注销。"""
        self._exhausted = True
        self._subscriber.close(reason)
        if not self._unsubscribed:
            self._unsubscribed = True
            self._on_close(self._session_id, self._subscriber.subscriber_id)

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self,
        _exc_type: type[BaseException] | None,
        _exc_val: BaseException | None,
        _exc_tb: TracebackType | None,
    ) -> None:
        self.close()

    def __aiter__(self) -> Self:
        return self

    async def next_item(self) -> SessionStreamItem | None:
        """读取下一条会话事件；断开或结束时返回 None。"""
        if self._exhausted:
            return None
        if self._backlog:
            item = self._backlog.popleft()
            if isinstance(item, SessionStreamEvent):
                self._last_emitted_seq = max(self._last_emitted_seq, item.seq)
            return item

        while True:
            queued = await self._subscriber.queue.get()
            if isinstance(queued, DisconnectSignal):
                self._exhausted = True
                return None
            if queued.seq <= self._last_emitted_seq:
                continue
            self._last_emitted_seq = queued.seq
            return queued

    async def __anext__(self) -> SessionStreamItem:
        item = await self.next_item()
        if item is None:
            self.close(self._subscriber.disconnect_reason or "completed")
            raise StopAsyncIteration
        return item

    async def stream_sse(
        self,
        *,
        heartbeat_interval: float | None = None,
        redactor: SecretRedactor | None = None,
    ) -> AsyncIterator[str]:
        """以标准 SSE 线格式输出会话事件流并定期发送 `: ping` 心跳。"""
        async for frame in stream_sse_items(
            self.next_item,
            lambda: self._exhausted or self._bus.is_closed,
            self.close,
            heartbeat_interval=heartbeat_interval,
            redactor=redactor,
        ):
            yield frame
