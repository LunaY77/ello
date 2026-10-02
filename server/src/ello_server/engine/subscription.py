"""会话订阅：每个观察者一个有界事件缓冲，发布只追加、从不等待。"""

import asyncio
from collections import deque
from collections.abc import AsyncIterator
from dataclasses import replace
from typing import Literal

from pydantic_ai.messages import PartDeltaEvent, TextPartDelta, ThinkingPartDelta, ToolCallPartDelta

from .events import ModelStreamed, SessionEvent

SUBSCRIPTION_BUFFER = 1024
"""每个订阅最多缓冲的（合并后的）事件数；超过时以 overflow 关闭。"""

type CloseReason = Literal["unsubscribed", "overflow", "session_closed"]


class Subscription:
    """一个观察者的有界事件缓冲；以 `async for` 消费，关闭后取完已有事件即结束。"""

    def __init__(self) -> None:
        self.closed: CloseReason | None = None
        self._buffer: deque[SessionEvent] = deque()
        self._ready = asyncio.Event()

    def __aiter__(self) -> AsyncIterator[SessionEvent]:
        return self._events()

    def close(self) -> None:
        """取消订阅；幂等。"""
        self._end("unsubscribed")

    def push(self, event: SessionEvent) -> None:
        """追加一个事件：可以与缓冲尾部的增量合并时合并；超出上限时丢弃缓冲并以 overflow 关闭。"""
        if self.closed is not None:
            return
        if self._buffer and (merged := _merge(self._buffer[-1], event)) is not None:
            self._buffer[-1] = merged
        elif len(self._buffer) >= SUBSCRIPTION_BUFFER:
            self._buffer.clear()
            self._end("overflow")
            return
        else:
            self._buffer.append(event)
        self._ready.set()

    def end(self, reason: CloseReason) -> None:
        """由会话关闭订阅；缓冲中已有的事件仍可取完（overflow 除外）。"""
        self._end(reason)

    def _end(self, reason: CloseReason) -> None:
        if self.closed is None:
            self.closed = reason
            self._ready.set()

    async def _events(self) -> AsyncIterator[SessionEvent]:
        while True:
            while self._buffer:
                yield self._buffer.popleft()
            if self.closed is not None:
                return
            self._ready.clear()
            await self._ready.wait()


def _merge(tail: SessionEvent, event: SessionEvent) -> SessionEvent | None:
    """尾部尚未取走的增量与新增量属于同一运行、同一 part 且可以拼接时返回合并后的事件。"""
    if not (isinstance(tail.body, ModelStreamed) and isinstance(event.body, ModelStreamed)):
        return None
    if tail.body.run_id != event.body.run_id:
        return None
    old, new = tail.body.event, event.body.event
    if not (isinstance(old, PartDeltaEvent) and isinstance(new, PartDeltaEvent)) or old.index != new.index:
        return None
    delta = _concat(old.delta, new.delta)
    if delta is None:
        return None
    body = tail.body.model_copy(update={"event": replace(new, delta=delta)})
    return event.model_copy(update={"body": body})


def _concat(
    old: TextPartDelta | ThinkingPartDelta | ToolCallPartDelta,
    new: TextPartDelta | ThinkingPartDelta | ToolCallPartDelta,
) -> TextPartDelta | ThinkingPartDelta | ToolCallPartDelta | None:
    match old, new:
        case TextPartDelta(), TextPartDelta():
            return replace(new, content_delta=old.content_delta + new.content_delta)
        case ThinkingPartDelta(), ThinkingPartDelta() if old.signature_delta is None and new.signature_delta is None:
            if old.content_delta is None or new.content_delta is None:
                return None
            return replace(new, content_delta=old.content_delta + new.content_delta)
        case ToolCallPartDelta(), ToolCallPartDelta() if (
            isinstance(old.args_delta, str)
            and isinstance(new.args_delta, str)
            and old.tool_call_id == new.tool_call_id
            and old.tool_name_delta is None
            and new.tool_name_delta is None
        ):
            return replace(new, args_delta=old.args_delta + new.args_delta)
        case _:
            return None
