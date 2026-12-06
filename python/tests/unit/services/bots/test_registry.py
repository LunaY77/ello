# pyright: strict
"""`BotRegistry` 单元测试：多 Bot CRUD、可变 handle、乐观锁、runtime_summary、项目授权、D6 删除策略与 Global SSE。"""

from __future__ import annotations

from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError, RunActiveError
from ello.models import BOT_PERMISSION_MODES
from ello.services.bots import (
    BotArchivedError,
    BotDeletePolicyError,
    BotHandleConflictError,
    BotMemoryTidyConfig,
    BotNotifyPrefs,
    BotPatrolConfig,
    BotRegistry,
    BotToolsConfig,
    CreateBotInput,
    InvalidBotCursorError,
    InvalidBotHandleError,
    UpdateBotInput,
)
from ello.services.connectors import ConnectorRepository
from ello.services.inbox import InboxRepository
from ello.services.memory import compute_etag
from ello.services.realtime import GlobalDeltaEvent, RealtimeHub
from ello.services.runs import RunRepository, SessionJournal
from ello.services.sessions import SessionNodeRepository, SessionRepository
from ello.services.workflows import WorkflowRepository
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello_agent.errors import SessionNotFoundError
from ello_agent.messages import Message
from ello_agent.session import DagJsonlSessionStore


class _StepClock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 1, 10, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        ts = self.current
        self.current = ts + timedelta(seconds=1)
        return ts


def _make_registry_db(tmp_path: Path, *, monotonic: Callable[[], float] | None = None) -> Database:
    if monotonic is None:
        return Database(tmp_path, _StepClock())
    return Database(tmp_path, _StepClock(), monotonic=monotonic)


async def _make_env(tmp_path: Path) -> tuple[Database, RealtimeHub, BotRegistry]:
    db = _make_registry_db(tmp_path)
    await db.init()
    hub = RealtimeHub()
    registry = BotRegistry(db, tmp_path, realtime=hub)
    return db, hub, registry


async def test_multi_bot_crud_layout_home_chat_and_all_permission_modes(tmp_path: Path) -> None:
    db, hub, registry = await _make_env(tmp_path)
    try:
        created_ids: list[str] = []
        for idx, perm in enumerate(BOT_PERMISSION_MODES):
            bot = await registry.create(
                CreateBotInput(
                    handle=f"engineer-{idx}",
                    display_name=f"Engineer {idx}",
                    role="Backend specialist",
                    default_harness_id="claude",
                    default_model="claude-opus-4-6",
                    fallback_model="claude-sonnet-4-6",
                    default_effort="high",
                    default_fast=True,
                    default_permission_mode=perm,
                    who_can_ask="whitelist",
                    tools_config=BotToolsConfig(web=True, browser=True, terminal=True, computer_use=False),
                    allowed_skills=("code-review", "sql-audit"),
                    patrol_config=BotPatrolConfig(enabled=True, every_sec=3600, precheck_cmd="git status -s"),
                    mem_tidy_config=BotMemoryTidyConfig(enabled=True, cron="0 3 * * *", stale_days=14),
                    notify_prefs=BotNotifyPrefs(ask=True, done=True, fail=True),
                )
            )
            created_ids.append(bot.id)
            assert bot.id.startswith("bot_")
            assert bot.handle == f"engineer-{idx}"
            assert bot.default_permission_mode == perm
            assert bot.home_session_id is not None and bot.home_session_id.startswith("sess_")
            assert bot.revision == 1
            assert bot.created_at.endswith("Z")

            bot_dir = tmp_path / "bots" / bot.id
            assert (bot_dir / "SOUL.md").is_file()
            assert (bot_dir / "MEMORY.md").is_file()
            assert (bot_dir / "memory").is_dir()
            assert (bot_dir / "memory" / "inferred").is_dir()
            assert (bot_dir / "snapshots").is_dir()
            assert (bot_dir / "workspace").is_dir()
            assert bot.soul_revision == compute_etag((bot_dir / "SOUL.md").read_bytes())

        assert len(set(created_ids)) == len(BOT_PERMISSION_MODES)

        # 分页遍历全部创建的 Bot
        page1 = await registry.list(limit=2)
        assert len(page1.items) == 2
        assert page1.has_more is True
        assert page1.next_cursor is not None

        page2 = await registry.list(cursor=page1.next_cursor, limit=2)
        assert len(page2.items) == 2
        assert page2.has_more is True

        page3 = await registry.list(cursor=page2.next_cursor, limit=2)
        assert len(page3.items) == 1
        assert page3.has_more is False
        assert page3.next_cursor is None

        collected = [item.id for item in (*page1.items, *page2.items, *page3.items)]
        assert collected == created_ids

        # 非法游标拒绝
        with pytest.raises(InvalidBotCursorError):
            await registry.list(cursor="not-valid-base64!!!")
    finally:
        await hub.close()
        await db.close()


