# pyright: strict
"""WorkflowEngine 强类型 Pydantic v2 输入、视图、分页与触发响应模型（纯 string、UTC ISO 8601、extra='forbid'）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.db.v2_schema import (
    WorkflowDeliveryPolicy,
    WorkflowDeliveryStatus,
    WorkflowLastStatus,
    WorkflowOverlapPolicy,
    WorkflowRunSource,
    WorkflowRunStatus,
    WorkflowTriggerKind,
)

type TriggerDisposition = Literal["queued", "skipped_overlap"]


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


__all__ = [
    "CreateWorkflowInput",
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
]
