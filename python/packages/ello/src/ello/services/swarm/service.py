# pyright: strict
"""Swarm 任务派发、改派与原子 Fencing Token 校验核心领域服务。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import SwarmTaskLifecycleStatus, SwarmTaskRow, VerificationVerdict, generate_id
from ello.services.realtime.hub import RealtimeHub
from ello.services.runs import RunScheduler
from ello.services.runs.state import ActiveRun
from ello.tracing.telemetry_v1 import SwarmTelemetryService

if TYPE_CHECKING:
    from ello.services.workspace.git.service import GitService

from .errors import (
    StaleDispatchError,
    SwarmError,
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
    SwarmWorktreeMode,
    row_to_dispatch_view,
    row_to_task_view,
)
from .routing import ScopedBotRouter
from .task_repository import (
    NESTED_WORKER_MAX_DEPTH,
    TERMINAL_SWARM_TASK_STATUSES,
    UNSET,
    DagConvergenceReport,
    SwarmTaskRepository,
)
from .verifier import (
    HandoffPayload,
    SwarmVerifierGate,
    VerificationPolicy,
    VerificationReceiptView,
    row_to_receipt_view,
    validate_handoff_payload,
)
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
        git_service: GitService | None = None,
        verifier: SwarmVerifierGate | None = None,
    ) -> None:
        self._db = db
        self._scheduler = scheduler
        self._realtime = realtime
        self._router = router if router is not None else ScopedBotRouter(db, journal=scheduler.journal)
        self._git_service = git_service
        self._verifier = verifier if verifier is not None else SwarmVerifierGate(db)
        self._telemetry = SwarmTelemetryService(db)
        self._task_repo = SwarmTaskRepository(db)
        self._dispatch_repo = SwarmDispatchRepository(db)
        self._msg_repo = BotMessageRepository(db)
        self._peers = SwarmPeerDirectory(db)
        scheduler.set_run_terminal_hook(self.handle_run_terminal)

    async def _hydrate_tasks(self, rows: Sequence[SwarmTaskRow]) -> list[SwarmTaskView]:
        """批量水合任务的 `origin_bot_id/name`、`assigned_bot_name` 与 `worktree_branch`。"""
        if not rows:
            return []
        maps = await self._task_repo.load_hydration_maps(rows)
        views: list[SwarmTaskView] = []
        for row in rows:
            origin_bot_id, origin_name, assigned_name, wt_branch = maps.resolve(row)
            views.append(
                row_to_task_view(
                    row,
                    redactor=self._realtime.redactor,
                    origin_bot_id=origin_bot_id,
                    origin_bot_name=origin_name,
                    assigned_bot_name=assigned_name,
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
            origin_bot_name=view.origin_bot_name,
            assigned_bot_name=view.assigned_bot_name,
            worktree_branch=view.worktree_branch,
        )
        return view

    async def _resolve_spawn_work_item(
        self,
        *,
        work_item_id: str | None,
        spec: Mapping[str, JsonValue] | None,
        coordinator_bot_id: str,
        resolved_swarm: str,
    ) -> tuple[str | None, bool]:
        """解析并鉴权派发关联的 `work_item_id`：显式越权抛 403、显式不存在抛 404，`spec` 无权项安全忽略。"""
        resolved_id = work_item_id.strip() if isinstance(work_item_id, str) and work_item_id.strip() else None
        extracted_from_spec = False
        if resolved_id is None and isinstance(spec, Mapping):
            raw_wi = spec.get("work_item_id")
            if isinstance(raw_wi, str) and raw_wi.strip():
                resolved_id = raw_wi.strip()
                extracted_from_spec = True
            else:
                raw_item_id = spec.get("item_id")
                if isinstance(raw_item_id, str) and raw_item_id.strip().startswith("witem_"):
                    resolved_id = raw_item_id.strip()
                    extracted_from_spec = True

        if resolved_id is None:
            return None, False

        access = await self._task_repo.check_work_item_access_for_coordinator(
            work_item_id=resolved_id,
            coordinator_bot_id=coordinator_bot_id,
            swarm_id=resolved_swarm,
        )
        if access == "ok":
            return resolved_id, True
        if extracted_from_spec:
            log.warning(
                "spec 中的 work_item_id 不存在或协调方无权操作，已跳过自动关联",
                event_name="swarm_spawn_spec_work_item_ignored",
                work_item_id=resolved_id,
                coordinator_bot_id=coordinator_bot_id,
                swarm_id=resolved_swarm,
                access_result=access,
            )
            return None, False
        if access == "not_found":
            raise ResourceNotFoundError(entity="work_item", entity_id=resolved_id)
        log.warning(
            "拒绝无关 Bot 显式通过 --work-item 越权绑定他人工作项",
            event_name="work_item_scope_forbidden",
            work_item_id=resolved_id,
            coordinator_bot_id=coordinator_bot_id,
            swarm_id=resolved_swarm,
        )
        raise SwarmError(
            "WORK_ITEM_SCOPE_FORBIDDEN",
            f"Bot '{coordinator_bot_id}' is not authorized to bind work item '{resolved_id}'.",
            http_status=403,
            details={"item_id": resolved_id, "caller_bot_id": coordinator_bot_id},
        )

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
        worktree_mode: SwarmWorktreeMode = "new_child",
        work_item_id: str | None = None,
        depends_on_task_ids: Sequence[str] = (),
        verification_policy: Mapping[str, JsonValue] | None = None,
        max_attempts: int = 3,
        depth: int = 1,
        traceparent: str | None = None,
        tracestate: str | None = None,
        dispatch_run: bool = True,
    ) -> SwarmSpawnResult:
        """创建 Swarm 任务与首条派发记录，绑定 Worktree 排他租约并按 Per-Harness 配额调度执行。"""
        parent_depth = await self._task_repo.get_parent_depth_for_session(coordinator_session_id)
        effective_depth = max(depth, parent_depth + 1)
        if effective_depth > NESTED_WORKER_MAX_DEPTH:
            raise SwarmScopeError(
                f"Nested worker depth {effective_depth} exceeds hard limit {NESTED_WORKER_MAX_DEPTH}.",
                details={"depth": effective_depth, "parent_depth": parent_depth, "max_depth": NESTED_WORKER_MAX_DEPTH},
            )
        policy_json: str | None = None
        if verification_policy is not None:
            validated_policy = VerificationPolicy.model_validate(dict(verification_policy))
            policy_json = validated_policy.model_dump_json()

        resolved_swarm = await resolve_caller_swarm_id(
            self._task_repo,
            coordinator_session_id,
            explicit_swarm_id=swarm_id,
            create_if_missing=True,
        )
        resolved_work_item_id, can_mutate_work_item = await self._resolve_spawn_work_item(
            work_item_id=work_item_id,
            spec=spec,
            coordinator_bot_id=coordinator_bot_id,
            resolved_swarm=resolved_swarm,
        )
        effective_worktree_id = await self._prepare_task_worktree(
            coordinator_session_id=coordinator_session_id,
            explicit_worktree_id=worktree_id,
            worktree_mode=worktree_mode,
            title=title,
        )
        target = await self._router.resolve(
            swarm_id=resolved_swarm,
            target=to,
            caller_session_id=coordinator_session_id,
            worktree_id=effective_worktree_id,
            dedicated_session=True,
            task_title=title,
            inherit_caller_worktree=worktree_mode != "new_child",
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
            worktree_id=effective_worktree_id,
            work_item_id=resolved_work_item_id,
            transfer_work_item_owner=can_mutate_work_item,
            depends_on_task_ids=depends_on_task_ids,
            verification_policy_json=policy_json,
            max_attempts=max_attempts,
            depth=effective_depth,
            traceparent=resolved_tp,
            tracestate=resolved_ts,
        )
        if effective_worktree_id is not None and self._git_service is not None:
            lease_mode = "shared_readonly" if worktree_mode == "existing_shared_readonly" else "exclusive"
            await self._git_service.acquire_worktree_lease(
                effective_worktree_id,
                holder_dispatch_id=dispatch_row.id,
                holder_session_id=target.session_id,
                mode=lease_mode,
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

        should_dispatch = dispatch_run and task_row.status == "running"
        woke_run_id, disposition, dispatch_row = await dispatch_task_to_scheduler(
            self._scheduler,
            self._dispatch_repo,
            task_row,
            dispatch_row,
            dispatch_run=should_dispatch,
            from_bot_name=task_view.origin_bot_name,
            to_bot_name=task_view.assigned_bot_name,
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
            worktree_id=effective_worktree_id,
            worktree_mode=worktree_mode,
            status=task_row.status,
            disposition=disposition,
        )
        return SwarmSpawnResult(
            task=task_view,
            dispatch=row_to_dispatch_view(dispatch_row),
            target=target,
            woke_run_id=woke_run_id,
            delivery_disposition=disposition,
        )

    async def _prepare_task_worktree(
        self,
        *,
        coordinator_session_id: str,
        explicit_worktree_id: str | None,
        worktree_mode: SwarmWorktreeMode,
        title: str,
    ) -> str | None:
        """按 `worktree_mode` 为写任务自动创建独立子 Worktree，拒绝隐式共享主控目录。"""
        if explicit_worktree_id is not None:
            return explicit_worktree_id
        if worktree_mode != "new_child" or self._git_service is None:
            return None
        caller_session = await self._peers.get_session(coordinator_session_id)
        if caller_session is None or caller_session.project_id is None:
            return None
        short_suffix = generate_id("wt")[-8:].lower()
        safe_slug = "".join(ch if ch.isalnum() else "-" for ch in title.lower()).strip("-")[:24] or "task"
        branch_name = f"ello/{safe_slug}-{short_suffix}"
        created = await self._git_service.create_worktree(
            caller_session.project_id,
            branch=branch_name,
            display_name=title[:60],
            parent_worktree_id=caller_session.worktree_id,
        )
        return created[0].id if created else None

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
                worktree_mode=item.worktree_mode,
                work_item_id=item.work_item_id,
                depends_on_task_ids=item.depends_on_task_ids,
                verification_policy=item.verification_policy,
                max_attempts=item.max_attempts,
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
        status: SwarmTaskLifecycleStatus | None = None,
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
            await self._release_dispatch_leases(prev_dispatch.id)
            publish_dispatch_event(self._realtime, prev_dispatch, swarm_id=task_row.swarm_id, op="updated")
        if task_row.worktree_id is not None and self._git_service is not None:
            await self._git_service.acquire_worktree_lease(
                task_row.worktree_id,
                holder_dispatch_id=new_dispatch.id,
                holder_session_id=target.session_id,
                mode="exclusive",
            )
        publish_dispatch_event(self._realtime, new_dispatch, swarm_id=task_row.swarm_id, op="created")
        task_view = await self._hydrate_and_publish_task(task_row, op="updated")
        publish_message_event(self._realtime, msg_row, created=True)

        woke_run_id, disposition, new_dispatch = await dispatch_task_to_scheduler(
            self._scheduler,
            self._dispatch_repo,
            task_row,
            new_dispatch,
            dispatch_run=dispatch_run,
            from_bot_name=task_view.origin_bot_name,
            to_bot_name=task_view.assigned_bot_name,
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
        status: SwarmTaskLifecycleStatus,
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
        status: SwarmTaskLifecycleStatus | None = None,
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
        new_status: SwarmTaskLifecycleStatus,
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
        if new_status == "cancelled":
            raise SwarmScopeError(
                f"Worker '{caller_bot_id}' cannot self-cancel assigned task '{task_id}'.",
                details={"task_id": task_id, "dispatch_id": dispatch_id, "caller_bot_id": caller_bot_id},
            )
        if new_status == "completed":
            current_task = await self._task_repo.get(task_id)
            if current_task is not None and current_task.verification_policy_json:
                raise SwarmInvalidStateError(
                    f"Task '{task_id}' has a verification_policy configured and cannot bypass "
                    "'awaiting_verification' via direct completion; use submit_task instead.",
                    details={"task_id": task_id, "status": current_task.status},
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
            await self._release_dispatch_leases(outcome.dispatch.id)
            await self._emit_dag_convergence_if_stalled(outcome.task.swarm_id)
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

    async def submit_task(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        handoff_payload: Mapping[str, JsonValue] | HandoffPayload,
        caller_session_id: str,
        caller_bot_id: str,
        caller_dispatch_id: str | None = None,
        expected_swarm_id: str | None = None,
    ) -> dict[str, JsonValue]:
        """Worker 提交 4 KB 结构化 `HandoffPayload` 进入 `awaiting_verification` 并触发控制面双层硬门禁。"""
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
        validated_payload, payload_json = validate_handoff_payload(handoff_payload)
        if validated_payload.task_id != task_id or validated_payload.dispatch_id != dispatch_id:
            raise SwarmInvalidStateError(
                "HandoffPayload task_id/dispatch_id must match the submitted task and dispatch.",
                details={
                    "task_id": task_id,
                    "dispatch_id": dispatch_id,
                    "payload_task_id": validated_payload.task_id,
                    "payload_dispatch_id": validated_payload.dispatch_id,
                },
            )

        awaiting_outcome = await self._task_repo.fenced_update_task(
            task_id,
            dispatch_id=dispatch_id,
            new_status="awaiting_verification",
            handoff_payload_json=payload_json,
        )
        if not awaiting_outcome.applied or awaiting_outcome.dispatch is None:
            raise StaleDispatchError(
                task_id=task_id,
                dispatch_id=dispatch_id,
                active_dispatch_id=awaiting_outcome.active_dispatch_id,
            )

        task_row = awaiting_outcome.task
        await self._hydrate_and_publish_task(task_row, op="updated")

        policy = self._load_verification_policy(task_row)
        receipt_view: VerificationReceiptView | None = None
        if policy is not None:
            worktree_path = await self._resolve_worktree_path(task_row.worktree_id)
            receipt_row, passed = await self._verifier.run_deterministic_gate(
                task_id=task_row.id,
                dispatch_id=dispatch_id,
                worktree_path=worktree_path,
                policy=policy,
                fallback_head_sha=validated_payload.head_sha or "no-worktree",
            )
            receipt_view = row_to_receipt_view(receipt_row)
            if not passed:
                return await self._handle_verification_rejection(
                    task_row=task_row,
                    dispatch_id=dispatch_id,
                    receipt_view=receipt_view,
                    failure_summary=receipt_row.stdout_tail
                    or f"Verification exited with code {receipt_row.exit_code}.",
                    caller_session_id=caller_session_id,
                    caller_bot_id=caller_bot_id,
                )
            if policy.require_independent_review:
                return {
                    "task": (await self._hydrate_tasks((task_row,)))[0].model_dump(mode="json"),
                    "dispatch": row_to_dispatch_view(awaiting_outcome.dispatch).model_dump(mode="json"),
                    "receipt": receipt_view.model_dump(mode="json"),
                    "verdict": "awaiting_independent_review",
                    "promoted_task_ids": [],
                }

        return await self._finalize_verified_completion(
            task_id=task_row.id,
            dispatch_id=dispatch_id,
            handoff_payload=validated_payload,
            receipt_view=receipt_view,
            worker_session_id=caller_session_id,
            worker_bot_id=caller_bot_id,
        )

    async def review_task(
        self,
        *,
        task_id: str,
        receipt_id: str,
        reviewer_bot_id: str,
        verdict: VerificationVerdict,
        notes: str | None = None,
        caller_session_id: str | None = None,
        expected_swarm_id: str | None = None,
    ) -> dict[str, JsonValue]:
        """独立只读 Reviewer 签发审查结论（强制 Swarm 作用域、回执绑定、确定性门禁与非自审校验）。"""
        task_row = await self._task_repo.get(task_id)
        if task_row is None:
            raise SwarmTargetNotFoundError(entity="swarm_task", target=task_id)
        if expected_swarm_id is not None and expected_swarm_id != task_row.swarm_id:
            raise SwarmScopeError(
                f"Reviewer swarm '{expected_swarm_id}' cannot review task '{task_id}' in swarm '{task_row.swarm_id}'.",
                details={
                    "task_id": task_id,
                    "expected_swarm_id": expected_swarm_id,
                    "task_swarm_id": task_row.swarm_id,
                },
            )
        if expected_swarm_id is None and caller_session_id is not None:
            caller_swarm = await self._task_repo.find_swarm_id_for_session(caller_session_id)
            if caller_swarm is not None and caller_swarm != task_row.swarm_id:
                raise SwarmScopeError(
                    f"Session '{caller_session_id}' belongs to swarm '{caller_swarm}', not '{task_row.swarm_id}'.",
                    details={"task_id": task_id, "caller_swarm_id": caller_swarm, "task_swarm_id": task_row.swarm_id},
                )
        if task_row.status != "awaiting_verification" or task_row.active_dispatch_id is None:
            raise SwarmInvalidStateError(
                f"Task '{task_id}' is in status '{task_row.status}', expected 'awaiting_verification'.",
                details={"task_id": task_id, "status": task_row.status},
            )
        policy = self._load_verification_policy(task_row)
        updated_receipt = await self._verifier.record_independent_review(
            receipt_id=receipt_id,
            reviewer_bot_id=reviewer_bot_id,
            worker_bot_id=task_row.assigned_bot_id,
            verdict=verdict,
            notes=notes,
            expected_task_id=task_row.id,
            expected_dispatch_id=task_row.active_dispatch_id,
            expected_reviewer_bot_id=policy.reviewer_bot_id if policy is not None else None,
        )
        receipt_view = row_to_receipt_view(updated_receipt)
        if verdict == "changes_requested":
            return await self._handle_verification_rejection(
                task_row=task_row,
                dispatch_id=task_row.active_dispatch_id,
                receipt_view=receipt_view,
                failure_summary=notes or "Independent reviewer requested changes.",
                caller_session_id=task_row.assigned_session_id or task_row.coordinator_session_id,
                caller_bot_id=task_row.assigned_bot_id or reviewer_bot_id,
            )

        handoff_payload: HandoffPayload | None = None
        if task_row.handoff_payload_json:
            try:
                handoff_payload = HandoffPayload.model_validate_json(task_row.handoff_payload_json)
            except ValueError:
                handoff_payload = None
        if handoff_payload is None:
            handoff_payload = HandoffPayload(
                task_id=task_row.id,
                dispatch_id=task_row.active_dispatch_id,
                summary="Approved by independent reviewer.",
            )
        return await self._finalize_verified_completion(
            task_id=task_row.id,
            dispatch_id=task_row.active_dispatch_id,
            handoff_payload=handoff_payload,
            receipt_view=receipt_view,
            worker_session_id=task_row.assigned_session_id or task_row.coordinator_session_id,
            worker_bot_id=task_row.assigned_bot_id or reviewer_bot_id,
        )

    async def _finalize_verified_completion(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        handoff_payload: HandoffPayload,
        receipt_view: VerificationReceiptView | None,
        worker_session_id: str,
        worker_bot_id: str,
    ) -> dict[str, JsonValue]:
        """双层门禁全部通过后原子推进任务至 `completed`、释放租约、推进下游 DAG 并唤醒主控。"""
        compact_handoff: dict[str, JsonValue] = dict(handoff_payload.model_dump(mode="json"))
        if receipt_view is not None:
            compact_handoff["verification_receipt_id"] = receipt_view.id
            compact_handoff["head_sha"] = receipt_view.head_sha
        outcome = await self._task_repo.fenced_update_task(
            task_id,
            dispatch_id=dispatch_id,
            new_status="completed",
            result=compact_handoff,
            latest_receipt_id=receipt_view.id if receipt_view is not None else None,
        )
        if not outcome.applied or outcome.dispatch is None:
            raise StaleDispatchError(
                task_id=task_id,
                dispatch_id=dispatch_id,
                active_dispatch_id=outcome.active_dispatch_id,
            )
        await self._release_dispatch_leases(dispatch_id)
        await self._telemetry.compute_and_persist_summary(outcome.task.swarm_id)
        task_view = await self._hydrate_and_publish_task(outcome.task, op="updated")
        publish_dispatch_event(self._realtime, outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
        await self._emit_dag_convergence_if_stalled(outcome.task.swarm_id)
        await self._notify_coordinator_task_settled(
            task=outcome.task,
            dispatch_id=dispatch_id,
            worker_session_id=worker_session_id,
            worker_bot_id=worker_bot_id,
            status="completed",
            result=compact_handoff,
        )
        return {
            "task": task_view.model_dump(mode="json"),
            "dispatch": row_to_dispatch_view(outcome.dispatch).model_dump(mode="json"),
            "receipt": receipt_view.model_dump(mode="json") if receipt_view is not None else None,
            "verdict": "verified_completed",
            "promoted_task_ids": list(outcome.promoted_task_ids),
        }

    async def _handle_verification_rejection(
        self,
        *,
        task_row: SwarmTaskRow,
        dispatch_id: str,
        receipt_view: VerificationReceiptView,
        failure_summary: str,
        caller_session_id: str,
        caller_bot_id: str,
    ) -> dict[str, JsonValue]:
        """轨道 B 门禁打回处理：未满上限原地返工并附报错摘要，满上限熔断释放租约并唤醒主控。"""
        next_failures = task_row.failure_count + 1
        circuit_broken = next_failures >= max(1, task_row.max_attempts)
        rejection_result: dict[str, JsonValue] = {
            "verification_receipt_id": receipt_view.id,
            "failure_count": next_failures,
            "max_attempts": task_row.max_attempts,
            "circuit_broken": circuit_broken,
            "failure_summary": failure_summary[:2000],
        }
        if circuit_broken:
            outcome = await self._task_repo.fenced_update_task(
                task_row.id,
                dispatch_id=dispatch_id,
                new_status="failed",
                result=rejection_result,
                increment_failure_count=True,
                dispatch_status_override="circuit_broken",
            )
            if not outcome.applied or outcome.dispatch is None:
                raise StaleDispatchError(
                    task_id=task_row.id,
                    dispatch_id=dispatch_id,
                    active_dispatch_id=outcome.active_dispatch_id,
                )
            await self._release_dispatch_leases(dispatch_id)
            await self._telemetry.compute_and_persist_summary(outcome.task.swarm_id)
            task_view = await self._hydrate_and_publish_task(outcome.task, op="updated")
            publish_dispatch_event(self._realtime, outcome.dispatch, swarm_id=outcome.task.swarm_id, op="updated")
            await self._emit_dag_convergence_if_stalled(outcome.task.swarm_id)
            await self._notify_coordinator_task_settled(
                task=outcome.task,
                dispatch_id=dispatch_id,
                worker_session_id=caller_session_id,
                worker_bot_id=caller_bot_id,
                status="failed",
                result=rejection_result,
            )
            return {
                "task": task_view.model_dump(mode="json"),
                "dispatch": row_to_dispatch_view(outcome.dispatch).model_dump(mode="json"),
                "receipt": receipt_view.model_dump(mode="json"),
                "verdict": "circuit_broken",
                "promoted_task_ids": [],
            }

        rework_outcome = await self._task_repo.fenced_update_task(
            task_row.id,
            dispatch_id=dispatch_id,
            new_status="ready",
            result=rejection_result,
            increment_failure_count=True,
        )
        if not rework_outcome.applied or rework_outcome.dispatch is None:
            raise StaleDispatchError(
                task_id=task_row.id,
                dispatch_id=dispatch_id,
                active_dispatch_id=rework_outcome.active_dispatch_id,
            )
        reassigned = await self.reassign_task(
            task_id=task_row.id,
            to=task_row.assigned_bot_id or caller_bot_id,
            caller_session_id=task_row.coordinator_session_id,
            caller_bot_id=task_row.origin_bot_id or caller_bot_id,
            worktree_id=task_row.worktree_id,
            reason=f"Verifier rejected (attempt {next_failures}/{task_row.max_attempts}): {failure_summary[:1000]}",
            dispatch_run=True,
        )
        return {
            "task": reassigned.task.model_dump(mode="json"),
            "dispatch": reassigned.dispatch.model_dump(mode="json"),
            "receipt": receipt_view.model_dump(mode="json"),
            "verdict": "rework_dispatched",
            "failure_count": rework_outcome.task.failure_count,
            "promoted_task_ids": [],
        }

    @staticmethod
    def _load_verification_policy(task_row: SwarmTaskRow) -> VerificationPolicy | None:
        if not task_row.verification_policy_json:
            return None
        try:
            raw = json.loads(task_row.verification_policy_json)
            if isinstance(raw, dict):
                return VerificationPolicy.model_validate(raw)
        except ValueError:
            return None
        return None

    async def _resolve_worktree_path(self, worktree_id: str | None) -> Path | None:
        if worktree_id is None:
            return None
        wt = await self._peers.get_worktree(worktree_id)
        return Path(wt.path) if wt is not None else None

    async def _release_dispatch_leases(self, dispatch_id: str) -> None:
        if self._git_service is None:
            return
        await self._git_service.release_leases_for_dispatch(dispatch_id)

    async def evaluate_dag_convergence(self, swarm_id: str) -> DagConvergenceReport:
        """评估指定 Swarm DAG 收敛状态并在检测到卡死时发出 `dag.stalled` 事件。"""
        report = await self._task_repo.evaluate_dag_convergence(swarm_id)
        if report.stalled:
            self._realtime.publish_global(
                entity="swarm_dag",
                entity_id=swarm_id,
                op="updated",
                payload={
                    "event": "dag.stalled",
                    "swarm_id": swarm_id,
                    "counts_by_status": dict(report.counts_by_status),
                    "reason": report.stalled_reason or "",
                },
                scope={"swarm_id": swarm_id},
            )
            log.warning(
                "检测到 Swarm DAG 卡死",
                event_name="dag.stalled",
                swarm_id=swarm_id,
                reason=report.stalled_reason,
                counts_by_status=report.counts_by_status,
            )
        return report

    async def _emit_dag_convergence_if_stalled(self, swarm_id: str) -> None:
        await self.evaluate_dag_convergence(swarm_id)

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
        task_row = await self._task_repo.get(dispatch.task_id)
        if task_row is None or task_row.status == "awaiting_verification":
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
        await self._release_dispatch_leases(outcome.dispatch.id)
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
        status: SwarmTaskLifecycleStatus,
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
