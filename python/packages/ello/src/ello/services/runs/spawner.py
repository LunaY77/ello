# pyright: strict
"""托管 Run 派发器：负责会话恢复校验、Harness 切换消费、并发任务托管与退出后队列排空。"""

from __future__ import annotations

import asyncio
from collections.abc import Callable
from typing import cast

from sqlalchemy import select

from ello.core.errors import ResourceNotFoundError, RunActiveError, ServerDrainingError
from ello.core.lifespan import RunTaskRegistry
from ello.models import RunRow, SessionRow, SwarmDispatchRow, SwarmTaskRow, WorkItemRow
from ello.models.enums import RunTriggerKind
from ello.services.realtime.session_bus import HarnessId
from ello.services.sessions.node_repository import SessionRewindRepository
from ello.services.sessions.repository import SessionRepository
from ello.tracing.context import W3CTraceContext

from .errors import SessionOperationError
from .executor import RunExecutor
from .ports import BACKGROUND_TRIGGER_KINDS, PRIORITY_INTERACTIVE, RunInputItem
from .queue_ops import RunQueueCoordinator
from .recovery import RunRecoveryService
from .repository import RunQueueRepository, RunRepository
from .state import ActiveRun, as_harness_id, resolve_parent_trace_context
from .threads import HarnessThreadManager


