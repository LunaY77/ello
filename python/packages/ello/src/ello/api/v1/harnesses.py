# pyright: strict
"""多 Harness 能力探测与熔断器健康度路由（`GET /v1/harnesses`、`POST /v1/harnesses/probe`）。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Annotated

from fastapi import APIRouter, Body, Depends, Query, Request
from fastapi.params import Depends as DependsParam
from pydantic import BaseModel, ConfigDict

from ello.core.errors import ResourceNotFoundError
from ello.services.harness import (
    HarnessId,
    HarnessProbeResult,
    HarnessRegistry,
)

from ..deps import require_auth
from ..errors import ErrorResponse, Fault


class HarnessProbeRequest(BaseModel):
    """手动触发 Harness 探测缓存刷新的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    harness_ids: list[HarnessId] | None = None


class HarnessListResponse(BaseModel):
    """`/v1/harnesses` 与 `/v1/harnesses/probe` 统一响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[HarnessProbeResult]


def get_harness_registry(request: Request) -> HarnessRegistry:
    """从应用状态获取 `HarnessRegistry` 实例（支持 `app.state.harness_registry` 或 `shell.harness_registry`）。"""
    direct = getattr(request.app.state, "harness_registry", None)
    if isinstance(direct, HarnessRegistry):
        return direct
    shell = getattr(request.app.state, "shell", None)
    nested = getattr(shell, "harness_registry", None)
    if isinstance(nested, HarnessRegistry):
        return nested
    raise Fault(503, "A0001", "Harness registry is not configured")


def create_harnesses_router(*, dependencies: Sequence[DependsParam] | None = None) -> APIRouter:
    """构造挂载 `/harnesses` 与 `/harnesses/probe` 端点的 FastAPI 路由器。"""
    api_router = APIRouter(
        prefix="/harnesses",
        tags=["harnesses"],
        dependencies=list(dependencies) if dependencies is not None else [],
    )

    @api_router.get(
        "",
        response_model=HarnessListResponse,
        responses={404: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
    )
    async def list_harnesses(
        registry: Annotated[HarnessRegistry, Depends(get_harness_registry)],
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

    @api_router.post(
        "/probe",
        response_model=HarnessListResponse,
        responses={404: {"model": ErrorResponse}, 503: {"model": ErrorResponse}},
    )
    async def probe_harnesses(
        registry: Annotated[HarnessRegistry, Depends(get_harness_registry)],
        payload: Annotated[HarnessProbeRequest | None, Body()] = None,
    ) -> HarnessListResponse:
        """强制刷新指定（或全部）Harness 的本地 CLI 版本、模型能力与熔断健康态探测缓存。"""
        target_ids = payload.harness_ids if payload is not None else None
        try:
            results = await registry.probe_all(harness_ids=target_ids, force=True)
            return HarnessListResponse(items=list(results))
        except ResourceNotFoundError as exc:
            raise Fault(404, "A0007", exc.message, dict(exc.details)) from exc

    return api_router


router = create_harnesses_router(dependencies=[Depends(require_auth)])

__all__ = [
    "HarnessListResponse",
    "HarnessProbeRequest",
    "create_harnesses_router",
    "get_harness_registry",
    "router",
]
