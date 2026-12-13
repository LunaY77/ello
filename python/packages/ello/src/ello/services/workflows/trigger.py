# pyright: strict
"""工作流触发协调器与异步定时调度器：管理重叠策略队列、事件匹配、到期扫描与调度循环。"""

from __future__ import annotations

import asyncio
import contextlib
from collections import deque
from collections.abc import Awaitable, Callable, Mapping
from datetime import UTC, datetime
from typing import cast
from weakref import WeakValueDictionary

from pydantic import JsonValue

from ello.core.database import Database, utc
from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import log
from ello.models import BotRow, WorkflowOverlapPolicy, WorkflowRow, WorkflowRunSource, WorkflowTriggerKind
from ello.tracing.context import get_current_trace_context
from ello_agent.errors import ElloError

from .models import QueuedTrigger, TriggerEventResponse, TriggerWorkflowResponse, run_to_view
from .repository import WorkflowRepository, WorkflowRunRepository
from .runner import WorkflowRunner
from .schedule import compute_next_fire_at, matches_event_pattern, validate_event_pattern

type ComplianceGuard = Callable[[WorkflowRow, BotRow], Awaitable[None]]
type DrainingCheck = Callable[[], bool]

_SCHEDULE_GUARD_ERRORS = (
    ElloError,
    RuntimeError,
    OSError,
    ValueError,
    TypeError,
    LookupError,
)


