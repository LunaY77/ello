# pyright: strict
"""工作流摘要投递、统一 Inbox 失败告警、全局 SSE 广播与引用校验辅助模块。"""

from __future__ import annotations

import asyncio
from contextlib import ExitStack
from pathlib import Path
from typing import TYPE_CHECKING, Literal, cast

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import (
    BotRow,
    ProjectRow,
    WorkflowDeliveryPolicy,
    WorkflowDeliveryStatus,
    WorkflowLastStatus,
    WorkflowRow,
    WorktreeRow,
)
from ello.observability.context import log_context_scope
from ello.services.inbox import FailInboxPayload, InboxService
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.tracing.context import (
    W3CTraceContext,
    get_current_trace_context,
    new_trace_context,
    parse_traceparent,
    trace_context_scope,
)
from ello_agent.errors import ElloError

from .errors import WorkflowValidationError
from .models import QueuedTrigger, WorkflowRunView, WorkflowView
from .ports import (
    DeliveryPort,
    WorkflowDeliveryRequest,
    WorkflowExecutionOutcome,
    should_deliver_summary,
)
from .repository import WorkflowRepository

if TYPE_CHECKING:
    from ello.tracing.harness import WorkflowRunSpan
    from ello.tracing.pipeline import Tracing

_DELIVERY_ERRORS = (
    ElloError,
    RuntimeError,
    OSError,
    ValueError,
    TypeError,
    LookupError,
    TimeoutError,
)


async def validate_workflow_references(
    wf_repo: WorkflowRepository,
    *,
    project_id: str | None,
    worktree_id: str | None,
    target_connector_id: str | None,
) -> None:
    """校验关联项目、工作树（归属关系）及投递目标连接器是否存在。"""
    if project_id is not None and await wf_repo.get_project(project_id) is None:
        raise ResourceNotFoundError(entity="project", entity_id=project_id)
    if worktree_id is not None:
        wt = await wf_repo.get_worktree(worktree_id)
        if wt is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        if project_id is not None and wt.project_id != project_id:
            raise WorkflowValidationError(
                f"Worktree '{worktree_id}' does not belong to project '{project_id}'.",
                details={"project_id": project_id, "worktree_id": worktree_id},
            )
    if target_connector_id is not None and await wf_repo.get_connector(target_connector_id) is None:
        raise ResourceNotFoundError(entity="connector", entity_id=target_connector_id)