async def test_handle_validation_rename_uniqueness_and_optimistic_locking(tmp_path: Path) -> None:
    db, hub, registry = await _make_env(tmp_path)
    try:
        with pytest.raises(InvalidBotHandleError):
            CreateBotInput(handle="Bad_Handle!", display_name="Invalid")

        bot_a = await registry.create(CreateBotInput(handle="alpha-dev", display_name="Alpha"))
        bot_b = await registry.create(CreateBotInput(handle="beta-dev", display_name="Beta"))

        # 重复 handle 创建拒绝，且无残留磁盘目录
        dirs_before = set((tmp_path / "bots").iterdir())
        with pytest.raises(BotHandleConflictError):
            await registry.create(CreateBotInput(handle="alpha-dev", display_name="Dup"))
        assert set((tmp_path / "bots").iterdir()) == dirs_before

        # 重命名 handle：不改变不可变 id，也不搬迁目录，并释放旧 handle 供新 Bot 复用
        renamed = await registry.update(
            bot_a.id,
            UpdateBotInput(expected_revision=1, handle="alpha-lead", fallback_model="gpt-5-mini"),
        )
        assert renamed.id == bot_a.id
        assert renamed.handle == "alpha-lead"
        assert renamed.fallback_model == "gpt-5-mini"
        assert renamed.revision == 2
        assert (tmp_path / "bots" / bot_a.id / "SOUL.md").is_file()
        assert (await registry.get_by_handle("alpha-lead")).id == bot_a.id

        # 旧 handle 已释放可被新 Bot 使用
        reused = await registry.create(CreateBotInput(handle="alpha-dev", display_name="Alpha New"))
        assert reused.id != bot_a.id

        # 重命名为其他 Bot 占用中的 handle 被 409 拦截
        with pytest.raises(BotHandleConflictError):
            await registry.update(bot_b.id, UpdateBotInput(expected_revision=1, handle="alpha-lead"))

        # 过期 expected_revision 触发 409 RevisionConflictError
        with pytest.raises(RevisionConflictError) as exc_info:
            await registry.update(bot_a.id, UpdateBotInput(expected_revision=1, display_name="Stale"))
        assert exc_info.value.expected_revision == 1
        assert exc_info.value.current_revision == 2

        # extra="forbid" 严格拒绝写入只读运行态字段
        with pytest.raises(ValidationError):
            UpdateBotInput.model_validate({"expected_revision": 2, "runtime_summary": {"active_run_count": 99}})
        with pytest.raises(ValidationError):
            CreateBotInput.model_validate({"handle": "gamma-dev", "display_name": "Gamma", "status": "running"})
    finally:
        await hub.close()
        await db.close()


