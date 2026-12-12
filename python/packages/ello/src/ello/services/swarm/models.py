# pyright: strict
"""Swarm 协同与 Bot Mailbox 强类型领域视图与输入模型。"""

from __future__ import annotations

import json
from typing import Literal, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models import (
    BotMessageKind,
    BotMessageRow,
    BotMessageStatus,
    SwarmDispatchRow,
    SwarmDispatchStatus,
    SwarmTaskRow,
    SwarmTaskStatus,
)
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output

type PeerResolutionScope = Literal["explicit_session", "swarm_existing", "worktree_existing", "swarm_created"]
type MailAskStatus = Literal["pending", "replied", "timeout", "cancelled"]
type MailWakeMode = Literal["none", "hot", "cold_fallback"]
type SwarmWorktreeMode = Literal["new_child", "existing_shared_readonly", "existing_exclusive"]


def parse_json_object(raw: str | None) -> dict[str, JsonValue]:
    """安全反序列化存储的 JSON 对象字符串，异常或非对象时返回空字典。"""
    if not raw:
        return {}
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return {}
    if isinstance(parsed, dict):
        return cast(dict[str, JsonValue], parsed)
    return {}


class SwarmTaskView(BaseModel):
    """`swarm_tasks` 只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    swarm_id: str
    coordinator_session_id: str
    origin_bot_id: str | None = None
    origin_bot_handle: str | None = None
    title: str
    spec: dict[str, JsonValue] = Field(default_factory=dict)
    status: SwarmTaskStatus
    active_dispatch_id: str | None = None
    assigned_bot_id: str | None = None
    assigned_bot_handle: str | None = None
    assigned_session_id: str | None = None
    worktree_id: str | None = None
    worktree_branch: str | None = None
    result: dict[str, JsonValue] | None = None
    revision: int
    created_at: str
    updated_at: str


class SwarmDispatchView(BaseModel):
    """`swarm_dispatches` 只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    task_id: str
    run_id: str | None = None
    session_id: str
    bot_id: str
    attempt: int
    status: SwarmDispatchStatus
    traceparent: str | None = None
    tracestate: str | None = None
    started_at: str
    ended_at: str | None = None


class BotMessageView(BaseModel):
    """`bot_messages` 只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    swarm_id: str
    from_session_id: str | None = None
    from_bot_id: str
    to_session_id: str | None = None
    to_bot_id: str
    thread_id: str | None = None
    reply_to_msg_id: str | None = None
    kind: BotMessageKind
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    status: BotMessageStatus
    dispatch_id: str | None = None
    traceparent: str | None = None
    tracestate: str | None = None
    created_at: str
    delivered_at: str | None = None
    consumed_at: str | None = None


class ResolvedPeerTarget(BaseModel):
    """上下文作用域 `@bot` 路由解析结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str
    bot_handle: str
    session_id: str
    swarm_id: str
    created_session: bool
    resolution_scope: PeerResolutionScope


class SwarmSpawnSpec(BaseModel):
    """单条 Swarm 任务派发规格（支持单条与 Unix 管道批量扇出）。"""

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


class SwarmSpawnResult(BaseModel):
    """Swarm 派发或改派后的完整回执。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task: SwarmTaskView
    dispatch: SwarmDispatchView
    target: ResolvedPeerTarget
    woke_run_id: str | None = None
    delivery_disposition: str | None = None


class SwarmStatusSnapshot(BaseModel):
    """指定 `swarm_id` 的任务与派发状态汇总视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    swarm_id: str
    tasks: list[SwarmTaskView]
    dispatches: list[SwarmDispatchView]
    counts_by_status: dict[str, int]


class MailSendResult(BaseModel):
    """发送或回复 Bot Mailbox 消息后的结构化回执。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    message: BotMessageView
    woke_session_id: str | None = None
    woke_run_id: str | None = None
    delivery_disposition: str | None = None


class MailAskResult(BaseModel):
    """发起 `mail ask`（含热/冷双路径等待）后的结构化结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    message: BotMessageView
    status: MailAskStatus
    reply: BotMessageView | None = None
    wake_mode: MailWakeMode = "none"


