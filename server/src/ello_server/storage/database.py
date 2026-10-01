"""SQLite 连接（一个写连接、一组读连接）与同步迁移入口。"""

import fcntl
import re
from collections.abc import AsyncIterator
from contextlib import AbstractAsyncContextManager, asynccontextmanager
from pathlib import Path
from typing import Any, Self

from alembic import command
from alembic.config import Config
from alembic.util import CommandError
from sqlalchemy import create_engine, event
from sqlalchemy.ext.asyncio import AsyncConnection, AsyncEngine, create_async_engine

_PRAGMAS = (
    "PRAGMA journal_mode=WAL",
    "PRAGMA synchronous=FULL",
    "PRAGMA foreign_keys=ON",
    "PRAGMA busy_timeout=5000",
)
_UNKNOWN_REVISION = re.compile(r"Can't locate revision identified by '([^']+)'")


class Database:
    """一个 SQLite 文件的连接：一个写连接、一组读连接。只由 open 构造。"""

    def __init__(self, writer: AsyncEngine, reader: AsyncEngine) -> None:
        self._writer = writer
        self._reader = reader

    @classmethod
    def open(cls, path: Path) -> Self:
        """构造 async engine，不建立连接、不建表；先调用 migrate。"""
        url = f"sqlite+aiosqlite:///{path}"
        writer = create_async_engine(url, pool_size=1, max_overflow=0)
        reader = create_async_engine(url)
        _configure(writer, "BEGIN IMMEDIATE")
        _configure(reader, "BEGIN")
        return cls(writer, reader)

    def write(self) -> AbstractAsyncContextManager[AsyncConnection]:
        """写事务（BEGIN IMMEDIATE）；正常退出时提交，异常时回滚。进程内的写事务串行。"""
        return _transaction(self._writer)

    def read(self) -> AbstractAsyncContextManager[AsyncConnection]:
        """读事务（BEGIN）；在 WAL 快照上读，不等待写事务。"""
        return _transaction(self._reader)

    async def dispose(self) -> None:
        """关闭全部连接；最后一个连接关闭时 SQLite 把 WAL 合并回主文件。"""
        await self._reader.dispose()
        await self._writer.dispose()


@asynccontextmanager
async def _transaction(engine: AsyncEngine) -> AsyncIterator[AsyncConnection]:
    async with engine.begin() as connection:
        yield connection


def _configure(engine: AsyncEngine, begin: str) -> None:
    # pysqlite 的隐式事务会推迟 BEGIN；交给 begin 事件显式开始，写连接因此一开始就取得写锁。
    def on_connect(dbapi_connection: Any, record: Any) -> None:
        dbapi_connection.isolation_level = None
        cursor = dbapi_connection.cursor()
        for pragma in _PRAGMAS:
            cursor.execute(pragma)
        cursor.close()

    def on_begin(connection: Any) -> None:
        connection.exec_driver_sql(begin)

    event.listen(engine.sync_engine, "connect", on_connect)
    event.listen(engine.sync_engine, "begin", on_begin)


def migrate(path: Path) -> None:
    """同步地把数据库升级到最新迁移；文件和父目录不存在时创建。

    同一目录下的 `migrate.lock` 使同时启动的进程只有一个执行迁移。

    Raises:
        ValueError: 数据库的迁移版本不在本程序已知范围内（由更新的 Ello 写入）；消息以数据库路径开头。
    """
    path.parent.mkdir(parents=True, exist_ok=True)
    with (path.parent / "migrate.lock").open("a") as lock:
        fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
        _upgrade(path)


def _upgrade(path: Path) -> None:
    engine = create_engine(f"sqlite:///{path}")
    try:
        with engine.connect() as connection:
            connection.exec_driver_sql("PRAGMA journal_mode=WAL")
        with engine.begin() as connection:
            config = Config()
            config.set_main_option("script_location", "ello_server.storage:migrations")
            config.attributes["connection"] = connection
            command.upgrade(config, "head")
    except CommandError as exc:
        match = _UNKNOWN_REVISION.search(str(exc))
        if match is None:
            raise
        raise ValueError(f"{path}: database revision {match[1]} is newer than this Ello; upgrade Ello") from exc
    finally:
        engine.dispose()
