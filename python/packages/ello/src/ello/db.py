"""外壳控制库及同事务变化通知。"""

import asyncio
import sqlite3
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from datetime import UTC, datetime
from pathlib import Path


def utc(value: datetime) -> str:
    return value.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class Database:
    """单写者连接；事务体只执行同步操作，不跨 await。"""

    def __init__(self, home: Path, clock: Callable[[], datetime] = lambda: datetime.now(UTC)):
        self.home, self.clock = home, clock
        self.changed = asyncio.Event()
        self.sql = sql = sqlite3.connect(home / "ello.db", isolation_level=None)
        sql.row_factory = sqlite3.Row
        try:
            sql.executescript("PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;")
            version = sql.execute("PRAGMA user_version").fetchone()[0]
            if version == 0:
                schema = Path(__file__).with_name("schema.sql").read_text()
                sql.executescript(f"BEGIN IMMEDIATE;\n{schema}\nPRAGMA user_version=3; COMMIT;")
            elif version in (1, 2):
                add_version = "ALTER TABLE approvals ADD COLUMN read_version TEXT;" if version == 1 else ""
                sql.executescript(
                    f"BEGIN IMMEDIATE; {add_version} ALTER TABLE approvals ADD COLUMN answer_mid TEXT; "
                    "CREATE UNIQUE INDEX approvals_answer_mid ON approvals(answer_mid) WHERE answer_mid IS NOT NULL; "
                    "PRAGMA user_version=3; COMMIT;"
                )
            elif version != 3:
                raise ValueError(f"不认识的数据库版本：{version}")
            sql.create_function("utc_now", 0, self.now)
            for table, entity in (
                ("sessions", "session"),
                ("runs", "run"),
                ("outbox", "outbox"),
                ("outbox_parts", "outbox"),
                ("timers", "timer"),
                ("approvals", "approval"),
            ):
                key = "outbox_id" if table == "outbox_parts" else "id"
                for op in ("insert", "update"):
                    sql.execute(
                        f"CREATE TEMP TRIGGER {table}_{op} AFTER {op} ON {table} BEGIN "
                        f"INSERT INTO changes(entity,entity_id,at) VALUES('{entity}',NEW.{key},utc_now()); END"
                    )
        except BaseException:
            sql.close()
            raise

    def now(self) -> str:
        return utc(self.clock())

    @contextmanager
    def transaction(self) -> Iterator[sqlite3.Connection]:
        if self.sql.in_transaction:
            yield self.sql
            return
        before = self.sql.total_changes
        self.sql.execute("BEGIN IMMEDIATE")
        try:
            yield self.sql
            self.sql.commit()
        except BaseException:
            self.sql.rollback()
            raise
        if self.sql.total_changes != before:
            self.changed.set()
            self.changed = asyncio.Event()

    def notify(self, entity: str, entity_id: str) -> None:
        with self.transaction() as sql:
            sql.execute("INSERT INTO changes(entity,entity_id,at) VALUES(?,?,?)", (entity, entity_id, self.now()))
