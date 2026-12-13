# pyright: strict
"""WorkflowEngine 门面服务：统一工作流 CRUD、引用与合规校验、生命周期管理与触发委托。"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from pathlib import Path
from typing import TYPE_CHECKING, Any, Literal, cast

from pydantic import JsonValue

from ello.core.database import Database, utc
from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator, RunTaskRegistry
from ello.core.logging import log
from ello.models import BotRow, OnceWaitRow, WorkflowOverlapPolicy, WorkflowRow, WorkflowRunSource, WorkflowTriggerKind
from ello.services.harness.base import AuthMode
from ello.services.inbox import InboxService
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.services.runs.ports import PRIORITY_WORKFLOW_SCHEDULED

from .compliance import AuthModeResolver, enforce_workflow_cli_compliance
from .delivery import emit_workflow_global_event, validate_workflow_references
from .errors import WorkflowValidationError
from .models import (
    CreateWorkflowInput,
    TriggerEventResponse,
    TriggerWorkflowResponse,
    UpdateWorkflowInput,
    WorkflowPage,
    WorkflowRunPage,
    WorkflowView,
    decode_pair_cursor,
    encode_pair_cursor,
    run_to_view,
    workflow_to_view,
)
from .once_wait import OnceWaitService
from .ports import DeliveryPort, WorkflowExecutionRequest, WorkflowRunExecutorPort
from .precheck import PrecheckRunner, parse_precheck_pipeline, render_workflow_prompt
from .repository import UNSET, WorkflowRepository, WorkflowRunRepository
from .runner import WorkflowRunner
from .schedule import compute_next_fire_at, validate_schedule_for_trigger
from .trigger import WorkflowTriggerCoordinator

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

DEFAULT_SCHEDULER_POLL_INTERVAL_S = 1.0

_NON_NULLABLE_UPDATE_FIELDS: frozenset[str] = frozenset(
    {
        "name",
        "trigger_kind",
        "timezone",
        "overlap_policy",
        "precheck_timeout_s",
        "prompt",
        "delivery_policy",
        "enabled",
    }
)


def _clean_optional_text(value: str | None) -> str | None:
    """裁剪可选字符串并在为空白时归一为 `None`。"""
    if value is None:
        return None
    stripped = value.strip()
    return stripped or None


class WorkflowEngine:
    """统一工作流引擎：支持 4 类触发器、防重叠、零 Token `--precheck`、CLI 合规门禁与 202 异步追踪。"""

    def __init__(
        self,
        *,
        db: Database,
        executor: WorkflowRunExecutorPort,
        realtime: RealtimeHub | None = None,
        task_registry: RunTaskRegistry | None = None,
        lifespan: LifespanCoordinator | None = None,
        inbox_service: InboxService | None = None,
        delivery_port: DeliveryPort | None = None,
        precheck_runner: PrecheckRunner | None = None,
        auth_mode_resolver: AuthModeResolver | None = None,
        redactor: SecretRedactor | None = None,
        tracing: Tracing | None = None,
        default_workspace_root: Path | None = None,
        poll_interval_s: float = DEFAULT_SCHEDULER_POLL_INTERVAL_S,
    ) -> None:
        if poll_interval_s <= 0:
            raise ValueError("poll_interval_s must be > 0")
        self._db = db
        self._realtime = realtime
        self._lifespan = lifespan
        self._task_registry = (
            task_registry
            if task_registry is not None
            else (lifespan.registry if lifespan is not None else RunTaskRegistry())
        )
        effective_redactor = redactor or (realtime.redactor if realtime is not None else SecretRedactor())
        self._auth_mode_resolver = auth_mode_resolver
        self._executor = executor
        self._wf_repo = WorkflowRepository(db)
        self._run_repo = WorkflowRunRepository(db)
        self._once_waits = OnceWaitService(db, on_wake=self._on_once_wait_wake)
        self._stopped = False

        self._runner = WorkflowRunner(
            db=db,
            wf_repo=self._wf_repo,
            run_repo=self._run_repo,
            executor=executor,
            inbox=inbox_service or InboxService(db, hub=realtime),
            precheck=precheck_runner or PrecheckRunner(redactor=effective_redactor),
            redactor=effective_redactor,
            realtime=realtime,
            delivery_port=delivery_port,
            tracing=tracing,
            default_workspace_root=default_workspace_root,
        )
        self._trigger = WorkflowTriggerCoordinator(
            db=db,
            wf_repo=self._wf_repo,
            run_repo=self._run_repo,
            runner=self._runner,
            task_registry=self._task_registry,
            enforce_compliance=self._enforce_runtime_compliance,
            is_draining=lambda: self.is_draining,
            poll_interval_s=poll_interval_s,
            on_scheduler_tick=self._once_waits.sweep_expired,
        )
        if self._lifespan is not None:
            self._lifespan.register_ingress_stopper("workflow-engine", self._on_draining)

    @property
    def db(self) -> Database:
        """底层控制面数据库实例。"""
        return self._db

    @property
    def lifespan(self) -> LifespanCoordinator | None:
        """关联的有序停机协调器。"""
        return self._lifespan

    @property
    def task_registry(self) -> RunTaskRegistry:
        """托管调度循环与工作流执行协程的任务注册表。"""
        return self._task_registry

    @property
    def is_draining(self) -> bool:
        """当前是否已进入停机排水或已停止接收新触发。"""
        if self._stopped or self._task_registry.is_draining:
            return True
        return self._lifespan is not None and self._lifespan.is_draining

    @property
    def is_running(self) -> bool:
        """异步调度循环是否处于运行状态。"""
        return self._trigger.is_running

    def _assert_accepting(self) -> None:
        if self.is_draining:
            raise ServerDrainingError()

    def _on_draining(self) -> None:
        self._stopped = True
        self._trigger.wake()

    def start(self) -> asyncio.Task[None]:
        """启动受 `RunTaskRegistry` 托管的异步调度循环（幂等）。"""
        self._assert_accepting()
        self._stopped = False
        return self._trigger.start()

    async def stop(self) -> None:
        """优雅停止调度循环并等待其退出（不遗留游离 Task）。"""
        self._stopped = True
        await self._trigger.stop()

    async def wait_idle(self, *, timeout: float = 5.0) -> None:
        """等待当前所有已派发的工作流执行任务完成（供单测与停机验证使用）。"""

        async def _drain() -> None:
            while True:
                pending = [
                    task
                    for task in self._task_registry.active_tasks()
                    if task is not self._trigger.scheduler_task and not task.done()
                ]
                if not pending:
                    return
                await asyncio.gather(*pending, return_exceptions=True)

        await asyncio.wait_for(_drain(), timeout=timeout)

    async def create_workflow(self, payload: CreateWorkflowInput) -> WorkflowView:
        """创建工作流：校验关联实体、调度表达式、precheck 语法与 CLI 防封号合规门禁。"""
        self._assert_accepting()
        bot = await self._require_bot(payload.bot_id)
        await validate_workflow_references(
            self._wf_repo,
            project_id=payload.project_id,
            worktree_id=payload.worktree_id,
            target_connector_id=payload.target_connector_id,
        )

        schedule_expr, timezone = validate_schedule_for_trigger(
            payload.trigger_kind,
            payload.schedule_expr,
            payload.timezone,
        )
        precheck_cmd = _clean_optional_text(payload.precheck_cmd)
        if precheck_cmd is not None:
            parse_precheck_pipeline(precheck_cmd)

        auth_mode = await self._resolve_auth_mode(bot.default_harness_id)
        enforce_workflow_cli_compliance(
            harness_id=bot.default_harness_id,
            auth_mode=auth_mode,
            trigger_kind=payload.trigger_kind,
            schedule_expr=schedule_expr,
            overlap_policy=payload.overlap_policy,
        )

        next_fire = compute_next_fire_at(
            trigger_kind=payload.trigger_kind,
            schedule_expr=schedule_expr,
            timezone=timezone,
            after=self._db.clock(),
            enabled=payload.enabled,
        )
        row = await self._wf_repo.create(
            name=payload.name.strip(),
            bot_id=payload.bot_id,
            project_id=payload.project_id,
            worktree_id=payload.worktree_id,
            trigger_kind=payload.trigger_kind,
            schedule_expr=schedule_expr,
            timezone=timezone,
            overlap_policy=payload.overlap_policy,
            precheck_cmd=precheck_cmd,
            precheck_timeout_s=payload.precheck_timeout_s,
            prompt=payload.prompt,
            delivery_policy=payload.delivery_policy,
            target_connector_id=payload.target_connector_id,
            target_peer_id=_clean_optional_text(payload.target_peer_id),
            enabled=payload.enabled,
            next_fire_at=utc(next_fire) if next_fire is not None else None,
        )
        view = workflow_to_view(row)
        emit_workflow_global_event(self._realtime, view, op="created")
        self._trigger.wake()
        return view

    async def get_workflow(self, workflow_id: str) -> WorkflowView:
        """按主键查询单个工作流定义；不存在时抛出 `ResourceNotFoundError`（404）。"""
        row = await self._wf_repo.get(workflow_id)
        if row is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        return workflow_to_view(row)

    async def list_workflows(
        self,
        *,
        bot_id: str | None = None,
        enabled_only: bool = False,
        trigger_kind: WorkflowTriggerKind | None = None,
        cursor: str | None = None,
        limit: int = 50,
    ) -> WorkflowPage:
        """按 `(updated_at DESC, id DESC)` 游标分页列举工作流定义。"""
        decoded = decode_pair_cursor(cursor)
        page_rows, has_more = await self._wf_repo.list_page(
            bot_id=bot_id,
            enabled_only=enabled_only,
            trigger_kind=trigger_kind,
            cursor=decoded,
            limit=limit,
        )
        next_cur = encode_pair_cursor(page_rows[-1].updated_at, page_rows[-1].id) if has_more and page_rows else None
        return WorkflowPage(
            items=tuple(workflow_to_view(r) for r in page_rows),
            next_cursor=next_cur,
            has_more=has_more,
        )

    async def update_workflow(self, workflow_id: str, payload: UpdateWorkflowInput) -> WorkflowView:
        """按乐观锁 `expected_revision` 更新工作流配置并重新执行调度与 CLI 合规门禁校验。"""
        self._assert_accepting()
        existing = await self._wf_repo.get(workflow_id)
        if existing is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        bot = await self._require_bot(existing.bot_id)

        fields_set = payload.model_fields_set - {"expected_revision"}
        for non_null in _NON_NULLABLE_UPDATE_FIELDS:
            if non_null in fields_set and getattr(payload, non_null) is None:
                raise WorkflowValidationError(f"Field '{non_null}' cannot be null.", details={"field": non_null})

        eff_project = payload.project_id if "project_id" in fields_set else existing.project_id
        eff_worktree = payload.worktree_id if "worktree_id" in fields_set else existing.worktree_id
        eff_connector = (
            payload.target_connector_id if "target_connector_id" in fields_set else existing.target_connector_id
        )
        await validate_workflow_references(
            self._wf_repo,
            project_id=eff_project,
            worktree_id=eff_worktree,
            target_connector_id=eff_connector,
        )

        eff_trigger = cast(
            WorkflowTriggerKind,
            payload.trigger_kind if "trigger_kind" in fields_set else existing.trigger_kind,
        )
        if "schedule_expr" in fields_set:
            raw_schedule = payload.schedule_expr
        elif eff_trigger == "manual" and "trigger_kind" in fields_set:
            raw_schedule = None
        else:
            raw_schedule = existing.schedule_expr
        eff_tz_raw = (
            payload.timezone if "timezone" in fields_set and payload.timezone is not None else existing.timezone
        )
        eff_schedule, eff_tz = validate_schedule_for_trigger(eff_trigger, raw_schedule, eff_tz_raw)

        eff_overlap = cast(
            WorkflowOverlapPolicy,
            payload.overlap_policy if "overlap_policy" in fields_set else existing.overlap_policy,
        )
        eff_precheck = (
            _clean_optional_text(payload.precheck_cmd) if "precheck_cmd" in fields_set else existing.precheck_cmd
        )
        if eff_precheck is not None:
            parse_precheck_pipeline(eff_precheck)

        auth_mode = await self._resolve_auth_mode(bot.default_harness_id)
        enforce_workflow_cli_compliance(
            harness_id=bot.default_harness_id,
            auth_mode=auth_mode,
            trigger_kind=eff_trigger,
            schedule_expr=eff_schedule,
            overlap_policy=eff_overlap,
        )

        eff_enabled = (
            payload.enabled if "enabled" in fields_set and payload.enabled is not None else bool(existing.enabled)
        )
        schedule_changed = bool(fields_set & {"trigger_kind", "schedule_expr", "timezone", "enabled"})
        next_fire_val: str | Any | None = UNSET
        if schedule_changed:
            next_dt = compute_next_fire_at(
                trigger_kind=eff_trigger,
                schedule_expr=eff_schedule,
                timezone=eff_tz,
                after=self._db.clock(),
                enabled=eff_enabled,
            )
            next_fire_val = utc(next_dt) if next_dt is not None else None

        updated = await self._wf_repo.update(
            workflow_id,
            expected_revision=payload.expected_revision,
            name=payload.name.strip() if "name" in fields_set and payload.name is not None else UNSET,
            project_id=eff_project if "project_id" in fields_set else UNSET,
            worktree_id=eff_worktree if "worktree_id" in fields_set else UNSET,
            trigger_kind=eff_trigger if "trigger_kind" in fields_set else UNSET,
            schedule_expr=eff_schedule if ("schedule_expr" in fields_set or "trigger_kind" in fields_set) else UNSET,
            timezone=eff_tz if "timezone" in fields_set else UNSET,
            overlap_policy=eff_overlap if "overlap_policy" in fields_set else UNSET,
            precheck_cmd=eff_precheck if "precheck_cmd" in fields_set else UNSET,
            precheck_timeout_s=(
                payload.precheck_timeout_s
                if "precheck_timeout_s" in fields_set and payload.precheck_timeout_s is not None
                else UNSET
            ),
            prompt=payload.prompt if "prompt" in fields_set and payload.prompt is not None else UNSET,
            delivery_policy=(
                payload.delivery_policy
                if "delivery_policy" in fields_set and payload.delivery_policy is not None
                else UNSET
            ),
            target_connector_id=eff_connector if "target_connector_id" in fields_set else UNSET,
            target_peer_id=(_clean_optional_text(payload.target_peer_id) if "target_peer_id" in fields_set else UNSET),
            enabled=eff_enabled if "enabled" in fields_set else UNSET,
            next_fire_at=next_fire_val,
        )
        view = workflow_to_view(updated)
        emit_workflow_global_event(self._realtime, view, op="updated")
        self._trigger.wake()
        return view

    async def delete_workflow(self, workflow_id: str) -> None:
        """删除工作流定义并清理其内存排队触发记录。"""
        self._assert_accepting()
        existing = await self._wf_repo.get(workflow_id)
        if existing is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        await self._wf_repo.delete(workflow_id)
        self._trigger.clear_queued(workflow_id)
        if self._realtime is not None and not self._realtime.is_closed:
            self._realtime.publish_global(
                "workflow",
                workflow_id,
                "deleted",
                scope={"bot_id": existing.bot_id},
                payload={"workflow_id": workflow_id},
            )
        self._trigger.wake()

    async def list_workflow_runs(
        self,
        workflow_id: str,
        *,
        cursor: str | None = None,
        limit: int = 50,
    ) -> WorkflowRunPage:
        """按 `(started_at DESC, id DESC)` 游标分页查询工作流执行历史。"""
        if await self._wf_repo.get(workflow_id) is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        decoded = decode_pair_cursor(cursor)
        page_rows, has_more = await self._run_repo.list_page(workflow_id, cursor=decoded, limit=limit)
        next_cur = encode_pair_cursor(page_rows[-1].started_at, page_rows[-1].id) if has_more and page_rows else None
        return WorkflowRunPage(
            items=tuple(run_to_view(r) for r in page_rows),
            next_cursor=next_cur,
            has_more=has_more,
        )

    async def trigger_workflow(
        self,
        workflow_id: str,
        *,
        source: WorkflowRunSource = "manual",
        event_name: str | None = None,
        event_payload: Mapping[str, JsonValue] | None = None,
        override_prompt: str | None = None,
    ) -> TriggerWorkflowResponse:
        """异步触发工作流并立即返回 `202 Accepted` 响应。"""
        return await self._trigger.trigger_workflow(
            workflow_id,
            source=source,
            event_name=event_name,
            event_payload=event_payload,
            override_prompt=override_prompt,
        )

    @property
    def once_waits(self) -> OnceWaitService:
        """返回托管的一次性事件等待原语服务（`OnceWaitService`）。"""
        return self._once_waits

    async def trigger_event(
        self,
        event_name: str,
        *,
        payload: Mapping[str, JsonValue] | None = None,
    ) -> TriggerEventResponse:
        """按事件名匹配全部已启用事件工作流与 `OnceWait` 监听并逐一异步派发。"""
        await self._once_waits.dispatch_event(event_name, payload or {})
        return await self._trigger.trigger_event(event_name, payload=payload)

    async def tick_due(self) -> list[TriggerWorkflowResponse]:
        """扫描已到期的定时工作流与超时 `OnceWait`，推进下次触发时间并异步派发。"""
        await self._once_waits.sweep_expired()
        return await self._trigger.tick_due()

    async def _on_once_wait_wake(
        self,
        row: OnceWaitRow,
        outcome: Literal["fired", "expired"],
        payload: dict[str, JsonValue],
    ) -> None:
        """`OnceWait` 竞争消费胜出后，经安全栅栏渲染提示词并异步唤醒目标 Bot。"""
        if self._realtime is not None:
            self._realtime.publish_global(
                "once_wait",
                row.id,
                "updated",
                event="once_wait.woken",
                scope={"bot_id": row.owner_bot_id},
                payload={
                    "wait_id": row.id,
                    "state": outcome,
                    "event_type": row.event_type,
                    "work_item_id": row.work_item_id,
                },
            )
        if not row.prompt.strip() or self.is_draining:
            return
        bot = await self._wf_repo.get_bot(row.owner_bot_id)
        if bot is None or bot.enabled == 0 or bot.paused == 1 or bot.archived_at is not None:
            return
        event_name = str(payload.get("event_type") or row.event_type)
        if outcome == "expired":
            rendered = (
                f"[Ello once-wait deadline reached ({row.deadline_at})]\n"
                "No matching event arrived before the deadline; inspect current state now.\n\n"
                f"{row.prompt}"
            )
        else:
            rendered = render_workflow_prompt(
                row.prompt,
                event_name=event_name,
                event_payload=payload,
            )

        async def _dispatch_wake() -> None:
            try:
                await self._executor.execute(
                    WorkflowExecutionRequest(
                        workflow_id=row.id,
                        workflow_run_id=row.id,
                        bot_id=row.owner_bot_id,
                        harness_id=bot.default_harness_id,
                        prompt=rendered,
                        trigger_source="event" if outcome == "fired" else "schedule",
                        priority=PRIORITY_WORKFLOW_SCHEDULED,
                        workflow_name=f"once-wait:{row.event_type}",
                        event_name=event_name if outcome == "fired" else None,
                        event_payload=payload,
                    )
                )
            except Exception as exc:  # noqa: BLE001  # 后台唤醒失败仅记录日志，不破坏事务调用方
                log.warning(
                    "OnceWait 异步唤醒目标 Bot 失败",
                    event_name="once_wait_wake_failed",
                    wait_id=row.id,
                    bot_id=row.owner_bot_id,
                    error=str(exc),
                )

        self._task_registry.spawn_background(f"once-wait-wake:{row.id}", _dispatch_wake())

    async def _require_bot(self, bot_id: str) -> BotRow:
        bot = await self._wf_repo.get_bot(bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return bot

    async def _resolve_auth_mode(self, harness_id: str) -> AuthMode:
        if harness_id == "native":
            return "api_key"
        if self._auth_mode_resolver is not None:
            return await self._auth_mode_resolver.resolve_auth_mode(harness_id)
        return "unknown"

    async def _enforce_runtime_compliance(self, wf: WorkflowRow, bot: BotRow) -> None:
        auth_mode = await self._resolve_auth_mode(bot.default_harness_id)
        enforce_workflow_cli_compliance(
            harness_id=bot.default_harness_id,
            auth_mode=auth_mode,
            trigger_kind=cast(WorkflowTriggerKind, wf.trigger_kind),
            schedule_expr=wf.schedule_expr,
            overlap_policy=cast(WorkflowOverlapPolicy, wf.overlap_policy),
        )


__all__ = [
    "DEFAULT_SCHEDULER_POLL_INTERVAL_S",
    "WorkflowEngine",
]
