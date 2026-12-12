# pyright: strict
"""Wave 1 R2 单元 5 回归测试：统一会话交接（UAT #4）+ 工作区 PATCH 契约 + HostBridge 心跳字段兼容。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.lifespan import RunTaskRegistry
from ello.models import WorkItemRow
from ello.services.bots import BotRepository
from ello.services.host_bridge.models import HostHeartbeatParams, HostRegisterParams
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
    SessionJournal,
    SessionOperationError,
)
from ello.services.sessions import (
    HandoverRequest,
    MessageIngressRequest,
    SessionCreateRequest,
    SessionManager,
    SessionPatchRequest,
    TextSegment,
)
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello_agent.messages import ItemMeta, Message, ReasoningItem, ReasoningSummaryPart
from ello_agent.session import DagJsonlSessionStore, SystemNoticeRecordV4


class _RecordingHandle:
    """最小假 Handle，立即返回预设完成结果。"""

    def __init__(self, run_id: str, assistant_text: str) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._assistant_text = assistant_text

    async def wait(self) -> HarnessRunOutcome:
        return HarnessRunOutcome(status="completed", assistant_text=self._assistant_text)

    async def steer(self, item: RunInputItem) -> bool:
        del item
        return True

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _RecordingRunner:
    """记录所有发往 Harness 的 `HarnessExecutionRequest`，用于断言 `handoff_context` 装载。"""

    def __init__(self) -> None:
        self.requests: list[HarnessExecutionRequest] = []

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(live_steer=True, native_rewind_any_node=(harness_id == "native"))

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> _RecordingHandle:
        del ctx
        self.requests.append(request)
        return _RecordingHandle(request.run_id, f"relay-reply:{request.harness_id}")


async def _wait_idle(registry: RunTaskRegistry) -> None:
    async def _drain() -> None:
        while pending := registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    await asyncio.wait_for(_drain(), timeout=3.0)


async def _make_stack(
    tmp_path: Path,
) -> tuple[Database, SessionJournal, SessionManager, RunTaskRegistry, _RecordingRunner]:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 12, 10, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "sessions")
    journal = SessionJournal(db, store)
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _RecordingRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    manager = SessionManager(
        db=db,
        journal=journal,
        scheduler=scheduler,
        runner=runner,
    )
    return db, journal, manager, registry, runner


async def test_noteless_handover_creates_relay_transfers_worktree_persists_receipts_and_runs_turn1(
    tmp_path: Path,
) -> None:
    """不填备注交接：新建目标引擎会话、转移 Worktree 归属、双向落盘回执、剥离私有推理并自动跑首轮接力。"""
    db, journal, manager, registry, runner = await _make_stack(tmp_path)
    try:
        bots = BotRepository(db)
        src_bot = await bots.create(
            bot_id="bot_src",
            name="全栈开发",
            default_harness_id="claude",
            default_model="claude-sonnet-4-6",
        )
        dst_bot = await bots.create(
            bot_id="bot_dst",
            name="代码审查员",
            default_harness_id="agy",
            default_model="gemini-3-pro",
        )
        projects = ProjectRepository(db)
        project_dir = tmp_path / "repo"
        project_dir.mkdir()
        proj = await projects.create(name="ello-core", root_path=str(project_dir), is_git_repo=True)
        worktrees = WorktreeRepository(db)
        wt = await worktrees.create(
            project_id=proj.id,
            path=str(project_dir),
            branch="feat/wave1-r2",
            is_primary=True,
            owner_bot_id=src_bot.id,
        )

        source_session = await manager.create_session(
            SessionCreateRequest(
                bot_id=src_bot.id,
                project_id=proj.id,
                worktree_id=wt.id,
                title="排查认证链路",
            )
        )
        # 写入关联活跃工作项，核验打包进 handoff_summary
        async with db.uow() as uow:
            uow.session.add(
                WorkItemRow(
                    id="itm_auth_01",
                    owner_bot_id=src_bot.id,
                    project_id=proj.id,
                    worktree_id=wt.id,
                    session_id=source_session.id,
                    title="修复多引擎凭据隔离",
                    status="in_progress",
                    priority="p1",
                    created_at="2026-12-12T10:00:00Z",
                    updated_at="2026-12-12T10:00:00Z",
                )
            )

        # 源会话执行一轮真实对话并混入私密 ReasoningItem（必须被剥离）
        await manager.send_message(
            source_session.id,
            MessageIngressRequest(
                segments=[TextSegment(text="我刚刚把 0600 凭据隔离修完了，验证令牌是 ECHO-HANDOVER-9981")]
            ),
        )
        await _wait_idle(registry)
        await journal.append_message(
            source_session.id,
            Message(
                item=ReasoningItem(
                    id="rs_secret",
                    summary=[ReasoningSummaryPart(text="SECRET-INTERNAL-THOUGHT")],
                    encrypted_content="enc_blob_never_leak",
                ),
                meta=ItemMeta(run_id="run_src_1"),
            ),
        )

        # 不填备注，直接按默认 fork_new_session 移交给中文名目标 Bot
        resp = await manager.handover_session(
            source_session.id,
            HandoverRequest(target_bot_id=dst_bot.id),
        )
        await _wait_idle(registry)

        assert resp.mode == "fork_new_session"
        assert resp.source_session_id == source_session.id
        assert resp.previous_bot_id == src_bot.id
        assert resp.target_bot_id == dst_bot.id
        assert resp.session.id != source_session.id
        assert resp.session.bot_id == dst_bot.id
        assert resp.session.harness_id == "agy"
        assert resp.session.project_id == proj.id
        assert resp.session.worktree_id == wt.id
        assert resp.worktree_owner_updated is True
        assert resp.instruction_run_id is not None
        assert resp.handoff_summary is not None

        # 1. Worktree 归属已同步切换给目标 Bot
        refreshed_wt = await worktrees.get(wt.id)
        assert refreshed_wt is not None
        assert refreshed_wt.owner_bot_id == dst_bot.id

        # 2. 双向持久化回执已写入源/目标 .v4.jsonl，刷新后不丢
        source_records = await journal.read_active_records(source_session.id)
        sent_notices = [
            rec for rec in source_records if isinstance(rec, SystemNoticeRecordV4) and rec.data.code == "handoff.sent"
        ]
        assert len(sent_notices) == 1
        sent_meta = sent_notices[0].data.metadata
        assert sent_meta is not None
        assert sent_meta["target_session_id"] == resp.session.id
        assert sent_meta["target_bot_name"] == "代码审查员"

        target_records = await journal.read_active_records(resp.session.id)
        recv_notices = [
            rec
            for rec in target_records
            if isinstance(rec, SystemNoticeRecordV4) and rec.data.code == "handoff.received"
        ]
        assert len(recv_notices) == 1
        recv_meta = recv_notices[0].data.metadata
        assert recv_meta is not None
        assert recv_meta["source_session_id"] == source_session.id
        assert recv_meta["source_bot_name"] == "全栈开发"

        # 3. 自动触发了目标会话首轮接力 Run，且 RunExecutor 已从持久化回执装载 handoff_context
        relay_requests = [req for req in runner.requests if req.session_id == resp.session.id]
        assert len(relay_requests) == 1
        relay_req = relay_requests[0]
        assert relay_req.harness_id == "agy"
        assert relay_req.handoff_context is not None
        assert "ECHO-HANDOVER-9981" in relay_req.handoff_context
        assert "修复多引擎凭据隔离" in relay_req.handoff_context
        assert "feat/wave1-r2" in relay_req.handoff_context
        assert "Security boundary:" in relay_req.handoff_context
        # 私有推理与加密块严禁泄露进交接包
        assert "SECRET-INTERNAL-THOUGHT" not in relay_req.handoff_context
        assert "enc_blob_never_leak" not in relay_req.handoff_context
    finally:
        await db.close()


async def test_session_patch_allows_switching_project_and_worktree_and_validates_consistency(
    tmp_path: Path,
) -> None:
    """修复 PATCH /v1/sessions/{sid} 422：支持已建会话切换或清空 project_id/worktree_id 并校验归属一致性。"""
    db, _journal, manager, _registry, _runner = await _make_stack(tmp_path)
    try:
        bots = BotRepository(db)
        bot = await bots.create(bot_id="bot_ws", name="工作区测试", default_harness_id="native")
        projects = ProjectRepository(db)
        p1_dir = tmp_path / "p1"
        p2_dir = tmp_path / "p2"
        p1_dir.mkdir()
        p2_dir.mkdir()
        p1 = await projects.create(name="repo-1", root_path=str(p1_dir), is_git_repo=True)
        p2 = await projects.create(name="repo-2", root_path=str(p2_dir), is_git_repo=True)
        worktrees = WorktreeRepository(db)
        wt1 = await worktrees.create(project_id=p1.id, path=str(p1_dir), branch="main", is_primary=True)
        wt2 = await worktrees.create(project_id=p2.id, path=str(p2_dir), branch="dev", is_primary=True)

        sess = await manager.create_session(SessionCreateRequest(bot_id=bot.id, title="自由会话"))
        assert sess.project_id is None
        assert sess.worktree_id is None

        # 仅传 worktree_id 时自动回填对应 project_id
        patched1 = await manager.patch_session(
            sess.id,
            SessionPatchRequest(expected_revision=sess.revision, worktree_id=wt1.id),
        )
        assert patched1.worktree_id == wt1.id
        assert patched1.project_id == p1.id

        # 切换到另一个项目及其 Worktree
        patched2 = await manager.patch_session(
            sess.id,
            SessionPatchRequest(expected_revision=patched1.revision, project_id=p2.id, worktree_id=wt2.id),
        )
        assert patched2.project_id == p2.id
        assert patched2.worktree_id == wt2.id

        # worktree_id 与 project_id 不一致时返回 400
        with pytest.raises(SessionOperationError) as mismatch_exc:
            await manager.patch_session(
                sess.id,
                SessionPatchRequest(expected_revision=patched2.revision, project_id=p1.id, worktree_id=wt2.id),
            )
        assert mismatch_exc.value.http_status == 400

        # 不存在的 worktree_id 返回 404
        with pytest.raises(ResourceNotFoundError):
            await manager.patch_session(
                sess.id,
                SessionPatchRequest(expected_revision=patched2.revision, worktree_id="wt_missing"),
            )
    finally:
        await db.close()


def test_host_bridge_register_and_heartbeat_accept_electron_metadata_fields() -> None:
    """修复 Electron HostBridgeClient 发送 platform/shell_version/active_tab_count/at 被 extra=forbid 拒绝的问题。"""
    reg = HostRegisterParams.model_validate(
        {
            "host_id": "electron_main_1",
            "capabilities": ["webview_browser", "design_mode"],
            "platform": "darwin",
            "shell_version": "40.0.0",
        }
    )
    assert reg.platform == "darwin"
    assert reg.shell_version == "40.0.0"

    hb = HostHeartbeatParams.model_validate(
        {
            "host_id": "electron_main_1",
            "capabilities": ["webview_browser", "design_mode"],
            "active_tab_count": 1,
            "at": "2026-12-12T10:00:00.000Z",
        }
    )
    assert hb.active_tab_count == 1
    assert hb.at == "2026-12-12T10:00:00.000Z"
