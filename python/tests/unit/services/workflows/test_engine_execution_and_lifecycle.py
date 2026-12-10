# pyright: strict
"""WorkflowEngine 核心执行测试：零 Token precheck、overlap_policy、SSE 广播、DeliveryPort、Inbox fail 与零泄漏停机。"""

from __future__ import annotations

import asyncio
import shlex
import sys
from collections.abc import Awaitable, Callable
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.bots import BotRepository
from ello.services.connectors.outbox_repository import OutboxRepository
from ello.services.connectors.repository import ConnectorRepository
from ello.services.inbox import InboxService
from ello.services.inbox.repository import InboxRepository
from ello.services.realtime.global_bus import GlobalDeltaEvent
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    HarnessUsage,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello.services.workflows import (
    CreateWorkflowInput,
    OutboxDeliveryAdapter,
    SchedulerWorkflowExecutor,
    WorkflowComplianceError,
    WorkflowDeliveryRequest,
    WorkflowDeliveryResult,
    WorkflowEngine,
    WorkflowExecutionOutcome,
    WorkflowExecutionRequest,
    WorkflowRunRepository,
)
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello_agent.session import DagJsonlSessionStore


def _py_cmd(code: str) -> str:
    return f"{shlex.quote(sys.executable)} -c {shlex.quote(code)}"


class _StepClock:
    def __init__(self, start: datetime | None = None) -> None:
        self.now = start or datetime(2026, 12, 1, 10, 0, 0, tzinfo=UTC)

    def advance(self, seconds: int) -> None:
        self.now += timedelta(seconds=seconds)

    def __call__(self) -> datetime:
        return self.now


class _RecordingExecutor:
    def __init__(
        self,
        handler: Callable[[WorkflowExecutionRequest], Awaitable[WorkflowExecutionOutcome]] | None = None,
    ) -> None:
        self.requests: list[WorkflowExecutionRequest] = []
        self.total_tokens: int = 0
        self._handler = handler

    async def execute(self, request: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
        self.requests.append(request)
        if self._handler is not None:
            outcome = await self._handler(request)
        else:
            outcome = WorkflowExecutionOutcome(
                status="completed",
                summary=f"Done for {request.workflow_id}",
                tokens_used=120,
            )
        self.total_tokens += outcome.tokens_used
        return outcome


class _RecordingDelivery:
    def __init__(self, *, fail_message: str | None = None, raise_exc: Exception | None = None) -> None:
        self.requests: list[WorkflowDeliveryRequest] = []
        self._fail_message = fail_message
        self._raise_exc = raise_exc

    async def deliver(self, request: WorkflowDeliveryRequest) -> WorkflowDeliveryResult:
        self.requests.append(request)
        if self._raise_exc is not None:
            raise self._raise_exc
        if self._fail_message is not None:
            return WorkflowDeliveryResult(
                delivered=False,
                error_code="CONNECTOR_OFFLINE",
                error_message=self._fail_message,
                retryable=True,
            )
        return WorkflowDeliveryResult(delivered=True, outbox_item_id=f"obx_{len(self.requests)}")


async def test_precheck_nonzero_short_circuits_with_zero_tokens_and_no_session(tmp_path: Path) -> None:
    """`precheck_cmd` 非 0 退出立即落盘 `skipped_precheck`、消耗 0 Token 且不创建冗余 Session。"""
    clock = _StepClock()
    db = Database(tmp_path, clock=clock)
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    executor = _RecordingExecutor()
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="patrol-bot", display_name="Patrol", default_harness_id="native")
        proj = await ProjectRepository(db).create(name="Demo", root_path=str(tmp_path))
        wt = await WorktreeRepository(db).create(project_id=proj.id, path=str(tmp_path), is_primary=True)

        engine = WorkflowEngine(db=db, executor=executor, realtime=hub)
        wf = await engine.create_workflow(
            CreateWorkflowInput(
                name="PR Patrol",
                bot_id=bot.id,
                project_id=proj.id,
                worktree_id=wt.id,
                trigger_kind="cron",
                schedule_expr="*/5 * * * *",
                timezone="UTC",
                precheck_cmd=_py_cmd("import sys; print('nothing pending'); sys.exit(1)"),
                prompt="Review open PRs",
            )
        )

        async with hub.subscribe_global() as sub:
            res = await engine.trigger_workflow(wf.id, source="manual")
            assert res.accepted is True
            assert res.workflow_run_id is not None
            await engine.wait_idle()

            events: list[GlobalDeltaEvent] = []
            while True:
                try:
                    item = await asyncio.wait_for(sub.next_item(), timeout=0.05)
                except TimeoutError:
                    break
                if isinstance(item, GlobalDeltaEvent) and item.event == "workflow_run.updated":
                    events.append(item)

        # 断言 0 LLM Token、0 执行器调用、0 会话创建、0 Inbox 失败卡
        assert executor.requests == []
        assert executor.total_tokens == 0
        sessions = await SessionRepository(db).list(bot_id=bot.id)
        assert sessions == []
        inbox_items = await InboxRepository(db).list(bot_id=bot.id)
        assert inbox_items == []

        run_row = await WorkflowRunRepository(db).get(res.workflow_run_id)
        assert run_row is not None
        assert run_row.status == "skipped_precheck"
        assert run_row.precheck_exit == 1
        assert run_row.precheck_output == "nothing pending"
        assert run_row.delivery_status == "skipped"
        assert run_row.duration_ms is not None and run_row.duration_ms >= 0

        wf_after = await engine.get_workflow(wf.id)
        assert wf_after.last_status == "skipped_precheck"
        assert wf_after.last_run_id == res.workflow_run_id

        # Global SSE 广播了 queued -> prechecking -> skipped_precheck 状态演进
        statuses = [ev.payload.get("status") for ev in events]
        assert "queued" in statuses
        assert "prechecking" in statuses
        assert statuses[-1] == "skipped_precheck"
    finally:
        await hub.close()
        await db.close()


