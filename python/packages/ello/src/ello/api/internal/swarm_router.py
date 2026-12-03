# pyright: strict
"""Internal Agent Bridge Swarm 与 Bot Mailbox 可插拔子路由（`/internal/v1/swarm/*`、`/internal/v1/mail/*`）。"""

from __future__ import annotations

from typing import Annotated, cast

from fastapi import APIRouter, Depends, FastAPI, Request, status
from pydantic import JsonValue

from ello.services.realtime.redaction import redact_tool_output
from ello.services.swarm.models import SwarmSpawnSpec
from ello.tracing.context import get_current_trace_context, normalize_tracestate, parse_traceparent

from .router import (
    InternalBridgeDependencies,
    InternalBridgeHttpError,
    get_internal_bridge_deps,
    mount_internal_subrouter,
    require_run_scope,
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
    InternalSwarmCompleteRequest,
    InternalSwarmCompleteResponse,
    InternalSwarmReassignRequest,
    InternalSwarmReassignResponse,
    InternalSwarmSpawnRequest,
    InternalSwarmSpawnResponse,
    InternalSwarmStatusRequest,
    InternalSwarmStatusResponse,
)
from .tokens import RunTokenScope


def _assert_scope_headers_match(request: Request, scope: RunTokenScope) -> None:
    """防止调用方通过伪造 `X-Ello-*` 头部冒充其他 Bot/Session/Run 身份。"""
    checks = (
        ("x-ello-run-id", scope.run_id),
        ("x-ello-session-id", scope.session_id),
        ("x-ello-bot-id", scope.bot_id),
    )
    for header_name, expected in checks:
        provided = request.headers.get(header_name)
        if provided is not None and provided.strip() and provided.strip() != expected:
            raise InternalBridgeHttpError(
                status.HTTP_403_FORBIDDEN,
                "SWARM_SCOPE_FORBIDDEN",
                f"Header '{header_name}' does not match the authenticated run token scope.",
                details={"header": header_name, "expected": expected},
            )


def _extract_trace_headers(
    request: Request,
    *,
    body_traceparent: str | None,
    body_tracestate: str | None,
) -> tuple[str | None, str | None]:
    raw_tp = body_traceparent or request.headers.get("traceparent")
    raw_ts = body_tracestate or request.headers.get("tracestate")
    if raw_tp and raw_tp.strip():
        parsed = parse_traceparent(raw_tp, tracestate=raw_ts)
        if parsed is not None:
            return parsed.traceparent, parsed.tracestate
        cleaned_ts = normalize_tracestate(raw_ts)
        return raw_tp.strip(), cleaned_ts
    active = get_current_trace_context()
    if active is not None:
        return active.traceparent, normalize_tracestate(raw_ts) or active.tracestate
    return None, normalize_tracestate(raw_ts)


def _redact_dict(
    tool_name: str,
    data: dict[str, JsonValue],
    deps: InternalBridgeDependencies,
) -> dict[str, JsonValue]:
    return redact_tool_output(tool_name, data, redactor=deps.redactor)


