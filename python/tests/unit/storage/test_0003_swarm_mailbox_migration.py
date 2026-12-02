# pyright: strict
"""0003_swarm_mailbox 迁移升降级幂等性、29 表 Schema 校验、部分唯一索引与 Swarm/Mailbox 仓储回归测试。"""

from __future__ import annotations

from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
from alembic import command
from alembic.config import Config as AlembicConfig
from sqlalchemy import text
from sqlalchemy.exc import IntegrityError

from ello.db import V2_TABLE_NAMES, V2Base, V2Database
from ello.repositories.v2 import (
    BotMessageRepository,
    BotRepository,
    InboxRepository,
    RunV2Repository,
    SessionV2Repository,
    SwarmDispatchRepository,
    SwarmTaskRepository,
)

_V2_ALEMBIC_INI = Path(__file__).resolve().parents[3] / "packages" / "ello" / "src" / "ello" / "db" / "v2_alembic.ini"


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 2, 4, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        return self.now


async def test_0003_swarm_mailbox_migration_roundtrip_and_29_table_columns(tmp_path: Path) -> None:
    """验证 0003 升降级幂等（含已有 runs/inbox_items 行）、29 表及 traceparent/tracestate 列完整。"""
    db = V2Database(tmp_path, _Clock())
    bot_repo = BotRepository(db)
    sess_repo = SessionV2Repository(db)
    run_repo = RunV2Repository(db)
    inbox_repo = InboxRepository(db)

    def _run_alembic(conn: Any, action: str, target: str) -> None:
        cfg = AlembicConfig(str(_V2_ALEMBIC_INI))
        cfg.attributes["connection"] = conn
        if action == "downgrade":
            command.downgrade(cfg, target)
        else:
            command.upgrade(cfg, target)

    try:
        await db.init()

        # 写入已有 bot/session/run/inbox_item 验证 runs 重建不破坏外键与现有数据
        bot = await bot_repo.create(handle="mig-bot", display_name="Mig Bot")
        sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")
        run = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="mailbox_wake",
            status="waiting_for_peer",
        )
        await inbox_repo.create(
            kind="choice",
            bot_id=bot.id,
            session_id=sess.id,
            run_id=run.id,
            title="Proceed?",
            payload={"question": "Proceed?"},
        )

        # 验证 29 表及新增列（含 traceparent/tracestate）
        assert len(V2_TABLE_NAMES) == 29
        async with db.read_session() as session:
            tables = {
                row[0]
                for row in (await session.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert tables - {"alembic_version"} == set(V2_TABLE_NAMES)

            msg_cols = {row[1] for row in (await session.execute(text("PRAGMA table_info(bot_messages)"))).all()}
            assert {"traceparent", "tracestate", "dispatch_id", "reply_to_msg_id"} <= msg_cols

            dsp_cols = {row[1] for row in (await session.execute(text("PRAGMA table_info(swarm_dispatches)"))).all()}
            assert {"traceparent", "tracestate", "attempt", "task_id"} <= dsp_cols

            for tbl_name, sa_table in V2Base.metadata.tables.items():
                db_cols = {row[1] for row in (await session.execute(text(f"PRAGMA table_info({tbl_name})"))).all()}
                assert db_cols == {col.name for col in sa_table.columns}

        # downgrade -1 到 0002_session_harness_threads（存在 waiting_for_peer/mailbox_wake 行也能平滑回滚）
        async with db.write_engine.begin() as conn:
            await conn.run_sync(_run_alembic, "downgrade", "-1")
            rev = (await conn.execute(text("SELECT version_num FROM alembic_version"))).scalar_one()
            assert rev == "0002_session_harness_threads"
            tables_down = {
                row[0]
                for row in (await conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert not ({"swarm_tasks", "swarm_dispatches", "bot_messages"} & tables_down)

            # 再次 upgrade head 幂等
            await conn.run_sync(_run_alembic, "upgrade", "head")
            await conn.run_sync(_run_alembic, "upgrade", "head")
            rev_up = (await conn.execute(text("SELECT version_num FROM alembic_version"))).scalar_one()
            assert rev_up == "0003_swarm_mailbox"
    finally:
        await db.close()


async def test_runs_unique_active_index_enforces_waiting_for_peer_mutex(tmp_path: Path) -> None:
    """验证 `uq_runs_one_active_per_session` 覆盖 `waiting_for_peer`，杜绝同会话双活跃 Run。"""
    db = V2Database(tmp_path, _Clock())
    bot_repo = BotRepository(db)
    sess_repo = SessionV2Repository(db)
    run_repo = RunV2Repository(db)

    try:
        await db.init()
        bot = await bot_repo.create(handle="mutex-bot", display_name="Mutex Bot")
        sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")

        r1 = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="mailbox_wake",
            status="waiting_for_peer",
        )
        assert r1.status == "waiting_for_peer"

        with pytest.raises(IntegrityError):
            await run_repo.create(
                session_id=sess.id,
                bot_id=bot.id,
                harness_id="native",
                trigger_kind="user",
                status="running",
            )

        # interrupt_incomplete_runs 纳管 waiting_for_peer
        interrupted = await run_repo.interrupt_incomplete_runs()
        assert len(interrupted) == 1
        assert interrupted[0].run_id == r1.id
        assert interrupted[0].previous_status == "waiting_for_peer"

        # 中断后可正常新建 running Run
        r2 = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="mailbox_wake",
            status="running",
        )
        assert r2.status == "running"
    finally:
        await db.close()


async def test_swarm_and_mailbox_repositories_crud_and_trace_fields(tmp_path: Path) -> None:
    """验证 SwarmTaskRepository / SwarmDispatchRepository / BotMessageRepository 原子写与 traceparent 持久化。"""
    db = V2Database(tmp_path, _Clock())
    bot_repo = BotRepository(db)
    sess_repo = SessionV2Repository(db)
    task_repo = SwarmTaskRepository(db)
    dispatch_repo = SwarmDispatchRepository(db)
    msg_repo = BotMessageRepository(db)

    try:
        await db.init()
        coord_bot = await bot_repo.create(handle="coord", display_name="Coordinator")
        worker_bot = await bot_repo.create(handle="worker-a", display_name="Worker A")
        coord_sess = await sess_repo.create(session_kind="project", bot_id=coord_bot.id, harness_id="native")
        worker_sess = await sess_repo.create(session_kind="delegation", bot_id=worker_bot.id, harness_id="native")

        tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
        task, d1 = await task_repo.create_task_with_dispatch(
            swarm_id="swarm_repo_1",
            coordinator_session_id=coord_sess.id,
            title="Audit module",
            assigned_bot_id=worker_bot.id,
            assigned_session_id=worker_sess.id,
            spec={"path": "src/auth.py"},
            traceparent=tp,
            tracestate="ello=1",
        )
        assert task.active_dispatch_id == d1.id
        assert d1.attempt == 1
        assert d1.traceparent == tp
        assert d1.tracestate == "ello=1"

        msg = await msg_repo.create(
            swarm_id="swarm_repo_1",
            from_session_id=coord_sess.id,
            from_bot_id=coord_bot.id,
            to_session_id=worker_sess.id,
            to_bot_id=worker_bot.id,
            kind="question",
            payload={"question": "Any findings?"},
            dispatch_id=d1.id,
            traceparent=tp,
            tracestate="ello=1",
        )
        assert msg.traceparent == tp
        inbox = await msg_repo.list_inbox(to_session_id=worker_sess.id, swarm_id="swarm_repo_1")
        assert [m.id for m in inbox] == [msg.id]

        reply, original = await msg_repo.create_reply_and_consume_original(
            original_message_id=msg.id,
            from_bot_id=worker_bot.id,
            from_session_id=worker_sess.id,
            payload={"body": "All clean"},
            dispatch_id=d1.id,
            traceparent=tp,
        )
        assert original.status == "consumed"
        assert reply.reply_to_msg_id == msg.id
        assert reply.to_session_id == coord_sess.id

        dispatches = await dispatch_repo.list_by_task(task.id)
        assert len(dispatches) == 1
    finally:
        await db.close()