async def test_precheck_zero_exit_injects_output_and_emits_session_sse(tmp_path: Path) -> None:
    """`precheck_cmd` 返回 0 时注入 `precheck_output` 到 Prompt，执行 Bot Run 并通过 SSE 广播 `session_id`。"""
    clock = _StepClock()
    db = Database(tmp_path, clock=clock)
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    delivery = _RecordingDelivery()
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="ci-bot", display_name="CI", default_harness_id="native")
        conn = await ConnectorRepository(db).create(kind="feishu", name="Feishu")
        sess = await SessionRepository(db).create(session_kind="workflow", bot_id=bot.id, harness_id="native")

        async def _run(req: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
            if req.on_session_created is not None:
                await req.on_session_created(sess.id, None)
            return WorkflowExecutionOutcome(
                status="completed",
                session_id=sess.id,
                summary="Found 2 failing checks on PR #88",
                tokens_used=250,
            )

        executor = _RecordingExecutor(_run)
        engine = WorkflowEngine(db=db, executor=executor, realtime=hub, delivery_port=delivery)
        wf = await engine.create_workflow(
            CreateWorkflowInput(
                name="Check PRs",
                bot_id=bot.id,
                trigger_kind="manual",
                precheck_cmd=_py_cmd("print('PR #88 CI failed')"),
                prompt="Analyze:\n{{precheck_output}}",
                delivery_policy="on_non_empty",
                target_connector_id=conn.id,
                target_peer_id="ou_owner_1",
            )
        )

        async with hub.subscribe_global() as sub:
            res = await engine.trigger_workflow(wf.id, source="manual")
            assert res.workflow_run_id is not None
            await engine.wait_idle()

            seen_sessions: list[object] = []
            while True:
                try:
                    item = await asyncio.wait_for(sub.next_item(), timeout=0.05)
                except TimeoutError:
                    break
                if (
                    isinstance(item, GlobalDeltaEvent)
                    and item.event == "workflow_run.updated"
                    and item.payload.get("session_id") is not None
                ):
                    seen_sessions.append(item.payload["session_id"])

        assert len(executor.requests) == 1
        assert executor.requests[0].prompt == "Analyze:\nPR #88 CI failed"
        assert executor.requests[0].precheck_output == "PR #88 CI failed"
        assert sess.id in seen_sessions

        assert len(delivery.requests) == 1
        assert delivery.requests[0].peer_id == "ou_owner_1"
        assert delivery.requests[0].summary == "Found 2 failing checks on PR #88"

        run_row = await WorkflowRunRepository(db).get(res.workflow_run_id)
        assert run_row is not None
        assert run_row.status == "completed"
        assert run_row.session_id == sess.id
        assert run_row.precheck_exit == 0
        assert run_row.delivery_status == "sent"
    finally:
        await hub.close()
        await db.close()


async def test_overlap_policies_skip_queue_and_parallel(tmp_path: Path) -> None:
    """完整覆盖三种 `overlap_policy`：`skip` 跳过重叠、`queue` 严格 FIFO 串行、`parallel` 真并发执行。"""
    db = Database(tmp_path, clock=_StepClock())
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="multi-bot", display_name="Multi", default_harness_id="native")

        # 1) overlap_policy="skip"
        gate_skip = asyncio.Event()
        entered_skip = asyncio.Event()

        async def _slow_skip(req: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
            entered_skip.set()
            await gate_skip.wait()
            return WorkflowExecutionOutcome(status="completed", summary=req.prompt)

        exec_skip = _RecordingExecutor(_slow_skip)
        engine_skip = WorkflowEngine(db=db, executor=exec_skip)
        wf_skip = await engine_skip.create_workflow(
            CreateWorkflowInput(
                name="Skip WF",
                bot_id=bot.id,
                trigger_kind="manual",
                overlap_policy="skip",
                prompt="run",
            )
        )
        first = await engine_skip.trigger_workflow(wf_skip.id)
        await asyncio.wait_for(entered_skip.wait(), timeout=2.0)
        second = await engine_skip.trigger_workflow(wf_skip.id)
        assert first.accepted is True
        assert second.accepted is False
        assert second.disposition == "skipped_overlap"
        assert second.active_workflow_run_id == first.workflow_run_id
        gate_skip.set()
        await engine_skip.wait_idle()
        assert len(exec_skip.requests) == 1

        # 2) overlap_policy="queue" — 3 次触发严格串行且按入队顺序完成
        active_now = 0
        max_active = 0
        order: list[str] = []
        gate_q1 = asyncio.Event()
        entered_q1 = asyncio.Event()

        async def _queued_run(req: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
            nonlocal active_now, max_active
            active_now += 1
            max_active = max(max_active, active_now)
            if req.prompt == "item-1":
                entered_q1.set()
                await gate_q1.wait()
            order.append(req.prompt)
            active_now -= 1
            return WorkflowExecutionOutcome(status="completed", summary=req.prompt)

        engine_q = WorkflowEngine(db=db, executor=_RecordingExecutor(_queued_run))
        wf_q = await engine_q.create_workflow(
            CreateWorkflowInput(
                name="Queue WF",
                bot_id=bot.id,
                trigger_kind="manual",
                overlap_policy="queue",
                prompt="default",
            )
        )
        r1 = await engine_q.trigger_workflow(wf_q.id, override_prompt="item-1")
        await asyncio.wait_for(entered_q1.wait(), timeout=2.0)
        r2 = await engine_q.trigger_workflow(wf_q.id, override_prompt="item-2")
        r3 = await engine_q.trigger_workflow(wf_q.id, override_prompt="item-3")
        assert r1.accepted and r2.accepted and r3.accepted
        gate_q1.set()
        await engine_q.wait_idle()
        assert max_active == 1
        assert order == ["item-1", "item-2", "item-3"]

        # 3) overlap_policy="parallel" — 两次触发必须同时进入屏障证明真并行
        both_entered = asyncio.Event()
        in_flight = 0

        async def _parallel_run(req: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
            nonlocal in_flight
            in_flight += 1
            if in_flight >= 2:
                both_entered.set()
            await asyncio.wait_for(both_entered.wait(), timeout=2.0)
            return WorkflowExecutionOutcome(status="completed", summary=req.prompt)

        engine_p = WorkflowEngine(db=db, executor=_RecordingExecutor(_parallel_run))
        wf_p = await engine_p.create_workflow(
            CreateWorkflowInput(
                name="Parallel WF",
                bot_id=bot.id,
                trigger_kind="manual",
                overlap_policy="parallel",
                prompt="parallel",
            )
        )
        p1 = await engine_p.trigger_workflow(wf_p.id)
        p2 = await engine_p.trigger_workflow(wf_p.id)
        assert p1.accepted and p2.accepted
        await engine_p.wait_idle()
        assert both_entered.is_set()
    finally:
        await db.close()


async def test_delivery_policies_and_failure_creates_inbox_fail_items(tmp_path: Path) -> None:
    """验证 4 种投递策略、`OutboxDeliveryAdapter`、执行失败与投递失败均生成统一 `inbox_items(kind='fail')`。"""
    db = Database(tmp_path, clock=_StepClock())
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="ops-bot", display_name="Ops", default_harness_id="native")
        conn = await ConnectorRepository(db).create(kind="feishu", name="Ops Feishu")
        inbox = InboxService(db)

        # 1) on_alert 跳过非告警；命中告警时写入 Outbox
        outbox_adapter = OutboxDeliveryAdapter(db)
        next_outcome: list[WorkflowExecutionOutcome] = [
            WorkflowExecutionOutcome(status="completed", summary="All green", is_alert=False),
            WorkflowExecutionOutcome(status="completed", summary="[ALERT] Disk 95%", is_alert=True),
            WorkflowExecutionOutcome(status="completed", summary="Should never send", is_alert=True),
            WorkflowExecutionOutcome(status="completed", summary="", is_alert=False),
        ]

        async def _scripted(_req: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
            return next_outcome.pop(0)

        engine = WorkflowEngine(
            db=db,
            executor=_RecordingExecutor(_scripted),
            inbox_service=inbox,
            delivery_port=outbox_adapter,
        )
        wf_alert = await engine.create_workflow(
            CreateWorkflowInput(
                name="Disk Alert",
                bot_id=bot.id,
                trigger_kind="manual",
                prompt="check disk",
                delivery_policy="on_alert",
                target_connector_id=conn.id,
                target_peer_id="ou_ops",
            )
        )
        r_ok = await engine.trigger_workflow(wf_alert.id)
        await engine.wait_idle()
        r_alert = await engine.trigger_workflow(wf_alert.id)
        await engine.wait_idle()

        wf_never = await engine.create_workflow(
            CreateWorkflowInput(
                name="Never Deliver",
                bot_id=bot.id,
                trigger_kind="manual",
                prompt="noop",
                delivery_policy="never",
                target_connector_id=conn.id,
                target_peer_id="ou_ops",
            )
        )
        r_never = await engine.trigger_workflow(wf_never.id)
        await engine.wait_idle()

        wf_always = await engine.create_workflow(
            CreateWorkflowInput(
                name="Always Deliver",
                bot_id=bot.id,
                trigger_kind="manual",
                prompt="heartbeat",
                delivery_policy="always",
                target_connector_id=conn.id,
                target_peer_id="ou_ops",
            )
        )
        r_always = await engine.trigger_workflow(wf_always.id)
        await engine.wait_idle()

        run_repo = WorkflowRunRepository(db)
        assert (await run_repo.get(r_ok.workflow_run_id or "")).delivery_status == "skipped"  # type: ignore[union-attr]
        assert (await run_repo.get(r_alert.workflow_run_id or "")).delivery_status == "sent"  # type: ignore[union-attr]
        assert (await run_repo.get(r_never.workflow_run_id or "")).delivery_status == "skipped"  # type: ignore[union-attr]
        assert (await run_repo.get(r_always.workflow_run_id or "")).delivery_status == "sent"  # type: ignore[union-attr]
        outbox_repo = OutboxRepository(db)
        assert await outbox_repo.get_by_idem_key(f"workflow:{r_ok.workflow_run_id}") is None
        assert await outbox_repo.get_by_idem_key(f"workflow:{r_alert.workflow_run_id}") is not None
        assert await outbox_repo.get_by_idem_key(f"workflow:{r_never.workflow_run_id}") is None
        assert await outbox_repo.get_by_idem_key(f"workflow:{r_always.workflow_run_id}") is not None

        # 2) 执行失败 -> Inbox fail 项
        async def _boom(_req: WorkflowExecutionRequest) -> WorkflowExecutionOutcome:
            raise RuntimeError("Upstream model crashed")

        failing_engine = WorkflowEngine(db=db, executor=_RecordingExecutor(_boom), inbox_service=inbox)
        r_fail = await failing_engine.trigger_workflow(wf_alert.id)
        await failing_engine.wait_idle()
        fail_run = await run_repo.get(r_fail.workflow_run_id or "")
        assert fail_run is not None and fail_run.status == "failed"

        # 3) 投递失败 -> delivery_status='failed' 且写入 Inbox fail 项
        bad_delivery = _RecordingDelivery(fail_message="Connector socket disconnected")
        deliv_fail_engine = WorkflowEngine(
            db=db,
            executor=_RecordingExecutor(),
            inbox_service=inbox,
            delivery_port=bad_delivery,
        )
        r_dfail = await deliv_fail_engine.trigger_workflow(wf_always.id)
        await deliv_fail_engine.wait_idle()
        dfail_run = await run_repo.get(r_dfail.workflow_run_id or "")
        assert dfail_run is not None
        assert dfail_run.status == "completed"
        assert dfail_run.delivery_status == "failed"

        inbox_page = await inbox.list_items(kind="fail", bot_id=bot.id)
        assert len(inbox_page.items) == 2
        ref_ids = {str(item.payload["ref_id"]) for item in inbox_page.items}
        assert r_fail.workflow_run_id in ref_ids
        assert r_dfail.workflow_run_id in ref_ids
        assert all(item.payload["failure_source"] == "workflow" for item in inbox_page.items)
    finally:
        await db.close()


async def test_scheduler_tick_event_trigger_and_zero_leak_lifespan_shutdown(tmp_path: Path) -> None:
    """验证定时调度 `tick_due`、事件触发、`LifespanCoordinator` 0 泄漏有序停机与运行期 CLI 合规复检。"""
    clock = _StepClock(datetime(2026, 12, 1, 10, 0, 0, tzinfo=UTC))
    db = Database(tmp_path, clock=clock)
    lifespan = LifespanCoordinator(shutdown_grace_sec=3.0)
    executor = _RecordingExecutor()
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="sched-bot", display_name="Sched", default_harness_id="native")
        engine = WorkflowEngine(
            db=db,
            executor=executor,
            lifespan=lifespan,
            poll_interval_s=0.05,
        )
        wf_interval = await engine.create_workflow(
            CreateWorkflowInput(
                name="Minute Patrol",
                bot_id=bot.id,
                trigger_kind="interval",
                schedule_expr="60",
                prompt="Check health",
            )
        )
        wf_event = await engine.create_workflow(
            CreateWorkflowInput(
                name="CI Failure Responder",
                bot_id=bot.id,
                trigger_kind="event",
                schedule_expr="pr.ci_failed",
                prompt="Diagnose CI",
            )
        )

        # 未到期时不触发
        assert await engine.tick_due() == []
        assert len(executor.requests) == 0

        # 推进时钟 61 秒触发 interval 工作流，并自动推进下一次 next_fire_at
        clock.advance(61)
        fired = await engine.tick_due()
        assert len(fired) == 1
        assert fired[0].workflow_id == wf_interval.id
        await engine.wait_idle()
        assert len(executor.requests) == 1

        # 再次 tick 未到下一个 60s 不会重复触发
        assert await engine.tick_due() == []

        # 事件触发匹配 pr.ci_failed 并注入载荷
        ev_res = await engine.trigger_event("pr.ci_failed", payload={"pr_number": 99})
        assert ev_res.matched_count == 1
        assert ev_res.triggered[0].workflow_id == wf_event.id
        await engine.wait_idle()
        assert len(executor.requests) == 2
        assert '"pr_number": 99' in executor.requests[1].prompt

        # 运行期若 Bot 被切为 agy，再次触发高频 interval 也会被防封号红线拦截
        await BotRepository(db).update(bot.id, expected_revision=bot.revision, default_harness_id="agy")
        with pytest.raises(WorkflowComplianceError):
            await engine.trigger_workflow(wf_interval.id, source="manual")

        # 启动调度循环并经 LifespanCoordinator 有序停机 -> 0 游离任务、0 泄漏
        engine.start()
        assert engine.is_running is True
        await asyncio.sleep(0.02)
        report = await lifespan.shutdown()
        assert report.remaining_tasks == 0
        assert engine.is_running is False
        assert engine.is_draining is True
    finally:
        await db.close()


class _InstantHarnessHandle:
    def __init__(self, outcome: HarnessRunOutcome) -> None:
        self.pid: int | None = None
        self._outcome = outcome

    async def wait(self) -> HarnessRunOutcome:
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        del item
        return False

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _StubHarnessRunner:
    def __init__(self) -> None:
        self.prompts: list[str] = []

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        del harness_id
        return HarnessCapabilitiesView()

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> _InstantHarnessHandle:
        del ctx
        self.prompts.append("\n".join(item.text for item in request.inputs))
        return _InstantHarnessHandle(
            HarnessRunOutcome(
                status="completed",
                assistant_text="All PR checks passed.",
                usage=HarnessUsage(requests=1, prompt_tokens=80, completion_tokens=20),
            )
        )


async def test_scheduler_workflow_executor_integrates_with_wave1_run_scheduler(tmp_path: Path) -> None:
    """集成验证：`SchedulerWorkflowExecutor` 对接 Wave 1 `RunScheduler` 创建 workflow 会话并完成执行。"""
    db = Database(tmp_path, clock=_StepClock())
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    lifespan = LifespanCoordinator(shutdown_grace_sec=3.0)
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="wf-sched-bot", display_name="WF Bot", default_harness_id="native")
        journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
        runner = _StubHarnessRunner()
        run_scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=hub,
            task_registry=lifespan.registry,
        )
        executor = SchedulerWorkflowExecutor(
            db=db,
            scheduler=run_scheduler,
            journal=journal,
            poll_interval_s=0.01,
        )
        delivery = _RecordingDelivery()
        conn = await ConnectorRepository(db).create(kind="feishu", name="Integrated Feishu")
        engine = WorkflowEngine(
            db=db,
            executor=executor,
            realtime=hub,
            lifespan=lifespan,
            delivery_port=delivery,
        )

        wf = await engine.create_workflow(
            CreateWorkflowInput(
                name="Integrated Patrol",
                bot_id=bot.id,
                trigger_kind="manual",
                precheck_cmd=_py_cmd("print('diff_files=2')"),
                prompt="Summarize diff",
                delivery_policy="on_non_empty",
                target_connector_id=conn.id,
                target_peer_id="ou_integrated",
            )
        )
        res = await engine.trigger_workflow(wf.id)
        assert res.workflow_run_id is not None
        await engine.wait_idle()

        wfr = await WorkflowRunRepository(db).get(res.workflow_run_id)
        assert wfr is not None
        assert wfr.status == "completed"
        assert wfr.session_id is not None and wfr.session_id.startswith("sess_")
        wf_session = await SessionRepository(db).get(wfr.session_id)
        assert wf_session is not None
        assert wf_session.title == "Integrated Patrol"
        assert wf.id not in (wf_session.title or "")
        assert wfr.run_id is not None and wfr.run_id.startswith("run_")
        assert wfr.precheck_exit == 0
        assert wfr.delivery_status == "sent"
        assert len(delivery.requests) == 1
        assert delivery.requests[0].summary == "All PR checks passed."
        assert len(runner.prompts) == 1
        assert "<precheck_output>\ndiff_files=2\n</precheck_output>" in runner.prompts[0]

        report = await lifespan.shutdown()
        assert report.remaining_tasks == 0
    finally:
        await hub.close()
        await db.close()