async def test_runtime_summary_lifecycle_toggles_project_auth_and_sse(tmp_path: Path) -> None:
    db, hub, registry = await _make_env(tmp_path)
    projects_repo = ProjectRepository(db)
    sessions_repo = SessionRepository(db)
    runs_repo = RunRepository(db)
    inbox_repo = InboxRepository(db)
    workflows_repo = WorkflowRepository(db)

    try:
        sub = hub.subscribe_global()
        proj = await projects_repo.create(name="ello", root_path=str(tmp_path / "repo"))
        bot = await registry.create(CreateBotInput(handle="ops-bot", display_name="Ops"))

        # 授权 / 查询 / 撤销项目权限
        grant = await registry.grant_project(bot.id, proj.id, access_role="readonly")
        assert grant.access_role == "readonly"
        assert await registry.is_project_authorized(bot.id, proj.id) is True

        grant_member = await registry.grant_project(bot.id, proj.id, access_role="member")
        assert grant_member.access_role == "member"
        assert [p.project_id for p in await registry.list_projects(bot.id)] == [proj.id]

        # 注入运行态记录，校验只读 runtime_summary 精确派生
        sess = await sessions_repo.create(
            session_kind="project", bot_id=bot.id, harness_id="native", project_id=proj.id
        )
        async with db.uow() as uow:
            from ello.models import SessionRow

            s_row = await uow.session.get(SessionRow, sess.id)
            assert s_row is not None
            s_row.latest_seq = 5
            s_row.last_read_seq = 2

        await runs_repo.create(
            session_id=sess.id, bot_id=bot.id, harness_id="native", trigger_kind="user", status="running"
        )
        await inbox_repo.create(kind="choice", bot_id=bot.id, session_id=sess.id, title="Choose", payload={})
        await workflows_repo.create(
            name="nightly",
            bot_id=bot.id,
            trigger_kind="cron",
            prompt="check",
            next_fire_at="2026-12-02T04:00:00.000Z",
        )

        loaded = await registry.get(bot.id)
        assert loaded.runtime_summary.active_run_count == 1
        assert loaded.runtime_summary.pending_inbox_count == 1
        assert loaded.runtime_summary.unread_session_count == 1
        assert loaded.runtime_summary.last_active_at is not None
        assert loaded.runtime_summary.next_scheduled_at == "2026-12-02T04:00:00.000Z"

        # pause / resume / mute / unmute
        paused = await registry.pause(bot.id, expected_revision=loaded.revision)
        assert paused.paused is True
        assert paused.runtime_summary.next_scheduled_at is None
        assert len((await registry.list(include_paused=False)).items) == 0

        resumed = await registry.resume(bot.id, expected_revision=paused.revision)
        assert resumed.paused is False
        assert resumed.runtime_summary.next_scheduled_at == "2026-12-02T04:00:00.000Z"

        muted = await registry.mute(bot.id)
        assert muted.muted is True
        unmuted = await registry.unmute(bot.id)
        assert unmuted.muted is False

        assert await registry.revoke_project(bot.id, proj.id) is True
        assert await registry.is_project_authorized(bot.id, proj.id) is False

        # 验证 Global SSE 收到增量事件
        events: list[str] = []
        for _ in range(8):
            item = await sub.next_item()
            assert isinstance(item, GlobalDeltaEvent)
            events.append(f"{item.entity}:{item.op}")
        assert "bot:created" in events
        assert "bot:updated" in events
        sub.close()
    finally:
        await hub.close()
        await db.close()


