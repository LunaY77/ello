# pyright: strict
"""Internal Agent Bridge Swarm & Mailbox 请求/响应强类型 Pydantic 模型。"""

from __future__ import annotations

from typing import Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models.enums import BotMessageKind, SwarmTaskStatus, VerificationVerdict
from ello.services.swarm.models import MailAskStatus, MailWakeMode, SwarmWorktreeMode


class InternalSwarmSpawnItem(BaseModel):
    """单条 Swarm 派发规格（用于单次或 Unix 管道批量扇出）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    to: str = Field(min_length=1, max_length=256)
    title: str = Field(min_length=1, max_length=500)
    spec: dict[str, JsonValue] = Field(default_factory=dict)
    worktree_id: str | None = None
    worktree_mode: SwarmWorktreeMode = "new_child"
    work_item_id: str | None = None
    depends_on_task_ids: tuple[str, ...] = ()
    verification_policy: dict[str, JsonValue] | None = None
    max_attempts: int = Field(default=3, ge=1, le=10)


class InternalSwarmSpawnRequest(BaseModel):
    """`POST /internal/v1/swarm/spawn` 请求体（支持单条与批量扇出）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    swarm_id: str | None = Field(default=None, min_length=1)
    to: str | None = Field(default=None, min_length=1, max_length=256)
    title: str | None = Field(default=None, min_length=1, max_length=500)
    spec: dict[str, JsonValue] = Field(default_factory=dict)
    worktree_id: str | None = None
    worktree_mode: SwarmWorktreeMode = "new_child"
    work_item_id: str | None = None
    depends_on_task_ids: tuple[str, ...] = ()
    verification_policy: dict[str, JsonValue] | None = None
    max_attempts: int = Field(default=3, ge=1, le=10)
    items: tuple[InternalSwarmSpawnItem, ...] = Field(default=(), max_length=100)
    dispatch_run: bool = True
    traceparent: str | None = None
    tracestate: str | None = None

    @model_validator(mode="after")
    def _validate_single_or_batch(self) -> Self:
        has_batch = len(self.items) > 0
        has_single = self.to is not None or self.title is not None
        if has_batch and has_single:
            raise ValueError("Provide either single ('to'+'title') or batch 'items', not both.")
        if not has_batch and (self.to is None or self.title is None):
            raise ValueError("Single spawn requires both 'to' and 'title', or provide non-empty 'items'.")
        return self


class InternalSwarmSpawnResponse(BaseModel):
    """`POST /internal/v1/swarm/spawn` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    swarm_id: str
    items: list[dict[str, JsonValue]]
    task: dict[str, JsonValue] | None = None
    dispatch: dict[str, JsonValue] | None = None


class InternalSwarmStatusRequest(BaseModel):
    """`POST /internal/v1/swarm/status` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    swarm_id: str | None = Field(default=None, min_length=1)
    status: SwarmTaskStatus | None = None
    limit: int = Field(default=100, ge=1, le=200)


class InternalSwarmStatusResponse(BaseModel):
    """`POST /internal/v1/swarm/status` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    swarm_id: str
    tasks: list[dict[str, JsonValue]]
    dispatches: list[dict[str, JsonValue]]
    counts_by_status: dict[str, int]


class InternalSwarmReassignRequest(BaseModel):
    """`POST /internal/v1/swarm/reassign` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task_id: str = Field(min_length=1)
    to: str = Field(min_length=1, max_length=256)
    swarm_id: str | None = Field(default=None, min_length=1)
    worktree_id: str | None = None
    reason: str | None = Field(default=None, max_length=2000)
    dispatch_run: bool = True
    traceparent: str | None = None
    tracestate: str | None = None


class InternalSwarmReassignResponse(BaseModel):
    """`POST /internal/v1/swarm/reassign` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    task: dict[str, JsonValue]
    dispatch: dict[str, JsonValue]
    woke_run_id: str | None = None
    delivery_disposition: str | None = None


type WorkerReportTaskStatus = Literal["running", "blocked", "completed", "failed"]


class InternalSwarmCompleteRequest(BaseModel):
    """`POST /internal/v1/swarm/complete` 请求体（强 Fencing `task_id` + `dispatch_id`，禁止 Worker 自取消）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task_id: str = Field(min_length=1)
    dispatch_id: str = Field(min_length=1)
    status: WorkerReportTaskStatus = "completed"
    result: dict[str, JsonValue] | None = None
    summary: str | None = None
    swarm_id: str | None = Field(default=None, min_length=1)


