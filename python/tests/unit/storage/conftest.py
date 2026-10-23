"""存储测试共用 fixture：三种 SessionStore 与三种 InputQueue 的实现，按参数化逐一运行同一组契约测试。"""

from collections.abc import AsyncIterator, Iterator
from pathlib import Path

import pytest
from loguru import logger

from ello.runtime import InputQueue
from ello.store import FileInputQueue, MemoryInputQueue
from ello.store.sql import Database, SqlInputQueue, SqlSessionStore, migrate
from ello_agent.session import JsonlSessionStore, MemorySessionStore, SessionStore

KINDS = ["memory", "file", "sql"]


@pytest.fixture
def db_path(tmp_path: Path) -> Path:
    """已迁移到 head 的数据库文件。"""
    path = tmp_path / "state" / "sessions.sqlite"
    migrate(path)
    return path


@pytest.fixture
async def database(db_path: Path) -> AsyncIterator[Database]:
    """打开的数据库；测试结束时释放连接。"""
    database = Database.open(db_path)
    yield database
    await database.dispose()


@pytest.fixture(params=KINDS)
def store(request: pytest.FixtureRequest, tmp_path: Path) -> SessionStore:
    """一种 SessionStore 实现。"""
    match request.param:
        case "memory":
            return MemorySessionStore()
        case "file":
            return JsonlSessionStore(tmp_path / "sessions")
        case _:
            return SqlSessionStore(request.getfixturevalue("database"))


@pytest.fixture(params=KINDS)
def queue(request: pytest.FixtureRequest, tmp_path: Path) -> InputQueue:
    """一种 InputQueue 实现。"""
    match request.param:
        case "memory":
            return MemoryInputQueue()
        case "file":
            return FileInputQueue(tmp_path / "queue")
        case _:
            return SqlInputQueue(request.getfixturevalue("database"))


@pytest.fixture
def logs() -> Iterator[list[str]]:
    """WARNING 及以上的日志，格式为 `LEVEL message`。"""
    records: list[str] = []
    handler = logger.add(records.append, level="WARNING", format="{level} {message}")
    yield records
    logger.remove(handler)
