"""Wave 3B 异步 SQLAlchemy 2.0、Alembic、UoW SAVEPOINT、EventBus、RawWriter 节流与 health 聚合回归测试。"""

import ast
import json
from datetime import UTC, datetime
from pathlib import Path

import pytest
from sqlalchemy import event, select, text

from ello.assembly import Paths, build
from ello.db import Change, Database, Run
from ello.harness.raw import FORMAT, TOUCH_INTERVAL, RawWriter
from ello.repositories import RunRepository, SessionRepository
from ello.services.shell import Shell
from ello_agent.models import ScriptedCompletion, StaticResolver


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 11, 26, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        return self.now


async def test_alembic_upgrade_head_idempotent_and_pragmas(tmp_path: Path) -> None:
    db = Database(tmp_path, _Clock())
    try:
        await db.init()
        await db.init()
        async with db.read_session() as session:
            tables = {
                row[0]
                for row in (await session.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
            }
            assert {
                "sessions",
                "routes",
                "events",
                "runs",
                "timers",
                "outbox",
                "outbox_parts",
                "approvals",
                "changes",
                "alembic_version",
            } <= tables
            triggers = (await session.execute(text("SELECT name FROM sqlite_master WHERE type='trigger'"))).all()
            assert triggers == []
            journal_mode = (await session.execute(text("PRAGMA journal_mode"))).scalar_one()
            foreign_keys = (await session.execute(text("PRAGMA foreign_keys"))).scalar_one()
            busy_timeout = (await session.execute(text("PRAGMA busy_timeout"))).scalar_one()
            assert str(journal_mode).lower() == "wal"
            assert foreign_keys == 1
            assert busy_timeout == 5000
    finally:
        await db.close()


async def test_nested_savepoint_rollback_and_event_bus(tmp_path: Path) -> None:
    db = Database(tmp_path, _Clock())
    sessions = SessionRepository(db)
    runs = RunRepository(db)
    try:
        await db.init()
        with db.event_bus.subscribe() as queue:
            async with db.uow():
                await sessions.create(sid="s1", agent="ello", harness="native", cwd=str(tmp_path))
                with pytest.raises(RuntimeError, match="boom"):
                    async with db.uow():
                        await runs.create("s1")
                        raise RuntimeError("boom")
                # 提交前不广播 EventBus。
                assert queue.empty()

            # 外层提交后，Session 保留且只发布 session 变更，被回滚的 Run 与 run 变更均不存在。
            assert await sessions.get("s1") is not None
            async with db.read_session() as session:
                run_rows = (await session.execute(select(Run))).scalars().all()
                change_rows = (await session.execute(select(Change).order_by(Change.seq))).scalars().all()
            assert run_rows == []
            assert [(c.entity, c.entity_id) for c in change_rows] == [("session", "s1")]
            event_item = queue.get_nowait()
            assert (event_item.entity, event_item.entity_id) == ("session", "s1")
            assert queue.empty()
    finally:
        await db.close()


async def test_raw_writer_throttles_db_updates(tmp_path: Path) -> None:
    clock = _Clock()
    db = Database(tmp_path, clock)
    sessions = SessionRepository(db)
    try:
        await db.init()
        await sessions.create(sid="s-raw", agent="claude-coder", harness="claude-code", cwd=str(tmp_path))
        statements: list[str] = []

        def before_exec(_conn, _cursor, statement, _parameters, _context, _executemany) -> None:
            if statement.lstrip().upper().startswith("UPDATE SESSIONS"):
                statements.append(statement)

        event.listen(db.engine.sync_engine, "before_cursor_execute", before_exec)
        raw_path = tmp_path / "s-raw.raw.jsonl"
        writer = RawWriter(raw_path, db, "s-raw", "r1")
        try:
            await writer.append({"type": "system", "subtype": "init"})
            await writer.append("line-1")
            await writer.append("line-2")
            assert len(statements) == 1
            assert "raw_format" in statements[0]

            clock.now += TOUCH_INTERVAL
            await writer.append("line-3")
            assert len(statements) == 2
            assert "raw_format" not in statements[1]
        finally:
            event.remove(db.engine.sync_engine, "before_cursor_execute", before_exec)
            await writer.close()

        stored = await sessions.get("s-raw")
        assert stored is not None and stored.raw_format == FORMAT
        lines = [json.loads(line) for line in raw_path.read_text().splitlines()]
        assert [item["seq"] for item in lines] == [0, 1, 2, 3]
    finally:
        await db.close()


async def test_health_uses_single_aggregate_query(tmp_path: Path) -> None:
    (tmp_path / "config.toml").write_text('[models]\nsource="file"\n')

    async def reply(_items, _info):
        yield "ok"

    shell = Shell(build(Paths(tmp_path), resolver=StaticResolver(ScriptedCompletion(reply).resolved())), _Clock())
    await shell.db.init()
    shell.refresh_models()
    selects: list[str] = []

    def before_exec(_conn, _cursor, statement, _parameters, _context, _executemany) -> None:
        if statement.lstrip().upper().startswith("SELECT"):
            selects.append(statement)

    event.listen(shell.db.engine.sync_engine, "before_cursor_execute", before_exec)
    try:
        health = await shell.health()
        assert health["counts"] == {
            "running_runs": 0,
            "pending_events": 0,
            "outbox_pending": 0,
            "outbox_dead": 0,
            "outbox_uncertain": 0,
            "approvals_pending": 0,
        }
        assert len(selects) == 1
    finally:
        event.remove(shell.db.engine.sync_engine, "before_cursor_execute", before_exec)
        await shell.assembly.close()
        await shell.db.close()


def test_zero_sync_sqlite3_in_ello_package() -> None:
    ello_root = Path(__file__).resolve().parents[3] / "packages" / "ello" / "src" / "ello"
    offenders: list[str] = []
    for path in ello_root.rglob("*.py"):
        tree = ast.parse(path.read_text(encoding="utf-8"), filename=str(path))
        has_sqlite3 = any(
            (isinstance(node, ast.Import) and any(alias.name == "sqlite3" for alias in node.names))
            or (isinstance(node, ast.ImportFrom) and node.module == "sqlite3")
            for node in ast.walk(tree)
        )
        if has_sqlite3:
            offenders.append(str(path))
    assert offenders == []