async def _handle_swarm_spawn(
    body: InternalSwarmSpawnRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalSwarmSpawnResponse:
    _assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    traceparent, tracestate = _extract_trace_headers(
        request,
        body_traceparent=body.traceparent,
        body_tracestate=body.tracestate,
    )
    if body.items:
        specs = [
            SwarmSpawnSpec(
                to=item.to,
                title=item.title,
                spec=item.spec,
                worktree_id=item.worktree_id,
            )
            for item in body.items
        ]
        spawned_list = await deps.swarm_port.spawn_batch(
            coordinator_session_id=scope.session_id,
            coordinator_bot_id=scope.bot_id,
            items=specs,
            swarm_id=body.swarm_id,
            traceparent=traceparent,
            tracestate=tracestate,
            dispatch_run=body.dispatch_run,
        )
        safe_items = [
            _redact_dict("swarm_spawn", cast(dict[str, JsonValue], res.model_dump(mode="json")), deps)
            for res in spawned_list
        ]
        resolved_swarm = spawned_list[0].task.swarm_id if spawned_list else (body.swarm_id or "")
        return InternalSwarmSpawnResponse(swarm_id=resolved_swarm, items=safe_items)

    spawned = await deps.swarm_port.spawn_task(
        coordinator_session_id=scope.session_id,
        coordinator_bot_id=scope.bot_id,
        to=body.to or "",
        title=body.title or "",
        swarm_id=body.swarm_id,
        spec=body.spec,
        worktree_id=body.worktree_id,
        traceparent=traceparent,
        tracestate=tracestate,
        dispatch_run=body.dispatch_run,
    )
    safe_item = _redact_dict("swarm_spawn", cast(dict[str, JsonValue], spawned.model_dump(mode="json")), deps)
    safe_task = _redact_dict("swarm_spawn", cast(dict[str, JsonValue], spawned.task.model_dump(mode="json")), deps)
    safe_dispatch = _redact_dict(
        "swarm_spawn",
        cast(dict[str, JsonValue], spawned.dispatch.model_dump(mode="json")),
        deps,
    )
    return InternalSwarmSpawnResponse(
        swarm_id=spawned.task.swarm_id,
        items=[safe_item],
        task=safe_task,
        dispatch=safe_dispatch,
    )


async def _handle_swarm_status(
    body: InternalSwarmStatusRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalSwarmStatusResponse:
    _assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    snap = await deps.swarm_port.get_status(
        swarm_id=body.swarm_id,
        caller_session_id=scope.session_id,
        status=body.status,
        limit=body.limit,
    )
    safe_tasks = [
        _redact_dict("swarm_status", cast(dict[str, JsonValue], t.model_dump(mode="json")), deps) for t in snap.tasks
    ]
    safe_dispatches = [
        _redact_dict("swarm_status", cast(dict[str, JsonValue], d.model_dump(mode="json")), deps)
        for d in snap.dispatches
    ]
    return InternalSwarmStatusResponse(
        swarm_id=snap.swarm_id,
        tasks=safe_tasks,
        dispatches=safe_dispatches,
        counts_by_status=dict(snap.counts_by_status),
    )


async def _handle_swarm_reassign(
    body: InternalSwarmReassignRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalSwarmReassignResponse:
    _assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    traceparent, tracestate = _extract_trace_headers(
        request,
        body_traceparent=body.traceparent,
        body_tracestate=body.tracestate,
    )
    reassigned = await deps.swarm_port.reassign_task(
        task_id=body.task_id,
        to=body.to,
        caller_session_id=scope.session_id,
        caller_bot_id=scope.bot_id,
        expected_swarm_id=body.swarm_id,
        worktree_id=body.worktree_id,
        reason=body.reason,
        traceparent=traceparent,
        tracestate=tracestate,
        dispatch_run=body.dispatch_run,
    )
    return InternalSwarmReassignResponse(
        task=_redact_dict("swarm_reassign", cast(dict[str, JsonValue], reassigned.task.model_dump(mode="json")), deps),
        dispatch=_redact_dict(
            "swarm_reassign",
            cast(dict[str, JsonValue], reassigned.dispatch.model_dump(mode="json")),
            deps,
        ),
        woke_run_id=reassigned.woke_run_id,
        delivery_disposition=reassigned.delivery_disposition,
    )


async def _handle_swarm_complete(
    body: InternalSwarmCompleteRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalSwarmCompleteResponse:
    _assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    merged_result: dict[str, JsonValue] | None = dict(body.result) if body.result is not None else None
    if body.summary is not None:
        if merged_result is None:
            merged_result = {}
        merged_result["summary"] = body.summary

    task_view, dispatch_view = await deps.swarm_port.update_progress(
        task_id=body.task_id,
        dispatch_id=body.dispatch_id,
        status=body.status,
        caller_session_id=scope.session_id,
        caller_bot_id=scope.bot_id,
        caller_dispatch_id=scope.dispatch_id,
        result=merged_result,
        expected_swarm_id=body.swarm_id,
    )
    return InternalSwarmCompleteResponse(
        task=_redact_dict("swarm_complete", cast(dict[str, JsonValue], task_view.model_dump(mode="json")), deps),
        dispatch=_redact_dict(
            "swarm_complete",
            cast(dict[str, JsonValue], dispatch_view.model_dump(mode="json")),
            deps,
        ),
    )


async def _handle_mail_send(
    body: InternalMailSendRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMailSendResponse:
    _assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    traceparent, tracestate = _extract_trace_headers(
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
        message=_redact_dict("mail_send", cast(dict[str, JsonValue], result.message.model_dump(mode="json")), deps),
        woke_session_id=result.woke_session_id,
        woke_run_id=result.woke_run_id,
        delivery_disposition=result.delivery_disposition,
    )


async def _handle_mail_ask(
    body: InternalMailAskRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMailAskResponse:
    _assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    traceparent, tracestate = _extract_trace_headers(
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
    safe_msg = _redact_dict("mail_ask", cast(dict[str, JsonValue], result.message.model_dump(mode="json")), deps)
    safe_reply = (
        _redact_dict("mail_ask", cast(dict[str, JsonValue], result.reply.model_dump(mode="json")), deps)
        if result.reply is not None
        else None
    )
    return InternalMailAskResponse(
        status=result.status,
        wake_mode=result.wake_mode,
        message=safe_msg,
        reply=safe_reply,
    )


async def _handle_mail_inbox(
    body: InternalMailInboxRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMailInboxResponse:
    _assert_scope_headers_match(request, scope)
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
        _redact_dict("mail_inbox", cast(dict[str, JsonValue], item.model_dump(mode="json")), deps) for item in items
    ]
    return InternalMailInboxResponse(items=safe_items)


async def _handle_mail_reply(
    body: InternalMailReplyRequest,
    request: Request,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMailReplyResponse:
    _assert_scope_headers_match(request, scope)
    if deps.mailbox_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MAILBOX_PORT_UNAVAILABLE",
            "Mailbox service port is not configured.",
        )
    traceparent, tracestate = _extract_trace_headers(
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
        message=_redact_dict("mail_reply", cast(dict[str, JsonValue], result.message.model_dump(mode="json")), deps),
        woke_session_id=result.woke_session_id,
        woke_run_id=result.woke_run_id,
        delivery_disposition=result.delivery_disposition,
    )


def create_swarm_internal_router() -> APIRouter:
    """构造 `/swarm` 内部桥接子路由（挂载后为 `/internal/v1/swarm/...`）。"""
    router = APIRouter(prefix="/swarm", tags=["internal-swarm"])
    router.add_api_route("/spawn", _handle_swarm_spawn, methods=["POST"], response_model=InternalSwarmSpawnResponse)
    router.add_api_route("/status", _handle_swarm_status, methods=["POST"], response_model=InternalSwarmStatusResponse)
    router.add_api_route(
        "/reassign",
        _handle_swarm_reassign,
        methods=["POST"],
        response_model=InternalSwarmReassignResponse,
    )
    router.add_api_route(
        "/complete",
        _handle_swarm_complete,
        methods=["POST"],
        response_model=InternalSwarmCompleteResponse,
    )
    return router


def create_mail_internal_router() -> APIRouter:
    """构造 `/mail` 内部桥接子路由（挂载后为 `/internal/v1/mail/...`）。"""
    router = APIRouter(prefix="/mail", tags=["internal-mail"])
    router.add_api_route("/send", _handle_mail_send, methods=["POST"], response_model=InternalMailSendResponse)
    router.add_api_route("/ask", _handle_mail_ask, methods=["POST"], response_model=InternalMailAskResponse)
    router.add_api_route("/inbox", _handle_mail_inbox, methods=["POST"], response_model=InternalMailInboxResponse)
    router.add_api_route("/reply", _handle_mail_reply, methods=["POST"], response_model=InternalMailReplyResponse)
    return router


def mount_swarm_internal_routers(app: FastAPI) -> None:
    """使用 `mount_internal_subrouter` 将 `/internal/v1/swarm/*` 与 `/internal/v1/mail/*` 挂载到桥接应用。"""
    mount_internal_subrouter(app, create_swarm_internal_router())
    mount_internal_subrouter(app, create_mail_internal_router())


__all__ = [
    "create_mail_internal_router",
    "create_swarm_internal_router",
    "mount_swarm_internal_routers",
]
