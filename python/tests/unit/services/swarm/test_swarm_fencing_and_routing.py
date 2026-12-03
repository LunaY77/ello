# pyright: strict
"""Swarm 原子 Fencing Token、双 Swarm 同 Bot 隔离路由、Per-Harness 并发护栏与 RealtimeHub 脱敏事件测试。"""

from __future__ import annotations

import asyncio
from collections.abc import Callable
from datetime import UTC, datetime
from pathlib import Path

import pytest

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
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello.services.swarm import (
    ScopedBotRouter,
    StaleDispatchError,
    SwarmDispatchRepository,
    SwarmScopeError,
    SwarmService,
    SwarmSpawnSpec,
    SwarmTaskRepository,
)
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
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
        gate: asyncio.Event | None = None,
        on_exit: Callable[[], None] | None = None,
    ) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._gate = gate
        self._on_exit = on_exit
        self.cancelled = False

    async def wait(self) -> HarnessRunOutcome:
        try:
            if self._gate is not None:
                await self._gate.wait()
            if self.cancelled:
                return HarnessRunOutcome(status="cancelled")
            return HarnessRunOutcome(status="completed", assistant_text=f"ok:{self.run_id}")
        finally:
            if self._on_exit is not None:
                self._on_exit()

    async def steer(self, item: RunInputItem) -> bool:
        _ = item
        return True

    async def cancel(self) -> None:
        self.cancelled = True
        if self._gate is not None:
            self._gate.set()

    async def force_kill(self) -> None:
        await self.cancel()


class _TrackingRunner:
    def __init__(self, *, release_gate: asyncio.Event | None = None) -> None:
        self.release_gate = release_gate
        self.active_by_harness: dict[str, int] = {}
        self.max_by_harness: dict[str, int] = {}
        self.requests: list[HarnessExecutionRequest] = []
        self.started_count = 0
        self.started_event = asyncio.Event()
        self.target_started = 0

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        _ = harness_id
        return HarnessCapabilitiesView(live_steer=True)

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> _ControlledHandle:
        _ = ctx
        self.requests.append(request)
        cur = self.active_by_harness.get(request.harness_id, 0) + 1
        self.active_by_harness[request.harness_id] = cur
        self.max_by_harness[request.harness_id] = max(self.max_by_harness.get(request.harness_id, 0), cur)
        self.started_count += 1
        if self.target_started and self.started_count >= self.target_started:
            self.started_event.set()

        def _release_metric() -> None:
            self.active_by_harness[request.harness_id] = max(
                0,
                self.active_by_harness.get(request.harness_id, 1) - 1,
            )

        return _ControlledHandle(run_id=request.run_id, gate=self.release_gate, on_exit=_release_metric)


async def _make_env(
    tmp_path: Path,
    *,
    runner: _TrackingRunner | None = None,
    policy: HarnessConcurrencyPolicy | None = None,
    clock: _VirtualClock | None = None,
) -> tuple[Database, RunScheduler, RealtimeHub, LifespanCoordinator, SwarmService, _TrackingRunner]:
    db = Database(tmp_path / "home", clock=lambda: datetime(2026, 12, 2, 5, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "home" / "sessions")
    journal = SessionJournal(db, store)
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    registry = RunTaskRegistry()
    lifespan = LifespanCoordinator(shutdown_grace_sec=2.0, registry=registry)
    actual_runner = runner or _TrackingRunner()
    vclock = clock or _VirtualClock()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=actual_runner,
        realtime=hub,
        task_registry=registry,
        policy=policy or HarnessConcurrencyPolicy(),
        monotonic=vclock.monotonic,
        sleep=vclock.sleep,
    )
    swarm_svc = SwarmService(db=db, scheduler=scheduler, realtime=hub)
    return db, scheduler, hub, lifespan, swarm_svc, actual_runner