async def test_d6_delete_policy_archive_reject_reassign_and_orphan_archive(tmp_path: Path) -> None:
    db, hub, registry = await _make_env(tmp_path)
    projects_repo = ProjectRepository(db)
    worktrees_repo = WorktreeRepository(db)
    connectors_repo = ConnectorRepository(db)
    sessions_repo = SessionRepository(db)
    runs_repo = RunRepository(db)
    workflows_repo = WorkflowRepository(db)

    try:
        bot_archive = await registry.create(CreateBotInput(handle="to-archive", display_name="Archive Me"))
        wf_arch = await workflows_repo.create(
            name="patrol",
            bot_id=bot_archive.id,
            trigger_kind="interval",
            prompt="patrol",
            enabled=True,
        )

        # 1. 默认 mode="archive" 软停用：保留会话、目录，停止工作流，并阻止 pause/resume
        res_archive = await registry.delete(bot_archive.id)
        assert res_archive.mode == "archive"
        assert res_archive.hard_deleted is False
        assert res_archive.bot_archived is True
        assert res_archive.archived_at is not None
        assert (tmp_path / "bots" / bot_archive.id / "SOUL.md").is_file()
        wf_after = await workflows_repo.get(wf_arch.id)
        assert wf_after is not None and wf_after.enabled == 0
        with pytest.raises(BotArchivedError):
            await registry.resume(bot_archive.id)
        with pytest.raises(BotArchivedError):
            await registry.update(bot_archive.id, UpdateBotInput(expected_revision=2, enabled=True, paused=False))

        # 2. mode="hard" 无 reassign_to_bot_id 且无 allow_orphan_archive=True 必须拒绝
        bot_src = await registry.create(CreateBotInput(handle="source-bot", display_name="Source"))
        bot_dst = await registry.create(CreateBotInput(handle="target-bot", display_name="Target"))
        with pytest.raises(BotDeletePolicyError):
            await registry.delete(bot_src.id, mode="hard")
        with pytest.raises(BotDeletePolicyError):
            await registry.delete(bot_src.id, mode="hard", reassign_to_bot_id=bot_src.id)

        # 关联项目、工作树、连接器、会话、运行与工作流
        proj = await projects_repo.create(name="p1", root_path=str(tmp_path / "p1"), default_bot_id=bot_src.id)
        wt = await worktrees_repo.create(project_id=proj.id, path=str(tmp_path / "p1"), owner_bot_id=bot_src.id)
        conn = await connectors_repo.create(kind="feishu", name="f1", default_bot_id=bot_src.id)
        sess = await sessions_repo.create(
            session_kind="project", bot_id=bot_src.id, harness_id="native", project_id=proj.id
        )
        wf = await workflows_repo.create(name="wf1", bot_id=bot_src.id, trigger_kind="manual", prompt="go")
        active_run = await runs_repo.create(
            session_id=sess.id,
            bot_id=bot_src.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )

        # 有活跃 Run 时硬删拒绝（409 RunActiveError）
        with pytest.raises(RunActiveError):
            await registry.delete(bot_src.id, mode="hard", reassign_to_bot_id=bot_dst.id)

        # 结束 Run 后，显式移交硬删原子迁移所有关联并物理删除 Bot
        await runs_repo.update_status(active_run.id, status="completed")
        res_reassign = await registry.delete(bot_src.id, mode="hard", reassign_to_bot_id=bot_dst.id)
        assert res_reassign.hard_deleted is True
        assert res_reassign.reassign_to_bot_id == bot_dst.id
        assert res_reassign.reassigned_project_count == 1
        assert res_reassign.reassigned_connector_count == 1
        assert res_reassign.reassigned_worktree_count == 1
        assert res_reassign.reassigned_session_count == 2  # home (archived) + project
        assert res_reassign.archived_session_count == 1
        assert res_reassign.reassigned_run_count == 1
        assert res_reassign.reassigned_workflow_count == 1
        assert not (tmp_path / "bots" / bot_src.id).exists()

        with pytest.raises(ResourceNotFoundError):
            await registry.get(bot_src.id)

        proj_after = await projects_repo.get(proj.id)
        wt_after = await worktrees_repo.get(wt.id)
        conn_after = await connectors_repo.get(conn.id)
        sess_after = await sessions_repo.get(sess.id)
        wf_moved = await workflows_repo.get(wf.id)
        run_moved = await runs_repo.get(active_run.id)
        assert proj_after is not None and proj_after.default_bot_id == bot_dst.id
        assert wt_after is not None and wt_after.owner_bot_id == bot_dst.id
        assert conn_after is not None and conn_after.default_bot_id == bot_dst.id
        assert sess_after is not None and sess_after.bot_id == bot_dst.id
        assert wf_moved is not None and wf_moved.bot_id == bot_dst.id
        assert run_moved is not None and run_moved.bot_id == bot_dst.id

        # 3a. allow_orphan_archive=True：无历史会话/运行的 Bot 直接物理删除
        bot_fresh = await registry.create(CreateBotInput(handle="fresh-bot", display_name="Fresh"))
        res_fresh = await registry.delete(bot_fresh.id, mode="hard", allow_orphan_archive=True)
        assert res_fresh.hard_deleted is True
        assert res_fresh.orphan_archived is False
        with pytest.raises(ResourceNotFoundError):
            await registry.get(bot_fresh.id)

        # 3b. allow_orphan_archive=True：有历史会话的 Bot 显式解绑外部默认引用、归档只读会话并释放原 handle
        bot_hist = await registry.create(CreateBotInput(handle="legacy-name", display_name="Historical"))
        proj2 = await projects_repo.create(name="p2", root_path=str(tmp_path / "p2"), default_bot_id=bot_hist.id)
        hist_sess = await sessions_repo.create(
            session_kind="project", bot_id=bot_hist.id, harness_id="native", project_id=proj2.id
        )
        res_orphan = await registry.delete(bot_hist.id, mode="hard", allow_orphan_archive=True)
        assert res_orphan.hard_deleted is False
        assert res_orphan.orphan_archived is True
        assert res_orphan.bot_archived is True
        assert res_orphan.archived_session_count == 2
        proj2_after = await projects_repo.get(proj2.id)
        hist_sess_after = await sessions_repo.get(hist_sess.id)
        assert proj2_after is not None and proj2_after.default_bot_id is None
        assert hist_sess_after is not None and hist_sess_after.archived_at is not None

        # 墓碑化孤儿 Bot 同样禁止通过 update() 修改 handle 或重新启用
        with pytest.raises(BotArchivedError):
            await registry.update(bot_hist.id, UpdateBotInput(expected_revision=2, enabled=True, handle="revived-bot"))

        # 原 handle 已释放可供新 Bot 重建
        reborn = await registry.create(CreateBotInput(handle="legacy-name", display_name="Reborn"))
        assert reborn.id != bot_hist.id
    finally:
        await hub.close()
        await db.close()


