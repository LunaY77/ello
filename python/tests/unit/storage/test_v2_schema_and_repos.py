"""Ello v2 29 张 SQLite 表结构、约束、Alembic 迁移与全量仓储契约测试。"""

from __future__ import annotations

import json
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
from alembic import command
from alembic.config import Config as AlembicConfig
from sqlalchemy import text
from sqlalchemy.exc import IntegrityError

from ello.core.errors import (
    DomainErrorCode,
    IdempotencyConflictError,
    ResourceNotFoundError,
    RevisionConflictError,
)
from ello.db import (
    BOT_PERMISSION_MODES,
    BROWSER_RESERVED_TABLES,
    CORE_BUSINESS_TABLES,
    RESERVED_V3_TABLE_PREFIXES,
    SESSION_PERMISSION_MODES,
    SYSTEM_TABLES,
    V2_TABLE_NAMES,
    ContextBreakdown,
    V2Base,
    V2Database,
)
from ello.repositories.v2 import (
    AppSettingRepository,
    BotProjectRepository,
    BotRepository,
    BrowserProfileRepository,
    BrowserTabRepository,
    ChangeEventRepository,
    CodeCommentRepository,
    ConnectorBotAclRepository,
    ConnectorRepository,
    ConnectorRouteRepository,
    ConnectorWhitelistRepository,
    IdempotencyKeyRepository,
    InboxRepository,
    MemoryTidyRunRepository,
    OutboxV2Repository,
    PageAnnotationRepository,
    ProjectRepository,
    RunQueueRepository,
    RunV2Repository,
    SessionHarnessThreadRepository,
    SessionNodeRepository,
    SessionRewindRepository,
    SessionV2Repository,
    WorkflowRepository,
    WorkflowRunRepository,
    WorktreeRepository,
)

_V2_ALEMBIC_INI = Path(__file__).resolve().parents[3] / "packages" / "ello" / "src" / "ello" / "db" / "v2_alembic.ini"


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 1, 10, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        return self.now