class RunSpawner:
    """负责单次 Run 托管派发、会话中断恢复编排与退出后队列排空。"""

    def __init__(
        self,
        *,
        task_registry: RunTaskRegistry,
        session_repo: SessionRepository,
        rewind_repo: SessionRewindRepository,
        run_repo: RunRepository,
        queue_repo: RunQueueRepository,
        threads: HarnessThreadManager,
        recovery: RunRecoveryService,
        executor: RunExecutor,
        queue_ops: RunQueueCoordinator,
        active_by_session: dict[str, ActiveRun],
        active_by_run: dict[str, ActiveRun],
        session_lock: Callable[[str], asyncio.Lock],
        publish_run_state: Callable[[str, HarnessId, str, str], None],
    ) -> None:
        self._task_registry = task_registry
        self._session_repo = session_repo
        self._rewind_repo = rewind_repo
        self._run_repo = run_repo
        self._queue_repo = queue_repo
        self._threads = threads
        self._recovery = recovery
        self._executor = executor
        self._queue_ops = queue_ops
        self._active_by_session = active_by_session
        self._active_by_run = active_by_run
        self._session_lock = session_lock
        self._publish_run_state = publish_run_state

    def assert_accepting(self) -> None:
        """停机排水期间拒绝受理新 Run。"""
        if self._task_registry.is_draining:
            raise ServerDrainingError()

    async def resume_session(
        self,
        session_id: str,
        *,
        fallback_model: str | None = None,
        allow_in_place_handoff: bool = False,
    ) -> RunRow:
        """一键恢复中断或因 `MODEL_UNAVAILABLE` 失败的会话。"""
        self.assert_accepting()
        async with self._session_lock(session_id):
            session_row = await self._session_repo.get(session_id)
            if session_row is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            if self._active_by_session.get(session_id) is not None:
                raise RunActiveError(f"Session '{session_id}' already has an active run.")
            recent_runs = await self._run_repo.list_by_session(session_id, limit=1)
            pending_items = await self._queue_repo.list_pending(session_id)
            latest_run = recent_runs[0] if recent_runs else None
            recoverable = (
                (latest_run is not None and latest_run.status in {"interrupted", "failed"})
                or bool(pending_items)
                or fallback_model is not None
            )
            if not recoverable:
                raise SessionOperationError(
                    "NO_RECOVERABLE_RUN",
                    f"Session '{session_id}' has no interrupted or failed run to resume.",
                    http_status=409,
                )

            handoff_context: str | None = None
            if fallback_model is not None:
                session_row = await self._recovery.apply_fallback_model(
                    session_row,
                    fallback_model=fallback_model,
                    allow_in_place_handoff=allow_in_place_handoff,
                )
                if allow_in_place_handoff:
                    handoff_context = f"Resumed session after switching model to {fallback_model}."

            inputs: tuple[RunInputItem, ...] = ()
            run_id: str | None = None
            resumed_trigger: RunTriggerKind = "user"
            resumed_swarm_id: str | None = None
            resumed_dispatch_id: str | None = None
            if pending_items:
                consumed, next_input, run_id = await self._queue_ops.consume_queued_item_for_run(
                    session_row, pending_items[0]
                )
                inputs = (next_input,)
                if consumed.swarm_id is not None or consumed.dispatch_id is not None:
                    resumed_swarm_id = consumed.swarm_id
                    resumed_dispatch_id = consumed.dispatch_id
                    resumed_trigger = cast(RunTriggerKind, consumed.trigger_kind or "delegation")

            if resumed_dispatch_id is None:
                active_dispatch = await self._find_active_dispatch_for_session(session_id)
                if active_dispatch is not None:
                    resumed_swarm_id, resumed_dispatch_id = active_dispatch
                    resumed_trigger = "delegation"

            return await self.spawn_managed_run(
                session_row,
                inputs=inputs,
                trigger_kind=resumed_trigger,
                priority=PRIORITY_INTERACTIVE,
                run_id=run_id,
                handoff_context=handoff_context,
                resume_from_interrupted=True,
                swarm_id=resumed_swarm_id,
                dispatch_id=resumed_dispatch_id,
            )

    async def _find_active_dispatch_for_session(self, session_id: str) -> tuple[str, str] | None:
        """反查指定会话当前活跃的 Swarm `(swarm_id, dispatch_id)` 以在重启恢复时保留 Fencing 身份。"""
        async with self._run_repo.db.read_session() as session:
            row = (
                await session.execute(
                    select(SwarmTaskRow.swarm_id, SwarmDispatchRow.id)
                    .join(SwarmTaskRow, SwarmDispatchRow.task_id == SwarmTaskRow.id)
                    .where(
                        SwarmDispatchRow.session_id == session_id,
                        SwarmDispatchRow.status == "running",
                        SwarmTaskRow.status.in_(("ready", "running")),
                    )
                    .order_by(SwarmDispatchRow.started_at.desc(), SwarmDispatchRow.id.desc())
                    .limit(1)
                )
            ).first()
            if row is None:
                return None
            return str(row[0]), str(row[1])

    async def spawn_managed_run(
        self,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        trigger_kind: RunTriggerKind,
        priority: int,
        run_id: str | None = None,
        handoff_context: str | None = None,
        resume_from_interrupted: bool = False,
        traceparent: str | None = None,
        tracestate: str | None = None,
        parent_context: W3CTraceContext | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        infra_retry_count: int = 0,
    ) -> RunRow:
        """消费潜在 Harness 切换、落库 Run 行并向 `RunTaskRegistry` 派发托管执行任务。"""
        self.assert_accepting()
        session_row, switch_context = await self._threads.apply_pending_harness_switch(
            session_row, current_run_id=run_id
        )
        merged_handoff = "\n\n".join(part for part in (switch_context, handoff_context) if part) or None
        fresh_session = await self._session_repo.get(session_row.id) or session_row
        latest_rewinds = await self._rewind_repo.list_for_session(fresh_session.id, limit=1)
        harness_id = as_harness_id(fresh_session.harness_id)
        parent_w3c = resolve_parent_trace_context(
            parent_context=parent_context, traceparent=traceparent, tracestate=tracestate
        )
        cache_break_reason = (
            "harness_switch"
            if switch_context is not None
            else ("fallback_model_handoff" if handoff_context is not None and resume_from_interrupted else None)
        )
        run_row = await self._run_repo.create(
            run_id=run_id,
            session_id=fresh_session.id,
            bot_id=fresh_session.bot_id,
            harness_id=harness_id,
            trigger_kind=trigger_kind,
            status="queued",
            priority=priority,
            trace_id=parent_w3c.trace_id if parent_w3c is not None else None,
            parent_span_id=parent_w3c.span_id if parent_w3c is not None else None,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            timeout_seconds=self._executor.default_timeout_seconds,
            infra_retry_count=infra_retry_count,
        )
        active = ActiveRun(
            run_id=run_row.id,
            session_id=fresh_session.id,
            bot_id=fresh_session.bot_id,
            harness_id=harness_id,
            priority=priority,
            is_background=trigger_kind in BACKGROUND_TRIGGER_KINDS,
            expected_head_node_id=fresh_session.active_head_node_id,
            initial_harness_ref_stale=bool(fresh_session.harness_ref_stale),
            initial_rewind_id=latest_rewinds[0].rewind_id if latest_rewinds else None,
            track_consistency=True,
            parent_trace_context=parent_w3c,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            worktree_id=fresh_session.worktree_id,
            cache_break_reason=cache_break_reason,
        )
        # 登记顺序不变量：必须先写入 _active_by_session/_active_by_run 再 spawn_run，
        # 保证协程立即调度执行时可观测到自身注册项，且同会话并发请求能即时感知活跃 Run；
        # 若 spawn_run 失败（如竞态进入 draining），必须捕获 BaseException 完整回滚索引，
        # 否则该会话将被永久锁死并持续返回 409 RUN_ACTIVE。
        self._active_by_session[fresh_session.id] = active
        self._active_by_run[run_row.id] = active
        self._publish_run_state(fresh_session.id, harness_id, run_row.id, "queued")

        async def _on_cancel() -> None:
            active.drain_queue_on_exit = False
            await self._executor.cancel_active_run(active)

        async def _on_force_kill() -> None:
            if active.handle is not None:
                await active.handle.force_kill()

        try:
            active.task = self._task_registry.spawn_run(
                run_row.id,
                self._executor.execute_run(
                    active,
                    fresh_session,
                    inputs=inputs,
                    handoff_context=merged_handoff,
                    resume_from_interrupted=resume_from_interrupted,
                ),
                on_cancel=_on_cancel,
                on_force_kill=_on_force_kill,
            )
        except BaseException:
            self._active_by_session.pop(fresh_session.id, None)
            self._active_by_run.pop(run_row.id, None)
            raise
        return run_row

    def schedule_queue_drain(self, session_id: str) -> None:
        """在 Run 退出后向 `RunTaskRegistry` 提交后台队列排空协程。"""
        if self._task_registry.is_draining:
            return
        try:
            self._task_registry.spawn_background(f"drain:{session_id}", self._drain_next_queued_item(session_id))
        except ServerDrainingError:
            return

    async def _drain_next_queued_item(self, session_id: str) -> None:
        """在会话锁保护下消费下一条 `queued` 消息并完整恢复 Swarm/Dispatch/Trace 上下文启动新 Run。"""
        async with self._session_lock(session_id):
            if self._task_registry.is_draining or self._active_by_session.get(session_id) is not None:
                return
            session_row = await self._session_repo.get(session_id)
            if session_row is None:
                return
            pending = await self._queue_repo.list_pending(session_id)
            now_iso = self._run_repo.db.now()
            next_item = next(
                (
                    row
                    for row in pending
                    if row.status == "queued" and (row.not_before_at is None or row.not_before_at <= now_iso)
                ),
                None,
            )
            if next_item is None:
                return
            consumed, input_item, run_id = await self._queue_ops.consume_queued_item_for_run(session_row, next_item)
            restored_trigger = cast(RunTriggerKind, consumed.trigger_kind or "user")
            restored_priority = consumed.priority
            inherited_retries = 0
            if consumed.not_before_at is not None:
                inherited_retries = await self._restore_rate_limited_session_state(session_id)
            await self.spawn_managed_run(
                session_row,
                inputs=(input_item,),
                trigger_kind=restored_trigger,
                priority=restored_priority,
                run_id=run_id,
                traceparent=consumed.traceparent,
                tracestate=consumed.tracestate,
                swarm_id=consumed.swarm_id,
                dispatch_id=consumed.dispatch_id,
                infra_retry_count=inherited_retries,
            )

    async def _restore_rate_limited_session_state(self, session_id: str) -> int:
        """延迟限流队列项到期续跑时：继承连续重试计数并将挂起 `WorkItem` 原子切回 `in_progress`。"""
        now = self._run_repo.db.now()
        inherited_retries = 0
        async with self._run_repo.db.uow() as uow:
            prev_run = (
                await uow.session.execute(
                    select(RunRow)
                    .where(RunRow.session_id == session_id)
                    .order_by(RunRow.created_at.desc(), RunRow.id.desc())
                    .limit(1)
                )
            ).scalar_one_or_none()
            if prev_run is not None and prev_run.status == "interrupted":
                inherited_retries = int(prev_run.infra_retry_count or 0)

            waiting_items = list(
                (
                    await uow.session.execute(
                        select(WorkItemRow).where(
                            WorkItemRow.session_id == session_id,
                            WorkItemRow.status == "waiting",
                            WorkItemRow.waiting_note.like("rate limit reset at %"),
                        )
                    )
                )
                .scalars()
                .all()
            )
            for item in waiting_items:
                item.status = "in_progress"
                item.waiting_note = None
                item.revision += 1
                item.updated_at = now
                uow.track(
                    entity="work_item",
                    action="updated",
                    entity_id=item.id,
                    scope={"bot_id": item.owner_bot_id, "session_id": item.session_id},
                    revision=item.revision,
                    patch={"status": "in_progress", "waiting_note": None},
                )
            if waiting_items:
                await uow.session.flush()
        return inherited_retries


__all__ = ["RunSpawner"]
