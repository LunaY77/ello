# pyright: strict
"""通道一全局事件流的订阅句柄定义。"""

from __future__ import annotations

from collections import deque
from collections.abc import AsyncIterator, Callable
from types import TracebackType
from typing import Protocol, Self

from ._sse import BoundedSubscriber, DisconnectSignal, stream_sse_items
from .global_models import GlobalDeltaEvent, GlobalStreamItem, ResyncReason, ResyncRequiredEvent
from .redaction import SecretRedactor


class _ClosableBus(Protocol):
    """全局总线只读状态视图协议，避免订阅句柄与总线循环依赖。"""

    @property
    def is_closed(self) -> bool:
        """总线是否已关闭。"""
        ...


class GlobalSubscription:
    """全局事件流订阅句柄：支持异步上下文管理、有序重放+实时衔接与自动注销。"""

    def __init__(
        self,
        bus: _ClosableBus,
        subscriber: BoundedSubscriber[GlobalDeltaEvent],
        backlog: deque[GlobalStreamItem],
        *,
        last_replayed_seq: int,
        emit_resync_on_evict: bool,
        on_close: Callable[[str], None],
        make_resync: Callable[[ResyncReason, int | None], ResyncRequiredEvent],
    ) -> None:
        self._bus = bus
        self._subscriber = subscriber
        self._backlog = backlog
        self._last_emitted_seq = last_replayed_seq
        self._emit_resync_on_evict = emit_resync_on_evict
        self._on_close = on_close
        self._make_resync = make_resync
        self._exhausted = False
        self._unsubscribed = False

    @property
    def subscriber_id(self) -> str:
        """订阅唯一标识。"""
        return self._subscriber.subscriber_id

    @property
    def evicted(self) -> bool:
        """是否因慢消费者背压被驱逐。"""
        return self._subscriber.evicted

    @property
    def closed(self) -> bool:
        """订阅是否已关闭。"""
        return self._subscriber.closed or self._exhausted

    @property
    def disconnect_reason(self) -> str | None:
        """订阅断开原因（如 `slow_consumer`、`hub_closed`、`client_closed`）。"""
        return self._subscriber.disconnect_reason

    def close(self, reason: str = "client_closed") -> None:
        """幂等关闭并从总线注销该订阅。"""
        self._exhausted = True
        self._subscriber.close(reason)
        if not self._unsubscribed:
            self._unsubscribed = True
            self._on_close(self._subscriber.subscriber_id)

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

    async def next_item(self) -> GlobalStreamItem | None:
        """读取下一条事件；流已结束或断开时返回 None。"""
        if self._exhausted:
            return None
        if self._backlog:
            item = self._backlog.popleft()
            if isinstance(item, GlobalDeltaEvent):
                self._last_emitted_seq = max(self._last_emitted_seq, item.seq)
            return item

        while True:
            queued = await self._subscriber.queue.get()
            if isinstance(queued, DisconnectSignal):
                self._exhausted = True
                if queued.reason == "slow_consumer" and self._emit_resync_on_evict:
                    return self._make_resync("slow_consumer", self._last_emitted_seq or None)
                return None
            if queued.seq <= self._last_emitted_seq:
                continue
            self._last_emitted_seq = queued.seq
            return queued

    async def __anext__(self) -> GlobalStreamItem:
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
        """以标准 SSE 文本帧输出该订阅的全部事件及周期心跳，退出时自动清理。"""
        async for frame in stream_sse_items(
            self.next_item,
            lambda: self._exhausted or self._bus.is_closed,
            self.close,
            heartbeat_interval=heartbeat_interval,
            redactor=redactor,
        ):
            yield frame
