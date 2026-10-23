"""会话存储与输入队列的装配单元，以及输入队列的内存与文件实现。

SQL 实现在 `ello.store.sql`（需要 `ello[sql]` extra），只在选用它的 profile 中导入。
"""

from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from pathlib import Path

from ello.runtime import InputQueue
from ello_agent.session import JsonlSessionStore, MemorySessionStore, SessionStore

from .queue import FileInputQueue, MemoryInputQueue


async def _nothing() -> None:
    pass


@dataclass(frozen=True)
class Stores:
    """一个 profile 选用的会话存储与输入队列；`close` 在进程退出前释放它们持有的资源。"""

    sessions: SessionStore
    queue: InputQueue
    close: Callable[[], Awaitable[None]] = field(default=_nothing)


def file_stores(sessions: Path, queue: Path) -> Stores:
    """本机文件：会话为 JSONL，输入队列为每会话一个 JSON 文件。"""
    return Stores(JsonlSessionStore(sessions), FileInputQueue(queue))


def memory_stores() -> Stores:
    """进程内：测试、一次性运行与嵌入。"""
    return Stores(MemorySessionStore(), MemoryInputQueue())


__all__ = ["FileInputQueue", "MemoryInputQueue", "Stores", "file_stores", "memory_stores"]
