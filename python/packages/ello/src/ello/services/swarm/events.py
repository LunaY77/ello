# pyright: strict
"""Swarm 与 Bot Mailbox 共享的 W3C Trace 传播解析与实时总线事件发布辅助。"""

from __future__ import annotations

from ello.models import BotMessageRow, SwarmDispatchRow, SwarmTaskRow
from ello.services.realtime.global_bus import (
    BotMessageEventPayload,
    DeltaOp,
    SwarmDispatchUpdatedPayload,
    SwarmTaskUpdatedPayload,
)
from ello.services.realtime.hub import RealtimeHub
from ello.tracing.context import get_current_trace_context, normalize_tracestate, parse_traceparent

from .models import parse_json_object


def resolve_outbound_trace(
    traceparent: str | None,
    tracestate: str | None,
) -> tuple[str | None, str | None]:
    """解析并规范化跨会话派发或邮箱消息携带的 W3C `traceparent` 与 `tracestate`。"""
    if traceparent and traceparent.strip():
        parsed = parse_traceparent(traceparent, tracestate=tracestate)
        if parsed is not None:
            return parsed.traceparent, parsed.tracestate
        return traceparent.strip(), normalize_tracestate(tracestate)
    active = get_current_trace_context()
    if active is not None:
        return active.traceparent, normalize_tracestate(tracestate) or active.tracestate
    return None, normalize_tracestate(tracestate)


def publish_task_event(
    realtime: RealtimeHub,
    row: SwarmTaskRow,
    *,
    op: DeltaOp,
    origin_bot_id: str | None = None,
    origin_bot_handle: str | None = None,
    assigned_bot_handle: str | None = None,
    worktree_branch: str | None = None,
) -> None:
    """向全局实时通道广播 Swarm 任务创建或状态更新事件（含水合归属与分支字段）。"""
    if realtime.is_closed:
        return
    resolved_origin_bot_id = origin_bot_id if origin_bot_id is not None else row.origin_bot_id
    realtime.publish_swarm_task_updated(
        SwarmTaskUpdatedPayload(
            task_id=row.id,
            swarm_id=row.swarm_id,
            coordinator_session_id=row.coordinator_session_id,
            origin_bot_id=resolved_origin_bot_id,
            origin_bot_handle=origin_bot_handle,
            title=row.title,
            status=row.status,
            active_dispatch_id=row.active_dispatch_id,
            assigned_bot_id=row.assigned_bot_id,
            assigned_bot_handle=assigned_bot_handle,
            assigned_session_id=row.assigned_session_id,
            worktree_id=row.worktree_id,
            worktree_branch=worktree_branch,
            result=parse_json_object(row.result_json) if row.result_json is not None else None,
            revision=row.revision,
        ),
        op=op,
    )


def publish_dispatch_event(realtime: RealtimeHub, row: SwarmDispatchRow, *, swarm_id: str, op: DeltaOp) -> None:
    """向全局实时通道广播 Swarm 派发尝试创建或状态变更事件。"""
    if realtime.is_closed:
        return
    realtime.publish_swarm_dispatch_updated(
        SwarmDispatchUpdatedPayload(
            dispatch_id=row.id,
            task_id=row.task_id,
            swarm_id=swarm_id,
            run_id=row.run_id,
            session_id=row.session_id,
            bot_id=row.bot_id,
            attempt=row.attempt,
            status=row.status,
        ),
        op=op,
    )


def publish_message_event(realtime: RealtimeHub, row: BotMessageRow, *, created: bool) -> None:
    """向全局实时通道广播 Bot 邮箱消息创建或消费事件。"""
    if realtime.is_closed:
        return
    payload = BotMessageEventPayload(
        message_id=row.id,
        swarm_id=row.swarm_id,
        from_bot_id=row.from_bot_id,
        from_session_id=row.from_session_id,
        to_bot_id=row.to_bot_id,
        to_session_id=row.to_session_id,
        thread_id=row.thread_id,
        reply_to_msg_id=row.reply_to_msg_id,
        kind=row.kind,
        status=row.status,
        dispatch_id=row.dispatch_id,
        payload=parse_json_object(row.payload_json),
    )
    if created:
        realtime.publish_bot_message_created(payload)
    else:
        realtime.publish_bot_message_consumed(payload)


__all__ = [
    "publish_dispatch_event",
    "publish_message_event",
    "publish_task_event",
    "resolve_outbound_trace",
]
