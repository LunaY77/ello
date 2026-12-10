# pyright: strict
"""RunScheduler 队列操控、实时 Steer/降级、Interrupt 与 D12 重启恢复/MODEL_UNAVAILABLE 降级测试。"""

from __future__ import annotations

import asyncio
from collections.abc import AsyncGenerator, Awaitable, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Literal

from ello.core.database import Database
from ello.core.errors import ModelUnavailableError
from ello.core.lifespan import RunTaskRegistry
from ello.services.bots import BotRepository
from ello.services.inbox import InboxRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId, SessionEventType, SessionStreamEvent
from ello.services.runs import (
    SETTING_CONTINUE_THREADS_AFTER_RESTART,
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunQueueRepository,
    RunRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionNodeRepository, SessionRepository
from ello.services.settings_repository import AppSettingRepository
from ello_agent.messages import UserMessageItem, content_text
from ello_agent.session import DagJsonlSessionStore, ItemRecordV4


class _ScriptedHandle:
    def __init__(
        self,
        *,
        run_id: str,
        finish_gate: asyncio.Event,
        accept_steer: bool = True,
        outcome: HarnessRunOutcome | None = None,
    ) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._gate = finish_gate
        self.accept_steer = accept_steer
        self._outcome = outcome or HarnessRunOutcome(status="completed", assistant_text=f"reply:{run_id}")
        self.steered_items: list[RunInputItem] = []
        self.cancelled = False

    async def wait(self) -> HarnessRunOutcome:
        await self._gate.wait()
        if self.cancelled:
            return HarnessRunOutcome(status="cancelled")
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        if not self.accept_steer:
            return False
        self.steered_items.append(item)
        return True

    async def cancel(self) -> None:
        self.cancelled = True
        self._gate.set()

    async def force_kill(self) -> None:
        await self.cancel()


class _ScriptedRunner:
    def __init__(self, *, live_steer: bool = True, accept_steer: bool = True) -> None:
        self.live_steer = live_steer
        self.accept_steer = accept_steer
        self.fail_models: set[str] = set()
        self.requests: list[HarnessExecutionRequest] = []
        self.handles: list[_ScriptedHandle] = []
        self.next_gate: asyncio.Event | None = None
        self.started_events: list[asyncio.Event] = []
        self.before_start: Callable[[HarnessExecutionRequest], Awaitable[None]] | None = None

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(live_steer=self.live_steer, native_rewind_any_node=(harness_id == "native"))

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> _ScriptedHandle:
        del ctx
        if self.before_start is not None:
            await self.before_start(request)
        self.requests.append(request)
        if request.model and request.model in self.fail_models:
            raise ModelUnavailableError(
                model=request.model,
                fallback_model=request.fallback_model,
            )
        gate = self.next_gate if self.next_gate is not None else asyncio.Event()
        if self.next_gate is None:
            gate.set()
        else:
            self.next_gate = None
        handle = _ScriptedHandle(run_id=request.run_id, finish_gate=gate, accept_steer=self.accept_steer)
        self.handles.append(handle)
        if self.started_events:
            self.started_events.pop(0).set()
        return handle


async def _wait_idle(registry: RunTaskRegistry, *, timeout: float = 3.0) -> None:
    async def _drain() -> None:
        while pending := registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    await asyncio.wait_for(_drain(), timeout=timeout)


async def test_steer_queue_crud_promote_and_fallback(tmp_path: Path) -> None:
    """覆盖运行中 Live Steer、Steer 失败降级 Queue、Queue CRUD 编辑/删除与 Promote 队首发射。"""
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _ScriptedRunner(live_steer=True, accept_steer=True)
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    try:
        bot = await BotRepository(db).create(handle="coder", display_name="Coder", default_harness_id="native")
        sess = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="native")
        await journal.init_session(sess.id, cwd="/workspace/demo", agent="coder", model="default")

        # 1) 启动首轮运行并保持在 streaming 状态
        run1_gate = asyncio.Event()
        run1_started = asyncio.Event()
        runner.next_gate = run1_gate
        runner.started_events.append(run1_started)
        first = await scheduler.submit_message(sess.id, RunInputItem(input_id="m1", text="initial task"))
        assert first.disposition == "started"
        await asyncio.wait_for(run1_started.wait(), timeout=2.0)

        # 2) Live Steer 实时注入运行中引擎
        steered = await scheduler.submit_message(
            sess.id,
            RunInputItem(input_id="m2", text="also fix lint"),
            delivery_mode="steer",
        )
        assert steered.disposition == "steered"
        assert len(runner.handles[0].steered_items) == 1
        assert runner.handles[0].steered_items[0].text == "also fix lint"

        # 3) Queue 持久化 + 编辑 + 删除 + Promote
        q1 = await scheduler.submit_message(
            sess.id,
            RunInputItem(input_id="m3", text="queued one"),
            delivery_mode="queue",
        )
        q2 = await scheduler.submit_message(
            sess.id,
            RunInputItem(input_id="m4", text="queued two"),
            delivery_mode="queue",
        )
        assert q1.disposition == "queued" and q1.queue_item_id is not None
        assert q2.disposition == "queued" and q2.queue_item_id is not None

        updated = await scheduler.update_queue_item(
            sess.id,
            q1.queue_item_id,
            item=RunInputItem(input_id="m3-edit", text="queued one edited"),
        )
        assert "queued one edited" in updated.payload_json

        # 令引擎拒绝即时 steer，验证 promote 提升到队首并安全保留在 queued
        runner.handles[0].accept_steer = False
        promoted = await scheduler.promote_queue_item(sess.id, q2.queue_item_id)
        assert promoted.status == "queued"
        pending = await scheduler.list_queue(sess.id)
        assert [row.id for row in pending] == [q2.queue_item_id, q1.queue_item_id]

        # 取消 q1，只保留被提升的 q2
        await scheduler.delete_queue_item(sess.id, q1.queue_item_id)
        pending_after_delete = await scheduler.list_queue(sess.id)
        assert [row.id for row in pending_after_delete] == [q2.queue_item_id]

        # 放行第一轮 -> 调度器自动消费队首 q2 启动第二轮
        run1_gate.set()
        await _wait_idle(registry)
        assert len(runner.requests) == 2
        assert runner.requests[1].inputs[0].text == "queued two"
        assert await scheduler.list_queue(sess.id) == []

        # 4) 验证 delivery_mode="interrupt" 自动取消当前 Run 并立刻拉起新消息
        run3_gate = asyncio.Event()
        run3_started = asyncio.Event()
        runner.next_gate = run3_gate
        runner.started_events.append(run3_started)
        await scheduler.submit_message(sess.id, RunInputItem(input_id="m5", text="long running"))
        await asyncio.wait_for(run3_started.wait(), timeout=2.0)

        interrupted = await scheduler.submit_message(
            sess.id,
            RunInputItem(input_id="m6", text="urgent interrupt"),
            delivery_mode="interrupt",
        )
        assert interrupted.disposition == "interrupting"
        await _wait_idle(registry)
        assert runner.handles[2].cancelled is True
        assert runner.requests[-1].inputs[0].text == "urgent interrupt"
    finally:
        await realtime.close()
        await db.close()