async def record_workflow_inbox_failure(
    inbox: InboxService,
    redactor: SecretRedactor,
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
    """向统一收件箱写入脱敏后的工作流失败告警条目。"""
    safe_msg = redactor.redact_text(error_message).strip() or "Workflow failure"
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
    await inbox.create_item(
        kind="fail",
        bot_id=bot_id,
        session_id=session_id,
        run_id=run_id,
        title=title,
        summary=safe_msg[:200],
        payload=payload,
    )


async def dispatch_workflow_delivery(
    *,
    delivery: DeliveryPort | None,
    inbox: InboxService,
    redactor: SecretRedactor,
    wf: WorkflowRow,
    bot: BotRow,
    wfr_id: str,
    outcome: WorkflowExecutionOutcome,
    session_id: str | None,
    run_id: str | None,
) -> tuple[WorkflowDeliveryStatus, str | None]:
    """依据 `delivery_policy` 决定是否投递结果摘要并在失败时记录 Inbox 告警。"""
    policy = cast(WorkflowDeliveryPolicy, wf.delivery_policy)
    if not should_deliver_summary(
        policy,
        summary=outcome.summary,
        is_alert=outcome.is_alert,
        target_connector_id=wf.target_connector_id,
        target_peer_id=wf.target_peer_id,
    ):
        return "skipped", None
    if delivery is None or wf.target_connector_id is None or wf.target_peer_id is None:
        return "skipped", None

    req = WorkflowDeliveryRequest(
        workflow_id=wf.id,
        workflow_run_id=wfr_id,
        bot_id=wf.bot_id,
        connector_id=wf.target_connector_id,
        peer_id=wf.target_peer_id,
        summary=redactor.redact_text(outcome.summary),
        idem_key=f"workflow:{wfr_id}",
        session_id=session_id,
        run_id=run_id,
        is_alert=outcome.is_alert,
    )
    try:
        res = await delivery.deliver(req)
    except asyncio.CancelledError:
        raise
    except _DELIVERY_ERRORS as exc:
        safe_err = redactor.redact_text(str(exc) or exc.__class__.__name__)
        await record_workflow_inbox_failure(
            inbox,
            redactor,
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

    safe_err = redactor.redact_text(res.error_message or "Workflow summary delivery failed.")
    await record_workflow_inbox_failure(
        inbox,
        redactor,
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


def emit_workflow_global_event(
    realtime: RealtimeHub | None,
    view: WorkflowView,
    *,
    op: Literal["created", "updated"],
) -> None:
    """向全局实时通道广播工作流配置视图变更。"""
    if realtime is None or realtime.is_closed:
        return
    realtime.publish_global(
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


def emit_workflow_run_global_event(
    realtime: RealtimeHub | None,
    bot_id: str,
    view: WorkflowRunView,
    *,
    op: Literal["created", "updated"],
) -> None:
    """向全局实时通道推送工作流单次执行视图变更。"""
    if realtime is None or realtime.is_closed:
        return
    scope: dict[str, str] = {"bot_id": bot_id, "workflow_id": view.workflow_id}
    if view.session_id is not None:
        scope["session_id"] = view.session_id
    realtime.publish_global(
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


async def resolve_workflow_worktree_cwd(
    db: Database,
    wf_repo: WorkflowRepository,
    wf: WorkflowRow,
    *,
    default_workspace_root: Path | None,
) -> Path:
    """解析 `--precheck` 执行目录（Worktree > Project > Bot 工作区）。"""
    if wf.worktree_id is not None:
        wt: WorktreeRow | None = await wf_repo.get_worktree(wf.worktree_id)
        if wt is not None:
            return Path(wt.path)
    if wf.project_id is not None:
        proj: ProjectRow | None = await wf_repo.get_project(wf.project_id)
        if proj is not None:
            return Path(proj.root_path)
    base = default_workspace_root or (db.home / "bots" / wf.bot_id / "workspace")
    await asyncio.to_thread(base.mkdir, parents=True, exist_ok=True)
    return base


async def update_workflow_runtime_fields_and_broadcast(
    wf_repo: WorkflowRepository,
    realtime: RealtimeHub | None,
    workflow_id: str,
    *,
    bot_id: str,
    last_run_id: str | None = None,
    last_status: WorkflowLastStatus | None = None,
    next_fire_at: str | Literal["__UNSET__"] | None = "__UNSET__",
) -> None:
    """持久化工作流运行态字段并向实时通道广播增量更新。"""
    patch = await wf_repo.update_runtime_fields(
        workflow_id,
        bot_id=bot_id,
        last_run_id=last_run_id,
        last_status=last_status,
        next_fire_at=next_fire_at,
    )
    if realtime is not None and not realtime.is_closed:
        realtime.publish_global(
            "workflow",
            workflow_id,
            "updated",
            scope={"bot_id": bot_id},
            payload=patch,
        )


def open_workflow_trace_scope(
    tracing: Tracing | None,
    stack: ExitStack,
    wf: WorkflowRow,
    trigger: QueuedTrigger,
) -> tuple[WorkflowRunSpan | None, W3CTraceContext | None]:
    """初始化工作流执行 Span 与协程日志关联上下文。"""
    parent_w3c = (
        parse_traceparent(trigger.traceparent, tracestate=trigger.tracestate)
        if trigger.traceparent
        else get_current_trace_context()
    )
    wf_span: WorkflowRunSpan | None = None
    active_w3c: W3CTraceContext | None
    if tracing is not None:
        wf_span = tracing.start_workflow_run(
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


__all__ = [
    "dispatch_workflow_delivery",
    "emit_workflow_global_event",
    "emit_workflow_run_global_event",
    "open_workflow_trace_scope",
    "record_workflow_inbox_failure",
    "resolve_workflow_worktree_cwd",
    "update_workflow_runtime_fields_and_broadcast",
    "validate_workflow_references",
]
