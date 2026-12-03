# pyright: strict
"""RunScheduler 并发与防封号护栏测试：3 Bot × 3 Session 真并行、Per-Harness 上限、300ms 错峰与 D7 审批槽释放。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator, RunTaskRegistry
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessConcurrencyPolicy,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunLifecycleState,
    RunRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello_agent.session import DagJsonlSessionStore


class _VirtualClock:
    def __init__(self) -> None:
        self.now_sec: float = 100.0
        self.sleeps: list[float] = []

    def monotonic(self) -> float:
        return self.now_sec

    async def sleep(self, seconds: float) -> None:
        self.sleeps.append(seconds)
        self.now_sec += seconds
        await asyncio.sleep(0)


class _ControlledHandle:
    def __init__(
        self,
        *,
        run_id: str,
        outcome: HarnessRunOutcome | None = None,
        finish_gate: asyncio.Event | None = None,
        on_wait: asyncio.Future[None] | None = None,
    ) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._outcome = outcome or HarnessRunOutcome(status="completed", assistant_text=f"done:{run_id}")
        self._finish_gate = finish_gate
        self._on_wait = on_wait
        self.cancelled = False
        self.steered: list[RunInputItem] = []

    async def wait(self) -> HarnessRunOutcome:
        if self._finish_gate is not None:
            await self._finish_gate.wait()
        if self.cancelled:
            return HarnessRunOutcome(status="cancelled")
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        self.steered.append(item)
        return True

    async def cancel(self) -> None:
        self.cancelled = True
        if self._finish_gate is not None:
            self._finish_gate.set()

    async def force_kill(self) -> None:
        await self.cancel()


class _BarrierHarnessRunner:
    """可观测并发峰值与可控放行的测试用 HarnessRunnerPort。"""

    def __init__(self, *, release_all: asyncio.Event | None = None) -> None:
        self.release_all = release_all
        self.active_total = 0
        self.max_active_total = 0
        self.active_by_harness: dict[str, int] = {}
        self.max_by_harness: dict[str, int] = {}
        self.started_by_session: dict[str, asyncio.Event] = {}
        self.started_count = 0
        self.started_event = asyncio.Event()
        self.target_started_count = 0
        self.handles: dict[str, _ControlledHandle] = {}
        self.contexts: dict[str, RunExecutionContext] = {}
        self.requests: dict[str, HarnessExecutionRequest] = {}
        self.per_session_gates: dict[str, asyncio.Event] = {}

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(
            live_steer=True,
            native_rewind_any_node=(harness_id == "native"),
            inline_tool_approval=True,
        )

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> _ControlledHandle:
        self.requests[request.session_id] = request
        self.contexts[request.session_id] = ctx
        self.active_total += 1
        self.max_active_total = max(self.max_active_total, self.active_total)
        h_active = self.active_by_harness.get(request.harness_id, 0) + 1
        self.active_by_harness[request.harness_id] = h_active
        self.max_by_harness[request.harness_id] = max(self.max_by_harness.get(request.harness_id, 0), h_active)

        self.started_count += 1
        self.started_by_session.setdefault(request.session_id, asyncio.Event()).set()
        if self.target_started_count > 0 and self.started_count >= self.target_started_count:
            self.started_event.set()

        gate = self.per_session_gates.get(request.session_id) or self.release_all
        runner = self

        class _TrackedHandle(_ControlledHandle):
            async def wait(self) -> HarnessRunOutcome:
                try:
                    return await super().wait()
                finally:
                    runner.active_total -= 1
                    runner.active_by_harness[request.harness_id] -= 1

        handle = _TrackedHandle(run_id=request.run_id, finish_gate=gate)
        self.handles[request.session_id] = handle
        return handle


async def _setup_harness_env(
    tmp_path: Path,
    *,
    policy: HarnessConcurrencyPolicy | None = None,
    runner: _BarrierHarnessRunner | None = None,
    clock: _VirtualClock | None = None,
) -> tuple[Database, SessionJournal, RunScheduler, RunTaskRegistry, RealtimeHub, _BarrierHarnessRunner]:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "sessions")
    journal = SessionJournal(db, store)
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    active_runner = runner or _BarrierHarnessRunner()
    vclock = clock or _VirtualClock()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=active_runner,
        realtime=realtime,
        task_registry=registry,
        policy=policy,
        monotonic=vclock.monotonic,
        sleep=vclock.sleep,
    )
    return db, journal, scheduler, registry, realtime, active_runner


async def _create_bot_and_session(
    db: Database,
    journal: SessionJournal,
    *,
    handle: str,
    harness_id: HarnessId,
) -> tuple[str, str]:
    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)
    bot = await bot_repo.create(handle=handle, display_name=handle.title(), default_harness_id=harness_id)
    sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id=harness_id, title=f"sess-{handle}")
    await journal.init_session(sess.id, cwd="/workspace/demo", agent=bot.handle, model="default")
    return bot.id, sess.id


async def _wait_all_done(registry: RunTaskRegistry, *, timeout: float = 5.0) -> None:
    async def _drain() -> None:
        while pending := registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    await asyncio.wait_for(_drain(), timeout=timeout)


async def test_three_bots_three_sessions_true_parallel_execution(tmp_path: Path) -> None:
    """3 Bot × 3 Session 必须真正并行进入运行态（若存在任何全局串行锁将立即死锁超时）。"""
    release_all = asyncio.Event()
    runner = _BarrierHarnessRunner(release_all=release_all)
    runner.target_started_count = 3
    db, journal, scheduler, registry, realtime, _ = await _setup_harness_env(tmp_path, runner=runner)
    try:
        sessions: list[str] = []
        for idx in range(3):
            _, sid = await _create_bot_and_session(db, journal, handle=f"bot-{idx}", harness_id="native")
            sessions.append(sid)

        results = await asyncio.gather(
            *(
                scheduler.submit_message(sid, RunInputItem(input_id=f"inp-{idx}", text=f"hello-{idx}"))
                for idx, sid in enumerate(sessions)
            )
        )
        assert [res.disposition for res in results] == ["started", "started", "started"]

        # 全部 3 个会话必须在未放行任一会话之前同时启动并处于活跃状态
        await asyncio.wait_for(runner.started_event.wait(), timeout=2.0)
        assert runner.active_total == 3
        assert runner.max_active_total == 3
        assert scheduler.concurrency_snapshot().active_global == 3

        release_all.set()
        await _wait_all_done(registry)
        assert scheduler.concurrency_snapshot().active_global == 0
        assert registry.active_task_count == 0
    finally:
        await realtime.close()
        await db.close()


@pytest.mark.parametrize(
    ("harness_id", "expected_cap"),
    [
        ("agy", 2),
        ("claude", 2),
        ("codex", 3),
    ],
)
async def test_per_harness_concurrency_caps_enforced_with_defaults(
    tmp_path: Path,
    harness_id: HarnessId,
    expected_cap: int,
) -> None:
    """默认策略必须强制执行 `agy <= 2`、`claude <= 2`、`codex <= 3` 并发上限，超额自动排队不饿死。"""
    runner = _BarrierHarnessRunner()
    policy = HarnessConcurrencyPolicy(max_global_runs=8, max_runs_per_bot=4)
    db, journal, scheduler, registry, realtime, _ = await _setup_harness_env(tmp_path, policy=policy, runner=runner)
    try:
        total_sessions = expected_cap + 2
        sids: list[str] = []
        for idx in range(total_sessions):
            _, sid = await _create_bot_and_session(db, journal, handle=f"{harness_id}-{idx}", harness_id=harness_id)
            runner.per_session_gates[sid] = asyncio.Event()
            sids.append(sid)

        runner.target_started_count = expected_cap
        for idx, sid in enumerate(sids):
            await scheduler.submit_message(sid, RunInputItem(input_id=f"in-{idx}", text=f"work-{idx}"))

        await asyncio.wait_for(runner.started_event.wait(), timeout=2.0)
        await asyncio.sleep(0.05)

        assert runner.active_by_harness[harness_id] == expected_cap
        assert runner.max_by_harness[harness_id] == expected_cap
        assert scheduler.concurrency_snapshot().waiting_count == 2

        # 逐个放行，验证队列中的剩余会话依次补位且峰值永远不超过上限
        for sid in sids:
            runner.per_session_gates[sid].set()
        await _wait_all_done(registry)
        assert runner.max_by_harness[harness_id] == expected_cap
        assert runner.started_count == total_sessions
        assert scheduler.concurrency_snapshot().active_global == 0
    finally:
        await realtime.close()
        await db.close()


async def test_external_cli_300ms_launch_stagger_and_non_starvation(tmp_path: Path) -> None:
    """外部 CLI Harness（agy）强制 300ms 启动错峰；`agy` 满载等待时不得饿死 `native` 会话。"""
    vclock = _VirtualClock()
    runner = _BarrierHarnessRunner()
    policy = HarnessConcurrencyPolicy(max_global_runs=4, max_runs_per_bot=4)
    db, journal, scheduler, registry, realtime, _ = await _setup_harness_env(
        tmp_path,
        policy=policy,
        runner=runner,
        clock=vclock,
    )
    try:
        agy_sids: list[str] = []
        for idx in range(3):
            _, sid = await _create_bot_and_session(db, journal, handle=f"agy-s-{idx}", harness_id="agy")
            runner.per_session_gates[sid] = asyncio.Event()
            agy_sids.append(sid)

        _, native_sid = await _create_bot_and_session(db, journal, handle="native-fast", harness_id="native")
        runner.per_session_gates[native_sid] = asyncio.Event()

        runner.target_started_count = 2
        for idx, sid in enumerate(agy_sids):
            await scheduler.submit_message(sid, RunInputItem(input_id=f"agy-{idx}", text="ping"))
        await asyncio.wait_for(runner.started_event.wait(), timeout=2.0)
        await asyncio.sleep(0.05)

        # 第 2 次 agy 启动必须记录精确 0.3s (300ms) 错峰等待
        assert any(pytest.approx(0.3, abs=1e-6) == s for s in vclock.sleeps)
        assert runner.active_by_harness["agy"] == 2
        assert scheduler.concurrency_snapshot().waiting_count == 1

        # 此时 agy 饱和且有 1 个 agy 在等待，但 native 会话必须立刻获得槽位启动（无全局饿死）
        await scheduler.submit_message(native_sid, RunInputItem(input_id="nat-1", text="immediate"))
        await asyncio.wait_for(runner.started_by_session.setdefault(native_sid, asyncio.Event()).wait(), timeout=2.0)
        assert runner.active_by_harness["native"] == 1

        for gate in runner.per_session_gates.values():
            gate.set()
        await _wait_all_done(registry)
    finally:
        await realtime.close()
        await db.close()


async def test_inline_approval_releases_llm_slot_while_holding_session_mutex(tmp_path: Path) -> None:
    """D7 内联审批：会话 A 进入 `waiting_for_user` 释放 LLM 并发槽让会话 B 立刻执行，同时保持会话 A 互斥锁。"""
    runner = _BarrierHarnessRunner()
    policy = HarnessConcurrencyPolicy(max_global_runs=1, max_runs_per_bot=1)
    db, journal, scheduler, registry, realtime, _ = await _setup_harness_env(tmp_path, policy=policy, runner=runner)
    run_repo = RunRepository(db)
    try:
        _, sid_a = await _create_bot_and_session(db, journal, handle="bot-alpha", harness_id="native")
        _, sid_b = await _create_bot_and_session(db, journal, handle="bot-beta", harness_id="native")
        gate_a = asyncio.Event()
        gate_b = asyncio.Event()
        runner.per_session_gates[sid_a] = gate_a
        runner.per_session_gates[sid_b] = gate_b

        sub_a = await scheduler.submit_message(sid_a, RunInputItem(input_id="a1", text="run tool"))
        assert sub_a.run_id is not None
        await asyncio.wait_for(runner.started_by_session.setdefault(sid_a, asyncio.Event()).wait(), timeout=2.0)
        assert scheduler.concurrency_snapshot().active_global == 1

        # 提交会话 B：因全局并发槽为 1，此时 B 排队等待
        await scheduler.submit_message(sid_b, RunInputItem(input_id="b1", text="other work"))
        await asyncio.sleep(0.05)
        assert sid_b not in runner.handles

        # 会话 A 进入内联审批上下文：释放 LLM 槽，但仍保持会话 A 互斥锁
        async with scheduler.llm_slot_suspended(sub_a.run_id):
            row_a = await run_repo.get(sub_a.run_id)
            assert row_a is not None and row_a.status == "waiting_for_user"

            # 会话 B 立即获得释放出的唯一 LLM 并发槽并启动
            await asyncio.wait_for(runner.started_by_session.setdefault(sid_b, asyncio.Event()).wait(), timeout=2.0)
            assert scheduler.concurrency_snapshot().active_global == 1

            # 同一时刻向会话 A 发送消息不能开启第二个并行 Run，而是进入队列
            sub_a2 = await scheduler.submit_message(
                sid_a,
                RunInputItem(input_id="a2", text="follow up"),
                delivery_mode="queue",
            )
            assert sub_a2.disposition == "queued"

            # 放行会话 B 完成并释放槽位，使会话 A 退出上下文后能平滑重获槽位
            gate_b.set()
            await asyncio.sleep(0.05)

        # 会话 A 重获 LLM 并发槽并恢复 running
        row_a_resumed = await run_repo.get(sub_a.run_id)
        assert row_a_resumed is not None and row_a_resumed.status == "running"
        assert scheduler.concurrency_snapshot().active_global == 1

        gate_a.set()
        await _wait_all_done(registry)
        assert scheduler.concurrency_snapshot().active_global == 0
    finally:
        await realtime.close()
        await db.close()


async def test_stop_state_machine_zero_deadlock_and_zero_stray_tasks_on_shutdown(tmp_path: Path) -> None:
    """验证 `pending` 与 `starting` 阶段取消零死锁（无 `started.wait()`），且停机后 0 游离任务。"""
    start_entered = asyncio.Event()
    never_returns = asyncio.Event()

    class _SlowStartRunner(_BarrierHarnessRunner):
        async def start(
            self,
            request: HarnessExecutionRequest,
            ctx: RunExecutionContext,
        ) -> _ControlledHandle:
            if request.session_id == slow_sid:
                start_entered.set()
                await never_returns.wait()
            return await super().start(request, ctx)

    runner = _SlowStartRunner()
    policy = HarnessConcurrencyPolicy(max_global_runs=1)
    db, journal, scheduler, registry, realtime, _ = await _setup_harness_env(tmp_path, policy=policy, runner=runner)
    run_repo = RunRepository(db)
    try:
        _, slow_sid = await _create_bot_and_session(db, journal, handle="slow-bot", harness_id="native")
        _, pending_sid = await _create_bot_and_session(db, journal, handle="pending-bot", harness_id="native")

        # 1) 启动一个卡在 starting 阶段的 Run（未返回 handle）
        sub_slow = await scheduler.submit_message(slow_sid, RunInputItem(input_id="s1", text="hang start"))
        assert sub_slow.run_id is not None
        await asyncio.wait_for(start_entered.wait(), timeout=2.0)
        assert scheduler.active_phase(slow_sid) == RunLifecycleState.STARTING

        # 2) 提交第二个会话，由于并发槽满它处于 PENDING 阶段
        sub_pending = await scheduler.submit_message(pending_sid, RunInputItem(input_id="p1", text="queued"))
        assert sub_pending.run_id is not None
        await asyncio.sleep(0.03)
        assert scheduler.active_phase(pending_sid) == RunLifecycleState.PENDING

        # 3) 在 PENDING 与 STARTING 阶段直接 stop，必须瞬间返回绝不死锁
        await asyncio.wait_for(scheduler.stop_session(pending_sid), timeout=1.0)
        await asyncio.wait_for(scheduler.stop_session(slow_sid), timeout=1.0)
        await _wait_all_done(registry)

        pending_row = await run_repo.get(sub_pending.run_id)
        slow_row = await run_repo.get(sub_slow.run_id)
        assert pending_row is not None and pending_row.status == "cancelled"
        assert slow_row is not None and slow_row.status == "cancelled"

        # 4) 验证 LifespanCoordinator 有序停机后 0 游离任务
        lifespan = LifespanCoordinator(shutdown_grace_sec=2.0, registry=registry)
        lifespan.register_subsystem("realtime", realtime.close)
        lifespan.register_database(db.close)
        report = await lifespan.shutdown()
        assert report.remaining_tasks == 0
        assert report.db_closed is True
    finally:
        if not realtime.is_closed:
            await realtime.close()
        await db.close()