async def test_startup_recovery_d12_and_model_unavailable_fallback_resume(tmp_path: Path) -> None:
    """D12 重启恢复：默认仅标记 interrupted 并保留 pending Inbox，支持自动续跑开关与 fallback_model 恢复。"""
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _ScriptedRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    run_repo = RunRepository(db)
    inbox_repo = InboxRepository(db)
    setting_repo = AppSettingRepository(db)
    try:
        bot = await BotRepository(db).create(
            handle="ops",
            display_name="Ops",
            default_harness_id="claude",
            default_model="claude-opus-deprecated",
            fallback_model="claude-sonnet-4-6",
        )
        s_running = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="claude")
        s_waiting = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="claude")
        await journal.init_session(s_running.id, cwd="/workspace/demo", agent="ops", model="claude-opus-deprecated")
        await journal.init_session(s_waiting.id, cwd="/workspace/demo", agent="ops", model="claude-opus-deprecated")

        # 模拟重启前遗留的 running / waiting_for_user Run 与 pending Inbox
        r1 = await run_repo.create(
            session_id=s_running.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="running",
        )
        r2 = await run_repo.create(
            session_id=s_waiting.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="waiting_for_user",
        )
        inb = await inbox_repo.create(
            kind="cmd",
            bot_id=bot.id,
            session_id=s_waiting.id,
            run_id=r2.id,
            title="Approve command",
            payload={"tool": "bash", "cmd": "pytest"},
        )

        # 默认设置 continue_threads_after_restart=False：仅标为 interrupted，绝不自动重跑，Inbox 保持 pending
        report = await scheduler.recover_on_startup()
        assert report.continue_threads_after_restart is False
        assert set(report.interrupted_run_ids) == {r1.id, r2.id}
        assert report.auto_resumed_session_ids == ()
        r1_after = await run_repo.get(r1.id)
        r2_after = await run_repo.get(r2.id)
        inb_after = await inbox_repo.get(inb.id)
        assert r1_after is not None and r1_after.status == "interrupted"
        assert r2_after is not None and r2_after.status == "interrupted"
        assert inb_after is not None and inb_after.state == "pending"

        # 模拟主模型触发 MODEL_UNAVAILABLE -> 失败落库 -> 通过 fallback_model 一键 Resume 恢复成功
        runner.fail_models.add("claude-opus-deprecated")
        failed_run = await scheduler.resume_session(s_running.id)
        await _wait_idle(registry)
        failed_row = await run_repo.get(failed_run.id)
        assert failed_row is not None
        assert failed_row.status == "failed"
        assert failed_row.error_code == "MODEL_UNAVAILABLE"

        recovered_run = await scheduler.resume_session(
            s_running.id,
            fallback_model="claude-sonnet-4-6",
            allow_in_place_handoff=True,
        )
        await _wait_idle(registry)
        recovered_row = await run_repo.get(recovered_run.id)
        assert recovered_row is not None and recovered_row.status == "completed"
        assert runner.requests[-1].model == "claude-sonnet-4-6"
        assert runner.requests[-1].resume_from_interrupted is True

        # 开启 continue_threads_after_restart=True：重启恢复自动续跑 running，不自动续跑 waiting_for_user
        await setting_repo.set(SETTING_CONTINUE_THREADS_AFTER_RESTART, True)
        await run_repo.create(
            session_id=s_running.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="running",
        )
        await run_repo.create(
            session_id=s_waiting.id,
            bot_id=bot.id,
            harness_id="claude",
            trigger_kind="user",
            status="waiting_for_user",
        )
        auto_report = await scheduler.recover_on_startup()
        await _wait_idle(registry)
        assert auto_report.continue_threads_after_restart is True
        assert auto_report.auto_resumed_session_ids == (s_running.id,)
        assert await RunQueueRepository(db).list_pending(s_running.id) == []
    finally:
        await realtime.close()
        await db.close()


