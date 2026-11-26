"""事务提交后的内存变更事件总线，用于唤醒长轮询与订阅者。"""

import asyncio
import contextlib
from collections.abc import Generator, Sequence
from contextlib import contextmanager
from dataclasses import dataclass

_MAX_SUBSCRIBER_QUEUE = 256


@dataclass(frozen=True, slots=True)
class ChangeEvent:
    """单条实体变更通知。"""

    entity: str
    entity_id: str
    at: str


class EventBus:
    """进程内变更广播总线：支持长轮询等待与有界队列订阅。"""

    def __init__(self) -> None:
        self._changed = asyncio.Event()
        self._subscribers: set[asyncio.Queue[ChangeEvent]] = set()

    @property
    def changed(self) -> asyncio.Event:
        """当前轮次的变更唤醒事件，在每次发布后轮换。"""
        return self._changed

    async def wait(self) -> None:
        """挂起等待下一次任意变更提交。"""
        await self._changed.wait()

    @contextmanager
    def subscribe(self) -> Generator[asyncio.Queue[ChangeEvent]]:
        """订阅事务提交后的变更事件流，退出上下文时自动注销。"""
        queue: asyncio.Queue[ChangeEvent] = asyncio.Queue(maxsize=_MAX_SUBSCRIBER_QUEUE)
        self._subscribers.add(queue)
        try:
            yield queue
        finally:
            self._subscribers.discard(queue)

    def publish(self, events: Sequence[ChangeEvent]) -> None:
        """在事务提交成功后广播变更并唤醒全部等待方。"""
        if not events:
            return
        for queue in self._subscribers:
            for event in events:
                if queue.full():
                    with contextlib.suppress(asyncio.QueueEmpty):
                        queue.get_nowait()
                with contextlib.suppress(asyncio.QueueFull):
                    queue.put_nowait(event)
        self._changed.set()
        self._changed = asyncio.Event()
