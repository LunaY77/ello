# pyright: strict
"""多 Harness 能力探测与熔断器健康度路由（`GET /v1/harnesses`、`POST /v1/harnesses/probe`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Body, Depends, Query

from ello.api.deps import HarnessRegistryDep, require_auth
from ello.api.errors import ErrorResponse, Fault
from ello.core.errors import ResourceNotFoundError
from ello.schemas.harnesses import HarnessListResponse, HarnessProbeRequest
from ello.services.harness import HarnessId

router = APIRouter(prefix="/harnesses", tags=["harnesses"], dependencies=[Depends(require_auth)])


@router.get(
    "",
    response_model=HarnessListResponse,
    responses={404: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
)
async def list_harnesses(
    registry: HarnessRegistryDep,
    harness_id: Annotated[HarnessId | None, Query()] = None,
    refresh: Annotated[bool, Query()] = False,
) -> HarnessListResponse:
    """返回四大 Harness 安装态、CLI 版本、能力矩阵、每模型动态 Schema、Provider 命令与熔断健康度。"""
    try:
        if harness_id is not None:
            result = await registry.probe_one(harness_id, force=refresh)
            return HarnessListResponse(items=[result])
        results = await registry.probe_all(force=refresh)
        return HarnessListResponse(items=list(results))
    except ResourceNotFoundError as exc:
        raise Fault(404, "A0007", exc.message, dict(exc.details)) from exc


@router.post(
    "/probe",
    response_model=HarnessListResponse,
    responses={404: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
)
async def probe_harnesses(
    registry: HarnessRegistryDep,
    payload: Annotated[HarnessProbeRequest | None, Body()] = None,
) -> HarnessListResponse:
    """强制刷新指定（或全部）Harness 的本地 CLI 版本、模型能力与熔断健康态探测缓存。"""
    target_ids = payload.harness_ids if payload is not None else None
    try:
        results = await registry.probe_all(harness_ids=target_ids, force=True)
        return HarnessListResponse(items=list(results))
    except ResourceNotFoundError as exc:
        raise Fault(404, "A0007", exc.message, dict(exc.details)) from exc


__all__ = ["router"]