async def test_resume_session_consuming_queue_persists_user_node_and_publishes_queue_event(tmp_path: Path) -> None:
    """回归：resume_session 消费排队消息时必须发布 queue_updated 并持久化 user 节点至 JSONL 与 session_nodes。"""
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _ScriptedRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    run_repo = RunRepository(db)
    queue_repo = RunQueueRepository(db)
    node_repo = SessionNodeRepository(db)
    try:
        bot = await BotRepository(db).create(handle="resumer", display_name="Resumer", default_harness_id="native")
        sess = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="native")
        await journal.init_session(sess.id, cwd="/workspace/demo", agent="resumer", model="default")

        await run_repo.create(
            session_id=sess.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="interrupted",
        )
        queued_input = RunInputItem(input_id="inp_resume_q1", text="Continue refactoring after crash")
        queued_row = await queue_repo.enqueue(
            session_id=sess.id,
            input_id=queued_input.input_id,
            payload=queued_input.model_dump(mode="json"),
            delivery_mode="queue",
            status="queued",
        )

        resumed_run = await scheduler.resume_session(sess.id)
        await _wait_idle(registry)

        latest_seq = realtime.session_bus.latest_seq(sess.id)
        events: list[SessionStreamEvent] = []
        async with realtime.subscribe_session(sess.id, last_event_id=0) as sub:
            while len(events) < latest_seq:
                item = await asyncio.wait_for(sub.next_item(), timeout=1.0)
                if isinstance(item, SessionStreamEvent):
                    events.append(item)
                    if item.seq >= latest_seq:
                        break
                elif item is None:
                    break

        resumed_row = await run_repo.get(resumed_run.id)
        assert resumed_row is not None and resumed_row.status == "completed"
        assert await scheduler.list_queue(sess.id) == []
        assert len(runner.requests) == 1
        assert runner.requests[0].inputs[0].text == "Continue refactoring after crash"

        # 必须发布 QUEUE_UPDATED(status="consumed")
        queue_events = [ev for ev in events if ev.event == SessionEventType.QUEUE_UPDATED]
        assert any(
            ev.payload.get("queue_item_id") == queued_row.id and ev.payload.get("status") == "consumed"
            for ev in queue_events
        )

        # 必须在 .v4.jsonl 活跃链与 SQLite session_nodes 中持久化对应 user 节点且位于 run.started 之前
        active_records = await journal.read_active_records(sess.id)
        user_pairs = [
            (rec, rec.data.item)
            for rec in active_records
            if isinstance(rec, ItemRecordV4) and isinstance(rec.data.item, UserMessageItem)
        ]
        assert len(user_pairs) == 1
        user_record, user_item = user_pairs[0]
        assert content_text(user_item.content) == "Continue refactoring after crash"
        assert user_record.run_id == resumed_run.id
        assert user_record.input_id == "inp_resume_q1"
        assert [rec.kind for rec in active_records] == ["item", "run.started", "item", "run.ended"]

        db_nodes = await node_repo.list_active_branch(sess.id)
        user_nodes = [node for node in db_nodes if node.kind == "item" and node.role == "user"]
        assert len(user_nodes) == 1
        assert user_nodes[0].node_id == user_record.node_id
        assert user_nodes[0].run_id == resumed_run.id
        assert user_nodes[0].input_id == "inp_resume_q1"
    finally:
        await realtime.close()
        await db.close()


