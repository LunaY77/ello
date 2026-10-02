"""存储测试共用 fixture：临时目录中的真实 SQLite 文件与真实 JsonlSessionStore。"""

from collections.abc import AsyncIterator, Iterator
from pathlib import Path

import pytest
from loguru import logger

from ello_server.session import JsonlSessionStore
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository, migrate


@pytest.fixture
def db_path(tmp_path: Path) -> Path:
    """已迁移到 head 的数据库文件。"""
    path = tmp_path / "state" / "ello.sqlite"
    migrate(path)
    return path


@pytest.fixture
async def database(db_path: Path) -> AsyncIterator[Database]:
    """打开的数据库；测试结束时释放连接。"""
    database = Database.open(db_path)
    yield database
    await database.dispose()


@pytest.fixture
def repository(database: Database) -> SqliteStateRepository:
    """真实 SQLite 仓储。"""
    return SqliteStateRepository(database)


@pytest.fixture
def inner(tmp_path: Path) -> JsonlSessionStore:
    """真实 JSONL 会话存储。"""
    return JsonlSessionStore(tmp_path / "sessions")


@pytest.fixture
def store(inner: JsonlSessionStore, repository: SqliteStateRepository) -> ProjectedSessionStore:
    """投影存储。"""
    return ProjectedSessionStore(inner, repository)


@pytest.fixture
def logs() -> Iterator[list[str]]:
    """WARNING 及以上的日志，格式为 `LEVEL message`。"""
    records: list[str] = []
    handler = logger.add(records.append, level="WARNING", format="{level} {message}")
    yield records
    logger.remove(handler)
