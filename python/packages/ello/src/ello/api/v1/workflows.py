# pyright: strict
"""工作流控制面 FastAPI 路由（`/v1/workflows/*`）：CRUD、202 异步运行、游标历史与事件触发。"""

from __future__ import annotations

from typing import Annotated
from weakref import WeakKeyDictionary

from fastapi import APIRouter, Body, Depends, Header, Path, Query, Response, status

from ello.api.deps import WorkflowEngineDep, require_auth, require_write_not_draining
from ello.core.errors import ServerDrainingError
from ello.models.enums import WorkflowTriggerKind
from ello.schemas.workflows import (
    CreateWorkflowInput,
    TriggerEventRequest,
    TriggerEventResponse,
    TriggerWorkflowRequest,
    TriggerWorkflowResponse,
    UpdateWorkflowInput,
    WorkflowPage,
    WorkflowRunPage,
    WorkflowView,
)
from ello.services.sessions.idempotency import IdempotencyGuard
from ello.services.workflows import WorkflowEngine, WorkflowOverlapSkippedError, WorkflowValidationError

_IDEM_GUARDS: WeakKeyDictionary[WorkflowEngine, IdempotencyGuard] = WeakKeyDictionary()


def _get_idem_guard(engine: WorkflowEngine) -> IdempotencyGuard:
    guard = _IDEM_GUARDS.get(engine)
    if guard is None:
        guard = IdempotencyGuard(engine.db)
        _IDEM_GUARDS[engine] = guard
    return guard


def _normalize_idempotency_key(raw: str | None) -> str | None:
    if raw is None:
        return None
    stripped = raw.strip()
    if not stripped:
        raise WorkflowValidationError(
            "Idempotency-Key header must not be empty.",
            details={"header": "Idempotency-Key"},
        )
    return stripped


def _check_engine_draining(engine: WorkflowEngine) -> None:
    if engine.is_draining:
        raise ServerDrainingError()


router = APIRouter(
    prefix="/workflows",
    tags=["workflows"],
    dependencies=[Depends(require_auth), Depends(require_write_not_draining)],
)


# 静态前缀 `/events/{event_name}` 必须在 `/{wf_id}` 之前注册
@router.post(
    "/events/{event_name}",
    response_model=TriggerEventResponse,
    status_code=status.HTTP_202_ACCEPTED,
)
async def trigger_event_workflows(
    event_name: Annotated[str, Path(min_length=1)],
    engine: WorkflowEngineDep,
    payload: Annotated[TriggerEventRequest | None, Body()] = None,
) -> TriggerEventResponse:
    """按事件名匹配全部已启用 `event` 类型工作流并异步触发（202 Accepted）。"""
    _check_engine_draining(engine)
    body = payload or TriggerEventRequest()
    return await engine.trigger_event(event_name, payload=body.payload)


@router.post(
    "/{wf_id}/run",
    response_model=TriggerWorkflowResponse,
    status_code=status.HTTP_202_ACCEPTED,
)
async def run_workflow(
    wf_id: Annotated[str, Path(min_length=1)],
    engine: WorkflowEngineDep,
    payload: Annotated[TriggerWorkflowRequest | None, Body()] = None,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> TriggerWorkflowResponse:
    """手动异步触发工作流：立即落盘 `queued` 并返回 `202 Accepted`（支持 `Idempotency-Key`）。"""
    _check_engine_draining(engine)
    idem = _normalize_idempotency_key(idempotency_key)
    body = payload or TriggerWorkflowRequest()

    async def _trigger() -> TriggerWorkflowResponse:
        res = await engine.trigger_workflow(
            wf_id,
            source="manual",
            event_payload=body.event_payload,
            override_prompt=body.override_prompt,
        )
        if not res.accepted:
            raise WorkflowOverlapSkippedError(
                workflow_id=wf_id,
                active_workflow_run_id=res.active_workflow_run_id,
            )
        return res

    result, _replayed = await _get_idem_guard(engine).execute(
        idem_key=idem,
        method="POST",
        route=f"/v1/workflows/{wf_id}/run",
        payload=body.model_dump(mode="json"),
        status_code=status.HTTP_202_ACCEPTED,
        response_model=TriggerWorkflowResponse,
        action=_trigger,
    )
    return result


@router.get("/{wf_id}/runs", response_model=WorkflowRunPage)
async def list_workflow_runs(
    wf_id: Annotated[str, Path(min_length=1)],
    engine: WorkflowEngineDep,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> WorkflowRunPage:
    """游标分页查询指定工作流的执行与投递历史。"""
    return await engine.list_workflow_runs(wf_id, cursor=cursor, limit=limit)


@router.get("", response_model=WorkflowPage)
async def list_workflows(
    engine: WorkflowEngineDep,
    bot_id: Annotated[str | None, Query()] = None,
    enabled_only: Annotated[bool, Query()] = False,
    trigger_kind: Annotated[WorkflowTriggerKind | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> WorkflowPage:
    """游标分页列举工作流定义。"""
    return await engine.list_workflows(
        bot_id=bot_id,
        enabled_only=enabled_only,
        trigger_kind=trigger_kind,
        cursor=cursor,
        limit=limit,
    )


@router.post("", response_model=WorkflowView, status_code=status.HTTP_201_CREATED)
async def create_workflow(
    payload: CreateWorkflowInput,
    engine: WorkflowEngineDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> WorkflowView:
    """创建工作流（强制校验调度表达式、precheck 语法与 CLI 防封号红线）。"""
    _check_engine_draining(engine)
    idem = _normalize_idempotency_key(idempotency_key)
    result, _replayed = await _get_idem_guard(engine).execute(
        idem_key=idem,
        method="POST",
        route="/v1/workflows",
        payload=payload.model_dump(mode="json"),
        status_code=status.HTTP_201_CREATED,
        response_model=WorkflowView,
        action=lambda: engine.create_workflow(payload),
    )
    return result


@router.get("/{wf_id}", response_model=WorkflowView)
async def get_workflow(
    wf_id: Annotated[str, Path(min_length=1)],
    engine: WorkflowEngineDep,
) -> WorkflowView:
    """查询单个工作流定义详情。"""
    return await engine.get_workflow(wf_id)


@router.patch("/{wf_id}", response_model=WorkflowView)
async def update_workflow(
    wf_id: Annotated[str, Path(min_length=1)],
    payload: UpdateWorkflowInput,
    engine: WorkflowEngineDep,
) -> WorkflowView:
    """按乐观锁 `expected_revision` 更新工作流配置（409 冲突保护）。"""
    _check_engine_draining(engine)
    return await engine.update_workflow(wf_id, payload)


@router.delete("/{wf_id}", status_code=status.HTTP_204_NO_CONTENT)
async def delete_workflow(
    wf_id: Annotated[str, Path(min_length=1)],
    engine: WorkflowEngineDep,
) -> Response:
    """删除工作流定义。"""
    _check_engine_draining(engine)
    await engine.delete_workflow(wf_id)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


__all__ = ["router"]
