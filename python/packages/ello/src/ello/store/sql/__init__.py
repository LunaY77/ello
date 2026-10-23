"""SQL 存储：会话记录、会话摘要与输入队列在同一个 SQLite 库中。需要 `ello[sql]` extra。"""

from pathlib import Path

from ello.store import Stores

from .database import Database, migrate
from .queue import SqlInputQueue
from .session_store import SqlSessionStore, SqlWriter


def sql_stores(path: Path) -> Stores:
    """迁移 `path` 处的库并以它构造会话存储与输入队列；同步执行，在事件循环外调用。

    Raises:
        ValueError: 数据库由更新的 Ello 迁移过；消息以数据库路径开头。
    """
    migrate(path)
    database = Database.open(path)
    return Stores(SqlSessionStore(database), SqlInputQueue(database), database.dispose)


__all__ = ["Database", "SqlInputQueue", "SqlSessionStore", "SqlWriter", "migrate", "sql_stores"]
