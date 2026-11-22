"""存储测试共用 fixture：两种 SessionStore 与两种 InputQueue 的实现，按参数化逐一运行同一组契约测试。"""

from collections.abc import Iterator
from pathlib import Path

import pytest
from loguru import logger

from ello.runtime import InputQueue
from ello.store import FileInputQueue, MemoryInputQueue
from ello_agent.session import JsonlSessionStore, MemorySessionStore, SessionStore

KINDS = ["memory", "file"]


@pytest.fixture(params=KINDS)
def store(request: pytest.FixtureRequest, tmp_path: Path) -> SessionStore:
    """一种 SessionStore 实现。"""
    match request.param:
        case "memory":
            return MemorySessionStore()
        case _:
            return JsonlSessionStore(tmp_path / "sessions")


@pytest.fixture(params=KINDS)
def queue(request: pytest.FixtureRequest, tmp_path: Path) -> InputQueue:
    """一种 InputQueue 实现。"""
    match request.param:
        case "memory":
            return MemoryInputQueue()
        case _:
            return FileInputQueue(tmp_path / "queue")


@pytest.fixture
def logs() -> Iterator[list[str]]:
    """WARNING 及以上的日志，格式为 `LEVEL message`。"""
    records: list[str] = []
    handler = logger.add(records.append, level="WARNING", format="{level} {message}")
    yield records
    logger.remove(handler)
