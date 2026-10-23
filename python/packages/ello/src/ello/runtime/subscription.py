"""会话订阅：每个观察者一个有界事件缓冲，发布只追加、从不等待。"""

import asyncio
from collections import deque
from collections.abc import AsyncIterator
from typing import Literal

from ello_agent.messages import JsonObject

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
    """尾部尚未取走的增量与新增量属于同一运行且可以拼接时返回合并后的事件。"""
    if not (isinstance(tail.body, ModelStreamed) and isinstance(event.body, ModelStreamed)):
        return None
    if tail.body.run_id != event.body.run_id:
        return None
    delta = _concat(tail.body.delta, event.body.delta)
    if delta is None:
        return None
    return event.model_copy(update={"body": event.body.model_copy(update={"delta": delta})})


def _concat(old: JsonObject, new: JsonObject) -> JsonObject | None:
    """两个只含同一个文本字段（content 或 reasoning_content），或只含同一工具调用参数片段的增量拼接为一个。"""
    if old.keys() != new.keys() or len(old) != 1:
        return None
    key = next(iter(old))
    if key in ("content", "reasoning_content"):
        return {key: old[key] + new[key]}
    if key != "tool_calls" or len(old[key]) != 1 or len(new[key]) != 1:
        return None
    first, second = old[key][0], new[key][0]
    # 只拼接后续的参数片段：带 id 或函数名的片段开始一个新调用，不与前一个合并。
    if first.get("index") != second.get("index") or "id" in second or set(second.get("function", {})) != {"arguments"}:
        return None
    function = {
        **first["function"],
        "arguments": first["function"].get("arguments", "") + second["function"]["arguments"],
    }
    return {"tool_calls": [{**first, "function": function}]}