async def test_bot_update_nullable_clear_project_reconcile_and_delete_edge_cases(tmp_path: Path) -> None:
    db, hub, registry = await _make_env(tmp_path)
    projects_repo = ProjectRepository(db)
    sessions_repo = SessionRepository(db)
    runs_repo = RunRepository(db)
    try:
        p1 = await projects_repo.create(name="repo-1", root_path=str(tmp_path / "r1"))
        p2 = await projects_repo.create(name="repo-2", root_path=str(tmp_path / "r2"))

        bot = await registry.create(
            CreateBotInput(
                handle="edge-bot",
                display_name="Edge Bot",
                default_model="gpt-5",
                fallback_model="gpt-5-mini",
                avatar_ref="preset:owl",
                project_ids=(p1.id,),
            )
        )
        assert bot.project_ids == (p1.id,)

        # 显式传 None 清空可空字段 + 原子同步 project_ids
        updated = await registry.update(
            bot.id,
            UpdateBotInput(
                expected_revision=1,
                default_model=None,
                fallback_model=None,
                avatar_ref=None,
                project_ids=(p2.id,),
            ),
        )
        assert updated.default_model is None
        assert updated.fallback_model is None
        assert updated.avatar_ref is None
        assert updated.project_ids == (p2.id,)
        assert await registry.is_project_authorized(bot.id, p1.id) is False
        assert await registry.is_project_authorized(bot.id, p2.id) is True

        # 不存在的 project_id 更新失败且不递增 revision
        with pytest.raises(ResourceNotFoundError):
            await registry.update(bot.id, UpdateBotInput(expected_revision=2, project_ids=("proj_missing",)))
        assert (await registry.get(bot.id)).revision == 2

        # waiting_for_user 状态的 Run 同样阻断 allow_orphan_archive 硬删
        sess = await sessions_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")
        await runs_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="waiting_for_user",
        )
        with pytest.raises(RunActiveError):
            await registry.delete(bot.id, mode="hard", allow_orphan_archive=True)

        # 不可将硬删移交目标指向已归档 Bot 或不存在 Bot
        other = await registry.create(CreateBotInput(handle="other-bot", display_name="Other"))
        archived_target = await registry.create(CreateBotInput(handle="arch-target", display_name="Archived Target"))
        await registry.delete(archived_target.id, mode="archive")
        with pytest.raises(BotArchivedError):
            await registry.delete(other.id, mode="hard", reassign_to_bot_id=archived_target.id)
        with pytest.raises(ResourceNotFoundError):
            await registry.delete(other.id, mode="hard", reassign_to_bot_id="bot_nonexistent")
    finally:
        await hub.close()
        await db.close()


async def test_create_bot_rolls_back_sqlite_and_files_when_journal_init_fails(tmp_path: Path) -> None:
    """验证 BotRegistry.create 在 home session .v4.jsonl 初始化失败时完整回滚 SQLite 与磁盘产物。"""
    db = _make_registry_db(tmp_path)
    await db.init()
    hub = RealtimeHub()
    store = DagJsonlSessionStore(tmp_path / "sessions")

    class _FailingJournal(SessionJournal):
        async def init_session(
            self,
            session_id: str,
            *,
            cwd: str,
            agent: str,
            model: str,
            parent_session_id: str | None = None,
            forked_from_node_id: str | None = None,
        ):
            # 模拟写入半成品文件后失败，确保回滚同时清理残余 .v4.jsonl
            partial = self.store.path(session_id)
            partial.parent.mkdir(parents=True, exist_ok=True)
            partial.write_text('{"partial": true', encoding="utf-8")
            raise OSError("simulated disk full during journal init")

    failing_journal = _FailingJournal(db, store)
    registry = BotRegistry(db, tmp_path, realtime=hub, session_journal=failing_journal)
    sessions_repo = SessionRepository(db)
    try:
        with pytest.raises(OSError, match="simulated disk full"):
            await registry.create(CreateBotInput(handle="rollback-bot", display_name="Rollback Bot"))

        # SQLite 中无残留 Bot 或 Home Session
        page = await registry.list(include_archived=True)
        assert page.items == ()
        assert await sessions_repo.list(include_archived=True) == []

        # 磁盘中无残留 bot 目录或 .v4.jsonl 文件
        bots_dir = tmp_path / "bots"
        if bots_dir.exists():
            assert list(bots_dir.iterdir()) == []
        sessions_dir = tmp_path / "sessions"
        if sessions_dir.exists():
            assert list(sessions_dir.glob("*.v4.jsonl")) == []

        # 使用正常 journal 后，原 handle 可立即重新创建
        healthy_registry = BotRegistry(db, tmp_path, realtime=hub, session_journal=SessionJournal(db, store))
        created = await healthy_registry.create(CreateBotInput(handle="rollback-bot", display_name="Rollback Bot"))
        assert created.home_session_id is not None
        assert store.path(created.home_session_id).is_file()
    finally:
        await hub.close()
        await db.close()