async def test_atomic_dispatch_fencing_rejects_stale_worker_and_preserves_fresh_result(tmp_path: Path) -> None:
    """并发 `dispatch_id` Fencing：改派后过期 Worker 回报必返 409 STALE_DISPATCH、标 stale 且绝不覆盖新结果。"""
    db, _scheduler, hub, lifespan, swarm_svc, _runner = await _make_env(tmp_path)
    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)
    task_repo = SwarmTaskRepository(db)
    dispatch_repo = SwarmDispatchRepository(db)

    try:
        coord = await bot_repo.create(handle="coord", display_name="Coordinator")
        worker_a = await bot_repo.create(handle="worker-a", display_name="Worker A")
        worker_b = await bot_repo.create(handle="worker-b", display_name="Worker B")
        coord_sess = await sess_repo.create(session_kind="project", bot_id=coord.id, harness_id="native")

        async with hub.subscribe_global() as sub:
            # 1. 初次派发给 worker-a (attempt=1)
            spawned = await swarm_svc.spawn_task(
                coordinator_session_id=coord_sess.id,
                coordinator_bot_id=coord.id,
                to="@worker-a",
                title="Implement parser",
                spec={"secret_note": "Authorization: Bearer sk-secret-1234567890abcdef"},
                dispatch_run=False,
            )
            task_id = spawned.task.id
            d1_id = spawned.dispatch.id
            assert spawned.dispatch.attempt == 1
            assert spawned.task.active_dispatch_id == d1_id

            # 2. 超时改派给 worker-b (attempt=2)，旧 dispatch 立即失效
            reassigned = await swarm_svc.reassign_task(
                task_id=task_id,
                to="@worker-b",
                caller_session_id=coord_sess.id,
                caller_bot_id=coord.id,
                reason="worker-a timed out",
                dispatch_run=False,
            )
            d2_id = reassigned.dispatch.id
            assert reassigned.dispatch.attempt == 2
            assert reassigned.task.active_dispatch_id == d2_id
            old_disp = await dispatch_repo.get(d1_id)
            assert old_disp is not None and old_disp.status == "stale"

            # 3. 并发竞争：worker-a (过期 d1) 与 worker-b (权威 d2) 同时上报结果
            async def _stale_report() -> str:
                try:
                    await swarm_svc.complete_task(
                        task_id=task_id,
                        dispatch_id=d1_id,
                        caller_session_id=spawned.target.session_id,
                        caller_bot_id=worker_a.id,
                        caller_dispatch_id=d1_id,
                        result={"winner": "stale-worker-a"},
                    )
                except StaleDispatchError as exc:
                    assert exc.http_status == 409
                    assert exc.error_code == "STALE_DISPATCH"
                    assert exc.active_dispatch_id == d2_id
                    return "rejected_stale"
                return "unexpected_ok"

            async def _fresh_report() -> str:
                t_view, d_view = await swarm_svc.complete_task(
                    task_id=task_id,
                    dispatch_id=d2_id,
                    caller_session_id=reassigned.target.session_id,
                    caller_bot_id=worker_b.id,
                    caller_dispatch_id=d2_id,
                    result={"winner": "worker-b", "token_leak": "ghp_1234567890abcdefghijklmnop"},
                )
                assert t_view.status == "completed"
                assert d_view.status == "completed"
                return "accepted_fresh"

            res_a, res_b = await asyncio.gather(_stale_report(), _fresh_report())
            assert res_a == "rejected_stale"
            assert res_b == "accepted_fresh"

            # 4. 确认最终落库结果由 worker-b 独占，未被 worker-a 脏写覆盖
            final_task = await task_repo.get(task_id)
            assert final_task is not None
            assert final_task.status == "completed"
            assert final_task.active_dispatch_id == d2_id
            assert final_task.result_json is not None
            assert "worker-b" in final_task.result_json
            assert "stale-worker-a" not in final_task.result_json

            # 5. 校验 RealtimeHub 增量事件已推送且密钥已脱敏
            events: list[GlobalDeltaEvent] = []
            while True:
                try:
                    item = await asyncio.wait_for(sub.next_item(), timeout=0.05)
                except TimeoutError:
                    break
                if isinstance(item, GlobalDeltaEvent):
                    events.append(item)

            event_names = {ev.event for ev in events}
            assert {"swarm.task_updated", "swarm.dispatch_updated", "bot.message_created"} <= event_names
            serialized = str([ev.model_dump(mode="json") for ev in events])
            assert "sk-secret-1234567890abcdef" not in serialized
            assert "ghp_1234567890abcdefghijklmnop" not in serialized
    finally:
        await lifespan.shutdown()
        await hub.close()
        await db.close()


