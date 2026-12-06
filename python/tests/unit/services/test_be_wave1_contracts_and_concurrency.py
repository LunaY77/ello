# pyright: strict
"""BE-Wave 1（Issue #69）核心契约与并发安全加固全量回归测试。

覆盖：
- C11：Home Chat 原子重置（409 HOME_SESSION_BUSY、force_stop 清理 Run/队列/inbox/waiter、幂等）；
- C17：`GET /v1/sessions/{sid}/branches` 分支聚合、`rewind_session` 清理与 `edit_fork`；
- C19：`SwarmTaskView` / `SwarmTaskUpdatedPayload` 水合 origin/assigned handle 与 worktree_branch；
- C20：高危审批强制 `expected_args_hash` + `Idempotency-Key`、双击并发幂等零 409、`decided_via` 枚举；
- C23：Browser `control_owner`/`control_epoch`、`handoff/takeover`、审批后重检与 `PageLedger._flush`；
- C14 / C15 / C28：`ImageRefSegment` 与 Rewind 还原、`SkillSegment` 多前缀剥离、全量会话搜索。
"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
from fastapi import FastAPI

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.bots import router as bots_router
from ello.api.v1.browser import router as browser_router
from ello.api.v1.inbox import router as inbox_router
from ello.api.v1.sessions import router as sessions_router
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.bots import BotRegistry, BotRepository, CreateBotInput
from ello.services.browser import (
    AgentBrowserDriver,
    BrowserActionRequest,
    BrowserExecutionContext,
    BrowserService,
    HeadlessBrowserPool,
    PageLedger,
    SubprocessResult,
)
from ello.services.host_bridge import ExecutionHostRouter, HostBridge
from ello.services.inbox import (
    BrowserWriteResolution,
    CmdInboxPayload,
    InboxService,
)
from ello.services.permissions import PermissionEngine
from ello.services.realtime import GlobalDeltaEvent, RealtimeHub
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunOutcome,
    RunInputItem,
    RunQueueRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.runs.ports import RunExecutionContext
from ello.services.sessions import (
    ForkRequest,
    HomeSessionResetRequest,
    ImageRefSegment,
    MessageIngressRequest,
    RewindRequest,
    SessionCreateRequest,
    SessionManager,
    SessionRepository,
    SkillSegment,
    TextSegment,
)
from ello.services.swarm import SwarmService
from ello.services.workspace.project_repository import ProjectRepository
from ello.services.workspace.repository import WorktreeRepository
from ello_agent.session import DagJsonlSessionStore


class _Clock:
    def __init__(self) -> None:
        self._now = datetime(2026, 12, 6, 12, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        self._now += timedelta(seconds=1)
        return self._now


class _BlockingHandle:
    def __init__(self, started: asyncio.Event, gate: asyncio.Event) -> None:
        self._started = started
        self._gate = gate
        self.cancelled = False

    @property
    def pid(self) -> int | None:
        return None

    async def wait(self) -> HarnessRunOutcome:
        self._started.set()
        await self._gate.wait()
        return HarnessRunOutcome(status="cancelled" if self.cancelled else "completed")

    async def steer(self, item: RunInputItem) -> bool:
        return False

    async def cancel(self) -> None:
        self.cancelled = True
        self._gate.set()

    async def force_kill(self) -> None:
        self.cancelled = True
        self._gate.set()


class _StubRunner:
    def __init__(self, *, blocking: bool = False) -> None:
        self._blocking = blocking
        self.started = asyncio.Event()
        self.gate = asyncio.Event()

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(native_rewind_any_node=(harness_id == "native"), live_steer=False)

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> HarnessRunHandle:
        if self._blocking:
            return _BlockingHandle(self.started, self.gate)
        gate = asyncio.Event()
        gate.set()
        return _BlockingHandle(asyncio.Event(), gate)


async def _make_session_stack(
    tmp_path: Path,
    *,
    blocking_runner: bool = False,
) -> tuple[Database, RealtimeHub, InboxService, BotRegistry, SessionManager, RunScheduler, _StubRunner]:
    db = Database(tmp_path, _Clock())
    await db.init()
    hub = RealtimeHub()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    inbox = InboxService(db, hub=hub)
    runner = _StubRunner(blocking=blocking_runner)
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=hub,
        task_registry=LifespanCoordinator().registry,
    )
    registry = BotRegistry(db, tmp_path, realtime=hub, session_journal=journal)
    manager = SessionManager(
        db=db,
        journal=journal,
        scheduler=scheduler,
        runner=runner,
        inbox_service=inbox,
    )
    return db, hub, inbox, registry, manager, scheduler, runner


# ==================== C11: Home Chat Atomic Reset ====================


async def test_c11_home_session_reset_busy_409_force_stop_and_idempotency(tmp_path: Path) -> None:
    """验证 C11：忙碌时返回 409 HOME_SESSION_BUSY，force_stop 按序停 Run/清队/忽略 inbox 并释放 waiter，且幂等重放。"""
    db, hub, inbox, registry, manager, scheduler, runner = await _make_session_stack(tmp_path, blocking_runner=True)
    try:
        bot = await registry.create(CreateBotInput(handle="home-bot", display_name="Home Bot"))
        old_home = await SessionRepository(db).get_home_for_bot(bot.id)
        assert old_home is not None

        # 1. 启动活跃 Run + 排队项 + 挂起中的 pending inbox waiter
        await manager.send_message(
            old_home.id,
            MessageIngressRequest(segments=[TextSegment(text="long running task")]),
        )
        await asyncio.wait_for(runner.started.wait(), timeout=2.0)

        queue_repo = RunQueueRepository(db)
        queued = await queue_repo.enqueue(
            session_id=old_home.id,
            input_id="inp_q1",
            payload={"input_id": "inp_q1", "text": "queued follow-up"},
        )
        pending_inbox = await inbox.create_item(
            kind="cmd",
            bot_id=bot.id,
            session_id=old_home.id,
            title="Need approval",
            payload=CmdInboxPayload(tool="bash", command_or_args="rm -rf /tmp/x"),
            register_waiter=True,
        )
        waiter_task = asyncio.create_task(inbox.await_item_resolution(pending_inbox.id, timeout=5.0))
        await asyncio.sleep(0)

        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.state.bot_registry = registry
        app.state.session_manager = manager
        app.include_router(bots_router, prefix="/v1")

        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 2. force_stop=false 返回 409 HOME_SESSION_BUSY 且附 active_run_id 与 pending_inbox_ids
            busy_resp = await client.post(
                f"/v1/bots/{bot.id}/home-session/reset",
                json={"force_stop": False},
            )
            assert busy_resp.status_code == 409
            busy_err = busy_resp.json()["error"]
            assert busy_err["code"] == "HOME_SESSION_BUSY"
            assert busy_err["details"]["active_run_id"] is not None
            assert pending_inbox.id in busy_err["details"]["pending_inbox_ids"]

            # 3. force_stop=true 原子按序清理并轮换新 Home Chat
            reset_resp = await client.post(
                f"/v1/bots/{bot.id}/home-session/reset",
                headers={"Idempotency-Key": "idem-home-reset-1"},
                json={"force_stop": True},
            )
            assert reset_resp.status_code == 200
            body = reset_resp.json()
            assert body["archived_session_id"] == old_home.id
            new_home_id = body["session"]["id"]
            assert new_home_id != old_home.id
            assert body["session"]["session_kind"] == "home"

            # 4. 同 Idempotency-Key 幂等重放不重复创建
            replay_resp = await client.post(
                f"/v1/bots/{bot.id}/home-session/reset",
                headers={"Idempotency-Key": "idem-home-reset-1"},
                json={"force_stop": True},
            )
            assert replay_resp.status_code == 200
            assert replay_resp.json() == body

        # 验证 waiter 已被释放、pending inbox 已置 ignored、队列已取消、旧 Home 已归档
        waiter_res = await asyncio.wait_for(waiter_task, timeout=2.0)
        assert waiter_res is not None
        assert waiter_res.outcome == "dismissed"
        assert waiter_res.item.state == "ignored"
        assert not inbox.has_active_waiter(pending_inbox.id)

        updated_queue = await queue_repo.get(queued.id)
        assert updated_queue is not None
        assert updated_queue.status == "cancelled"

        archived_row = await SessionRepository(db).get(old_home.id)
        assert archived_row is not None
        assert archived_row.archived_at is not None
        assert scheduler.active_run_id(old_home.id) is None
    finally:
        await hub.close()
        await db.close()


# ==================== C17 & C14 & C15 & C28 ====================


async def test_c14_c15_c17_segments_rewind_cleanup_and_branches(tmp_path: Path) -> None:
    """验证 C14 ImageRefSegment 校验与 Rewind 无损还原、C15 SkillSegment 前缀剥离、C17 分支聚合与 rewind 清理。"""
    db, hub, inbox, registry, manager, _scheduler, _runner = await _make_session_stack(tmp_path)
    try:
        bot = await registry.create(CreateBotInput(handle="dev-bot", display_name="Dev Bot"))
        sess = await manager.create_session(SessionCreateRequest(bot_id=bot.id, title="Main Feature"))

        # C14: ImageRefSegment 越界校验返回 400
        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.state.session_manager = manager
        app.include_router(sessions_router, prefix="/v1")
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            bad_img = await client.post(
                f"/v1/sessions/{sess.id}/messages",
                json={
                    "segments": [
                        {"type": "text", "text": "check "},
                        {"type": "image_ref", "index": 2, "attachment_id": "att_2"},
                    ],
                    "parts": [{"type": "input_image", "image_url": "data:image/png;base64,AA=="}],
                },
            )
            assert bad_img.status_code == 400
            assert bad_img.json()["error"]["code"] == "INVALID_MESSAGE_PAYLOAD"

        # C14 + C15: 合法 ImageRefSegment + /skill: 前缀 SkillSegment 发送并落盘
        ingress = await manager.send_message(
            sess.id,
            MessageIngressRequest(
                segments=[
                    TextSegment(text="Review "),
                    ImageRefSegment(index=1, attachment_id="att_1"),
                    TextSegment(text=" with "),
                    SkillSegment(name="/skill:orca-be-craft"),
                    TextSegment(text=" and "),
                    SkillSegment(name="/modern-python"),
                ],
                parts=[{"type": "input_image", "image_url": "data:image/png;base64,AA=="}],
            ),
        )
        assert ingress.node_id is not None
        assert ingress.skills == ("orca-be-craft", "modern-python")
        assert "[Image #1]" in ingress.rendered_text
        assert "$orca-be-craft" in ingress.rendered_text
        assert "$modern-python" in ingress.rendered_text

        # 等待短运行结束
        await asyncio.sleep(0.05)

        # C17: edit_fork 创建两条同源分支，GET /v1/sessions/{sid}/branches 按 forked_at_node_id 聚合
        fork1 = await manager.fork_session(
            sess.id,
            ForkRequest(mode="edit_fork", up_to_node_id=ingress.node_id, title="Alt 1"),
        )
        fork2 = await manager.fork_session(
            sess.id,
            ForkRequest(mode="edit_fork", up_to_node_id=ingress.node_id, title="Alt 2"),
        )
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            branches_resp = await client.get(f"/v1/sessions/{fork1.session.id}/branches")
            assert branches_resp.status_code == 200
            bdata = branches_resp.json()
            assert bdata["root_session_id"] == sess.id
            assert len(bdata["groups"]) == 1
            group = bdata["groups"][0]
            assert group["forked_at_node_id"] == ingress.node_id
            assert group["total"] == 3
            assert group["current_index"] == 1
            assert [b["session_id"] for b in group["branches"]] == [sess.id, fork1.session.id, fork2.session.id]

        # C17 + C14: 制造 pending inbox + 残留队列，验证 rewind 无损还原 prefill_segments + 清理副作用
        stale_inbox = await inbox.create_item(
            kind="cmd",
            bot_id=bot.id,
            session_id=sess.id,
            run_id=ingress.run_id,
            title="Stale turn approval",
            payload=CmdInboxPayload(tool="bash", command_or_args="echo 1"),
            register_waiter=True,
        )
        stale_waiter = asyncio.create_task(inbox.await_item_resolution(stale_inbox.id, timeout=5.0))
        await asyncio.sleep(0)
        q_row = await RunQueueRepository(db).enqueue(
            session_id=sess.id,
            input_id="inp_rewind_q",
            payload={"input_id": "inp_rewind_q", "text": "residual"},
        )

        rewound = await manager.rewind_session(sess.id, RewindRequest(before_node_id=ingress.node_id))
        assert any(
            seg.get("type") == "image_ref" and seg.get("attachment_id") == "att_1" for seg in rewound.prefill_segments
        )
        waiter_out = await asyncio.wait_for(stale_waiter, timeout=2.0)
        assert waiter_out is not None
        assert waiter_out.item.state == "ignored"
        assert (waiter_out.item.resolution or {}).get("reason") == "session_rewound"
        q_after = await RunQueueRepository(db).get(q_row.id)
        assert q_after is not None
        assert q_after.status == "cancelled"
    finally:
        await hub.close()
        await db.close()


async def test_c28_full_history_session_search_archived_home_and_bot_filter(tmp_path: Path) -> None:
    """验证 C28：跨全量历史（>50 条）检索命中老会话、归档旧 Home 与 include_home/bot_id 筛选。"""
    db, hub, _inbox, registry, manager, _scheduler, _runner = await _make_session_stack(tmp_path)
    try:
        bot_a = await registry.create(CreateBotInput(handle="alpha", display_name="Alpha SearchTarget"))
        bot_b = await registry.create(CreateBotInput(handle="beta", display_name="Beta Bot"))

        # 重置 Alpha 的 Home Chat，产生一条已归档的旧 Home 会话
        reset_res = await manager.reset_home_session(bot_a.id, HomeSessionResetRequest(force_stop=True))
        archived_home_id = reset_res.archived_session_id

        # 先建一条目标历史会话，再灌入 55 条新会话把目标压到前 50 条之外
        needle = await manager.create_session(SessionCreateRequest(bot_id=bot_a.id, title="Needle Deep History"))
        for idx in range(55):
            await manager.create_session(SessionCreateRequest(bot_id=bot_b.id, title=f"Filler Session {idx}"))

        # 全量搜索突破 50 条截断直接命中 Needle
        found_needle = await manager.list_sessions(q="Needle", bot_id=bot_a.id, include_home=False)
        assert [s.id for s in found_needle.items] == [needle.id]

        # include_archived=True + include_home=True 命中归档旧 Home + 新 Home
        homes = await manager.list_sessions(
            q="Alpha SearchTarget",
            bot_id=bot_a.id,
            include_archived=True,
            include_home=True,
        )
        home_ids = {s.id for s in homes.items}
        assert archived_home_id in home_ids
        assert reset_res.session.id in home_ids

        # include_home=False 排除全部 home 会话
        no_homes = await manager.list_sessions(
            q="Alpha SearchTarget",
            bot_id=bot_a.id,
            include_archived=True,
            include_home=False,
        )
        assert no_homes.items == ()
    finally:
        await hub.close()
        await db.close()


# ==================== C19: SwarmTask Hydration ====================


async def test_c19_swarm_task_view_and_event_hydrate_handles_and_branch(tmp_path: Path) -> None:
    """验证 C19：SwarmTaskView 与 Global SSE `swarm.task_updated` 水合 origin/assigned handle 与 worktree_branch。"""
    db, hub, _inbox, registry, manager, scheduler, _runner = await _make_session_stack(tmp_path)
    try:
        lead_bot = await registry.create(CreateBotInput(handle="lead-bot", display_name="Lead"))
        worker_bot = await registry.create(CreateBotInput(handle="worker-bot", display_name="Worker"))
        proj = await ProjectRepository(db).create(name="ello", root_path=str(tmp_path / "repo"))
        wt = await WorktreeRepository(db).create(
            project_id=proj.id,
            path=str(tmp_path / "repo-wt"),
            branch="feat/69-ui-ux-be-wave1",
            owner_bot_id=worker_bot.id,
        )
        coord_sess = await manager.create_session(
            SessionCreateRequest(bot_id=lead_bot.id, project_id=proj.id, worktree_id=wt.id, title="Coord")
        )
        swarm = SwarmService(db=db, scheduler=scheduler, realtime=hub)
        sub = hub.subscribe_global()

        spawned = await swarm.spawn_task(
            coordinator_session_id=coord_sess.id,
            coordinator_bot_id=lead_bot.id,
            to="@worker-bot",
            title="Implement C19",
            worktree_id=wt.id,
            dispatch_run=False,
        )
        assert spawned.task.origin_bot_id == lead_bot.id
        assert spawned.task.origin_bot_handle == "lead-bot"
        assert spawned.task.assigned_bot_handle == "worker-bot"
        assert spawned.task.worktree_branch == "feat/69-ui-ux-be-wave1"

        listed = await swarm.list_tasks(spawned.task.swarm_id)
        assert len(listed) == 1
        assert listed[0].origin_bot_handle == "lead-bot"
        assert listed[0].assigned_bot_handle == "worker-bot"
        assert listed[0].worktree_branch == "feat/69-ui-ux-be-wave1"

        # 校验 Global SSE 广播载荷包含全部水合字段
        task_evt: GlobalDeltaEvent | None = None
        for _ in range(5):
            evt = await asyncio.wait_for(sub.next_item(), timeout=1.0)
            if isinstance(evt, GlobalDeltaEvent) and evt.event == "swarm.task_updated":
                task_evt = evt
                break
        assert task_evt is not None
        assert task_evt.payload["origin_bot_id"] == lead_bot.id
        assert task_evt.payload["origin_bot_handle"] == "lead-bot"
        assert task_evt.payload["assigned_bot_handle"] == "worker-bot"
        assert task_evt.payload["worktree_branch"] == "feat/69-ui-ux-be-wave1"
        sub.close()
    finally:
        await hub.close()
        await db.close()


# ==================== C20: Concurrent Double-Click Approval Idempotency ====================


async def test_c20_concurrent_double_click_resolve_returns_200_without_spurious_409(tmp_path: Path) -> None:
    """验证 C20：高危审批并发双击同一 Idempotency-Key 均返回 200（零误报 409），且非法 decided_via 返回 422。"""
    db = Database(tmp_path, _Clock())
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="sec-bot", display_name="Sec Bot")
        sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")
        service = InboxService(db)
        item = await service.create_item(
            kind="cmd",
            bot_id=bot.id,
            session_id=sess.id,
            title="Run migration",
            payload=CmdInboxPayload(tool="bash", command_or_args="alembic upgrade head"),
        )

        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.state.inbox_service = service
        app.include_router(inbox_router, prefix="/v1")

        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 非法 decided_via 被 Literal 枚举拒绝 422
            bad_via = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-bad-via"},
                json={
                    "kind": "cmd",
                    "decision": "allow",
                    "expected_args_hash": item.args_hash,
                    "decided_via": "unknown_channel",
                },
            )
            assert bad_via.status_code == 422

            # 5 路并发双击同一 Idempotency-Key -> 全部返回 200 且响应完全一致
            req_body = {
                "kind": "cmd",
                "decision": "allow",
                "expected_args_hash": item.args_hash,
                "decided_via": "app",
            }
            responses = await asyncio.gather(
                *[
                    client.post(
                        f"/v1/inbox/{item.id}/resolve",
                        headers={"Idempotency-Key": "idem-double-click-01"},
                        json=req_body,
                    )
                    for _ in range(5)
                ]
            )
            assert all(resp.status_code == 200 for resp in responses)
            first_json = responses[0].json()
            assert all(resp.json() == first_json for resp in responses)
    finally:
        await db.close()


# ==================== C23: Browser Takeover, Post-Approval Recheck & PageLedger Flush ====================


class _RecordingBrowserRunner:
    def __init__(self) -> None:
        self.calls: int = 0

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        self.calls += 1
        return SubprocessResult(returncode=0, stdout='{"ok": true, "url": "https://example.com"}', stderr="")

    async def close(self) -> None:
        return None


async def test_c23_browser_takeover_409_post_approval_recheck_and_ledger_flush(tmp_path: Path) -> None:
    """验证 C23：takeover 原子递增 control_epoch、审批中抢占导致审批恢复后中止且不调驱动、PageLedger 并发落盘安全。"""
    db = Database(tmp_path, _Clock())
    hub = RealtimeHub(ws_token="tok")  # noqa: S106
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="br-bot", display_name="Browser Bot")
        sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")
        inbox = InboxService(db, hub=hub)
        runner = _RecordingBrowserRunner()
        driver = AgentBrowserDriver(runner=runner)
        pool = HeadlessBrowserPool(ello_home=tmp_path, driver=driver)
        bridge = HostBridge(ws_manager=hub.ws, hub=hub)
        router = ExecutionHostRouter(bridge)
        ledger = PageLedger(persist_path=tmp_path / "page_ledger.json")
        service = BrowserService(
            db=db,
            router=router,
            driver=driver,
            headless_pool=pool,
            permission_engine=PermissionEngine(),
            inbox_service=inbox,
            hub=hub,
            ledger=ledger,
        )

        profile = await service.create_profile(name="default")
        tab = await service.create_tab(
            profile_id=profile.id,
            session_id=sess.id,
            url="https://example.com/checkout",
            opened_by=f"bot:{bot.id}",
        )
        assert tab.control_owner == "agent"
        assert tab.control_epoch == 0

        # 1. HTTP takeover 切换 control_owner='human' 并递增 control_epoch，后续 action 返回 409 BROWSER_HANDOFF_ACTIVE
        app = FastAPI()
        register_exception_handlers(app)
        app.dependency_overrides[require_auth] = lambda: None
        app.state.browser_service = service
        app.include_router(browser_router, prefix="/v1")
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            takeover_resp = await client.post(
                f"/v1/browser/tabs/{tab.browser_tab_id}/handoff/takeover",
                json={"reason": "user_clicked_takeover"},
            )
            assert takeover_resp.status_code == 200
            taken_tab = takeover_resp.json()["tab"]
            assert taken_tab["control_owner"] == "human"
            assert taken_tab["control_epoch"] == 1
            assert taken_tab["handoff_active"] is True

            blocked_http = await client.post(
                f"/v1/browser/tabs/{tab.browser_tab_id}/action",
                json={"action": "click", "ref": "@e1", "bot_id": bot.id},
            )
            assert blocked_http.status_code == 409
            assert blocked_http.json()["error"]["code"] == "BROWSER_HANDOFF_ACTIVE"

            # resume 归还控制权，epoch 递增到 2
            resumed_resp = await client.post(
                f"/v1/browser/tabs/{tab.browser_tab_id}/handoff/resume",
                json={"action": "completed", "decided_via": "app"},
            )
            assert resumed_resp.status_code == 200
            assert resumed_resp.json()["tab"]["control_owner"] == "agent"
            assert resumed_resp.json()["tab"]["control_epoch"] == 2

        # 2. 审批挂起期间人类抢占 takeover -> 审批通过后重检 control_epoch 变化并中止，绝不调用底层驱动
        ctx = BrowserExecutionContext(
            bot_id=bot.id,
            session_id=sess.id,
            session_permission_mode="ask",
            wait_for_approval=True,
        )
        action_task = asyncio.create_task(
            service.execute_action(
                tab.browser_tab_id,
                BrowserActionRequest(action="click", ref="@e9"),
                ctx=ctx,
            )
        )
        # 等待 browser_write 审批条目入库
        pending_id: str | None = None
        for _ in range(50):
            page = await inbox.list_items(state="pending", kind="browser_write", session_id=sess.id)
            if page.items:
                pending_id = page.items[0].id
                break
            await asyncio.sleep(0.01)
        assert pending_id is not None

        # 人类在审批期间点击接管，再放行审批
        await service.takeover_handoff(tab.browser_tab_id, reason="mid_approval_takeover")
        await inbox.resolve(pending_id, BrowserWriteResolution(decision="allow"))

        action_res = await asyncio.wait_for(action_task, timeout=3.0)
        assert action_res.ok is False
        assert action_res.error_code == "BROWSER_HANDOFF_ACTIVE"
        assert runner.calls == 0

        # 3. PageLedger._flush 并发写压测：20 路并发更新零报错且目录无残留 .tmp 文件
        await asyncio.gather(*[ledger.update_metadata(tab.browser_tab_id, title=f"Title-{idx}") for idx in range(20)])
        ledger_exists = await asyncio.to_thread((tmp_path / "page_ledger.json").is_file)
        stray_tmps = await asyncio.to_thread(lambda: list(tmp_path.glob("*.tmp")))
        assert ledger_exists
        assert stray_tmps == []
    finally:
        await hub.close()
        await db.close()
