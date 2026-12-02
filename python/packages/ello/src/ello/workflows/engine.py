# pyright: strict
"""WorkflowEngine 核心调度、零 Token `--precheck` 短路、防重叠队列、投递编排与统一 Inbox 失败告警引擎。"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import time
from collections import deque
from collections.abc import Mapping
from contextlib import ExitStack
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import TYPE_CHECKING, Any, Literal, cast
from weakref import WeakValueDictionary

from loguru import logger
from pydantic import JsonValue
from sqlalchemy import and_, or_, select, update

from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator, RunTaskRegistry
from ello.db.uow import utc
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, ConnectorRow, ProjectRow, WorkflowRow, WorkflowRunRow, WorktreeRow
from ello.db.v2_schema import (
    WorkflowDeliveryPolicy,
    WorkflowDeliveryStatus,
    WorkflowLastStatus,
    WorkflowOverlapPolicy,
    WorkflowRunSource,
    WorkflowRunStatus,
    WorkflowTriggerKind,
)
from ello.harness.v2.base import AuthMode
from ello.observability.context import log_context_scope
from ello.realtime.hub import RealtimeHub
from ello.realtime.redaction import SecretRedactor
from ello.repositories.v2._base import UNSET
from ello.repositories.v2.bots import BotRepository
from ello.repositories.v2.projects import ProjectRepository, WorktreeRepository
from ello.repositories.v2.workflows import WorkflowRepository, WorkflowRunRepository
from ello.services.inbox_v2 import FailInboxPayload, InboxService
from ello.services.runs.ports import PRIORITY_WORKFLOW_MANUAL, PRIORITY_WORKFLOW_SCHEDULED
from ello.tracing.context import (
    W3CTraceContext,
    get_current_trace_context,
    new_trace_context,
    parse_traceparent,
    trace_context_scope,
)

from .compliance import AuthModeResolver, enforce_workflow_cli_compliance
from .errors import WorkflowInvalidCursorError, WorkflowValidationError
from .models import (
    CreateWorkflowInput,
    TriggerEventResponse,
    TriggerWorkflowResponse,
    UpdateWorkflowInput,
    WorkflowPage,
    WorkflowRunPage,
    WorkflowRunView,
    WorkflowView,
)
from .ports import (
    DeliveryPort,
    WorkflowDeliveryRequest,
    WorkflowExecutionOutcome,
    WorkflowExecutionRequest,
    WorkflowRunExecutorPort,
    should_deliver_summary,
)
from .precheck import PrecheckRunner, parse_precheck_pipeline, render_workflow_prompt
from .schedule import (
    compute_next_fire_at,
    matches_event_pattern,
    validate_event_pattern,
    validate_schedule_for_trigger,
)

if TYPE_CHECKING:
    from ello.tracing.harness import WorkflowRunSpan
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


@dataclass(frozen=True, slots=True)
class _QueuedTrigger:
    workflow_id: str
    workflow_run_id: str
    trigger_source: WorkflowRunSource
    event_name: str | None
    event_payload: dict[str, JsonValue]
    override_prompt: str | None
    traceparent: str | None = None
    tracestate: str | None = None


def _encode_pair_cursor(ts: str, entity_id: str) -> str:
    raw = f"{ts}|{entity_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def _decode_pair_cursor(cursor: str | None) -> tuple[str, str] | None:
    if not cursor:
        return None
    try:
        decoded = base64.b64decode(cursor, altchars=b"-_", validate=True).decode("utf-8")
    except ValueError as exc:
        raise WorkflowInvalidCursorError("Invalid pagination cursor.") from exc
    parts = decoded.split("|")
    if len(parts) != 2 or not parts[0] or not parts[1]:
        raise WorkflowInvalidCursorError("Invalid pagination cursor.")
    return parts[0], parts[1]


def _workflow_to_view(row: WorkflowRow) -> WorkflowView:
    return WorkflowView(
        id=row.id,
        name=row.name,
        bot_id=row.bot_id,
        project_id=row.project_id,
        worktree_id=row.worktree_id,
        trigger_kind=cast(WorkflowTriggerKind, row.trigger_kind),
        schedule_expr=row.schedule_expr,
        timezone=row.timezone,
        overlap_policy=cast(WorkflowOverlapPolicy, row.overlap_policy),
        precheck_cmd=row.precheck_cmd,
        precheck_timeout_s=row.precheck_timeout_s,
        prompt=row.prompt,
        delivery_policy=cast(WorkflowDeliveryPolicy, row.delivery_policy),
        target_connector_id=row.target_connector_id,
        target_peer_id=row.target_peer_id,
        enabled=bool(row.enabled),
        next_fire_at=row.next_fire_at,
        last_run_id=row.last_run_id,
        last_status=cast(WorkflowLastStatus, row.last_status),
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def _run_to_view(row: WorkflowRunRow) -> WorkflowRunView:
    return WorkflowRunView(
        id=row.id,
        workflow_id=row.workflow_id,
        session_id=row.session_id,
        run_id=row.run_id,
        trigger_source=cast(WorkflowRunSource, row.trigger_source),
        status=cast(WorkflowRunStatus, row.status),
        precheck_exit=row.precheck_exit,
        precheck_output=row.precheck_output,
        delivery_status=cast(WorkflowDeliveryStatus, row.delivery_status) if row.delivery_status is not None else None,
        duration_ms=row.duration_ms,
        error_message=row.error_message,
        started_at=row.started_at,
        ended_at=row.ended_at,
    )


def _clean_optional_text(value: str | None) -> str | None:
    if value is None:
        return None
    stripped = value.strip()
    return stripped or None


class WorkflowEngine:
    """Ello v2 统一工作流引擎：支持 4 类触发器、防重叠、零 Token `--precheck`、CLI 合规门禁与 202 异步追踪。"""

    def __init__(
        self,
        *,
        db: V2Database,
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
        self._executor = executor
        self._realtime = realtime
        self._lifespan = lifespan
        self._task_registry = (
            task_registry
            if task_registry is not None
            else (lifespan.registry if lifespan is not None else RunTaskRegistry())
        )
        self._redactor = redactor or (realtime.redactor if realtime is not None else SecretRedactor())
        self._tracing = tracing
        self._inbox = inbox_service or InboxService(db, hub=realtime)
        self._delivery = delivery_port
        self._precheck = precheck_runner or PrecheckRunner(redactor=self._redactor)
        self._auth_mode_resolver = auth_mode_resolver
        self._default_workspace_root = default_workspace_root
        self._poll_interval_s = poll_interval_s

        self._wf_repo = WorkflowRepository(db)
        self._run_repo = WorkflowRunRepository(db)
        self._bot_repo = BotRepository(db)
        self._project_repo = ProjectRepository(db)
        self._worktree_repo = WorktreeRepository(db)

        self._wf_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()
        self._active_runs: dict[str, set[str]] = {}
        self._queued_runs: dict[str, deque[_QueuedTrigger]] = {}
        self._wake_event = asyncio.Event()
        self._scheduler_task: asyncio.Task[None] | None = None
        self._stopped = False
        self._lifespan_registered = False
        if self._lifespan is not None:
            self._lifespan.register_ingress_stopper("workflow-engine", self._on_draining)
            self._lifespan_registered = True

    @property
    def db(self) -> V2Database:
        """底层控制面 v2 数据库实例。"""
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
        return self._scheduler_task is not None and not self._scheduler_task.done()

    def _assert_accepting(self) -> None:
        if self.is_draining:
            raise ServerDrainingError()

    def _on_draining(self) -> None:
        self._stopped = True
        self._wake_event.set()

    def _lock_for(self, workflow_id: str) -> asyncio.Lock:
        lock = self._wf_locks.get(workflow_id)
        if lock is None:
            lock = asyncio.Lock()
            self._wf_locks[workflow_id] = lock
        return lock

    def start(self) -> asyncio.Task[None]:
        """启动受 `RunTaskRegistry` 托管的异步调度循环（幂等）。"""
        self._assert_accepting()
        if self._scheduler_task is not None and not self._scheduler_task.done():
            return self._scheduler_task
        self._stopped = False
        self._scheduler_task = self._task_registry.spawn_background("workflow-scheduler", self._scheduler_loop())
        return self._scheduler_task

    async def stop(self) -> None:
        """优雅停止调度循环并等待其退出（不遗留游离 Task）。"""
        self._stopped = True
        self._wake_event.set()
        task = self._scheduler_task
        self._scheduler_task = None
        if task is not None and not task.done():
            task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await task

    async def wait_idle(self, *, timeout: float = 5.0) -> None:
        """等待当前所有已派发的工作流执行任务完成（供单测与停机验证使用）。"""

        async def _drain() -> None:
            while True:
                pending = [
                    task
                    for task in self._task_registry.active_tasks()
                    if task is not self._scheduler_task and not task.done()
                ]
                if not pending:
                    return
                await asyncio.gather(*pending, return_exceptions=True)

        await asyncio.wait_for(_drain(), timeout=timeout)

    # ==================== CRUD & Query ====================

    async def create_workflow(self, payload: CreateWorkflowInput) -> WorkflowView:
        """创建工作流：校验关联实体、调度表达式、precheck 语法与 CLI 防封号合规门禁。"""
        self._assert_accepting()
        bot = await self._require_bot(payload.bot_id)
        await self._validate_references(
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
        view = _workflow_to_view(row)
        self._emit_workflow_global(view, op="created")
        self._wake_event.set()
        return view

    async def get_workflow(self, workflow_id: str) -> WorkflowView:
        """按主键查询单个工作流定义；不存在时抛出 `ResourceNotFoundError`（404）。"""
        row = await self._wf_repo.get(workflow_id)
        if row is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        return _workflow_to_view(row)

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
        clamped = max(1, min(limit, 200))
        decoded = _decode_pair_cursor(cursor)
        async with self._db.read_session() as session:
            stmt = select(WorkflowRow)
            if bot_id is not None:
                stmt = stmt.where(WorkflowRow.bot_id == bot_id)
            if enabled_only:
                stmt = stmt.where(WorkflowRow.enabled == 1)
            if trigger_kind is not None:
                stmt = stmt.where(WorkflowRow.trigger_kind == trigger_kind)
            if decoded is not None:
                cur_ts, cur_id = decoded
                stmt = stmt.where(
                    or_(
                        WorkflowRow.updated_at < cur_ts,
                        and_(WorkflowRow.updated_at == cur_ts, WorkflowRow.id < cur_id),
                    )
                )
            stmt = stmt.order_by(WorkflowRow.updated_at.desc(), WorkflowRow.id.desc()).limit(clamped + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > clamped
        page_rows = rows[:clamped]
        next_cur = _encode_pair_cursor(page_rows[-1].updated_at, page_rows[-1].id) if has_more and page_rows else None
        return WorkflowPage(
            items=tuple(_workflow_to_view(r) for r in page_rows),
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
        await self._validate_references(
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
        view = _workflow_to_view(updated)
        self._emit_workflow_global(view, op="updated")
        self._wake_event.set()
        return view

    async def delete_workflow(self, workflow_id: str) -> None:
        """删除工作流定义并清理其内存排队触发记录。"""
        self._assert_accepting()
        existing = await self._wf_repo.get(workflow_id)
        if existing is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        await self._wf_repo.delete(workflow_id)
        self._queued_runs.pop(workflow_id, None)
        if self._realtime is not None and not self._realtime.is_closed:
            self._realtime.publish_global(
                "workflow",
                workflow_id,
                "deleted",
                scope={"bot_id": existing.bot_id},
                payload={"workflow_id": workflow_id},
            )
        self._wake_event.set()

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
        clamped = max(1, min(limit, 200))
        decoded = _decode_pair_cursor(cursor)
        async with self._db.read_session() as session:
            stmt = select(WorkflowRunRow).where(WorkflowRunRow.workflow_id == workflow_id)
            if decoded is not None:
                cur_ts, cur_id = decoded
                stmt = stmt.where(
                    or_(
                        WorkflowRunRow.started_at < cur_ts,
                        and_(WorkflowRunRow.started_at == cur_ts, WorkflowRunRow.id < cur_id),
                    )
                )
            stmt = stmt.order_by(WorkflowRunRow.started_at.desc(), WorkflowRunRow.id.desc()).limit(clamped + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > clamped
        page_rows = rows[:clamped]
        next_cur = _encode_pair_cursor(page_rows[-1].started_at, page_rows[-1].id) if has_more and page_rows else None
        return WorkflowRunPage(
            items=tuple(_run_to_view(r) for r in page_rows),
            next_cursor=next_cur,
            has_more=has_more,
        )

    # ==================== Triggering & Scheduling ====================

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
        self._assert_accepting()
        wf = await self._wf_repo.get(workflow_id)
        if wf is None:
            raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
        bot = await self._require_bot(wf.bot_id)
        await self._enforce_runtime_compliance(wf, bot)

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
            run_view = _run_to_view(run_row)
            self._emit_run_global(wf.bot_id, run_view, op="created")

            ambient_trace = get_current_trace_context()
            trigger = _QueuedTrigger(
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
        self._assert_accepting()
        normalized = validate_event_pattern(event_name)
        async with self._db.read_session() as session:
            stmt = (
                select(WorkflowRow)
                .where(WorkflowRow.enabled == 1, WorkflowRow.trigger_kind == "event")
                .order_by(WorkflowRow.created_at.asc(), WorkflowRow.id.asc())
            )
            candidates = list((await session.execute(stmt)).scalars().all())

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
        if self.is_draining:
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
            await self._update_workflow_runtime_fields(
                wf.id,
                bot_id=wf.bot_id,
                next_fire_at=utc(next_dt) if next_dt is not None else None,
            )
            bot = await self._bot_repo.get(wf.bot_id)
            if bot is None or bot.enabled == 0 or bot.paused == 1 or bot.archived_at is not None:
                continue
            try:
                res = await self.trigger_workflow(wf.id, source="schedule")
            except ServerDrainingError:
                break
            except Exception as exc:  # noqa: BLE001  # 单条到期工作流合规/配置异常不得阻断其余工作流调度
                logger.warning("工作流 {} 到期触发被拦截: {}", wf.id, exc)
                await self._record_inbox_failure(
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
        while not self.is_draining:
            await self.tick_due()
            sleep_s = await self._compute_sleep_seconds()
            self._wake_event.clear()
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(self._wake_event.wait(), timeout=sleep_s)

    async def _compute_sleep_seconds(self) -> float:
        async with self._db.read_session() as session:
            stmt = (
                select(WorkflowRow.next_fire_at)
                .where(WorkflowRow.enabled == 1, WorkflowRow.next_fire_at.is_not(None))
                .order_by(WorkflowRow.next_fire_at.asc())
                .limit(1)
            )
            earliest = (await session.execute(stmt)).scalar_one_or_none()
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

    # ==================== Execution Pipeline ====================

    def _spawn_execution(self, trigger: _QueuedTrigger) -> None:
        self._task_registry.spawn_background(
            f"workflow-run:{trigger.workflow_run_id}",
            self._run_lifecycle(trigger),
        )

    async def _run_lifecycle(self, trigger: _QueuedTrigger) -> None:
        try:
            await self._execute_single_run(trigger)
        finally:
            await self._release_and_drain_queue(trigger.workflow_id, trigger.workflow_run_id)

    async def _release_and_drain_queue(self, workflow_id: str, workflow_run_id: str) -> None:
        async with self._lock_for(workflow_id):
            active = self._active_runs.get(workflow_id)
            if active is not None:
                active.discard(workflow_run_id)
                if not active:
                    self._active_runs.pop(workflow_id, None)
            if self.is_draining:
                return
            queue = self._queued_runs.get(workflow_id)
            if queue and workflow_id not in self._active_runs:
                next_trigger = queue.popleft()
                if not queue:
                    self._queued_runs.pop(workflow_id, None)
                self._active_runs.setdefault(workflow_id, set()).add(next_trigger.workflow_run_id)
                self._spawn_execution(next_trigger)

    def _enter_workflow_tracing(
        self,
        stack: ExitStack,
        *,
        wf: WorkflowRow,
        trigger: _QueuedTrigger,
    ) -> tuple[WorkflowRunSpan | None, W3CTraceContext | None]:
        parent_w3c = (
            parse_traceparent(trigger.traceparent, tracestate=trigger.tracestate)
            if trigger.traceparent
            else get_current_trace_context()
        )
        wf_span: WorkflowRunSpan | None = None
        active_w3c: W3CTraceContext | None
        if self._tracing is not None:
            wf_span = self._tracing.start_workflow_run(
                workflow_id=wf.id,
                workflow_run_id=trigger.workflow_run_id,
                bot_id=wf.bot_id,
                trigger_source=trigger.trigger_source,
                parent_context=parent_w3c,
            )
            active_w3c = wf_span.trace_context
        else:
            active_w3c = parent_w3c.child() if parent_w3c is not None else new_trace_context()
            stack.enter_context(trace_context_scope(active_w3c))

        stack.enter_context(
            log_context_scope(
                trace_id=active_w3c.trace_id if active_w3c is not None else None,
                span_id=active_w3c.span_id if active_w3c is not None else None,
                bot_id=wf.bot_id,
            )
        )
        return wf_span, active_w3c

    async def _execute_single_run(self, trigger: _QueuedTrigger) -> None:
        started = time.monotonic()
        wf = await self._wf_repo.get(trigger.workflow_id)
        if wf is None:
            return
        with ExitStack() as stack:
            wf_span, active_w3c = self._enter_workflow_tracing(stack, wf=wf, trigger=trigger)
            wf_status: Literal["completed", "failed", "cancelled"] = "completed"
            wf_err_type: str | None = None
            wf_err_msg: str | None = None
            try:
                bot = await self._bot_repo.get(wf.bot_id)
                if bot is None:
                    wf_status = "failed"
                    wf_err_type = "BOT_NOT_FOUND"
                    wf_err_msg = f"Target bot '{wf.bot_id}' no longer exists."
                    await self._mark_run_failed(
                        wf=wf,
                        wfr_id=trigger.workflow_run_id,
                        harness_id="native",
                        error_code=wf_err_type,
                        error_message=wf_err_msg,
                        duration_ms=int((time.monotonic() - started) * 1000),
                    )
                    return

                precheck_exit: int | None = None
                precheck_output: str | None = None
                if wf.precheck_cmd:
                    passed, precheck_exit, precheck_output = await self._run_precheck_stage(
                        wf=wf,
                        bot=bot,
                        wfr_id=trigger.workflow_run_id,
                        started=started,
                    )
                    if not passed:
                        return

                run_ok = await self._run_bot_and_deliver_stage(
                    wf=wf,
                    bot=bot,
                    trigger=trigger,
                    precheck_exit=precheck_exit,
                    precheck_output=precheck_output,
                    started=started,
                    trace_context=active_w3c,
                )
                if not run_ok:
                    wf_status = "failed"
                    wf_err_type = "WORKFLOW_RUN_FAILED"
            except asyncio.CancelledError:
                wf_status = "cancelled"
                raise
            except BaseException as exc:
                wf_status = "failed"
                wf_err_type = type(exc).__name__
                wf_err_msg = str(exc)
                raise
            finally:
                if wf_span is not None:
                    wf_span.finish(status=wf_status, error_type=wf_err_type, error_message=wf_err_msg)

    async def _run_precheck_stage(
        self,
        *,
        wf: WorkflowRow,
        bot: BotRow,
        wfr_id: str,
        started: float,
    ) -> tuple[bool, int | None, str | None]:
        precheck_cmd = wf.precheck_cmd
        if not precheck_cmd:
            return True, None, None
        row = await self._run_repo.update_status(wfr_id, status="prechecking")
        self._emit_run_global(wf.bot_id, _run_to_view(row), op="updated")

        cwd = await self._resolve_worktree_cwd(wf)
        result = await self._precheck.run(precheck_cmd, cwd=cwd, timeout_s=wf.precheck_timeout_s)
        duration_ms = max(result.duration_ms, int((time.monotonic() - started) * 1000))

        if result.timed_out or result.error is not None:
            code = "PRECHECK_TIMEOUT" if result.timed_out else "PRECHECK_ERROR"
            await self._mark_run_failed(
                wf=wf,
                wfr_id=wfr_id,
                harness_id=bot.default_harness_id,
                error_code=code,
                error_message=result.error or "Precheck execution failed.",
                duration_ms=duration_ms,
                precheck_exit=result.exit_code,
                precheck_output=result.output,
            )
            return False, result.exit_code, result.output

        if result.skipped:
            skipped_row = await self._run_repo.update_status(
                wfr_id,
                status="skipped_precheck",
                precheck_exit=result.exit_code,
                precheck_output=result.output,
                delivery_status="skipped",
                duration_ms=duration_ms,
            )
            await self._update_workflow_runtime_fields(
                wf.id,
                bot_id=wf.bot_id,
                last_run_id=wfr_id,
                last_status="skipped_precheck",
            )
            self._emit_run_global(wf.bot_id, _run_to_view(skipped_row), op="updated")
            return False, result.exit_code, result.output

        return True, result.exit_code, result.output

    async def _run_bot_and_deliver_stage(
        self,
        *,
        wf: WorkflowRow,
        bot: BotRow,
        trigger: _QueuedTrigger,
        precheck_exit: int | None,
        precheck_output: str | None,
        started: float,
        trace_context: W3CTraceContext | None = None,
    ) -> bool:
        wfr_id = trigger.workflow_run_id
        running_row = await self._run_repo.update_status(
            wfr_id,
            status="running",
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
        )
        await self._update_workflow_runtime_fields(wf.id, bot_id=wf.bot_id, last_run_id=wfr_id, last_status="running")
        self._emit_run_global(wf.bot_id, _run_to_view(running_row), op="updated")

        bound_session_id: str | None = None
        bound_run_id: str | None = None

        async def _on_session_created(session_id: str, run_id: str | None) -> None:
            nonlocal bound_session_id, bound_run_id
            bound_session_id = session_id
            if run_id is not None:
                bound_run_id = run_id
            updated_row = await self._run_repo.update_status(
                wfr_id,
                status="running",
                session_id=session_id,
                run_id=run_id,
            )
            self._emit_run_global(wf.bot_id, _run_to_view(updated_row), op="updated")

        base_prompt = trigger.override_prompt or wf.prompt
        rendered_prompt = render_workflow_prompt(
            base_prompt,
            precheck_output=precheck_output,
            event_name=trigger.event_name,
            event_payload=trigger.event_payload or None,
        )
        priority = PRIORITY_WORKFLOW_MANUAL if trigger.trigger_source == "manual" else PRIORITY_WORKFLOW_SCHEDULED
        exec_req = WorkflowExecutionRequest(
            workflow_id=wf.id,
            workflow_run_id=wfr_id,
            bot_id=wf.bot_id,
            harness_id=bot.default_harness_id,
            prompt=rendered_prompt,
            trigger_source=trigger.trigger_source,
            priority=priority,
            project_id=wf.project_id,
            worktree_id=wf.worktree_id,
            precheck_output=precheck_output,
            event_name=trigger.event_name,
            event_payload=trigger.event_payload,
            on_session_created=_on_session_created,
            traceparent=trace_context.traceparent if trace_context is not None else trigger.traceparent,
            tracestate=trace_context.tracestate if trace_context is not None else trigger.tracestate,
        )

        try:
            outcome = await self._executor.execute(exec_req)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001  # 后台执行任务边界必须捕获并记录失败与 Inbox 告警
            logger.exception("工作流执行异常 workflow_id={} workflow_run_id={}", wf.id, wfr_id)
            await self._mark_run_failed(
                wf=wf,
                wfr_id=wfr_id,
                harness_id=bot.default_harness_id,
                error_code="WORKFLOW_EXECUTION_ERROR",
                error_message=str(exc) or exc.__class__.__name__,
                duration_ms=int((time.monotonic() - started) * 1000),
                session_id=bound_session_id,
                run_id=bound_run_id,
                precheck_exit=precheck_exit,
                precheck_output=precheck_output,
            )
            return False

        duration_ms = int((time.monotonic() - started) * 1000)
        final_session_id = outcome.session_id or bound_session_id
        final_run_id = outcome.run_id or bound_run_id
        if outcome.status != "completed":
            await self._mark_run_failed(
                wf=wf,
                wfr_id=wfr_id,
                harness_id=bot.default_harness_id,
                error_code=outcome.error_code or f"WORKFLOW_RUN_{outcome.status.upper()}",
                error_message=outcome.error_message or f"Workflow run ended with status '{outcome.status}'.",
                duration_ms=duration_ms,
                session_id=final_session_id,
                run_id=final_run_id,
                precheck_exit=precheck_exit,
                precheck_output=precheck_output,
            )
            return False

        delivery_status, delivery_error = await self._dispatch_delivery(
            wf=wf,
            bot=bot,
            wfr_id=wfr_id,
            outcome=outcome,
            session_id=final_session_id,
            run_id=final_run_id,
        )
        done_row = await self._run_repo.update_status(
            wfr_id,
            status="completed",
            session_id=final_session_id,
            run_id=final_run_id,
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
            delivery_status=delivery_status,
            duration_ms=duration_ms,
            error_message=delivery_error,
        )
        await self._update_workflow_runtime_fields(
            wf.id,
            bot_id=wf.bot_id,
            last_run_id=wfr_id,
            last_status="completed",
        )
        self._emit_run_global(wf.bot_id, _run_to_view(done_row), op="updated")
        return True

    async def _dispatch_delivery(
        self,
        *,
        wf: WorkflowRow,
        bot: BotRow,
        wfr_id: str,
        outcome: WorkflowExecutionOutcome,
        session_id: str | None,
        run_id: str | None,
    ) -> tuple[WorkflowDeliveryStatus, str | None]:
        policy = cast(WorkflowDeliveryPolicy, wf.delivery_policy)
        if not should_deliver_summary(
            policy,
            summary=outcome.summary,
            is_alert=outcome.is_alert,
            target_connector_id=wf.target_connector_id,
            target_peer_id=wf.target_peer_id,
        ):
            return "skipped", None
        if self._delivery is None or wf.target_connector_id is None or wf.target_peer_id is None:
            return "skipped", None

        safe_summary = self._redactor.redact_text(outcome.summary)
        req = WorkflowDeliveryRequest(
            workflow_id=wf.id,
            workflow_run_id=wfr_id,
            bot_id=wf.bot_id,
            connector_id=wf.target_connector_id,
            peer_id=wf.target_peer_id,
            summary=safe_summary,
            idem_key=f"workflow:{wfr_id}",
            session_id=session_id,
            run_id=run_id,
            is_alert=outcome.is_alert,
        )
        try:
            res = await self._delivery.deliver(req)
        except asyncio.CancelledError:
            raise
        except Exception as exc:  # noqa: BLE001  # 投递异常需落盘并写入 Inbox fail 项
            safe_err = self._redactor.redact_text(str(exc) or exc.__class__.__name__)
            await self._record_inbox_failure(
                bot_id=wf.bot_id,
                ref_id=wfr_id,
                title=f"Workflow '{wf.name}' delivery failed",
                error_code="WORKFLOW_DELIVERY_FAILED",
                error_message=safe_err,
                session_id=session_id,
                run_id=run_id,
                connector_id=wf.target_connector_id,
                harness_id=bot.default_harness_id,
                retryable=True,
            )
            return "failed", safe_err

        if res.delivered:
            return "sent", None

        safe_err = self._redactor.redact_text(res.error_message or "Workflow summary delivery failed.")
        await self._record_inbox_failure(
            bot_id=wf.bot_id,
            ref_id=wfr_id,
            title=f"Workflow '{wf.name}' delivery failed",
            error_code=res.error_code or "WORKFLOW_DELIVERY_FAILED",
            error_message=safe_err,
            session_id=session_id,
            run_id=run_id,
            connector_id=wf.target_connector_id,
            harness_id=bot.default_harness_id,
            retryable=res.retryable,
        )
        return "failed", safe_err

    async def _mark_run_failed(
        self,
        *,
        wf: WorkflowRow,
        wfr_id: str,
        harness_id: str,
        error_code: str,
        error_message: str,
        duration_ms: int,
        session_id: str | None = None,
        run_id: str | None = None,
        precheck_exit: int | None = None,
        precheck_output: str | None = None,
    ) -> None:
        safe_msg = self._redactor.redact_text(error_message).strip() or "Workflow execution failed."
        failed_row = await self._run_repo.update_status(
            wfr_id,
            status="failed",
            session_id=session_id,
            run_id=run_id,
            precheck_exit=precheck_exit,
            precheck_output=precheck_output,
            delivery_status="skipped",
            duration_ms=duration_ms,
            error_message=safe_msg,
        )
        await self._update_workflow_runtime_fields(
            wf.id,
            bot_id=wf.bot_id,
            last_run_id=wfr_id,
            last_status="failed",
        )
        self._emit_run_global(wf.bot_id, _run_to_view(failed_row), op="updated")
        await self._record_inbox_failure(
            bot_id=wf.bot_id,
            ref_id=wfr_id,
            title=f"Workflow '{wf.name}' failed",
            error_code=error_code,
            error_message=safe_msg,
            session_id=session_id,
            run_id=run_id,
            harness_id=harness_id,
            retryable=True,
        )

    async def _record_inbox_failure(
        self,
        *,
        bot_id: str,
        ref_id: str,
        title: str,
        error_code: str,
        error_message: str,
        session_id: str | None = None,
        run_id: str | None = None,
        connector_id: str | None = None,
        harness_id: str | None = None,
        retryable: bool = True,
    ) -> None:
        safe_msg = self._redactor.redact_text(error_message).strip() or "Workflow failure"
        payload = FailInboxPayload(
            failure_source="workflow",
            ref_id=ref_id,
            connector_id=connector_id,
            harness_id=harness_id,
            error_code=error_code,
            error_message=safe_msg,
            retryable=retryable,
            priority="normal",
        )
        await self._inbox.create_item(
            kind="fail",
            bot_id=bot_id,
            session_id=session_id,
            run_id=run_id,
            title=title,
            summary=safe_msg[:200],
            payload=payload,
        )

    # ==================== Helpers ====================

    async def _require_bot(self, bot_id: str) -> BotRow:
        bot = await self._bot_repo.get(bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return bot

    async def _validate_references(
        self,
        *,
        project_id: str | None,
        worktree_id: str | None,
        target_connector_id: str | None,
    ) -> None:
        if project_id is not None and await self._project_repo.get(project_id) is None:
            raise ResourceNotFoundError(entity="project", entity_id=project_id)
        if worktree_id is not None:
            wt = await self._worktree_repo.get(worktree_id)
            if wt is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
            if project_id is not None and wt.project_id != project_id:
                raise WorkflowValidationError(
                    f"Worktree '{worktree_id}' does not belong to project '{project_id}'.",
                    details={"project_id": project_id, "worktree_id": worktree_id},
                )
        if target_connector_id is not None:
            async with self._db.read_session() as session:
                conn = await session.get(ConnectorRow, target_connector_id)
            if conn is None:
                raise ResourceNotFoundError(entity="connector", entity_id=target_connector_id)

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

    async def _resolve_worktree_cwd(self, wf: WorkflowRow) -> Path:
        if wf.worktree_id is not None:
            wt: WorktreeRow | None = await self._worktree_repo.get(wf.worktree_id)
            if wt is not None:
                return Path(wt.path)
        if wf.project_id is not None:
            proj: ProjectRow | None = await self._project_repo.get(wf.project_id)
            if proj is not None:
                return Path(proj.root_path)
        base = self._default_workspace_root or (self._db.home / "bots" / wf.bot_id / "workspace")
        await asyncio.to_thread(base.mkdir, parents=True, exist_ok=True)
        return base

    async def _update_workflow_runtime_fields(
        self,
        workflow_id: str,
        *,
        bot_id: str,
        last_run_id: str | None = None,
        last_status: WorkflowLastStatus | None = None,
        next_fire_at: str | Literal["__UNSET__"] | None = "__UNSET__",
    ) -> None:
        values: dict[str, Any] = {"updated_at": self._db.now()}
        patch: dict[str, JsonValue] = {}
        if last_run_id is not None:
            values["last_run_id"] = last_run_id
            patch["last_run_id"] = last_run_id
        if last_status is not None:
            values["last_status"] = last_status
            patch["last_status"] = last_status
        if next_fire_at != "__UNSET__":
            values["next_fire_at"] = next_fire_at
            patch["next_fire_at"] = next_fire_at
        async with self._db.uow() as uow:
            await uow.session.execute(update(WorkflowRow).where(WorkflowRow.id == workflow_id).values(**values))
            uow.track("workflow", "state_changed", workflow_id, scope={"bot_id": bot_id}, patch=patch)
        if self._realtime is not None and not self._realtime.is_closed:
            self._realtime.publish_global(
                "workflow",
                workflow_id,
                "updated",
                scope={"bot_id": bot_id},
                payload=patch,
            )

    def _emit_workflow_global(self, view: WorkflowView, *, op: Literal["created", "updated"]) -> None:
        if self._realtime is None or self._realtime.is_closed:
            return
        self._realtime.publish_global(
            "workflow",
            view.id,
            op,
            revision=view.revision,
            scope={"bot_id": view.bot_id},
            payload={
                "workflow_id": view.id,
                "name": view.name,
                "trigger_kind": view.trigger_kind,
                "enabled": view.enabled,
                "last_status": view.last_status,
                "next_fire_at": view.next_fire_at,
            },
        )

    def _emit_run_global(self, bot_id: str, view: WorkflowRunView, *, op: Literal["created", "updated"]) -> None:
        if self._realtime is None or self._realtime.is_closed:
            return
        scope: dict[str, str] = {"bot_id": bot_id, "workflow_id": view.workflow_id}
        if view.session_id is not None:
            scope["session_id"] = view.session_id
        self._realtime.publish_global(
            "workflow_run",
            view.id,
            op,
            event="workflow_run.updated",
            scope=scope,
            payload={
                "workflow_id": view.workflow_id,
                "workflow_run_id": view.id,
                "session_id": view.session_id,
                "run_id": view.run_id,
                "trigger_source": view.trigger_source,
                "status": view.status,
                "precheck_exit": view.precheck_exit,
                "delivery_status": view.delivery_status,
                "duration_ms": view.duration_ms,
                "error_message": view.error_message,
            },
        )


__all__ = [
    "DEFAULT_SCHEDULER_POLL_INTERVAL_S",
    "WorkflowEngine",
]