async def test_v2_schema_has_exact_29_tables_and_reserved_prefixes(tmp_path: Path) -> None:
    assert len(CORE_BUSINESS_TABLES) == 23
    assert len(BROWSER_RESERVED_TABLES) == 3
    assert len(SYSTEM_TABLES) == 3
    assert len(V2_TABLE_NAMES) == 29
    assert {"session_harness_threads", "swarm_tasks", "swarm_dispatches", "bot_messages"} <= set(CORE_BUSINESS_TABLES)
    assert set(V2Base.metadata.tables.keys()) == set(V2_TABLE_NAMES)

    # 绝不占用 v3 预留的 kb_* 或 canvas_* 表前缀。
    for table_name in V2_TABLE_NAMES:
        assert not table_name.startswith(RESERVED_V3_TABLE_PREFIXES)

    db = V2Database(tmp_path, _Clock())
    try:
        await db.init()
        await db.init()  # 幂等

        async with db.read_session() as session:
            tables = {
                row[0]
                for row in (await session.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert tables - {"alembic_version"} == set(V2_TABLE_NAMES)

            # 校验读引擎 PRAGMA 配置与只读保护。
            journal_mode = (await session.execute(text("PRAGMA journal_mode"))).scalar_one()
            foreign_keys = (await session.execute(text("PRAGMA foreign_keys"))).scalar_one()
            busy_timeout = (await session.execute(text("PRAGMA busy_timeout"))).scalar_one()
            query_only = (await session.execute(text("PRAGMA query_only"))).scalar_one()
            assert str(journal_mode).lower() == "wal"
            assert foreign_keys == 1
            assert busy_timeout == 5000
            assert query_only == 1

            # 校验关键冻结列存在。
            sessions_cols = {
                row[1]: row[2] for row in (await session.execute(text("PRAGMA table_info(sessions)"))).all()
            }
            assert "fork_anchor_json" in sessions_cols
            assert sessions_cols["context_tokens"] == "INTEGER"
            assert sessions_cols["context_prev_tokens"] == "INTEGER"
            assert sessions_cols["context_window"] == "INTEGER"

            projects_cols = {row[1] for row in (await session.execute(text("PRAGMA table_info(projects)"))).all()}
            assert "nested_repos_json" in projects_cols

            worktrees_cols = {row[1] for row in (await session.execute(text("PRAGMA table_info(worktrees)"))).all()}
            assert {"repo_rel_path", "owner_bot_id"} <= worktrees_cols

            pa_cols = {row[1] for row in (await session.execute(text("PRAGMA table_info(page_annotations)"))).all()}
            assert "browser_tab_id" in pa_cols
            assert "browser_page_id" not in pa_cols

            # Alembic 表结构与 ORM metadata 列集合 100% 对齐。
            for tbl_name, sa_table in V2Base.metadata.tables.items():
                db_cols = {row[1] for row in (await session.execute(text(f"PRAGMA table_info({tbl_name})"))).all()}
                orm_cols = {col.name for col in sa_table.columns}
                assert db_cols == orm_cols, f"Table {tbl_name} column mismatch: {db_cols ^ orm_cols}"
    finally:
        await db.close()


async def test_v2_alembic_downgrade_and_reupgrade_roundtrip(tmp_path: Path) -> None:
    db = V2Database(tmp_path, _Clock())
    try:
        await db.init()

        def _downgrade(conn) -> None:
            cfg = AlembicConfig(str(_V2_ALEMBIC_INI))
            cfg.attributes["connection"] = conn
            command.downgrade(cfg, "base")

        def _upgrade(conn) -> None:
            cfg = AlembicConfig(str(_V2_ALEMBIC_INI))
            cfg.attributes["connection"] = conn
            command.upgrade(cfg, "head")

        async with db.write_engine.begin() as conn:
            await conn.run_sync(_downgrade)
            remaining = {
                row[0]
                for row in (await conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert remaining == {"alembic_version"}

            await conn.run_sync(_upgrade)
            recreated = {
                row[0]
                for row in (await conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert recreated - {"alembic_version"} == set(V2_TABLE_NAMES)
    finally:
        await db.close()


async def test_0002_session_harness_threads_migration_step_and_repository_crud(tmp_path: Path) -> None:
    """验证 0002 迁移可幂等 downgrade -1 / upgrade head，并完整覆盖 SessionHarnessThreadRepository 与级联删除。"""
    clock = _Clock()
    db = V2Database(tmp_path, clock)
    bot_repo = BotRepository(db)
    sess_repo = SessionV2Repository(db)
    thread_repo = SessionHarnessThreadRepository(db)

    def _downgrade_to_0001(conn) -> None:
        cfg = AlembicConfig(str(_V2_ALEMBIC_INI))
        cfg.attributes["connection"] = conn
        command.downgrade(cfg, "0001_v2_initial")

    def _upgrade_to_0002(conn) -> None:
        cfg = AlembicConfig(str(_V2_ALEMBIC_INI))
        cfg.attributes["connection"] = conn
        command.upgrade(cfg, "0002_session_harness_threads")

    def _upgrade_head(conn) -> None:
        cfg = AlembicConfig(str(_V2_ALEMBIC_INI))
        cfg.attributes["connection"] = conn
        command.upgrade(cfg, "head")

    try:
        await db.init()

        # 1) 验证回退到 0001_v2_initial 并升级到 0002_session_harness_threads 与 head 的幂等性
        swarm_tables = {"swarm_tasks", "swarm_dispatches", "bot_messages"}
        async with db.write_engine.begin() as conn:
            await conn.run_sync(_downgrade_to_0001)
            rev_after_down = (await conn.execute(text("SELECT version_num FROM alembic_version"))).scalar_one()
            assert rev_after_down == "0001_v2_initial"
            tables_after_down = {
                row[0]
                for row in (await conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert "session_harness_threads" not in tables_after_down
            assert tables_after_down - {"alembic_version"} == set(V2_TABLE_NAMES) - {
                "session_harness_threads",
                *swarm_tables,
            }

            await conn.run_sync(_upgrade_to_0002)
            rev_after_0002 = (await conn.execute(text("SELECT version_num FROM alembic_version"))).scalar_one()
            assert rev_after_0002 == "0002_session_harness_threads"
            tables_after_0002 = {
                row[0]
                for row in (await conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert tables_after_0002 - {"alembic_version"} == set(V2_TABLE_NAMES) - swarm_tables

            await conn.run_sync(_upgrade_head)
            await conn.run_sync(_upgrade_head)  # 幂等
            rev_after_up = (await conn.execute(text("SELECT version_num FROM alembic_version"))).scalar_one()
            assert rev_after_up == "0003_swarm_mailbox"
            tables_after_up = {
                row[0]
                for row in (await conn.execute(text("SELECT name FROM sqlite_master WHERE type='table'"))).all()
                if not str(row[0]).startswith("sqlite_")
            }
            assert tables_after_up - {"alembic_version"} == set(V2_TABLE_NAMES)

        # 2) 验证 SessionHarnessThreadRepository CRUD、非法空入参校验与会话删除 ON DELETE CASCADE
        bot = await bot_repo.create(handle="thread-bot", display_name="Thread Bot", default_harness_id="codex")
        sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")

        assert await thread_repo.get(sess.id, "codex") is None
        assert await thread_repo.list_for_session(sess.id) == []

        with pytest.raises(ValueError, match="native_ref"):
            await thread_repo.upsert(sess.id, "codex", native_ref="   ", synced_up_to_node_id=None)
        with pytest.raises(ValueError, match="harness_id"):
            await thread_repo.upsert(sess.id, " ", native_ref="thr_1", synced_up_to_node_id=None)

        codex_row = await thread_repo.upsert(sess.id, "codex", native_ref="codex_ref_1", synced_up_to_node_id="nd_01")
        assert codex_row.native_ref == "codex_ref_1"
        assert codex_row.synced_up_to_node_id == "nd_01"

        clock.now += timedelta(seconds=5)
        claude_row = await thread_repo.upsert(
            sess.id, "claude", native_ref="claude_ref_1", synced_up_to_node_id="nd_02"
        )
        assert claude_row.native_ref == "claude_ref_1"

        # 列表按 updated_at 倒序返回
        listed = await thread_repo.list_for_session(sess.id)
        assert [(row.harness_id, row.native_ref) for row in listed] == [
            ("claude", "claude_ref_1"),
            ("codex", "codex_ref_1"),
        ]

        # upsert 幂等更新已有主键
        clock.now += timedelta(seconds=5)
        codex_v2 = await thread_repo.upsert(sess.id, "codex", native_ref="codex_ref_2", synced_up_to_node_id="nd_05")
        assert codex_v2.native_ref == "codex_ref_2"
        assert codex_v2.synced_up_to_node_id == "nd_05"
        fetched = await thread_repo.get(sess.id, "codex")
        assert fetched is not None and fetched.native_ref == "codex_ref_2" and fetched.synced_up_to_node_id == "nd_05"

        # delete 单条 + delete_for_session
        assert await thread_repo.delete(sess.id, "claude") is True
        assert await thread_repo.delete(sess.id, "claude") is False
        assert await thread_repo.delete_for_session(sess.id) == 1
        assert await thread_repo.list_for_session(sess.id) == []

        # 重新写入后删除父 Session，验证 ON DELETE CASCADE
        await thread_repo.upsert(sess.id, "codex", native_ref="codex_cascade", synced_up_to_node_id="nd_09")
        await sess_repo.delete(sess.id)
        assert await thread_repo.list_for_session(sess.id) == []
    finally:
        await db.close()


async def test_v2_constraints_permissions_home_uniqueness_and_active_run_mutex(tmp_path: Path) -> None:
    db = V2Database(tmp_path, _Clock())
    bots = BotRepository(db)
    sessions = SessionV2Repository(db)
    runs = RunV2Repository(db)
    changes = ChangeEventRepository(db)

    try:
        await db.init()

        # Bot 支持 4 档权限 + inherit，拒绝旧 3 档值 (default/turbo)。
        for idx, mode in enumerate(BOT_PERMISSION_MODES):
            await bots.create(handle=f"bot-{idx}", display_name=f"Bot {idx}", default_permission_mode=mode)

        with pytest.raises(IntegrityError):
            await bots.create(
                handle="bad-bot",
                display_name="Bad",
                default_permission_mode="turbo",  # type: ignore[arg-type]
            )

        bot = await bots.get_by_handle("bot-0")
        assert bot is not None

        # Session 仅接受 4 档权限或 NULL，拒绝 inherit 与 default/turbo。
        for mode in SESSION_PERMISSION_MODES:
            s = await sessions.create(
                session_kind="project",
                bot_id=bot.id,
                harness_id="native",
                permission_mode_override=mode,
            )
            assert s.permission_mode_override == mode

        with pytest.raises(IntegrityError):
            await sessions.create(
                session_kind="project",
                bot_id=bot.id,
                harness_id="native",
                permission_mode_override="inherit",  # type: ignore[arg-type]
            )

        # 每个活跃 Bot 至多 1 个 Home Chat。
        home = await sessions.create(session_kind="home", bot_id=bot.id, harness_id="native")
        with pytest.raises(IntegrityError):
            await sessions.create(session_kind="home", bot_id=bot.id, harness_id="native")

        # 同一 Session 同一时刻至多 1 个 running/waiting_for_user Run。
        r1 = await runs.create(
            session_id=home.id, bot_id=bot.id, harness_id="native", trigger_kind="user", status="running"
        )
        with pytest.raises(IntegrityError):
            await runs.create(
                session_id=home.id,
                bot_id=bot.id,
                harness_id="native",
                trigger_kind="user",
                status="waiting_for_user",
            )
        await runs.update_status(r1.id, status="completed")
        r2 = await runs.create(
            session_id=home.id, bot_id=bot.id, harness_id="native", trigger_kind="user", status="running"
        )
        assert r2.status == "running"

        # sessions.harness_id 无 SQL CHECK，支持任意新注册 Harness；change_events.entity 开放允许 kb/canvas。
        custom = await sessions.create(session_kind="project", bot_id=bot.id, harness_id="custom_future_harness")
        assert custom.harness_id == "custom_future_harness"

        kb_ev = await changes.append(entity="kb", action="created", entity_id="kb_01")
        canvas_ev = await changes.append(entity="canvas", action="updated", entity_id="cvs_01")
        assert kb_ev.entity == "kb"
        assert canvas_ev.entity == "canvas"
    finally:
        await db.close()


async def test_all_26_repositories_crud_optimistic_lock_and_idempotency(tmp_path: Path) -> None:
    clock = _Clock()
    db = V2Database(tmp_path, clock)
    bot_repo = BotRepository(db)
    bp_repo = BotProjectRepository(db)
    proj_repo = ProjectRepository(db)
    wt_repo = WorktreeRepository(db)
    sess_repo = SessionV2Repository(db)
    node_repo = SessionNodeRepository(db)
    rewind_repo = SessionRewindRepository(db)
    thread_repo = SessionHarnessThreadRepository(db)
    run_repo = RunV2Repository(db)
    queue_repo = RunQueueRepository(db)
    inbox_repo = InboxRepository(db)
    conn_repo = ConnectorRepository(db)
    wl_repo = ConnectorWhitelistRepository(db)
    acl_repo = ConnectorBotAclRepository(db)
    route_repo = ConnectorRouteRepository(db)
    outbox_repo = OutboxV2Repository(db)
    wf_repo = WorkflowRepository(db)
    wfr_repo = WorkflowRunRepository(db)
    cmt_repo = CodeCommentRepository(db)
    tidy_repo = MemoryTidyRunRepository(db)
    bprof_repo = BrowserProfileRepository(db)
    btab_repo = BrowserTabRepository(db)
    pann_repo = PageAnnotationRepository(db)
    chg_repo = ChangeEventRepository(db)
    idem_repo = IdempotencyKeyRepository(db)
    set_repo = AppSettingRepository(db)

    try:
        await db.init()

        # 1-4: bots, projects, bot_projects, worktrees
        bot = await bot_repo.create(
            handle="dev-lead",
            display_name="Dev Lead",
            default_permission_mode="accept_edits",
            allowed_skills=["code-walkthrough"],
        )
        assert bot.id.startswith("bot_")
        bot_v2 = await bot_repo.update(bot.id, expected_revision=1, display_name="Lead Architect")
        assert bot_v2.revision == 2
        with pytest.raises(RevisionConflictError) as exc_info:
            await bot_repo.update(bot.id, expected_revision=1, display_name="Stale Write")
        assert exc_info.value.http_status == 409
        assert exc_info.value.code == DomainErrorCode.REVISION_CONFLICT
        assert exc_info.value.details["expected_revision"] == 1
        assert exc_info.value.details["current_revision"] == 2

        with pytest.raises(ResourceNotFoundError):
            await bot_repo.update("bot_missing", expected_revision=1, display_name="Nope")

        proj = await proj_repo.create(
            name="ello",
            root_path=str(tmp_path / "repo"),
            is_git_repo=True,
            nested_repos=["packages/a", "packages/b"],
            default_bot_id=bot.id,
        )
        assert json.loads(proj.nested_repos_json) == ["packages/a", "packages/b"]
        await bp_repo.grant(bot.id, proj.id, access_role="member")
        assert await bp_repo.is_authorized(bot.id, proj.id) is True

        wt = await wt_repo.create(
            project_id=proj.id,
            path=str(tmp_path / "repo"),
            repo_rel_path="packages/a",
            branch="dev",
            is_primary=True,
            owner_bot_id=bot.id,
        )
        assert len(await wt_repo.list_by_project(proj.id, hide_bot_workspaces=True)) == 0
        assert len(await wt_repo.list_by_owner_bot(bot.id)) == 1
        wt_v2 = await wt_repo.update(wt.id, expected_revision=1, sleep_state="sleeping")
        assert wt_v2.revision == 2

        # 5-7: sessions, session_nodes, session_rewinds
        sess = await sess_repo.create(
            session_kind="btw",
            bot_id=bot.id,
            project_id=proj.id,
            worktree_id=wt.id,
            harness_id="claude",
            fork_anchor={"kind": "text_quote", "quote": "BEGIN IMMEDIATE"},
            title="Check WAL lock",
        )
        assert sess.ephemeral == 1
        assert sess.fork_anchor_json is not None

        n1 = await node_repo.append(
            session_id=sess.id,
            seq=1,
            kind="item",
            role="user",
            byte_offset=0,
            byte_length=128,
            has_file_changes=False,
        )
        n2 = await node_repo.append(
            session_id=sess.id,
            parent_node_id=n1.node_id,
            seq=2,
            kind="item",
            role="assistant",
            reply_to_node_id=n1.node_id,
            git_checkpoint_ref="refs/ello/ckpt-2",
            has_file_changes=True,
            byte_offset=128,
            byte_length=256,
        )
        assert await node_repo.has_file_changes_after(sess.id, seq=n1.seq) is True
        assert await node_repo.has_file_changes_after(sess.id, seq=n2.seq) is False
        active_nodes = await node_repo.list_active_branch(sess.id)
        assert [n.seq for n in active_nodes] == [1, 2]

        rw = await rewind_repo.create(
            session_id=sess.id,
            prev_head_node_id=n2.node_id,
            new_head_node_id=n1.node_id,
            discarded_count=1,
            prefill_text="original prompt",
            git_checkpoint_ref="refs/ello/ckpt-2",
        )
        rw_restored = await rewind_repo.mark_restored(rw.rewind_id)
        assert rw_restored.restored_at is not None

        thr = await thread_repo.upsert(
            sess.id,
            "claude",
            native_ref="claude_ref_crud",
            synced_up_to_node_id=n2.node_id,
        )
        assert thr.native_ref == "claude_ref_crud"
        assert len(await thread_repo.list_for_session(sess.id)) == 1

        sess_ctx = await sess_repo.update_context_stats(
            sess.id,
            context_tokens=69240,
            context_prev_tokens=58100,
            context_window=1_000_000,
            breakdown=ContextBreakdown(system_prompt=4120, messages=47750, free_space=882760),
        )
        assert sess_ctx.context_tokens == 69240
        sess_promoted = await sess_repo.update(
            sess.id,
            expected_revision=sess_ctx.revision,
            session_kind="project",
            ephemeral=False,
        )
        assert sess_promoted.ephemeral == 0

        # 8-9: runs, run_queue_items
        run = await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="running",
            priority=100,
        )
        q1 = await queue_repo.enqueue(
            session_id=sess.id, input_id="in-1", payload=[{"type": "input_text", "text": "a"}]
        )
        q2 = await queue_repo.enqueue(
            session_id=sess.id, input_id="in-2", payload=[{"type": "input_text", "text": "b"}]
        )
        await queue_repo.promote(q2.id)
        pending_q = await queue_repo.list_pending(sess.id)
        assert [item.id for item in pending_q] == [q2.id, q1.id]

        # 10: inbox_items
        inb = await inbox_repo.create(
            kind="browser_handoff",
            bot_id=bot.id,
            session_id=sess.id,
            run_id=run.id,
            title="Complete 2FA login",
            payload={"browser_tab_id": "btab_01TEST", "origin": "https://example.com"},
            args_hash="sha256:abc",
        )
        assert await inbox_repo.count_pending(bot_id=bot.id) == 1
        inb_resolved = await inbox_repo.resolve(
            inb.id,
            expected_revision=1,
            state="resolved",
            resolution={"action": "completed"},
            decided_via="app",
        )
        assert inb_resolved.revision == 2
        with pytest.raises(RevisionConflictError):
            await inbox_repo.resolve(
                inb.id,
                expected_revision=1,
                state="rejected",
                resolution={"action": "cancel"},
                decided_via="app",
            )

        # 11-17: connectors, whitelist, bot_acl, routes, outbox, workflows, workflow_runs
        cred_ref = "env:WEBHOOK_CRED"
        conn = await conn_repo.create(kind="webhook", name="Local Hook", secret_ref=cred_ref, default_bot_id=bot.id)
        await wl_repo.upsert(conn.id, "peer_1", display_name="Alice")
        assert await wl_repo.is_allowed(conn.id, "peer_1") is True
        await acl_repo.grant(conn.id, bot.id)
        assert await acl_repo.is_allowed(conn.id, bot.id) is True
        await route_repo.upsert(conn.id, "peer_1", bot.id, sess.id)
        route = await route_repo.get(conn.id, "peer_1", bot.id)
        assert route is not None and route.active_session_id == sess.id

        obx1 = await outbox_repo.enqueue(
            connector_id=conn.id,
            peer_id="peer_1",
            kind="reply",
            idem_key="idem-obx-1",
            payload={"text": "hello"},
            session_id=sess.id,
            run_id=run.id,
        )
        obx_dup = await outbox_repo.enqueue(
            connector_id=conn.id,
            peer_id="peer_1",
            kind="reply",
            idem_key="idem-obx-1",
            payload={"text": "hello"},
        )
        assert obx_dup.id == obx1.id

        wf = await wf_repo.create(
            name="Nightly PR check",
            bot_id=bot.id,
            project_id=proj.id,
            worktree_id=wt.id,
            trigger_kind="cron",
            schedule_expr="0 9 * * *",
            precheck_cmd="git status --porcelain",
            prompt="Summarize changes",
            target_connector_id=conn.id,
            target_peer_id="peer_1",
            next_fire_at=db.now(),
        )
        assert len(await wf_repo.list_due()) == 1
        wfr = await wfr_repo.create(workflow_id=wf.id, trigger_source="manual", session_id=sess.id, run_id=run.id)
        wfr_done = await wfr_repo.update_status(wfr.id, status="skipped_precheck", precheck_exit=1, duration_ms=18)
        assert wfr_done.ended_at is not None

        # 18-19: code_comments, memory_tidy_runs
        cmt = await cmt_repo.create(
            session_id=sess.id,
            project_id=proj.id,
            worktree_id=wt.id,
            file_path="src/main.py",
            start_line=10,
            end_line=15,
            body="Extract helper",
        )
        assert await cmt_repo.mark_sent_batch([cmt.id]) == 1
        cmt_after = await cmt_repo.get(cmt.id)
        assert cmt_after is not None and cmt_after.status == "sent" and cmt_after.revision == 2

        tidy = await tidy_repo.create(bot_id=bot.id, snapshot_dir=f"bots/{bot.id}/snapshots/tidy-1", session_id=sess.id)
        await tidy_repo.finish(
            tidy.id,
            status="completed",
            sessions_scanned=3,
            changes_count=2,
            diff_summary={"adds": [], "updates": [], "deletes": [], "skipped": []},
            duration_ms=420,
        )
        tidy_undone = await tidy_repo.mark_undone(tidy.id)
        assert tidy_undone.status == "undone" and tidy_undone.undone_at is not None

        # 20-22: browser_profiles, browser_tabs (btab_ prefix), page_annotations (anchor subkey)
        bprof = await bprof_repo.create(name="Default", scope_kind="global")
        btab = await btab_repo.create(
            profile_id=bprof.id, session_id=sess.id, project_id=proj.id, url="http://localhost:5173"
        )
        assert btab.id.startswith("btab_")
        with pytest.raises(ValueError, match="btab_"):
            await btab_repo.create(profile_id=bprof.id, browser_tab_id="bad_prefix_1")

        with pytest.raises(ValueError, match="anchor"):
            await pann_repo.create(session_id=sess.id, browser_tab_id=btab.id, payload={"comment": "missing anchor"})

        pann = await pann_repo.create(
            session_id=sess.id,
            browser_tab_id=btab.id,
            intent="change",
            priority="high",
            payload={
                "anchor": {
                    "kind": "dom_selector",
                    "uri": f"ello://sessions/{sess.id}",
                    "selector": "button.primary",
                    "rect": {"x": 10, "y": 20, "width": 120, "height": 36},
                },
                "comment": "Tighten padding",
            },
        )
        assert pann.browser_tab_id == btab.id
        pann_v2 = await pann_repo.update(pann.id, expected_revision=1, status="sent")
        assert pann_v2.revision == 2
        with pytest.raises(RevisionConflictError):
            await pann_repo.update(pann.id, expected_revision=1, status="resolved")

        # 23-25: change_events, idempotency_keys, app_settings
        assert await chg_repo.latest_seq() > 0
        delta = await chg_repo.list_after(0, limit=50)
        assert len(delta) > 0

        stored_idem = await idem_repo.insert(
            idem_key="req-key-1",
            method="POST",
            route="/v1/sessions",
            request_hash="sha256:111",
            status_code=201,
            response={"id": sess.id},
            ttl_seconds=60,
        )
        found_idem = await idem_repo.lookup(
            idem_key="req-key-1",
            method="POST",
            route="/v1/sessions",
            request_hash="sha256:111",
        )
        assert found_idem is not None and found_idem.response_json == stored_idem.response_json

        with pytest.raises(IdempotencyConflictError) as idem_exc:
            await idem_repo.lookup(
                idem_key="req-key-1",
                method="POST",
                route="/v1/sessions",
                request_hash="sha256:DIFFERENT",
            )
        assert idem_exc.value.http_status == 409

        # TTL 过期后视为未命中且可清理。
        clock.now += timedelta(seconds=120)
        assert (
            await idem_repo.lookup(
                idem_key="req-key-1",
                method="POST",
                route="/v1/sessions",
                request_hash="sha256:111",
            )
            is None
        )
        assert await idem_repo.purge_expired() == 1

        setting = await set_repo.set("follow_up_behavior", "steer")
        assert setting.revision == 1
        setting_v2 = await set_repo.set("follow_up_behavior", "queue", expected_revision=1)
        assert setting_v2.revision == 2
        with pytest.raises(RevisionConflictError):
            await set_repo.set("follow_up_behavior", "steer", expected_revision=1)
    finally:
        await db.close()
