# pyright: strict
"""Internal Agent Bridge Swarm 子路由（`/internal/v1/swarm/*`）。"""

from __future__ import annotations

from typing import cast

from fastapi import APIRouter, Request, status
from pydantic import JsonValue

from ello.services.swarm.models import SwarmSpawnSpec

from .deps import (
    InternalBridgeHttpError,
    InternalDepsDep,
    RunScopeDep,
    assert_scope_headers_match,
    extract_trace_headers,
    redact_dict,
)
from .swarm_models import (
    InternalSwarmCompleteRequest,
    InternalSwarmCompleteResponse,
    InternalSwarmReassignRequest,
    InternalSwarmReassignResponse,
    InternalSwarmReviewRequest,
    InternalSwarmReviewResponse,
    InternalSwarmSpawnRequest,
    InternalSwarmSpawnResponse,
    InternalSwarmStatusRequest,
    InternalSwarmStatusResponse,
    InternalSwarmSubmitRequest,
    InternalSwarmSubmitResponse,
)

router = APIRouter(prefix="/swarm", tags=["internal-swarm"])


@router.post("/spawn", response_model=InternalSwarmSpawnResponse)
async def handle_swarm_spawn(
    body: InternalSwarmSpawnRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalSwarmSpawnResponse:
    """派发单个或批量 Swarm 子任务。"""
    assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    traceparent, tracestate = extract_trace_headers(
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
                worktree_mode=item.worktree_mode,
                work_item_id=item.work_item_id,
                depends_on_task_ids=item.depends_on_task_ids,
                verification_policy=item.verification_policy,
                max_attempts=item.max_attempts,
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
            redact_dict("swarm_spawn", cast(dict[str, JsonValue], res.model_dump(mode="json")), deps)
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
        worktree_mode=body.worktree_mode,
        work_item_id=body.work_item_id,
        depends_on_task_ids=body.depends_on_task_ids,
        verification_policy=body.verification_policy,
        max_attempts=body.max_attempts,
        traceparent=traceparent,
        tracestate=tracestate,
        dispatch_run=body.dispatch_run,
    )
    safe_item = redact_dict("swarm_spawn", cast(dict[str, JsonValue], spawned.model_dump(mode="json")), deps)
    safe_task = redact_dict("swarm_spawn", cast(dict[str, JsonValue], spawned.task.model_dump(mode="json")), deps)
    safe_dispatch = redact_dict(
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


@router.post("/status", response_model=InternalSwarmStatusResponse)
async def handle_swarm_status(
    body: InternalSwarmStatusRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalSwarmStatusResponse:
    """查询 Swarm 任务与派发状态快照。"""
    assert_scope_headers_match(request, scope)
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
        redact_dict("swarm_status", cast(dict[str, JsonValue], t.model_dump(mode="json")), deps) for t in snap.tasks
    ]
    safe_dispatches = [
        redact_dict("swarm_status", cast(dict[str, JsonValue], d.model_dump(mode="json")), deps)
        for d in snap.dispatches
    ]
    return InternalSwarmStatusResponse(
        swarm_id=snap.swarm_id,
        tasks=safe_tasks,
        dispatches=safe_dispatches,
        counts_by_status=dict(snap.counts_by_status),
    )


@router.post("/reassign", response_model=InternalSwarmReassignResponse)
async def handle_swarm_reassign(
    body: InternalSwarmReassignRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalSwarmReassignResponse:
    """重新指派 Swarm 任务到新 Bot。"""
    assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    traceparent, tracestate = extract_trace_headers(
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
        task=redact_dict("swarm_reassign", cast(dict[str, JsonValue], reassigned.task.model_dump(mode="json")), deps),
        dispatch=redact_dict(
            "swarm_reassign",
            cast(dict[str, JsonValue], reassigned.dispatch.model_dump(mode="json")),
            deps,
        ),
        woke_run_id=reassigned.woke_run_id,
        delivery_disposition=reassigned.delivery_disposition,
    )


@router.post("/complete", response_model=InternalSwarmCompleteResponse)
async def handle_swarm_complete(
    body: InternalSwarmCompleteRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalSwarmCompleteResponse:
    """上报 Swarm 任务阶段进展或终态结果。"""
    assert_scope_headers_match(request, scope)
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
        task=redact_dict("swarm_complete", cast(dict[str, JsonValue], task_view.model_dump(mode="json")), deps),
        dispatch=redact_dict(
            "swarm_complete",
            cast(dict[str, JsonValue], dispatch_view.model_dump(mode="json")),
            deps,
        ),
    )


@router.post("/submit", response_model=InternalSwarmSubmitResponse)
async def handle_swarm_submit(
    body: InternalSwarmSubmitRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalSwarmSubmitResponse:
    """提交 4 KB 结构化 `HandoffPayload` 进入 `awaiting_verification` 并执行控制面 Verifier 门禁。"""
    assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    result = await deps.swarm_port.submit_task(
        task_id=body.task_id,
        dispatch_id=body.dispatch_id,
        handoff_payload=body.handoff_payload,
        caller_session_id=scope.session_id,
        caller_bot_id=scope.bot_id,
        caller_dispatch_id=scope.dispatch_id,
        expected_swarm_id=body.swarm_id,
    )
    return InternalSwarmSubmitResponse(data=redact_dict("swarm_submit", result, deps))


@router.post("/review", response_model=InternalSwarmReviewResponse)
async def handle_swarm_review(
    body: InternalSwarmReviewRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalSwarmReviewResponse:
    """独立只读 Reviewer 签发审查结论（强制非自审校验）。"""
    assert_scope_headers_match(request, scope)
    if deps.swarm_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "SWARM_PORT_UNAVAILABLE",
            "Swarm service port is not configured.",
        )
    result = await deps.swarm_port.review_task(
        task_id=body.task_id,
        receipt_id=body.receipt_id,
        reviewer_bot_id=scope.bot_id,
        verdict=body.verdict,
        notes=body.notes,
        caller_session_id=scope.session_id,
        expected_swarm_id=scope.swarm_id,
    )
    return InternalSwarmReviewResponse(data=redact_dict("swarm_review", result, deps))


__all__ = ["router"]