async def test_workflow_session_title_uses_name_and_falls_back_without_leaking_id(tmp_path: Path) -> None:
    """回归 P1-3：工作流会话标题优先采用 `workflow.name`，缺失时兜底为 `"Workflow"`，绝不裸露 `wf_` 内部 ID。"""
    db = Database(tmp_path, clock=_StepClock())
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    lifespan = LifespanCoordinator(shutdown_grace_sec=3.0)
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="title-bot", display_name="Title Bot", default_harness_id="native")
        journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
        runner = _StubHarnessRunner()
        run_scheduler = RunScheduler(
            db=db,
            journal=journal,
            runner=runner,
            realtime=hub,
            task_registry=lifespan.registry,
        )
        executor = SchedulerWorkflowExecutor(
            db=db,
            scheduler=run_scheduler,
            journal=journal,
            poll_interval_s=0.01,
        )
        engine = WorkflowEngine(db=db, executor=executor, realtime=hub, lifespan=lifespan)
        wf = await engine.create_workflow(
            CreateWorkflowInput(
                name="Daily Release Check",
                bot_id=bot.id,
                trigger_kind="manual",
                prompt="Check release status",
            )
        )

        # 1. 请求未显式填 workflow_name 时，从 DB 自动回填 workflow.name
        outcome_from_db = await executor.execute(
            WorkflowExecutionRequest(
                workflow_id=wf.id,
                workflow_run_id="wfr_test_1",
                bot_id=bot.id,
                harness_id="native",
                prompt="Check",
                trigger_source="manual",
                priority=50,
            )
        )
        assert outcome_from_db.session_id is not None
        sess_from_db = await SessionRepository(db).get(outcome_from_db.session_id)
        assert sess_from_db is not None
        assert sess_from_db.title == "Daily Release Check"

        # 2. 名称空白且 DB 无对应 workflow 时，兜底为 "Workflow" 且绝不暴露 wf_ ID
        outcome_fallback = await executor.execute(
            WorkflowExecutionRequest(
                workflow_id="wf_01M9INTERNALLEAK",
                workflow_run_id="wfr_test_2",
                bot_id=bot.id,
                harness_id="native",
                prompt="Check",
                trigger_source="schedule",
                priority=30,
                workflow_name="   ",
            )
        )
        assert outcome_fallback.session_id is not None
        sess_fallback = await SessionRepository(db).get(outcome_fallback.session_id)
        assert sess_fallback is not None
        assert sess_fallback.title == "Workflow"
        assert "wf_01M9INTERNALLEAK" not in (sess_fallback.title or "")

        await lifespan.shutdown()
    finally:
        await hub.close()
        await db.close()