async def test_session_journal_idempotent_bootstrap_for_missing_file_and_rejects_unknown(tmp_path: Path) -> None:
    """验证 SessionJournal 对 SQLite 已有会话缺失 .v4.jsonl 的幂等补建兜底，且对不存在会话仍抛 SessionNotFoundError。"""
    db = _make_registry_db(tmp_path)
    await db.init()
    hub = RealtimeHub()
    store = DagJsonlSessionStore(tmp_path / "sessions")
    journal = SessionJournal(db, store)
    registry = BotRegistry(db, tmp_path, realtime=hub, session_journal=journal)
    sessions_repo = SessionRepository(db)
    nodes_repo = SessionNodeRepository(db)
    try:
        bot = await registry.create(CreateBotInput(handle="legacy-bot", display_name="Legacy Bot"))

        # 1. 模拟历史仅写 SQLite 未建 .v4.jsonl 的会话
        legacy_row = await sessions_repo.create(
            session_kind="project",
            bot_id=bot.id,
            harness_id="native",
            title="Legacy Session",
        )
        legacy_path = store.path(legacy_row.id)
        assert not legacy_path.exists()

        # 首次读取活跃记录幂等补建文件并返回空活跃链
        assert await journal.read_active_records(legacy_row.id) == []
        assert legacy_path.is_file()

        # 删除磁盘文件但保留 SQLite 中 seq=0 节点，再次追加消息仍应幂等补建且不报唯一约束冲突
        legacy_path.unlink()
        assert not legacy_path.exists()
        entry1 = await journal.append_message(legacy_row.id, Message.user("first message"))
        assert entry1.seq == 1
        assert legacy_path.is_file()

        entry2 = await journal.append_message(legacy_row.id, Message.user("second message"))
        assert entry2.seq == 2
        active_nodes = await nodes_repo.list_active_branch(legacy_row.id)
        assert [n.seq for n in active_nodes] == [1, 2]

        # 2. 对真正不存在的 session_id 绝不静默创建，必须准确抛出 SessionNotFoundError
        ghost_id = "sess_01ARZ3NDEKTSV4RRFFQ69G5FAV"
        with pytest.raises(SessionNotFoundError):
            await journal.append_message(ghost_id, Message.user("should fail"))
        with pytest.raises(SessionNotFoundError):
            await journal.read_active_records(ghost_id)
        assert not store.path(ghost_id).exists()
    finally:
        await hub.close()
        await db.close()


async def test_registry_db_records_slow_commit_without_crashing_on_ci_jitter(tmp_path: Path) -> None:
    """回归：模拟 CI 宿主机写事务提交耗时 450ms 时，业务单测 DB 仅记录慢事务告警而不抛 SlowTransactionError 误杀。"""
    call_count = 0
    now_mono = 100.0

    def _monotonic() -> float:
        nonlocal call_count, now_mono
        call_count += 1
        if call_count == 2:
            now_mono += 0.45
        elif call_count > 2:
            now_mono += 0.001
        return now_mono

    db = _make_registry_db(tmp_path, monotonic=_monotonic)
    await db.init()
    hub = RealtimeHub()
    store = DagJsonlSessionStore(tmp_path / "sessions")
    registry = BotRegistry(db, tmp_path, realtime=hub, session_journal=SessionJournal(db, store))
    try:
        bot = await registry.create(CreateBotInput(handle="ci-jitter-bot", display_name="CI Jitter Bot"))
        assert bot.handle == "ci-jitter-bot"
        assert db.slow_tx_count == 1
    finally:
        await hub.close()
        await db.close()