async def test_scoped_bot_routing_isolates_identical_swarms_on_same_worktree(tmp_path: Path) -> None:
    """验证同 Worktree 下两个配置相同的独立 Swarm 路由同一 `@reviewer` 时绝不跨 Swarm 串消息。"""
    db, _scheduler, hub, lifespan, _swarm_svc, _runner = await _make_env(tmp_path)
    bot_repo = BotRepository(db)
    proj_repo = ProjectRepository(db)
    wt_repo = WorktreeRepository(db)
    sess_repo = SessionRepository(db)
    router = ScopedBotRouter(db)

    try:
        coord = await bot_repo.create(handle="lead", display_name="Lead")
        reviewer = await bot_repo.create(handle="reviewer", display_name="Reviewer")
        proj = await proj_repo.create(name="repo", root_path=str(tmp_path / "repo"))
        wt = await wt_repo.create(
            project_id=proj.id,
            branch="main",
            path=str(tmp_path / "repo"),
            is_primary=True,
        )
        coord_a = await sess_repo.create(
            session_kind="project",
            bot_id=coord.id,
            harness_id="native",
            project_id=proj.id,
            worktree_id=wt.id,
        )
        coord_b = await sess_repo.create(
            session_kind="project",
            bot_id=coord.id,
            harness_id="native",
            project_id=proj.id,
            worktree_id=wt.id,
        )

        # Swarm A 首次路由 @reviewer -> 自动创建专属子会话
        target_a1 = await router.resolve(
            swarm_id="swarm_alpha",
            target="@reviewer",
            caller_session_id=coord_a.id,
            worktree_id=wt.id,
        )
        assert target_a1.bot_id == reviewer.id
        assert target_a1.created_session is True
        assert target_a1.resolution_scope == "swarm_created"

        # Swarm B 在完全相同的 worktree 路由同一个 @reviewer -> 必须创建独立新会话，绝不复用 Swarm A 的会话！
        target_b1 = await router.resolve(
            swarm_id="swarm_beta",
            target="@reviewer",
            caller_session_id=coord_b.id,
            worktree_id=wt.id,
        )
        assert target_b1.bot_id == reviewer.id
        assert target_b1.created_session is True
        assert target_b1.session_id != target_a1.session_id

        # 各自再次路由应稳定命中各自 Swarm 内既有子会话
        target_a2 = await router.resolve(
            swarm_id="swarm_alpha",
            target="reviewer",
            caller_session_id=coord_a.id,
            worktree_id=wt.id,
        )
        target_b2 = await router.resolve(
            swarm_id="swarm_beta",
            target=reviewer.id,
            caller_session_id=coord_b.id,
            worktree_id=wt.id,
        )
        assert target_a2.session_id == target_a1.session_id
        assert target_a2.resolution_scope == "swarm_existing"
        assert target_b2.session_id == target_b1.session_id
        assert target_b2.resolution_scope == "swarm_existing"

        # 试图在 Swarm A 中显式指定 Swarm B 的 session_id -> 强制 403 跨 Swarm 拒绝
        with pytest.raises(SwarmScopeError) as exc_info:
            await router.resolve(
                swarm_id="swarm_alpha",
                target=target_b1.session_id,
                caller_session_id=coord_a.id,
            )
        assert exc_info.value.http_status == 403
        assert exc_info.value.error_code == "SWARM_SCOPE_FORBIDDEN"
    finally:
        await lifespan.shutdown()
        await hub.close()
        await db.close()


async def test_swarm_batch_fanout_enforces_per_harness_limit_and_stagger(tmp_path: Path) -> None:
    """验证 Swarm 批量扇出严守 Per-Harness 并发上限（`agy<=2`）与 `300ms` 外部 CLI 启动错峰。"""
    gate = asyncio.Event()
    runner = _TrackingRunner(release_gate=gate)
    runner.target_started = 2
    vclock = _VirtualClock()
    db, _scheduler, hub, lifespan, swarm_svc, _ = await _make_env(
        tmp_path,
        runner=runner,
        policy=HarnessConcurrencyPolicy(max_global_runs=6, max_runs_per_bot=6),
        clock=vclock,
    )
    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)

    try:
        coord = await bot_repo.create(handle="coord-agy", display_name="Coord", default_harness_id="native")
        workers = [
            await bot_repo.create(handle=f"agy-w{i}", display_name=f"AGY {i}", default_harness_id="agy")
            for i in range(4)
        ]
        coord_sess = await sess_repo.create(session_kind="project", bot_id=coord.id, harness_id="native")

        specs = [SwarmSpawnSpec(to=f"@{w.handle}", title=f"Task {idx}") for idx, w in enumerate(workers)]
        results = await swarm_svc.spawn_batch(
            coordinator_session_id=coord_sess.id,
            coordinator_bot_id=coord.id,
            items=specs,
        )
        assert len(results) == 4
        assert len({r.task.swarm_id for r in results}) == 1

        await asyncio.wait_for(runner.started_event.wait(), timeout=2.0)
        await asyncio.sleep(0.05)

        # agy 并发峰值绝不超过 2，且触发了 300ms (0.3s) 错峰等待
        assert runner.max_by_harness.get("agy", 0) <= 2
        assert any(abs(s - 0.3) < 1e-6 for s in vclock.sleeps)

        # 放行全部任务，等待全部 4 个任务执行完毕，确认历史峰值始终 <= 2
        runner.started_event = asyncio.Event()
        runner.target_started = 4
        gate.set()
        await asyncio.wait_for(runner.started_event.wait(), timeout=2.0)
        assert runner.started_count == 4
        assert runner.max_by_harness.get("agy", 0) == 2
        await lifespan.shutdown()
    finally:
        gate.set()
        await lifespan.shutdown()
        await hub.close()
        await db.close()
