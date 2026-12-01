"""HTTP API 全量 Pydantic 请求与响应契约模型。"""

from datetime import datetime
from typing import Any, Literal
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field, model_validator

from ello_agent.memory import MemoryType


class _RequestModel(BaseModel):
    model_config = ConfigDict(extra="forbid")


# ---------------------------------------------------------------------------
# System
# ---------------------------------------------------------------------------


class ConnectorHealth(BaseModel):
    """外部连接器健康状态。"""

    enabled: bool
    connected: bool
    error: str | None = None


class ConnectorsHealth(BaseModel):
    """各连接器健康状态汇总。"""

    feishu: ConnectorHealth
    qq: ConnectorHealth


class HealthCounts(BaseModel):
    """控制面核心表计数。"""

    running_runs: int
    pending_events: int
    outbox_pending: int
    outbox_dead: int
    outbox_uncertain: int
    approvals_pending: int


class QuietHoursHealth(BaseModel):
    """免打扰时段状态。"""

    active: bool
    until: str | None = None


class ModelSourceHealth(BaseModel):
    """模型目录来源状态。"""

    source: str
    ok: bool
    error: str | None = None
    primary: str | None = None


class HealthResponse(BaseModel):
    """GET /v1/health 响应体。"""

    model_config = ConfigDict(extra="allow")

    status: Literal["ok", "degraded"]
    version: str
    started_at: str
    timezone: str
    connectors: ConnectorsHealth
    counts: HealthCounts
    quiet_hours: QuietHoursHealth
    model_source: ModelSourceHealth


class ModelsResponse(BaseModel):
    """GET /v1/models 响应体。"""

    source: str
    path: str
    ok: bool
    error: str | None = None
    primary: str | None = None
    auxiliary: str | None = None
    models: list[dict[str, Any]] = Field(default_factory=list[dict[str, Any]])


# ---------------------------------------------------------------------------
# Sessions & Messages
# ---------------------------------------------------------------------------


class SessionItem(BaseModel):
    """会话聚合视图 DTO。"""

    id: str
    agent: str
    harness: str
    parent_id: str | None = None
    parent_call_id: str | None = None
    timer_id: int | None = None
    title: str | None = None
    cwd: str
    raw_format: str | None = None
    created_at: str
    updated_at: str
    timer_name: str | None = None
    is_system_timer: bool
    is_feishu_current: bool
    running_run_id: str | None = None
    last_run_status: str | None = None
    child_count: int
    running_child_count: int


class SessionListResponse(BaseModel):
    """GET /v1/sessions 分页响应体。"""

    items: list[SessionItem]
    next_cursor: str | None = None


class SessionCreateRequest(_RequestModel):
    """POST /v1/sessions 请求体。"""

    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionPatchRequest(_RequestModel):
    """PATCH /v1/sessions/{sid} 请求体。"""

    title: str = Field(min_length=1, max_length=80)


class ImageAttachmentIn(_RequestModel):
    """消息内联 Base64 图片附件。"""

    media_type: str
    data: str


class FileAttachmentIn(_RequestModel):
    """消息内联 Base64 文件附件。"""

    name: str
    data: str


class MessageCreateRequest(_RequestModel):
    """POST /v1/sessions/{sid}/messages 与 new-message 请求体。"""

    client_id: UUID
    text: str = ""
    images: list[ImageAttachmentIn] = Field(default_factory=list[ImageAttachmentIn])
    files: list[FileAttachmentIn] = Field(default_factory=list[FileAttachmentIn])

    @model_validator(mode="after")
    def _require_non_empty(self) -> "MessageCreateRequest":
        if not self.text.strip() and not self.images and not self.files:
            raise ValueError("Message must contain text, images, or files")
        return self


class MessageAcceptedResponse(BaseModel):
    """POST /v1/sessions/{sid}/messages 202 响应体。"""

    event_id: int
    duplicate: bool


class NewMessageAcceptedResponse(BaseModel):
    """POST /v1/sessions/new-message 202 响应体。"""

    event_id: int
    duplicate: bool
    session: SessionItem


class AppEventResponse(BaseModel):
    """GET /v1/events/{eid} 响应体。"""

    event_id: int
    client_id: str
    session_id: str
    kind: str
    status: str
    run_id: str | None = None
    error: str | None = None


class RecordsResponse(BaseModel):
    """GET /v1/sessions/{sid}/records 分页响应体。"""

    records: list[dict[str, Any]]
    first_seq: int | None = None
    last_seq: int | None = None
    has_more_before: bool
    has_more_after: bool


class OutboxPartItem(BaseModel):
    """待发送队列分片状态视图。"""

    part: int
    status: str
    sending_at: str | None = None
    sent_at: str | None = None


class OutboxItem(BaseModel):
    """单会话待发送队列条目。"""

    id: int
    kind: str
    channel: str
    text: str
    status: str
    not_before: str
    attempts: int
    error: str | None = None
    created_at: str
    sent_at: str | None = None
    run_id: str | None = None
    parts: list[OutboxPartItem]


class OutboxWithSessionItem(OutboxItem):
    """带 session_id 的跨会话待发送队列条目。"""

    session_id: str


class SessionOutboxListResponse(BaseModel):
    """GET /v1/sessions/{sid}/outbox 响应体。"""

    items: list[OutboxItem]


class SessionCancelResponse(BaseModel):
    """POST /v1/sessions/{sid}/cancel 响应体。"""

    cancelled: bool


class RawRecordsResponse(BaseModel):
    """GET /v1/sessions/{sid}/raw 响应体。"""

    format: str
    lines: list[dict[str, Any]]
    last_seq: int
    has_more_after: bool


