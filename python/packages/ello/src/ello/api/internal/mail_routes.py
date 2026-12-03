# pyright: strict
"""Internal Agent Bridge Bot Mailbox 子路由（`/internal/v1/mail/*`）。"""

from __future__ import annotations

from typing import cast

from fastapi import APIRouter, Request, status
from pydantic import JsonValue

from .deps import (
    InternalBridgeHttpError,
    InternalDepsDep,
    RunScopeDep,
    assert_scope_headers_match,
    extract_trace_headers,
    redact_dict,
)
from .swarm_models import (
    InternalMailAskRequest,
    InternalMailAskResponse,
    InternalMailInboxRequest,
    InternalMailInboxResponse,
    InternalMailReplyRequest,
    InternalMailReplyResponse,
    InternalMailSendRequest,
    InternalMailSendResponse,
)

router = APIRouter(prefix="/mail", tags=["internal-mail"])


@router.post("/send", response_model=InternalMailSendResponse)
async def handle_mail_send(
    body: InternalMailSendRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMailSendResponse:
    """向同级或协调者 Bot 发送持久化邮箱消息。"""
    assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    traceparent, tracestate = extract_trace_headers(
        request,
        body_traceparent=body.traceparent,
        body_tracestate=body.tracestate,
    )
    merged_payload: dict[str, JsonValue] = dict(body.payload)
    if body.body:
        merged_payload["body"] = body.body
    result = await deps.mailbox_port.send_message(
        from_bot_id=scope.bot_id,
        from_session_id=scope.session_id,
        to=body.to,
        kind=body.kind,
        payload=merged_payload,
        swarm_id=body.swarm_id,
        thread_id=body.thread_id,
        dispatch_id=scope.dispatch_id,
        worktree_id=body.worktree_id,
        traceparent=traceparent,
        tracestate=tracestate,
        wake_target=body.wake_target,
    )
    return InternalMailSendResponse(
        message=redact_dict("mail_send", cast(dict[str, JsonValue], result.message.model_dump(mode="json")), deps),
        woke_session_id=result.woke_session_id,
        woke_run_id=result.woke_run_id,
        delivery_disposition=result.delivery_disposition,
    )


@router.post("/ask", response_model=InternalMailAskResponse)
async def handle_mail_ask(
    body: InternalMailAskRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMailAskResponse:
    """向其他 Bot 发起问答消息，可选阻塞等待回复。"""
    assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    traceparent, tracestate = extract_trace_headers(
        request,
        body_traceparent=body.traceparent,
        body_tracestate=body.tracestate,
    )
    result = await deps.mailbox_port.ask_peer(
        from_bot_id=scope.bot_id,
        from_session_id=scope.session_id,
        to=body.to,
        question=body.question,
        payload=body.payload,
        swarm_id=body.swarm_id,
        thread_id=body.thread_id,
        dispatch_id=scope.dispatch_id,
        worktree_id=body.worktree_id,
        wait=body.wait,
        timeout_seconds=body.timeout_seconds,
        caller_run_id=scope.run_id,
        traceparent=traceparent,
        tracestate=tracestate,
    )
    safe_msg = redact_dict("mail_ask", cast(dict[str, JsonValue], result.message.model_dump(mode="json")), deps)
    safe_reply = (
        redact_dict("mail_ask", cast(dict[str, JsonValue], result.reply.model_dump(mode="json")), deps)
        if result.reply is not None
        else None
    )
    return InternalMailAskResponse(
        status=result.status,
        wake_mode=result.wake_mode,
        message=safe_msg,
        reply=safe_reply,
    )


@router.post("/inbox", response_model=InternalMailInboxResponse)
async def handle_mail_inbox(
    body: InternalMailInboxRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMailInboxResponse:
    """拉取当前 Bot/Session 邮箱中的未消费消息。"""
    assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    items = await deps.mailbox_port.read_inbox(
        session_id=scope.session_id,
        bot_id=scope.bot_id,
        swarm_id=body.swarm_id,
        mark_consumed=body.mark_consumed,
        limit=body.limit,
    )
    safe_items = [
        redact_dict("mail_inbox", cast(dict[str, JsonValue], item.model_dump(mode="json")), deps) for item in items
    ]
    return InternalMailInboxResponse(items=safe_items)


@router.post("/reply", response_model=InternalMailReplyResponse)
async def handle_mail_reply(
    body: InternalMailReplyRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalMailReplyResponse:
    """回复指定邮箱消息并唤醒原发送方。"""
    assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    traceparent, tracestate = extract_trace_headers(
        request,
        body_traceparent=body.traceparent,
        body_tracestate=body.tracestate,
    )
    result = await deps.mailbox_port.reply_message(
        from_bot_id=scope.bot_id,
        from_session_id=scope.session_id,
        reply_to_msg_id=body.reply_to_msg_id,
        body=body.body,
        payload=body.payload,
        expected_swarm_id=body.swarm_id,
        dispatch_id=scope.dispatch_id,
        traceparent=traceparent,
        tracestate=tracestate,
    )
    return InternalMailReplyResponse(
        message=redact_dict("mail_reply", cast(dict[str, JsonValue], result.message.model_dump(mode="json")), deps),
        woke_session_id=result.woke_session_id,
        woke_run_id=result.woke_run_id,
        delivery_disposition=result.delivery_disposition,
    )


__all__ = ["router"]