def row_to_task_view(
    row: SwarmTaskRow,
    *,
    redactor: SecretRedactor | None = None,
    origin_bot_id: str | None = None,
    origin_bot_handle: str | None = None,
    assigned_bot_handle: str | None = None,
    worktree_branch: str | None = None,
) -> SwarmTaskView:
    """将 `SwarmTaskRow` 转换为脱敏且已水合归属与分支字段的不可变 `SwarmTaskView`。"""
    spec = parse_json_object(row.spec_json)
    result = parse_json_object(row.result_json) if row.result_json is not None else None
    if redactor is not None:
        spec = redact_tool_output("swarm_task_spec", spec, redactor=redactor)
        if result is not None:
            result = redact_tool_output("swarm_task_result", result, redactor=redactor)
    public_status: SwarmTaskStatus
    if row.status == "ready":
        public_status = "pending"
    elif row.status == "awaiting_verification":
        public_status = "running"
    else:
        public_status = cast(SwarmTaskStatus, row.status)
    resolved_origin_bot_id = origin_bot_id if origin_bot_id is not None else row.origin_bot_id
    return SwarmTaskView(
        id=row.id,
        swarm_id=row.swarm_id,
        coordinator_session_id=row.coordinator_session_id,
        origin_bot_id=resolved_origin_bot_id,
        origin_bot_handle=origin_bot_handle,
        title=row.title,
        spec=spec,
        status=public_status,
        active_dispatch_id=row.active_dispatch_id,
        assigned_bot_id=row.assigned_bot_id,
        assigned_bot_handle=assigned_bot_handle,
        assigned_session_id=row.assigned_session_id,
        worktree_id=row.worktree_id,
        worktree_branch=worktree_branch,
        result=result,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def row_to_dispatch_view(row: SwarmDispatchRow) -> SwarmDispatchView:
    """将 `SwarmDispatchRow` 转换为不可变 `SwarmDispatchView`。"""
    return SwarmDispatchView(
        id=row.id,
        task_id=row.task_id,
        run_id=row.run_id,
        session_id=row.session_id,
        bot_id=row.bot_id,
        attempt=row.attempt,
        status=cast(SwarmDispatchStatus, row.status),
        traceparent=row.traceparent,
        tracestate=row.tracestate,
        started_at=row.started_at,
        ended_at=row.ended_at,
    )


def row_to_message_view(
    row: BotMessageRow,
    *,
    redactor: SecretRedactor | None = None,
) -> BotMessageView:
    """将 `BotMessageRow` 转换为脱敏后的不可变 `BotMessageView`。"""
    payload = parse_json_object(row.payload_json)
    if redactor is not None:
        payload = redact_tool_output("bot_message", payload, redactor=redactor)
    return BotMessageView(
        id=row.id,
        swarm_id=row.swarm_id,
        from_session_id=row.from_session_id,
        from_bot_id=row.from_bot_id,
        to_session_id=row.to_session_id,
        to_bot_id=row.to_bot_id,
        thread_id=row.thread_id,
        reply_to_msg_id=row.reply_to_msg_id,
        kind=cast(BotMessageKind, row.kind),
        payload=payload,
        status=cast(BotMessageStatus, row.status),
        dispatch_id=row.dispatch_id,
        traceparent=row.traceparent,
        tracestate=row.tracestate,
        created_at=row.created_at,
        delivered_at=row.delivered_at,
        consumed_at=row.consumed_at,
    )


__all__ = [
    "BotMessageView",
    "MailAskResult",
    "MailAskStatus",
    "MailSendResult",
    "MailWakeMode",
    "PeerResolutionScope",
    "ResolvedPeerTarget",
    "SwarmDispatchView",
    "SwarmSpawnResult",
    "SwarmSpawnSpec",
    "SwarmStatusSnapshot",
    "SwarmTaskView",
    "SwarmWorktreeMode",
    "parse_json_object",
    "row_to_dispatch_view",
    "row_to_message_view",
    "row_to_task_view",
]
