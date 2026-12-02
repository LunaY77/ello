# pyright: strict
"""Swarm 任务派发、改派与原子 Fencing Token 校验核心领域服务。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence

from loguru import logger
from pydantic import JsonValue

from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotMessageRow, SwarmDispatchRow, SwarmTaskRow
from ello.db.v2_schema import ID_PREFIX_SWARM, SwarmTaskStatus, generate_id
from ello.realtime.global_bus import (
    BotMessageEventPayload,
    DeltaOp,
    SwarmDispatchUpdatedPayload,
    SwarmTaskUpdatedPayload,
)
from ello.realtime.hub import RealtimeHub
from ello.repositories.v2 import (
    TERMINAL_SWARM_TASK_STATUSES,
    UNSET,
    BotMessageRepository,
    SwarmDispatchRepository,
    SwarmTaskRepository,
)
from ello.services.runs import RunInputItem, RunScheduler
from ello.tracing.context import get_current_trace_context, normalize_tracestate, parse_traceparent

from .errors import (
    StaleDispatchError,
    SwarmInvalidStateError,
    SwarmScopeError,
    SwarmTargetNotFoundError,
)
from .models import (
    SwarmDispatchView,
    SwarmSpawnResult,
    SwarmSpawnSpec,
    SwarmStatusSnapshot,
    SwarmTaskView,
    parse_json_object,
    row_to_dispatch_view,
    row_to_task_view,
)
from .routing import ScopedBotRouter


def _resolve_outbound_trace(
    traceparent: str | None,
    tracestate: str | None,
) -> tuple[str | None, str | None]:
    if traceparent and traceparent.strip():
        parsed = parse_traceparent(traceparent, tracestate=tracestate)
        if parsed is not None:
            return parsed.traceparent, parsed.tracestate
        return traceparent.strip(), normalize_tracestate(tracestate)
    active = get_current_trace_context()
    if active is not None:
        return active.traceparent, normalize_tracestate(tracestate) or active.tracestate
    return None, normalize_tracestate(tracestate)


def _format_task_dispatch_input(task: SwarmTaskRow, dispatch: SwarmDispatchRow) -> RunInputItem:
    spec_text = json.dumps(parse_json_object(task.spec_json), ensure_ascii=False)
    lines = [
        f"[swarm:task] task_id={task.id} dispatch_id={dispatch.id} attempt={dispatch.attempt} swarm_id={task.swarm_id}",
        f"Title: {task.title}",
        f"Spec: {spec_text}",
        f"Complete with: ello swarm complete --task {task.id} --dispatch {dispatch.id} --result-json '<json>' --json",
    ]
    return RunInputItem(
        input_id=f"sdsp:{dispatch.id}",
        text="\n".join(lines),
        source_kind="swarm",
    )


class SwarmService:
    """管理 Swarm 任务全生命周期、改派与原子 `active_dispatch_id` Fencing 铁律。"""

    def __init__(
        self,
        *,
        db: V2Database,
        scheduler: RunScheduler,
        realtime: RealtimeHub,
        router: ScopedBotRouter | None = None,
    ) -> None:
        self._db = db
        self._scheduler = scheduler
        self._realtime = realtime
        self._router = router if router is not None else ScopedBotRouter(db, journal=scheduler.journal)
        self._task_repo = SwarmTaskRepository(db)
        self._dispatch_repo = SwarmDispatchRepository(db)
        self._msg_repo = BotMessageRepository(db)

    async def spawn_task(
        self,
        *,
        coordinator_session_id: str,
        coordinator_bot_id: str,
        to: str,
        title: str,
        swarm_id: str | None = None,
        spec: Mapping[str, JsonValue] | None = None,
        worktree_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> SwarmSpawnResult:
        """创建 Swarm 任务与首条派发记录，写入任务信件并按 Per-Harness 配额调度执行。"""
        resolved_swarm = await self._resolve_caller_swarm_id(
            coordinator_session_id,
            explicit_swarm_id=swarm_id,
            create_if_missing=True,
        )
        target = await self._router.resolve(
            swarm_id=resolved_swarm,
            target=to,
            caller_session_id=coordinator_session_id,
            worktree_id=worktree_id,
        )
        resolved_traceparent, resolved_tracestate = _resolve_outbound_trace(traceparent, tracestate)
        task_row, dispatch_row = await self._task_repo.create_task_with_dispatch(
            swarm_id=resolved_swarm,
            coordinator_session_id=coordinator_session_id,
            title=title,
            assigned_bot_id=target.bot_id,
            assigned_session_id=target.session_id,
            spec=spec,
            worktree_id=worktree_id,
            traceparent=resolved_traceparent,
            tracestate=resolved_tracestate,
        )
        msg_row = await self._msg_repo.create(
            swarm_id=resolved_swarm,
            from_session_id=coordinator_session_id,
            from_bot_id=coordinator_bot_id,
            to_session_id=target.session_id,
            to_bot_id=target.bot_id,
            kind="task",
            payload={
                "task_id": task_row.id,
                "dispatch_id": dispatch_row.id,
                "title": title,
                "spec": dict(spec) if spec is not None else {},
            },
            dispatch_id=dispatch_row.id,
            status="pending",
            traceparent=resolved_traceparent,
            tracestate=resolved_tracestate,
        )

        self._publish_task_event(task_row, op="created")
        self._publish_dispatch_event(dispatch_row, swarm_id=resolved_swarm, op="created")
        self._publish_message_created(msg_row)

        woke_run_id, disposition, dispatch_row = await self._dispatch_to_scheduler(
            task_row,
            dispatch_row,
            dispatch_run=dispatch_run,
        )
        if woke_run_id is not None:
            await self._msg_repo.mark_delivered([msg_row.id])

        logger.info(
            "Swarm 已派发任务 task_id={} dispatch_id={} swarm_id={} target_bot={} target_session={} disposition={}",
            task_row.id,
            dispatch_row.id,
            resolved_swarm,
            target.bot_id,
            target.session_id,
            disposition,
        )
        return SwarmSpawnResult(
            task=row_to_task_view(task_row, redactor=self._realtime.redactor),
            dispatch=row_to_dispatch_view(dispatch_row),
            target=target,
            woke_run_id=woke_run_id,
            delivery_disposition=disposition,
        )

    async def spawn_batch(
        self,
        *,
        coordinator_session_id: str,
        coordinator_bot_id: str,
        items: Sequence[SwarmSpawnSpec],
        swarm_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> list[SwarmSpawnResult]:
        """批量扇出多个 Swarm 任务（共用同一 `swarm_id` 并统一受 `RunScheduler` Per-Harness 限流保护）。"""
        if not items:
            return []
        resolved_swarm = await self._resolve_caller_swarm_id(
            coordinator_session_id,
            explicit_swarm_id=swarm_id,
            create_if_missing=True,
        )
        results: list[SwarmSpawnResult] = []
        for item in items:
            spawned = await self.spawn_task(
                coordinator_session_id=coordinator_session_id,
                coordinator_bot_id=coordinator_bot_id,
                to=item.to,
                title=item.title,
                swarm_id=resolved_swarm,
                spec=item.spec,
                worktree_id=item.worktree_id,
                traceparent=traceparent,
                tracestate=tracestate,
                dispatch_run=dispatch_run,
            )
            results.append(spawned)
        return results

    async def get_status(
        self,
        *,
        swarm_id: str | None,
        caller_session_id: str | None = None,
        status: SwarmTaskStatus | None = None,
        limit: int = 100,
    ) -> SwarmStatusSnapshot:
        """查询指定 Swarm 的任务与派发汇总视图。"""
        resolved_swarm = swarm_id
        if resolved_swarm is None and caller_session_id is not None:
            resolved_swarm = await self._task_repo.find_swarm_id_for_session(caller_session_id)
        if resolved_swarm is None:
            return SwarmStatusSnapshot(swarm_id="", tasks=[], dispatches=[], counts_by_status={})

        if caller_session_id is not None:
            bound = await self._task_repo.find_swarm_id_for_session(caller_session_id)
            if bound is not None and bound != resolved_swarm:
                raise SwarmScopeError(
                    f"Session '{caller_session_id}' belongs to swarm '{bound}', cannot inspect '{resolved_swarm}'.",
                    details={"session_id": caller_session_id, "bound_swarm_id": bound, "swarm_id": resolved_swarm},
                )

        task_rows = await self._task_repo.list_by_swarm(resolved_swarm, status=status, limit=limit)
        dispatch_rows = await self._dispatch_repo.list_by_swarm(resolved_swarm, limit=limit)
        counts: dict[str, int] = {}
        for row in task_rows:
            counts[row.status] = counts.get(row.status, 0) + 1
        return SwarmStatusSnapshot(
            swarm_id=resolved_swarm,
            tasks=[row_to_task_view(r, redactor=self._realtime.redactor) for r in task_rows],
            dispatches=[row_to_dispatch_view(r) for r in dispatch_rows],
            counts_by_status=counts,
        )

    async def reassign_task(
        self,
        *,
        task_id: str,
        to: str,
        caller_session_id: str,
        caller_bot_id: str,
        expected_swarm_id: str | None = None,
        worktree_id: str | None = None,
        reason: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> SwarmSpawnResult:
        """原子改派任务：将原派发标为 `stale`，递增 `attempt` 切换 `active_dispatch_id` 并调度新 Worker。"""
        existing = await self._task_repo.get(task_id)
        if existing is None:
            raise SwarmTargetNotFoundError(entity="swarm_task", target=task_id)

        await self._verify_task_mutation_scope(
            existing,
            caller_session_id=caller_session_id,
            expected_swarm_id=expected_swarm_id,
        )
        if existing.status in TERMINAL_SWARM_TASK_STATUSES:
            raise SwarmInvalidStateError(
                f"Task '{task_id}' is already in terminal status '{existing.status}' and cannot be reassigned.",
                details={"task_id": task_id, "status": existing.status},
            )

        target = await self._router.resolve(
            swarm_id=existing.swarm_id,
            target=to,
            caller_session_id=caller_session_id,
            worktree_id=worktree_id if worktree_id is not None else existing.worktree_id,
        )
        resolved_traceparent, resolved_tracestate = _resolve_outbound_trace(traceparent, tracestate)
        task_row, new_dispatch, prev_dispatch = await self._task_repo.reassign_task(
            task_id,
            new_bot_id=target.bot_id,
            new_session_id=target.session_id,
            worktree_id=worktree_id if worktree_id is not None else UNSET,
            traceparent=resolved_traceparent,
            tracestate=resolved_tracestate,
        )
        msg_row = await self._msg_repo.create(
            swarm_id=task_row.swarm_id,
            from_session_id=caller_session_id,
            from_bot_id=caller_bot_id,
            to_session_id=target.session_id,
            to_bot_id=target.bot_id,
            kind="handoff",
            payload={
                "task_id": task_row.id,
                "dispatch_id": new_dispatch.id,
                "previous_dispatch_id": prev_dispatch.id if prev_dispatch is not None else None,
                "reason": reason or "",
            },
            dispatch_id=new_dispatch.id,
            status="pending",
            traceparent=resolved_traceparent,
            tracestate=resolved_tracestate,
        )

        if prev_dispatch is not None:
            self._publish_dispatch_event(prev_dispatch, swarm_id=task_row.swarm_id, op="updated")
        self._publish_dispatch_event(new_dispatch, swarm_id=task_row.swarm_id, op="created")
        self._publish_task_event(task_row, op="updated")
        self._publish_message_created(msg_row)

        woke_run_id, disposition, new_dispatch = await self._dispatch_to_scheduler(
            task_row,
            new_dispatch,
            dispatch_run=dispatch_run,
        )
        if woke_run_id is not None:
            await self._msg_repo.mark_delivered([msg_row.id])

        logger.info(
            "Swarm 已改派任务 task_id={} prev_dispatch={} new_dispatch={} attempt={} target_bot={}",
            task_row.id,
            prev_dispatch.id if prev_dispatch is not None else None,
            new_dispatch.id,
            new_dispatch.attempt,
            target.bot_id,
        )
        return SwarmSpawnResult(
            task=row_to_task_view(task_row, redactor=self._realtime.redactor),
            dispatch=row_to_dispatch_view(new_dispatch),
            target=target,
            woke_run_id=woke_run_id,
            delivery_disposition=disposition,
        )

    async def complete_task(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None = None,
        result: Mapping[str, JsonValue] | None = None,
        expected_swarm_id: str | None = None,
    ) -> tuple[SwarmTaskView, SwarmDispatchView]:
        """原子 Fencing 校验并完成任务；过期 `dispatch_id` 抛出 `StaleDispatchError`（409）。"""
        return await self._report_fenced_status(
            task_id=task_id,
            dispatch_id=dispatch_id,
            new_status="completed",
            caller_session_id=caller_session_id,
            caller_bot_id=caller_bot_id,
            caller_dispatch_id=caller_dispatch_id,
            result=result,
            expected_swarm_id=expected_swarm_id,
        )

    async def fail_task(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None = None,
        result: Mapping[str, JsonValue] | None = None,
        expected_swarm_id: str | None = None,
    ) -> tuple[SwarmTaskView, SwarmDispatchView]:
        """原子 Fencing 校验并标记任务失败；过期 `dispatch_id` 抛出 `StaleDispatchError`（409）。"""
        return await self._report_fenced_status(
            task_id=task_id,
            dispatch_id=dispatch_id,
            new_status="failed",
            caller_session_id=caller_session_id,
            caller_bot_id=caller_bot_id,
            caller_dispatch_id=caller_dispatch_id,
            result=result,
            expected_swarm_id=expected_swarm_id,
        )

    async def update_progress(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        status: SwarmTaskStatus,
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None = None,
        result: Mapping[str, JsonValue] | None = None,
        expected_swarm_id: str | None = None,
    ) -> tuple[SwarmTaskView, SwarmDispatchView]:
        """原子 Fencing 校验并上报任务进度/阻塞/终态；过期 `dispatch_id` 抛出 `StaleDispatchError`（409）。"""
        return await self._report_fenced_status(
            task_id=task_id,
            dispatch_id=dispatch_id,
            new_status=status,
            caller_session_id=caller_session_id,
            caller_bot_id=caller_bot_id,
            caller_dispatch_id=caller_dispatch_id,
            result=result,
            expected_swarm_id=expected_swarm_id,
        )

    async def list_tasks(
        self,
        swarm_id: str,
        *,
        status: SwarmTaskStatus | None = None,
        limit: int = 50,
        offset: int = 0,
    ) -> list[SwarmTaskView]:
        """只读分页查询指定 Swarm 的脱敏任务列表（供 `/v1/swarms/{swarm_id}/tasks`）。"""
        rows = await self._task_repo.list_by_swarm(swarm_id, status=status, limit=limit, offset=offset)
        return [row_to_task_view(r, redactor=self._realtime.redactor) for r in rows]

    async def _report_fenced_status(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        new_status: SwarmTaskStatus,
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None,
        result: Mapping[str, JsonValue] | None,
        expected_swarm_id: str | None,
    ) -> tuple[SwarmTaskView, SwarmDispatchView]:
        if caller_dispatch_id is not None and caller_dispatch_id != dispatch_id:
            logger.warning(
                "拒绝冒充他人 dispatch_id 写回任务 task_id={} caller_dispatch={} requested_dispatch={}",
                task_id,
                caller_dispatch_id,
                dispatch_id,
            )
            raise SwarmScopeError(
                f"Run token is scoped to dispatch '{caller_dispatch_id}', cannot report for '{dispatch_id}'.",
                details={
                    "task_id": task_id,
                    "caller_dispatch_id": caller_dispatch_id,
                    "requested_dispatch_id": dispatch_id,
                },
            )

        existing_task = await self._task_repo.get(task_id)
        if existing_task is None:
            raise SwarmTargetNotFoundError(entity="swarm_task", target=task_id)

        if expected_swarm_id is not None and existing_task.swarm_id != expected_swarm_id:
            raise SwarmScopeError(
                f"Task '{task_id}' belongs to swarm '{existing_task.swarm_id}', not '{expected_swarm_id}'.",
                details={"task_id": task_id, "task_swarm_id": existing_task.swarm_id},
            )

        existing_dispatch = await self._dispatch_repo.get(dispatch_id)
        if existing_dispatch is not None and existing_dispatch.task_id == task_id:
            is_owner = existing_dispatch.bot_id == caller_bot_id and existing_dispatch.session_id == caller_session_id
            is_coordinator = existing_task.coordinator_session_id == caller_session_id
            if not is_owner and not is_coordinator:
                logger.warning(
                    "拒绝非归属 Worker 写回任务 task_id={} dispatch_id={} caller_bot={} caller_session={}",
                    task_id,
                    dispatch_id,
                    caller_bot_id,
                    caller_session_id,
                )
                raise SwarmScopeError(
                    f"Caller session '{caller_session_id}' is not authorized to report dispatch '{dispatch_id}'.",
                    details={"task_id": task_id, "dispatch_id": dispatch_id, "caller_session_id": caller_session_id},
                )

        try:
            outcome = await self._task_repo.fenced_update_task(
                task_id,
                dispatch_id=dispatch_id,
                new_status=new_status,
                result=result,
            )
        except ResourceNotFoundError as exc:
            raise SwarmTargetNotFoundError(entity="swarm_task", target=task_id) from exc

        if not outcome.applied or outcome.dispatch is None:
            if outcome.dispatch is not None:
                self._publish_dispatch_event(outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
            logger.warning(
                "原子 Fencing 拒收过期 dispatch 回报 task_id={} stale_dispatch={} active_dispatch={}",
                task_id,
                dispatch_id,
                outcome.active_dispatch_id,
            )
            raise StaleDispatchError(
                task_id=task_id,
                dispatch_id=dispatch_id,
                active_dispatch_id=outcome.active_dispatch_id,
            )

        self._publish_task_event(outcome.task, op="updated")
        self._publish_dispatch_event(outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
        logger.info(
            "Swarm 任务 Fencing 写回成功 task_id={} dispatch_id={} status={} revision={}",
            outcome.task.id,
            outcome.dispatch.id,
            outcome.task.status,
            outcome.task.revision,
        )
        return (
            row_to_task_view(outcome.task, redactor=self._realtime.redactor),
            row_to_dispatch_view(outcome.dispatch),
        )

    async def _dispatch_to_scheduler(
        self,
        task_row: SwarmTaskRow,
        dispatch_row: SwarmDispatchRow,
        *,
        dispatch_run: bool,
    ) -> tuple[str | None, str | None, SwarmDispatchRow]:
        if not dispatch_run:
            return None, "skipped", dispatch_row
        input_item = _format_task_dispatch_input(task_row, dispatch_row)
        try:
            submission = await self._scheduler.submit_message(
                dispatch_row.session_id,
                input_item,
                delivery_mode="auto",
                trigger_kind="delegation",
                traceparent=dispatch_row.traceparent,
                tracestate=dispatch_row.tracestate,
                swarm_id=task_row.swarm_id,
                dispatch_id=dispatch_row.id,
            )
        except ServerDrainingError:
            logger.warning("服务排水中，Swarm 派发暂缓调度 task_id={} dispatch_id={}", task_row.id, dispatch_row.id)
            return None, "deferred_draining", dispatch_row

        if submission.run_id is not None:
            dispatch_row = await self._dispatch_repo.attach_run(dispatch_row.id, submission.run_id)
        return submission.run_id, submission.disposition, dispatch_row

    async def _resolve_caller_swarm_id(
        self,
        caller_session_id: str,
        *,
        explicit_swarm_id: str | None,
        create_if_missing: bool,
    ) -> str:
        bound = await self._task_repo.find_swarm_id_for_session(caller_session_id)
        if explicit_swarm_id is not None:
            if bound is not None and bound != explicit_swarm_id:
                raise SwarmScopeError(
                    f"Session '{caller_session_id}' belongs to swarm '{bound}', cannot write to '{explicit_swarm_id}'.",
                    details={
                        "session_id": caller_session_id,
                        "bound_swarm_id": bound,
                        "requested_swarm_id": explicit_swarm_id,
                    },
                )
            return explicit_swarm_id
        if bound is not None:
            return bound
        if create_if_missing:
            return generate_id(ID_PREFIX_SWARM)
        raise SwarmTargetNotFoundError(entity="swarm", target=caller_session_id)

    async def _verify_task_mutation_scope(
        self,
        task: SwarmTaskRow,
        *,
        caller_session_id: str,
        expected_swarm_id: str | None,
    ) -> None:
        if expected_swarm_id is not None and task.swarm_id != expected_swarm_id:
            raise SwarmScopeError(
                f"Task '{task.id}' belongs to swarm '{task.swarm_id}', not '{expected_swarm_id}'.",
                details={"task_id": task.id, "task_swarm_id": task.swarm_id},
            )
        if task.coordinator_session_id == caller_session_id:
            return
        caller_swarm = await self._task_repo.find_swarm_id_for_session(caller_session_id)
        if caller_swarm != task.swarm_id:
            raise SwarmScopeError(
                f"Session '{caller_session_id}' does not belong to swarm '{task.swarm_id}'.",
                details={"task_id": task.id, "caller_session_id": caller_session_id, "task_swarm_id": task.swarm_id},
            )

    def _publish_task_event(self, row: SwarmTaskRow, *, op: DeltaOp) -> None:
        if self._realtime.is_closed:
            return
        self._realtime.publish_swarm_task_updated(
            SwarmTaskUpdatedPayload(
                task_id=row.id,
                swarm_id=row.swarm_id,
                coordinator_session_id=row.coordinator_session_id,
                title=row.title,
                status=row.status,
                active_dispatch_id=row.active_dispatch_id,
                assigned_bot_id=row.assigned_bot_id,
                assigned_session_id=row.assigned_session_id,
                worktree_id=row.worktree_id,
                result=parse_json_object(row.result_json) if row.result_json is not None else None,
                revision=row.revision,
            ),
            op=op,
        )

    def _publish_dispatch_event(self, row: SwarmDispatchRow, *, swarm_id: str, op: DeltaOp) -> None:
        if self._realtime.is_closed:
            return
        self._realtime.publish_swarm_dispatch_updated(
            SwarmDispatchUpdatedPayload(
                dispatch_id=row.id,
                task_id=row.task_id,
                swarm_id=swarm_id,
                run_id=row.run_id,
                session_id=row.session_id,
                bot_id=row.bot_id,
                attempt=row.attempt,
                status=row.status,
            ),
            op=op,
        )

    def _publish_message_created(self, row: BotMessageRow) -> None:
        if self._realtime.is_closed:
            return
        self._realtime.publish_bot_message_created(
            BotMessageEventPayload(
                message_id=row.id,
                swarm_id=row.swarm_id,
                from_bot_id=row.from_bot_id,
                from_session_id=row.from_session_id,
                to_bot_id=row.to_bot_id,
                to_session_id=row.to_session_id,
                thread_id=row.thread_id,
                reply_to_msg_id=row.reply_to_msg_id,
                kind=row.kind,
                status=row.status,
                dispatch_id=row.dispatch_id,
                payload=parse_json_object(row.payload_json),
            )
        )


__all__ = ["SwarmService"]
