# pyright: strict
"""工作流引擎强类型 Pydantic 输入、视图、分页、排队触发与行转换模型。"""

from __future__ import annotations

import base64
from dataclasses import dataclass
from typing import Literal, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models import (
    WorkflowDeliveryPolicy,
    WorkflowDeliveryStatus,
    WorkflowLastStatus,
    WorkflowOverlapPolicy,
    WorkflowRow,
    WorkflowRunRow,
    WorkflowRunSource,
    WorkflowRunStatus,
    WorkflowTriggerKind,
)

from .errors import WorkflowInvalidCursorError

type TriggerDisposition = Literal["queued", "skipped_overlap"]


@dataclass(frozen=True, slots=True)
class QueuedTrigger:
    """进入内存调度/执行管线的单次工作流触发上下文。"""

    workflow_id: str
    workflow_run_id: str
    trigger_source: WorkflowRunSource
    event_name: str | None
    event_payload: dict[str, JsonValue]
    override_prompt: str | None
    traceparent: str | None = None
    tracestate: str | None = None


class CreateWorkflowInput(BaseModel):
    """创建工作流的严格请求模型（`extra='forbid'`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1, max_length=120)
    bot_id: str = Field(min_length=1)
    project_id: str | None = Field(default=None, min_length=1)
    worktree_id: str | None = Field(default=None, min_length=1)
    trigger_kind: WorkflowTriggerKind
    schedule_expr: str | None = None
    timezone: str = Field(default="UTC", min_length=1)
    overlap_policy: WorkflowOverlapPolicy = "skip"
    precheck_cmd: str | None = None
    precheck_timeout_s: int = Field(default=15, ge=1, le=300)
    prompt: str = Field(min_length=1)
    delivery_policy: WorkflowDeliveryPolicy = "on_non_empty"
    target_connector_id: str | None = Field(default=None, min_length=1)
    target_peer_id: str | None = Field(default=None, min_length=1)
    enabled: bool = True


class UpdateWorkflowInput(BaseModel):
    """按乐观锁 `expected_revision` 更新工作流的严格 PATCH 模型（禁止修改只读衍生字段）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int = Field(ge=1)
    name: str | None = Field(default=None, min_length=1, max_length=120)
    project_id: str | None = None
    worktree_id: str | None = None
    trigger_kind: WorkflowTriggerKind | None = None
    schedule_expr: str | None = None
    timezone: str | None = Field(default=None, min_length=1)
    overlap_policy: WorkflowOverlapPolicy | None = None
    precheck_cmd: str | None = None
    precheck_timeout_s: int | None = Field(default=None, ge=1, le=300)
    prompt: str | None = Field(default=None, min_length=1)
    delivery_policy: WorkflowDeliveryPolicy | None = None
    target_connector_id: str | None = None
    target_peer_id: str | None = None
    enabled: bool | None = None


class WorkflowView(BaseModel):
    """工作流定义的不可变只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    name: str
    bot_id: str
    project_id: str | None = None
    worktree_id: str | None = None
    trigger_kind: WorkflowTriggerKind
    schedule_expr: str | None = None
    timezone: str
    overlap_policy: WorkflowOverlapPolicy
    precheck_cmd: str | None = None
    precheck_timeout_s: int
    prompt: str
    delivery_policy: WorkflowDeliveryPolicy
    target_connector_id: str | None = None
    target_peer_id: str | None = None
    enabled: bool
    next_fire_at: str | None = None
    last_run_id: str | None = None
    last_status: WorkflowLastStatus
    revision: int
    created_at: str
    updated_at: str


class WorkflowRunView(BaseModel):
    """工作流单次执行与前置检查结果的不可变视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    workflow_id: str
    session_id: str | None = None
    run_id: str | None = None
    trigger_source: WorkflowRunSource
    status: WorkflowRunStatus
    precheck_exit: int | None = None
    precheck_output: str | None = None
    delivery_status: WorkflowDeliveryStatus | None = None
    duration_ms: int | None = None
    error_message: str | None = None
    started_at: str
    ended_at: str | None = None


class WorkflowPage(BaseModel):
    """工作流定义游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[WorkflowView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class WorkflowRunPage(BaseModel):
    """工作流执行历史游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[WorkflowRunView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class TriggerWorkflowRequest(BaseModel):
    """手动触发工作流的可选严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    event_payload: dict[str, JsonValue] | None = None
    override_prompt: str | None = Field(default=None, min_length=1)


class TriggerWorkflowResponse(BaseModel):
    """异步触发工作流（`202 Accepted`）的响应模型。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    workflow_id: str
    workflow_run_id: str | None = None
    session_id: str | None = None
    status: WorkflowRunStatus | None = None
    accepted: bool = True
    disposition: TriggerDisposition = "queued"
    active_workflow_run_id: str | None = None


class TriggerEventRequest(BaseModel):
    """事件触发端点（`POST /v1/workflows/events/{event_name}`）的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    payload: dict[str, JsonValue] = Field(default_factory=dict)


class TriggerEventResponse(BaseModel):
    """事件批量匹配触发工作流的响应模型。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    event_name: str
    matched_count: int = Field(ge=0)
    triggered: tuple[TriggerWorkflowResponse, ...]


def encode_pair_cursor(ts: str, entity_id: str) -> str:
    """将 `(timestamp, id)` 编码为 URL 安全的 Base64 游标字符串。"""
    raw = f"{ts}|{entity_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def decode_pair_cursor(cursor: str | None) -> tuple[str, str] | None:
    """解码 `(timestamp, id)` 分页游标，非法时抛出 `WorkflowInvalidCursorError`。"""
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


def workflow_to_view(row: WorkflowRow) -> WorkflowView:
    """将 `WorkflowRow` 转换为不可变 `WorkflowView`。"""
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


def run_to_view(row: WorkflowRunRow) -> WorkflowRunView:
    """将 `WorkflowRunRow` 转换为不可变 `WorkflowRunView`。"""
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


__all__ = [
    "CreateWorkflowInput",
    "QueuedTrigger",
    "TriggerDisposition",
    "TriggerEventRequest",
    "TriggerEventResponse",
    "TriggerWorkflowRequest",
    "TriggerWorkflowResponse",
    "UpdateWorkflowInput",
    "WorkflowPage",
    "WorkflowRunPage",
    "WorkflowRunView",
    "WorkflowView",
    "decode_pair_cursor",
    "encode_pair_cursor",
    "run_to_view",
    "workflow_to_view",
]