@dataclass(frozen=True)
class _RecoveryDedupHarness:
    scheduler: RunScheduler
    registry: RunTaskRegistry
    runner: _ScriptedRunner
    s1_id: str
    s2_id: str


@asynccontextmanager
async def _recovery_dedup_context(tmp_path: Path) -> AsyncGenerator[_RecoveryDedupHarness]:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _ScriptedRunner()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
    )
    run_repo = RunRepository(db)
    setting_repo = AppSettingRepository(db)
    try:
        bot = await BotRepository(db).create(handle="dedup", display_name="Dedup", default_harness_id="native")
        s1 = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="native")
        s2 = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="native")
        s_wait = await SessionRepository(db).create(session_kind="project", bot_id=bot.id, harness_id="native")
        for sid in (s1.id, s2.id, s_wait.id):
            await journal.init_session(sid, cwd="/workspace/demo", agent="dedup", model="default")

        await setting_repo.set(SETTING_CONTINUE_THREADS_AFTER_RESTART, True)
        # 模拟异常崩溃或损坏库导致单会话存在多条活跃遗留行（移除部分唯一索引后插入重复行）
        async with db.write_engine.begin() as conn:
            await conn.exec_driver_sql("DROP INDEX uq_runs_one_active_per_session")
        stale_specs: tuple[tuple[str, Literal["running", "waiting_for_user"]], ...] = (
            (s1.id, "running"),
            (s1.id, "running"),
            (s2.id, "running"),
            (s_wait.id, "waiting_for_user"),
            (s_wait.id, "running"),
        )
        for idx, (sid, status) in enumerate(stale_specs, start=1):
            await run_repo.create(
                session_id=sid,
                bot_id=bot.id,
                harness_id="native",
                trigger_kind="user",
                status=status,
                run_id=f"run_stale_{idx:02d}",
            )

        yield _RecoveryDedupHarness(
            scheduler=scheduler,
            registry=registry,
            runner=runner,
            s1_id=s1.id,
            s2_id=s2.id,
        )
    finally:
        await realtime.close()
        await db.close()


async def test_recover_on_startup_deduplicates_duplicate_stale_runs_per_session(tmp_path: Path) -> None:
    """回归：continue_threads_after_restart=True 时按 session_id 去重，不因单会话多条遗留行抛 RunActiveError。"""
    async with _recovery_dedup_context(tmp_path) as env:
        report = await env.scheduler.recover_on_startup()
        await _wait_idle(env.registry)
        assert report.interrupted_run_ids == (
            "run_stale_01",
            "run_stale_02",
            "run_stale_03",
            "run_stale_04",
            "run_stale_05",
        )
        assert report.auto_resumed_session_ids == (env.s1_id, env.s2_id)
        assert sorted(req.session_id for req in env.runner.requests) == sorted((env.s1_id, env.s2_id))


async def test_recover_on_startup_tolerates_out_of_order_concurrent_runner_start(tmp_path: Path) -> None:
    """回归：并发恢复任务的 runner.start 到达顺序反转时，仍应正确完成全部会话续跑校验。"""
    async with _recovery_dedup_context(tmp_path) as env:
        s2_started = asyncio.Event()
        env.runner.started_events.append(s2_started)

        async def _delay_s1_until_s2_starts(request: HarnessExecutionRequest) -> None:
            if request.session_id == env.s1_id:
                await asyncio.wait_for(s2_started.wait(), timeout=2.0)

        env.runner.before_start = _delay_s1_until_s2_starts
        report = await env.scheduler.recover_on_startup()
        await _wait_idle(env.registry)
        assert report.auto_resumed_session_ids == (env.s1_id, env.s2_id)
        assert [req.session_id for req in env.runner.requests] == [env.s2_id, env.s1_id]
