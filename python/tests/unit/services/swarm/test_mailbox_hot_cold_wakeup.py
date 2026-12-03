# pyright: strict
"""Bot Mailbox 热/冷双路径唤醒引擎测试：`waiting_for_peer` 释放 LLM 并发槽、热唤醒原地恢复与冷路径重启续跑。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime
from pathlib import Path

from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator, RunTaskRegistry
from ello.services.bots import BotRepository
from ello.services.realtime.global_bus import GlobalDeltaEvent
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessConcurrencyPolicy,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello.services.swarm import BotMessageRepository, MailboxService
from ello_agent.session import DagJsonlSessionStore


class _VirtualClock:
    def __init__(self) -> None:
        self.now_sec: float = 100.0

    def monotonic(self) -> float:
        return self.now_sec

    async def sleep(self, seconds: float) -> None:
        self.now_sec += seconds
        await asyncio.sleep(0)


class _GateHandle:
    def __init__(
        self,
        *,
        run_id: str,
        gate: asyncio.Event | None,
        harness_ref: str | None = None,
    ) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._gate = gate
        self._harness_ref = harness_ref
        self.cancelled = False
        self.steered: list[RunInputItem] = []

    async def wait(self) -> HarnessRunOutcome:
        if self._gate is not None:
            await self._gate.wait()
        if self.cancelled:
            return HarnessRunOutcome(status="cancelled")
        return HarnessRunOutcome(
            status="completed",
            assistant_text=f"done:{self.run_id}",
            harness_ref=self._harness_ref,
        )

    async def steer(self, item: RunInputItem) -> bool:
        self.steered.append(item)
        return True

    async def cancel(self) -> None:
        self.cancelled = True
        if self._gate is not None:
            self._gate.set()

    async def force_kill(self) -> None:
        await self.cancel()


class _InteractiveRunner:
    def __init__(self) -> None:
        self.requests: list[HarnessExecutionRequest] = []
        self.requests_by_session: dict[str, list[HarnessExecutionRequest]] = {}
        self.started_by_session: dict[str, asyncio.Event] = {}
        self.gates_by_session: dict[str, asyncio.Event] = {}
        self.refs_by_session: dict[str, str] = {}

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        _ = harness_id
        return HarnessCapabilitiesView(live_steer=True)

    def set_gate(self, session_id: str) -> asyncio.Event:
        gate = asyncio.Event()
        self.gates_by_session[session_id] = gate
        return gate

    def wait_event(self, session_id: str) -> asyncio.Event:
        ev = self.started_by_session.get(session_id)
        if ev is None:
            ev = asyncio.Event()
            self.started_by_session[session_id] = ev
        return ev

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> _GateHandle:
        _ = ctx
        self.requests.append(request)
        self.requests_by_session.setdefault(request.session_id, []).append(request)
        self.wait_event(request.session_id).set()
        gate = self.gates_by_session.get(request.session_id)
        ref = self.refs_by_session.get(request.session_id)
        return _GateHandle(run_id=request.run_id, gate=gate, harness_ref=ref)


async def test_hot_path_mail_ask_releases_llm_slot_and_wakes_in_place(tmp_path: Path) -> None:
    """热路径验证：仅 1 个 LLM 槽时 Worker A 挂起释放槽 -> Worker B 立即获槽回复 -> Worker A 原地恢复。"""
    db = Database(tmp_path / "home", clock=lambda: datetime(2026, 12, 2, 6, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "home" / "sessions")
    journal = SessionJournal(db, store)
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    registry = RunTaskRegistry()
    lifespan = LifespanCoordinator(shutdown_grace_sec=2.0, registry=registry)
    runner = _InteractiveRunner()
    vclock = _VirtualClock()
    # 故意限制 max_global_runs=1：如果 Worker A 不释放 LLM 并发槽，Worker B 根本无法启动，必死锁！
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=hub,
        task_registry=registry,
        policy=HarnessConcurrencyPolicy(max_global_runs=1, max_runs_per_bot=1),
        monotonic=vclock.monotonic,
        sleep=vclock.sleep,
    )
    mailbox = MailboxService(db=db, scheduler=scheduler, realtime=hub)
    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)
    run_repo = RunRepository(db)

    try:
        bot_a = await bot_repo.create(handle="worker-a", display_name="Worker A")
        bot_b = await bot_repo.create(handle="worker-b", display_name="Worker B")
        sess_a = await sess_repo.create(session_kind="project", bot_id=bot_a.id, harness_id="native")
        sess_b = await sess_repo.create(
            session_kind="delegation",
            bot_id=bot_b.id,
            harness_id="native",
            parent_call_id=f"swarm:swarm_hot_1:{bot_b.id}",
        )
        await journal.init_session(sess_a.id, cwd=str(tmp_path), agent="worker-a", model="gpt-5")
        await journal.init_session(sess_b.id, cwd=str(tmp_path), agent="worker-b", model="gpt-5")

        gate_a = runner.set_gate(sess_a.id)
        gate_b = runner.set_gate(sess_b.id)

        # 1. 启动 Worker A 占满唯一的全局 LLM 并发槽
        sub_a = await scheduler.submit_message(
            sess_a.id,
            RunInputItem(input_id="in_a1", text="Start work A"),
        )
        assert sub_a.run_id is not None
        await asyncio.wait_for(runner.wait_event(sess_a.id).wait(), timeout=2.0)
        assert scheduler.concurrency_snapshot().active_global == 1

        async with hub.subscribe_global() as sub:
            # 2. Worker A 在运行中调用 mail ask --wait（传入 caller_run_id=sub_a.run_id）
            ask_task = asyncio.create_task(
                mailbox.ask_peer(
                    from_bot_id=bot_a.id,
                    from_session_id=sess_a.id,
                    to="@worker-b",
                    question="What is the API token format? Avoid leaking sk-secret-1234567890abcdef",
                    swarm_id="swarm_hot_1",
                    wait=True,
                    timeout_seconds=5.0,
                    caller_run_id=sub_a.run_id,
                )
            )

            # 3. 验证 Worker A 切入 waiting_for_peer 并释放了唯一并发槽，使 Worker B 立即被调度启动！
            await asyncio.wait_for(runner.wait_event(sess_b.id).wait(), timeout=2.0)
            run_a_row = await run_repo.get(sub_a.run_id)
            assert run_a_row is not None
            assert run_a_row.status == "waiting_for_peer"
            assert scheduler.run_wait_status(sub_a.run_id) == "waiting_for_peer"
            assert scheduler.concurrency_snapshot().active_global == 1  # 现在是 Worker B 持有该唯一槽！

            # 校验 Worker B 是以 mailbox_wake 触发唤醒的
            runs_b = await run_repo.list_by_session(sess_b.id)
            assert len(runs_b) == 1
            assert runs_b[0].trigger_kind == "mailbox_wake"

            # 4. Worker B 读收件箱并回复，随后 Worker B 结束释放槽位
            inbox_b = await mailbox.read_inbox(session_id=sess_b.id, bot_id=bot_b.id, swarm_id="swarm_hot_1")
            assert len(inbox_b) == 1
            question_msg_id = inbox_b[0].id

            reply_res = await mailbox.reply_message(
                from_bot_id=bot_b.id,
                from_session_id=sess_b.id,
                reply_to_msg_id=question_msg_id,
                body="Use Bearer format (redacted ghp_1234567890abcdefghijklmnop)",
            )
            assert reply_res.delivery_disposition == "hot_woken"

            # 放行 Worker B 释放唯一并发槽，让 Worker A 原地 reacquire_llm_slot 恢复 running
            gate_b.set()
            ask_result = await asyncio.wait_for(ask_task, timeout=2.0)
            assert ask_result.status == "replied"
            assert ask_result.wake_mode == "hot"
            assert ask_result.reply is not None
            assert ask_result.reply.status == "consumed"

            # Worker A 恢复为 running（仍是同一个 run_id，未重启！）
            run_a_after = await run_repo.get(sub_a.run_id)
            assert run_a_after is not None
            assert run_a_after.status == "running"
            assert scheduler.active_run_id(sess_a.id) == sub_a.run_id
            assert len(runner.requests_by_session[sess_a.id]) == 1

            # 校验 RealtimeHub 推送了 bot.message_created & bot.message_consumed 且已脱敏
            events: list[GlobalDeltaEvent] = []
            while True:
                try:
                    ev = await asyncio.wait_for(sub.next_item(), timeout=0.05)
                except TimeoutError:
                    break
                if isinstance(ev, GlobalDeltaEvent):
                    events.append(ev)
            ev_names = {ev.event for ev in events}
            assert {"bot.message_created", "bot.message_consumed"} <= ev_names
            dumped = str([ev.model_dump(mode="json") for ev in events])
            assert "sk-secret-1234567890abcdef" not in dumped
            assert "ghp_1234567890abcdefghijklmnop" not in dumped

        gate_a.set()
        await lifespan.shutdown()
    finally:
        mailbox.close()
        await lifespan.shutdown()
        await hub.close()
        await db.close()


async def test_cold_path_timeout_and_daemon_restart_wakes_via_mailbox_wake(tmp_path: Path) -> None:
    """冷路径验证：超时与进程重启后，reply 触发 `trigger_kind='mailbox_wake'` 携带既有 `harness_ref` 自动续跑。"""
    home_dir = tmp_path / "home"
    db = Database(home_dir, clock=lambda: datetime(2026, 12, 2, 7, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(home_dir / "sessions")
    journal = SessionJournal(db, store)
    hub1 = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    reg1 = RunTaskRegistry()
    life1 = LifespanCoordinator(shutdown_grace_sec=2.0, registry=reg1)
    runner1 = _InteractiveRunner()
    vclock = _VirtualClock()
    sched1 = RunScheduler(
        db=db,
        journal=journal,
        runner=runner1,
        realtime=hub1,
        task_registry=reg1,
        monotonic=vclock.monotonic,
        sleep=vclock.sleep,
    )
    mailbox1 = MailboxService(db=db, scheduler=sched1, realtime=hub1)
    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)
    run_repo = RunRepository(db)
    msg_repo = BotMessageRepository(db)

    try:
        bot_a = await bot_repo.create(handle="cold-a", display_name="Cold A", default_harness_id="codex")
        bot_b = await bot_repo.create(handle="cold-b", display_name="Cold B", default_harness_id="native")
        sess_a = await sess_repo.create(
            session_kind="project",
            bot_id=bot_a.id,
            harness_id="codex",
            harness_ref="codex_thread_persist_99",
        )
        sess_b = await sess_repo.create(
            session_kind="delegation",
            bot_id=bot_b.id,
            harness_id="native",
            parent_call_id=f"swarm:swarm_cold_1:{bot_b.id}",
        )
        await journal.init_session(sess_a.id, cwd=str(tmp_path), agent="cold-a", model="gpt-5")
        await journal.init_session(sess_b.id, cwd=str(tmp_path), agent="cold-b", model="gpt-5")

        # 场景 A：热路径超时降级为冷路径
        gate_b = runner1.set_gate(sess_b.id)
        ask_timeout = await mailbox1.ask_peer(
            from_bot_id=bot_a.id,
            from_session_id=sess_a.id,
            to="@cold-b",
            question="Please run slow analysis",
            swarm_id="swarm_cold_1",
            wait=True,
            timeout_seconds=0.05,
        )
        assert ask_timeout.status == "timeout"
        assert ask_timeout.wake_mode == "cold_fallback"
        assert ask_timeout.reply is None
        assert mailbox1.pending_waiter_count == 0
        # 确认消息持久留在 SQLite
        persisted_q = await msg_repo.get(ask_timeout.message.id)
        assert persisted_q is not None and persisted_q.status in ("pending", "delivered")

        # 场景 B：模拟进程崩溃，此时 sess_a 另有一个 waiting_for_peer Run 遗留在库中
        gate_b.set()
        await life1.shutdown()
        mailbox1.close()
        await hub1.close()

        crashed_run = await run_repo.create(
            session_id=sess_a.id,
            bot_id=bot_a.id,
            harness_id="codex",
            trigger_kind="user",
            status="waiting_for_peer",
        )

        # 新进程重启：新建 RunScheduler + MailboxService（内存零 waiter）
        hub2 = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
        reg2 = RunTaskRegistry()
        life2 = LifespanCoordinator(shutdown_grace_sec=2.0, registry=reg2)
        runner2 = _InteractiveRunner()
        sched2 = RunScheduler(
            db=db,
            journal=journal,
            runner=runner2,
            realtime=hub2,
            task_registry=reg2,
            monotonic=vclock.monotonic,
            sleep=vclock.sleep,
        )
        mailbox2 = MailboxService(db=db, scheduler=sched2, realtime=hub2)
        try:
            report = await sched2.recover_on_startup()
            assert crashed_run.id in report.interrupted_run_ids
            # waiting_for_peer 不会自动盲目续跑，而是等回复触发冷路径唤醒
            assert sess_a.id not in report.auto_resumed_session_ids

            # 重启后 Worker B 发送 reply -> 命中冷路径 mailbox_wake，自动以原 harness_ref 拉起 sess_a 续跑！
            reply_res = await mailbox2.reply_message(
                from_bot_id=bot_b.id,
                from_session_id=sess_b.id,
                reply_to_msg_id=ask_timeout.message.id,
                body="Analysis complete: 0 regressions",
            )
            assert reply_res.delivery_disposition == "cold_started"
            assert reply_res.woke_session_id == sess_a.id
            assert reply_res.woke_run_id is not None

            await asyncio.wait_for(runner2.wait_event(sess_a.id).wait(), timeout=2.0)
            woken_req = runner2.requests_by_session[sess_a.id][0]
            assert woken_req.harness_ref == "codex_thread_persist_99"
            assert "Analysis complete: 0 regressions" in woken_req.inputs[0].text

            woken_run = await run_repo.get(reply_res.woke_run_id)
            assert woken_run is not None
            assert woken_run.trigger_kind == "mailbox_wake"
        finally:
            mailbox2.close()
            await life2.shutdown()
            await hub2.close()
    finally:
        await db.close()
