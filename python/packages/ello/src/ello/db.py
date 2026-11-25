"""外壳控制库及同事务变化通知。"""

import asyncio
import sqlite3
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from datetime import UTC, datetime
from pathlib import Path

SCHEMA_VERSION = 4


def utc(value: datetime) -> str:
    return value.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def _migrate_to_v4(sql: sqlite3.Connection, version: int) -> None:
    """将 v1/v2/v3 数据库原地升级至 v4，保留审批与变更记录及序列号。"""
    read_version = "NULL" if version == 1 else "read_version"
    answer_mid = "answer_mid" if version == 3 else "NULL"
    sql.execute("BEGIN IMMEDIATE")
    try:
        has_seq = sql.execute("SELECT 1 FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'").fetchone()
        seq_row = sql.execute("SELECT seq FROM sqlite_sequence WHERE name='changes'").fetchone() if has_seq else None
        max_row = sql.execute("SELECT max(seq) FROM changes").fetchone()
        old_seq = max(seq_row[0] if seq_row else 0, max_row[0] if max_row and max_row[0] is not None else 0)

        sql.execute(
            """CREATE TABLE approvals_new (
              id           INTEGER PRIMARY KEY,
              session_id   TEXT NOT NULL REFERENCES sessions(id),
              run_id       TEXT NOT NULL REFERENCES runs(id),
              call_id      TEXT NOT NULL,
              tool         TEXT NOT NULL,
              arguments    TEXT NOT NULL,
              answer_mid   TEXT,
              read_version TEXT,
              args_hash    TEXT NOT NULL,
              summary      TEXT NOT NULL,
              status       TEXT NOT NULL DEFAULT 'pending'
                           CHECK (status IN (
                             'pending', 'allowed', 'denied', 'executing', 'executed', 'failed', 'uncertain'
                           )),
              decided_via  TEXT,
              result       TEXT,
              created_at   TEXT NOT NULL,
              updated_at   TEXT NOT NULL,
              UNIQUE (session_id, call_id)
            )"""
        )
        sql.execute(
            f"""INSERT INTO approvals_new(
              id,session_id,run_id,call_id,tool,arguments,answer_mid,read_version,
              args_hash,summary,status,decided_via,result,created_at,updated_at
            )
            SELECT id,session_id,run_id,call_id,tool,arguments,{answer_mid},{read_version},
              args_hash,summary,status,decided_via,result,created_at,updated_at
            FROM approvals"""
        )
        sql.execute("DROP TABLE approvals")
        sql.execute("ALTER TABLE approvals_new RENAME TO approvals")
        sql.execute("CREATE UNIQUE INDEX approvals_answer_mid ON approvals(answer_mid) WHERE answer_mid IS NOT NULL")
        sql.execute("CREATE INDEX approvals_status ON approvals(status)")

        sql.execute(
            """CREATE TABLE changes_new (
              seq       INTEGER PRIMARY KEY AUTOINCREMENT,
              entity    TEXT NOT NULL CHECK (
                          entity IN ('session', 'run', 'timer', 'outbox', 'approval', 'memory', 'models')
                        ),
              entity_id TEXT NOT NULL,
              at        TEXT NOT NULL
            )"""
        )
        sql.execute("INSERT INTO changes_new(seq,entity,entity_id,at) SELECT seq,entity,entity_id,at FROM changes")
        sql.execute("DROP TABLE changes")
        sql.execute("ALTER TABLE changes_new RENAME TO changes")
        if old_seq > 0:
            sql.execute("DELETE FROM sqlite_sequence WHERE name='changes'")
            sql.execute("INSERT INTO sqlite_sequence(name, seq) VALUES('changes', ?)", (old_seq,))

        if sql.execute("PRAGMA foreign_key_check").fetchall():
            raise ValueError("数据库迁移后外键检查未通过")
        sql.execute(f"PRAGMA user_version={SCHEMA_VERSION}")
        sql.commit()
    except BaseException:
        sql.rollback()
        raise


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
                sql.executescript(f"BEGIN IMMEDIATE;\n{schema}\nPRAGMA user_version={SCHEMA_VERSION}; COMMIT;")
            elif version in (1, 2, 3):
                _migrate_to_v4(sql, version)
            elif version != SCHEMA_VERSION:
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