# ---------------------------------------------------------------------------
# Activity (Runs, Timers, Outbox, Changes)
# ---------------------------------------------------------------------------


class RunItem(BaseModel):
    """运行记录聚合视图。"""

    id: str
    session_id: str
    session_title: str | None = None
    agent: str
    harness: str
    status: str
    attempt: int
    attended: bool
    error_code: str | None = None
    error_message: str | None = None
    usage: dict[str, Any] | None = None
    started_at: str
    ended_at: str | None = None
    trigger_kinds: list[str]


class RunListResponse(BaseModel):
    """GET /v1/runs 分页响应体。"""

    items: list[RunItem]
    next_cursor: str | None = None


class RunCancelResponse(BaseModel):
    """POST /v1/runs/{rid}/cancel 响应体。"""

    cancelled: bool


class TimerItem(BaseModel):
    """定时器视图。"""

    id: int
    kind: str
    name: str | None = None
    prompt: str
    cron: str | None = None
    timezone: str | None = None
    next_fire_at: str | None = None
    status: str
    created_by: str
    session_id: str | None = None
    last_fired_at: str | None = None
    skipped: int
    created_at: str
    next_fire_local: str | None = None


class TimerListResponse(BaseModel):
    """GET /v1/timers 分页响应体。"""

    items: list[TimerItem]
    next_cursor: str | None = None


class TimerPatchRequest(_RequestModel):
    """PATCH /v1/timers/{tid} 请求体。"""

    status: Literal["paused", "active"]


class TimerCancelResponse(BaseModel):
    """DELETE /v1/timers/{tid} 响应体。"""

    id: int
    status: Literal["cancelled"]


class OutboxResolveRequest(_RequestModel):
    """POST /v1/outbox/{oid}/resolve 请求体。"""

    action: Literal["resend", "mark_sent"]


class OutboxListResponse(BaseModel):
    """GET /v1/outbox 分页响应体。"""

    items: list[OutboxWithSessionItem]
    next_cursor: str | None = None


class ChangeItem(BaseModel):
    """单条控制面变更事件。"""

    seq: int
    entity: str
    entity_id: str
    session_id: str | None = None


class ChangesResponse(BaseModel):
    """GET /v1/changes 长轮询响应体。"""

    seq: int
    reset: bool
    changes: list[ChangeItem]


# ---------------------------------------------------------------------------
# Approvals
# ---------------------------------------------------------------------------


class ApprovalItem(BaseModel):
    """审批聚合视图。"""

    id: int
    session_id: str
    session_title: str | None = None
    call_id: str
    tool: str
    arguments: str
    summary: str
    status: str
    decided_via: str | None = None
    result: str | None = None
    created_at: str
    updated_at: str


class ApprovalListResponse(BaseModel):
    """GET /v1/approvals 分页响应体。"""

    items: list[ApprovalItem]
    next_cursor: str | None = None


class ApprovalAnswerRequest(_RequestModel):
    """POST /v1/approvals/{aid} 请求体。"""

    decision: Literal["allow", "deny"]


# ---------------------------------------------------------------------------
# Delegations & Agents
# ---------------------------------------------------------------------------


class AgentItem(BaseModel):
    """Agent 定义与解析后模型视图。"""

    name: str
    description: str
    harness: str
    boundary: str | dict[str, Any]
    grants: list[Any] | dict[str, Any]
    model: str | None = None
    tools: list[str] | None = None
    delegable: bool
    origin: Literal["builtin", "user"]
    path: str
    resolved_model: str | None = None


class AgentListResponse(BaseModel):
    """GET /v1/agents 响应体。"""

    items: list[AgentItem]


# ---------------------------------------------------------------------------
# Memory, Instructions & Dream
# ---------------------------------------------------------------------------


class MemoryTopicSummary(BaseModel):
    """记忆 topic 列表摘要项。"""

    name: str
    description: str
    type: MemoryType
    revision: str
    updated_at: datetime


class MemoryProblemItem(BaseModel):
    """无效记忆文件条目。"""

    file: str
    message: str
    revision: str | None = None


class MemoryListResponse(BaseModel):
    """GET /v1/memory 响应体。"""

    topics: list[MemoryTopicSummary]
    problems: list[MemoryProblemItem]


class MemoryTopicResponse(MemoryTopicSummary):
    """单条记忆 topic 详情（含正文）。"""

    body: str


class MemoryTopicPutRequest(_RequestModel):
    """PUT /v1/memory/{name} 请求体。"""

    description: str
    type: str
    body: str
    expected_revision: str | None


class InstructionFile(BaseModel):
    """用户指令文件状态。"""

    text: str
    revision: str | None = None


class InstructionsResponse(BaseModel):
    """GET /v1/instructions 响应体。"""

    agents_md: InstructionFile
    ello_md: InstructionFile


class InstructionPutRequest(_RequestModel):
    """PUT /v1/instructions/{name} 请求体。"""

    text: str
    expected_revision: str | None


class DreamWriteItem(BaseModel):
    """单次 Dream 整理写入或更新的记忆条目。"""

    name: str
    operation: str | None = None


class DreamRunItem(BaseModel):
    """服务端聚合的 Dream 运行摘要。"""

    session_id: str
    title: str | None = None
    created_at: str
    updated_at: str
    running: bool
    running_run_id: str | None = None
    last_run_status: str | None = None
    writes: list[DreamWriteItem]
    deletes: list[str]


class DreamRunListResponse(BaseModel):
    """GET /v1/dream/runs 分页响应体。"""

    items: list[DreamRunItem]
    next_cursor: str | None = None