class InternalSwarmCompleteResponse(BaseModel):
    """`POST /internal/v1/swarm/complete` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    task: dict[str, JsonValue]
    dispatch: dict[str, JsonValue]


class InternalSwarmSubmitRequest(BaseModel):
    """`POST /internal/v1/swarm/submit` 请求体（携带 4 KB 结构化 `HandoffPayload`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task_id: str = Field(min_length=1)
    dispatch_id: str = Field(min_length=1)
    handoff_payload: dict[str, JsonValue]
    swarm_id: str | None = Field(default=None, min_length=1)


class InternalSwarmSubmitResponse(BaseModel):
    """`POST /internal/v1/swarm/submit` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    data: dict[str, JsonValue]


class InternalSwarmReviewRequest(BaseModel):
    """`POST /internal/v1/swarm/review` 请求体（独立只读 Reviewer 签发审查结论）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task_id: str = Field(min_length=1)
    receipt_id: str = Field(min_length=1)
    verdict: VerificationVerdict
    notes: str | None = Field(default=None, max_length=4000)


class InternalSwarmReviewResponse(BaseModel):
    """`POST /internal/v1/swarm/review` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    data: dict[str, JsonValue]


class InternalMailSendRequest(BaseModel):
    """`POST /internal/v1/mail/send` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    to: str = Field(min_length=1, max_length=256)
    body: str = Field(default="", max_length=32_000)
    kind: BotMessageKind = "status"
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    swarm_id: str | None = Field(default=None, min_length=1)
    thread_id: str | None = Field(default=None, min_length=1)
    worktree_id: str | None = None
    wake_target: bool = True
    traceparent: str | None = None
    tracestate: str | None = None

    @model_validator(mode="after")
    def _validate_content(self) -> Self:
        if not self.body.strip() and not self.payload:
            raise ValueError("Provide non-empty 'body' or 'payload'.")
        return self


class InternalMailSendResponse(BaseModel):
    """`POST /internal/v1/mail/send` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    message: dict[str, JsonValue]
    woke_session_id: str | None = None
    woke_run_id: str | None = None
    delivery_disposition: str | None = None


class InternalMailAskRequest(BaseModel):
    """`POST /internal/v1/mail/ask` 请求体（支持 `--wait` 热/冷双路径唤醒）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    to: str = Field(min_length=1, max_length=256)
    question: str = Field(min_length=1, max_length=16_000)
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    swarm_id: str | None = Field(default=None, min_length=1)
    thread_id: str | None = Field(default=None, min_length=1)
    worktree_id: str | None = None
    wait: bool = False
    timeout_seconds: float | None = Field(default=None, gt=0, le=3600)
    traceparent: str | None = None
    tracestate: str | None = None


class InternalMailAskResponse(BaseModel):
    """`POST /internal/v1/mail/ask` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    status: MailAskStatus
    wake_mode: MailWakeMode
    message: dict[str, JsonValue]
    reply: dict[str, JsonValue] | None = None


class InternalMailInboxRequest(BaseModel):
    """`POST /internal/v1/mail/inbox` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    swarm_id: str | None = Field(default=None, min_length=1)
    mark_consumed: bool = False
    limit: int = Field(default=50, ge=1, le=200)


class InternalMailInboxResponse(BaseModel):
    """`POST /internal/v1/mail/inbox` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    items: list[dict[str, JsonValue]]


class InternalMailReplyRequest(BaseModel):
    """`POST /internal/v1/mail/reply` 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    reply_to_msg_id: str = Field(min_length=1)
    body: str = Field(min_length=1, max_length=32_000)
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    swarm_id: str | None = Field(default=None, min_length=1)
    traceparent: str | None = None
    tracestate: str | None = None


class InternalMailReplyResponse(BaseModel):
    """`POST /internal/v1/mail/reply` 响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    message: dict[str, JsonValue]
    woke_session_id: str | None = None
    woke_run_id: str | None = None
    delivery_disposition: str | None = None


__all__ = [
    "InternalMailAskRequest",
    "InternalMailAskResponse",
    "InternalMailInboxRequest",
    "InternalMailInboxResponse",
    "InternalMailReplyRequest",
    "InternalMailReplyResponse",
    "InternalMailSendRequest",
    "InternalMailSendResponse",
    "InternalSwarmCompleteRequest",
    "InternalSwarmCompleteResponse",
    "InternalSwarmReassignRequest",
    "InternalSwarmReassignResponse",
    "InternalSwarmReviewRequest",
    "InternalSwarmReviewResponse",
    "InternalSwarmSpawnItem",
    "InternalSwarmSpawnRequest",
    "InternalSwarmSpawnResponse",
    "InternalSwarmStatusRequest",
    "InternalSwarmStatusResponse",
    "InternalSwarmSubmitRequest",
    "InternalSwarmSubmitResponse",
]
