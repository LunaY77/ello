# pyright: strict
"""Swarm 任务派发、改派与原子 Fencing Token 校验核心领域服务。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import SwarmTaskRow, SwarmTaskStatus
from ello.services.realtime.hub import RealtimeHub
from ello.services.runs import RunScheduler
from ello.services.runs.state import ActiveRun

from .errors import (
    StaleDispatchError,
    SwarmInvalidStateError,
    SwarmScopeError,
    SwarmTargetNotFoundError,
)
from .events import publish_dispatch_event, publish_message_event, publish_task_event, resolve_outbound_trace
from .guard import (
    dispatch_task_to_scheduler,
    resolve_caller_swarm_id,
    verify_dispatch_report_scope,
    verify_task_mutation_scope,
)
from .message_repository import BotMessageRepository, SwarmDispatchRepository, SwarmPeerDirectory
from .models import (
    SwarmDispatchView,
    SwarmSpawnResult,
    SwarmSpawnSpec,
    SwarmStatusSnapshot,
    SwarmTaskView,
    row_to_dispatch_view,
    row_to_task_view,
)
from .routing import ScopedBotRouter
from .task_repository import TERMINAL_SWARM_TASK_STATUSES, UNSET, SwarmTaskRepository
from .wakeup import deliver_mailbox_via_scheduler


class SwarmService:
    """管理 Swarm 任务全生命周期、改派与原子 `active_dispatch_id` Fencing 铁律。"""

    def __init__(
        self,
        *,
        db: Database,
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
        self._peers = SwarmPeerDirectory(db)
        scheduler.set_run_terminal_hook(self.handle_run_terminal)

    async def _hydrate_tasks(self, rows: Sequence[SwarmTaskRow]) -> list[SwarmTaskView]:
        """批量水合任务的 `origin_bot_id/handle`、`assigned_bot_handle` 与 `worktree_branch`。"""
        if not rows:
            return []
        maps = await self._task_repo.load_hydration_maps(rows)
        views: list[SwarmTaskView] = []
        for row in rows:
            origin_bot_id, origin_handle, assigned_handle, wt_branch = maps.resolve(row)
            views.append(
                row_to_task_view(
                    row,
                    redactor=self._realtime.redactor,
                    origin_bot_id=origin_bot_id,
                    origin_bot_handle=origin_handle,
                    assigned_bot_handle=assigned_handle,
                    worktree_branch=wt_branch,
                )
            )
        return views

    async def _hydrate_and_publish_task(self, row: SwarmTaskRow, *, op: str) -> SwarmTaskView:
        """水合单条任务并广播带完整归属/分支字段的 `swarm.task_updated` 事件。"""
        view = (await self._hydrate_tasks((row,)))[0]
        publish_task_event(
            self._realtime,
            row,
            op="created" if op == "created" else "updated",
            origin_bot_id=view.origin_bot_id,
            origin_bot_handle=view.origin_bot_handle,
            assigned_bot_handle=view.assigned_bot_handle,
            worktree_branch=view.worktree_branch,
        )
        return view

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
        resolved_swarm = await resolve_caller_swarm_id(
            self._task_repo,
            coordinator_session_id,
            explicit_swarm_id=swarm_id,
            create_if_missing=True,
        )
        target = await self._router.resolve(
            swarm_id=resolved_swarm,
            target=to,
            caller_session_id=coordinator_session_id,
            worktree_id=worktree_id,
            dedicated_session=True,
            task_title=title,
        )
        resolved_tp, resolved_ts = resolve_outbound_trace(traceparent, tracestate)
        task_row, dispatch_row = await self._task_repo.create_task_with_dispatch(
            swarm_id=resolved_swarm,
            coordinator_session_id=coordinator_session_id,
            origin_bot_id=coordinator_bot_id,
            title=title,
            assigned_bot_id=target.bot_id,
            assigned_session_id=target.session_id,
            spec=spec,
            worktree_id=worktree_id,
            traceparent=resolved_tp,
            tracestate=resolved_ts,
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
            traceparent=resolved_tp,
            tracestate=resolved_ts,
        )

        task_view = await self._hydrate_and_publish_task(task_row, op="created")
        publish_dispatch_event(self._realtime, dispatch_row, swarm_id=resolved_swarm, op="created")
        publish_message_event(self._realtime, msg_row, created=True)

        woke_run_id, disposition, dispatch_row = await dispatch_task_to_scheduler(
            self._scheduler,
            self._dispatch_repo,
            task_row,
            dispatch_row,
            dispatch_run=dispatch_run,
        )
        if woke_run_id is not None:
            await self._msg_repo.mark_delivered([msg_row.id])

        log.info(
            "Swarm 已派发任务",
            event_name="swarm_task_spawned",
            task_id=task_row.id,
            dispatch_id=dispatch_row.id,
            swarm_id=resolved_swarm,
            target_bot_id=target.bot_id,
            target_session_id=target.session_id,
            disposition=disposition,
        )
        return SwarmSpawnResult(
            task=task_view,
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
        resolved_swarm = await resolve_caller_swarm_id(
            self._task_repo,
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
            tasks=await self._hydrate_tasks(task_rows),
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

        await verify_task_mutation_scope(
            self._task_repo,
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
            dedicated_session=True,
            task_title=existing.title,
        )
        resolved_tp, resolved_ts = resolve_outbound_trace(traceparent, tracestate)
        task_row, new_dispatch, prev_dispatch = await self._task_repo.reassign_task(
            task_id,
            new_bot_id=target.bot_id,
            new_session_id=target.session_id,
            worktree_id=worktree_id if worktree_id is not None else UNSET,
            traceparent=resolved_tp,
            tracestate=resolved_ts,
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
            traceparent=resolved_tp,
            tracestate=resolved_ts,
        )

        if prev_dispatch is not None:
            publish_dispatch_event(self._realtime, prev_dispatch, swarm_id=task_row.swarm_id, op="updated")
        publish_dispatch_event(self._realtime, new_dispatch, swarm_id=task_row.swarm_id, op="created")
        task_view = await self._hydrate_and_publish_task(task_row, op="updated")
        publish_message_event(self._realtime, msg_row, created=True)

        woke_run_id, disposition, new_dispatch = await dispatch_task_to_scheduler(
            self._scheduler,
            self._dispatch_repo,
            task_row,
            new_dispatch,
            dispatch_run=dispatch_run,
        )
        if woke_run_id is not None:
            await self._msg_repo.mark_delivered([msg_row.id])

        log.info(
            "Swarm 已改派任务",
            event_name="swarm_task_reassigned",
            task_id=task_row.id,
            prev_dispatch_id=prev_dispatch.id if prev_dispatch is not None else None,
            new_dispatch_id=new_dispatch.id,
            attempt=new_dispatch.attempt,
            target_bot_id=target.bot_id,
        )
        return SwarmSpawnResult(
            task=task_view,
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
        """只读分页查询指定 Swarm 的脱敏任务列表（含归属 Bot 与 Worktree 分支水合）。"""
        rows = await self._task_repo.list_by_swarm(swarm_id, status=status, limit=limit, offset=offset)
        return await self._hydrate_tasks(rows)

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
        """执行作用域鉴权与原子 Fencing 状态写回。"""
        await verify_dispatch_report_scope(
            task_repo=self._task_repo,
            dispatch_repo=self._dispatch_repo,
            task_id=task_id,
            dispatch_id=dispatch_id,
            caller_session_id=caller_session_id,
            caller_bot_id=caller_bot_id,
            caller_dispatch_id=caller_dispatch_id,
            expected_swarm_id=expected_swarm_id,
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
                publish_dispatch_event(self._realtime, outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
            log.warning(
                "原子 Fencing 拒收过期 dispatch 回报",
                event_name="swarm_stale_dispatch_rejected",
                task_id=task_id,
                stale_dispatch_id=dispatch_id,
                active_dispatch_id=outcome.active_dispatch_id,
            )
            raise StaleDispatchError(
                task_id=task_id,
                dispatch_id=dispatch_id,
                active_dispatch_id=outcome.active_dispatch_id,
            )

        task_view = await self._hydrate_and_publish_task(outcome.task, op="updated")
        publish_dispatch_event(self._realtime, outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
        log.info(
            "Swarm 任务 Fencing 写回成功",
            event_name="swarm_task_fenced_updated",
            task_id=outcome.task.id,
            dispatch_id=outcome.dispatch.id,
            status=outcome.task.status,
            revision=outcome.task.revision,
        )
        if new_status in ("completed", "failed"):
            await self._notify_coordinator_task_settled(
                task=outcome.task,
                dispatch_id=outcome.dispatch.id,
                worker_session_id=caller_session_id,
                worker_bot_id=caller_bot_id,
                status=new_status,
                result=result,
            )
        return (
            task_view,
            row_to_dispatch_view(outcome.dispatch),
        )

    async def handle_run_terminal(
        self,
        active: ActiveRun,
        final_status: str,
        error_code: str | None,
        error_message: str | None,
    ) -> None:
        """Run 终态/异常兜底回调：若 Worker 崩溃或超时且未上报任务结果，自动收敛任务为 `failed` 并唤醒主控。"""
        if active.dispatch_id is None or final_status not in ("failed", "cancelled"):
            return
        dispatch = await self._dispatch_repo.get(active.dispatch_id)
        if dispatch is None or dispatch.status != "running":
            return
        fallback_result: dict[str, JsonValue] = {
            "source": "run_terminal_fallback",
            "run_id": active.run_id,
            "final_status": final_status,
            "error_code": error_code or "RUN_FAILED",
            "error_message": error_message or f"Worker run ended with status '{final_status}'.",
        }
        outcome = await self._task_repo.fenced_update_task(
            dispatch.task_id,
            dispatch_id=dispatch.id,
            new_status="failed",
            result=fallback_result,
        )
        if not outcome.applied or outcome.dispatch is None:
            return
        await self._hydrate_and_publish_task(outcome.task, op="updated")
        publish_dispatch_event(self._realtime, outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
        log.warning(
            "Worker Run 异常终态触发 Swarm 任务自动收敛并唤醒主控",
            event_name="swarm_dispatch_terminal_fallback",
            task_id=outcome.task.id,
            dispatch_id=outcome.dispatch.id,
            run_id=active.run_id,
            final_status=final_status,
            error_code=error_code,
        )
        await self._notify_coordinator_task_settled(
            task=outcome.task,
            dispatch_id=outcome.dispatch.id,
            worker_session_id=dispatch.session_id,
            worker_bot_id=dispatch.bot_id,
            status="failed",
            result=fallback_result,
        )

    async def _notify_coordinator_task_settled(
        self,
        *,
        task: SwarmTaskRow,
        dispatch_id: str,
        worker_session_id: str,
        worker_bot_id: str,
        status: SwarmTaskStatus,
        result: Mapping[str, JsonValue] | None,
    ) -> None:
        """Worker 完工或失败后，向 `coordinator_session_id` 持久化结果摘要并唤醒主控会话。"""
        coordinator_session_id = task.coordinator_session_id
        if not coordinator_session_id or coordinator_session_id == worker_session_id:
            return
        coordinator_session = await self._peers.get_session(coordinator_session_id)
        if coordinator_session is None or coordinator_session.archived_at is not None:
            return
        coordinator_bot_id = task.origin_bot_id or coordinator_session.bot_id
        result_dict: dict[str, JsonValue] = dict(result) if result is not None else {}
        summary_text = (
            f"Swarm task '{task.title}' (task_id={task.id}, dispatch_id={dispatch_id}) settled with status={status}."
        )
        if result_dict:
            compact_result = json.dumps(result_dict, ensure_ascii=False)[:2000]
            summary_text = f"{summary_text}\nResult: {compact_result}"

        resolved_tp, resolved_ts = resolve_outbound_trace(None, None)
        msg_row = await self._msg_repo.create(
            swarm_id=task.swarm_id,
            from_session_id=worker_session_id,
            from_bot_id=worker_bot_id,
            to_session_id=coordinator_session_id,
            to_bot_id=coordinator_bot_id,
            kind="reply",
            payload={
                "task_id": task.id,
                "dispatch_id": dispatch_id,
                "title": task.title,
                "status": status,
                "result": result_dict,
                "body": summary_text,
            },
            dispatch_id=dispatch_id,
            status="pending",
            traceparent=resolved_tp,
            tracestate=resolved_ts,
            awaits_answer=False,
        )
        publish_message_event(self._realtime, msg_row, created=True)
        woke_sid, woke_rid, disposition, _ = await deliver_mailbox_via_scheduler(
            msg_row,
            peers=self._peers,
            scheduler=self._scheduler,
            msg_repo=self._msg_repo,
        )
        log.info(
            "Swarm 任务结算已唤醒主控会话",
            event_name="swarm_coordinator_woken",
            task_id=task.id,
            dispatch_id=dispatch_id,
            status=status,
            coordinator_session_id=woke_sid or coordinator_session_id,
            woke_run_id=woke_rid,
            disposition=disposition,
        )


__all__ = ["SwarmService"]