class WorkflowTriggerCoordinator:
    """负责工作流的手动/事件/定时触发、Per-Workflow 重叠控制与后台调度循环。"""

    def __init__(
        self,
        *,
        db: Database,
        wf_repo: WorkflowRepository,
        run_repo: WorkflowRunRepository,
        runner: WorkflowRunner,
        task_registry: RunTaskRegistry,
        enforce_compliance: ComplianceGuard,
        is_draining: DrainingCheck,
        poll_interval_s: float,
        on_scheduler_tick: Callable[[], Awaitable[object]] | None = None,
    ) -> None:
        self._db = db
        self._wf_repo = wf_repo
        self._run_repo = run_repo
        self._runner = runner
        self._task_registry = task_registry
        self._enforce_compliance = enforce_compliance
        self._is_draining = is_draining
        self._poll_interval_s = poll_interval_s
        self._on_scheduler_tick = on_scheduler_tick

        self._wf_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()
        self._active_runs: dict[str, set[str]] = {}
        self._queued_runs: dict[str, deque[QueuedTrigger]] = {}
        self._wake_event = asyncio.Event()
        self._scheduler_task: asyncio.Task[None] | None = None

    @property
    def is_running(self) -> bool:
        """异步调度循环是否处于运行状态。"""
        return self._scheduler_task is not None and not self._scheduler_task.done()

    @property
    def scheduler_task(self) -> asyncio.Task[None] | None:
        """当前调度循环协程任务句柄。"""
        return self._scheduler_task

    def wake(self) -> None:
        """唤醒调度循环以立即重新评估下一次到期时间。"""
        self._wake_event.set()

    def clear_queued(self, workflow_id: str) -> None:
        """清理被删除工作流的内存排队触发记录。"""
        self._queued_runs.pop(workflow_id, None)

    def _lock_for(self, workflow_id: str) -> asyncio.Lock:
        lock = self._wf_locks.get(workflow_id)
        if lock is None:
            lock = asyncio.Lock()
            self._wf_locks[workflow_id] = lock
        return lock

    def start(self) -> asyncio.Task[None]:
        """启动受 `RunTaskRegistry` 托管的异步调度循环（幂等）。"""
        if self._scheduler_task is not None and not self._scheduler_task.done():
            return self._scheduler_task
        self._scheduler_task = self._task_registry.spawn_background("workflow-scheduler", self._scheduler_loop())
        return self._scheduler_task

    async def stop(self) -> None:
        """优雅停止调度循环并等待其退出。"""
        self._wake_event.set()
        task = self._scheduler_task
        self._scheduler_task = None
        if task is not None and not task.done():
            task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await task

    async def trigger_workflow(
        self,
        workflow_id: str,
        *,
        source: WorkflowRunSource = "manual",
        event_name: str | None = None,
        event_payload: Mapping[str, JsonValue] | None = None,
        override_prompt: str | None = None,
    ) -> TriggerWorkflowResponse:
        """异步触发工作流：立即落盘 `workflow_runs(status='queued')` 并按 `overlap_policy` 派发或跳过。"""
        if self._is_draining():
            raise ServerDrainingError()
        wf = await self._wf_repo.get(workflow_id)
        if wf is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        bot = await self._wf_repo.get_bot(wf.bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=wf.bot_id)
        await self._enforce_compliance(wf, bot)

        overlap = cast(WorkflowOverlapPolicy, wf.overlap_policy)
        payload_copy: dict[str, JsonValue] = dict(event_payload) if event_payload is not None else {}

        async with self._lock_for(workflow_id):
            active = self._active_runs.setdefault(workflow_id, set())
            if active and overlap == "skip":
                active_id = next(iter(active))
                return TriggerWorkflowResponse(
                    workflow_id=workflow_id,
                    workflow_run_id=None,
                    session_id=None,
                    status=None,
                    accepted=False,
                    disposition="skipped_overlap",
                    active_workflow_run_id=active_id,
                )

            run_row = await self._run_repo.create(
                workflow_id=workflow_id,
                trigger_source=source,
                status="queued",
            )
            self._runner.emit_run_global(wf.bot_id, run_to_view(run_row), op="created")

            ambient_trace = get_current_trace_context()
            trigger = QueuedTrigger(
                workflow_id=workflow_id,
                workflow_run_id=run_row.id,
                trigger_source=source,
                event_name=event_name,
                event_payload=payload_copy,
                override_prompt=override_prompt,
                traceparent=ambient_trace.traceparent if ambient_trace is not None else None,
                tracestate=ambient_trace.tracestate if ambient_trace is not None else None,
            )
            if active and overlap == "queue":
                self._queued_runs.setdefault(workflow_id, deque()).append(trigger)
            else:
                active.add(run_row.id)
                self._spawn_execution(trigger)

            return TriggerWorkflowResponse(
                workflow_id=workflow_id,
                workflow_run_id=run_row.id,
                session_id=run_row.session_id,
                status="queued",
                accepted=True,
                disposition="queued",
            )

    async def trigger_event(
        self,
        event_name: str,
        *,
        payload: Mapping[str, JsonValue] | None = None,
    ) -> TriggerEventResponse:
        """按事件名匹配全部已启用 `trigger_kind='event'` 工作流并逐一异步派发。"""
        if self._is_draining():
            raise ServerDrainingError()
        normalized = validate_event_pattern(event_name)
        candidates = await self._wf_repo.list_enabled_event_workflows()

        triggered: list[TriggerWorkflowResponse] = []
        for wf in candidates:
            if wf.schedule_expr and matches_event_pattern(wf.schedule_expr, normalized):
                res = await self.trigger_workflow(
                    wf.id,
                    source="event",
                    event_name=normalized,
                    event_payload=payload,
                )
                triggered.append(res)

        return TriggerEventResponse(
            event_name=normalized,
            matched_count=len(triggered),
            triggered=tuple(triggered),
        )

    async def tick_due(self) -> list[TriggerWorkflowResponse]:
        """扫描已到期的 `cron`/`interval` 工作流，原子推进 `next_fire_at` 并按规则异步派发。"""
        if self._is_draining():
            return []
        now_dt = self._db.clock()
        due_rows = await self._wf_repo.list_due(now=utc(now_dt), limit=100)
        results: list[TriggerWorkflowResponse] = []
        for wf in due_rows:
            next_dt = compute_next_fire_at(
                trigger_kind=cast(WorkflowTriggerKind, wf.trigger_kind),
                schedule_expr=wf.schedule_expr,
                timezone=wf.timezone,
                after=now_dt,
                enabled=bool(wf.enabled),
            )
            await self._runner.update_workflow_runtime_fields(
                wf.id,
                bot_id=wf.bot_id,
                next_fire_at=utc(next_dt) if next_dt is not None else None,
            )
            bot = await self._wf_repo.get_bot(wf.bot_id)
            if bot is None or bot.enabled == 0 or bot.paused == 1 or bot.archived_at is not None:
                continue
            try:
                res = await self.trigger_workflow(wf.id, source="schedule")
            except ServerDrainingError:
                break
            except _SCHEDULE_GUARD_ERRORS as exc:
                log.warning(
                    "到期工作流触发被拦截",
                    event_name="workflow_schedule_trigger_blocked",
                    workflow_id=wf.id,
                    error=str(exc),
                )
                await self._runner.record_inbox_failure(
                    bot_id=wf.bot_id,
                    ref_id=wf.id,
                    title=f"Workflow '{wf.name}' blocked at schedule trigger",
                    error_code=getattr(exc, "error_code", "WORKFLOW_SCHEDULE_ERROR"),
                    error_message=str(exc),
                    harness_id=bot.default_harness_id,
                    retryable=False,
                )
                continue
            results.append(res)
        return results

    async def _scheduler_loop(self) -> None:
        """持续扫描到期工作流与超时 `OnceWait` 并按最近触发时间自适应休眠。"""
        while not self._is_draining():
            if self._on_scheduler_tick is not None:
                with contextlib.suppress(*_SCHEDULE_GUARD_ERRORS):
                    await self._on_scheduler_tick()
            await self.tick_due()
            sleep_s = await self._compute_sleep_seconds()
            self._wake_event.clear()
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(self._wake_event.wait(), timeout=sleep_s)

    async def _compute_sleep_seconds(self) -> float:
        """根据最早到期工作流计算下一轮休眠秒数。"""
        earliest = await self._wf_repo.earliest_next_fire_at()
        if not earliest:
            return self._poll_interval_s
        try:
            due_dt = datetime.fromisoformat(earliest.replace("Z", "+00:00"))
        except ValueError:
            return self._poll_interval_s
        now_dt = self._db.clock()
        now_utc = now_dt.astimezone(UTC) if now_dt.tzinfo is not None else now_dt.replace(tzinfo=UTC)
        delta = (due_dt - now_utc).total_seconds()
        if delta <= 0:
            return 0.01
        return min(self._poll_interval_s, delta)

    def _spawn_execution(self, trigger: QueuedTrigger) -> None:
        """在任务注册表下派发单次工作流后台执行协程。"""
        self._task_registry.spawn_background(
            f"workflow-run:{trigger.workflow_run_id}",
            self._run_lifecycle(trigger),
        )

    async def _run_lifecycle(self, trigger: QueuedTrigger) -> None:
        """包裹单次执行并在结束时释放活跃槽、推进排队队列。"""
        try:
            await self._runner.execute_run(trigger)
        finally:
            await self._release_and_drain_queue(trigger.workflow_id, trigger.workflow_run_id)

    async def _release_and_drain_queue(self, workflow_id: str, workflow_run_id: str) -> None:
        """释放已结束的运行槽位并拉起同工作流的下一条排队触发。"""
        async with self._lock_for(workflow_id):
            active = self._active_runs.get(workflow_id)
            if active is not None:
                active.discard(workflow_run_id)
                if not active:
                    self._active_runs.pop(workflow_id, None)
            if self._is_draining():
                return
            queue = self._queued_runs.get(workflow_id)
            if queue and workflow_id not in self._active_runs:
                next_trigger = queue.popleft()
                if not queue:
                    self._queued_runs.pop(workflow_id, None)
                self._active_runs.setdefault(workflow_id, set()).add(next_trigger.workflow_run_id)
                self._spawn_execution(next_trigger)


__all__ = ["WorkflowTriggerCoordinator"]
