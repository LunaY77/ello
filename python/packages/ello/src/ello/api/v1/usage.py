# pyright: strict
"""全局 Usage FinOps HTTP 路由（`GET /v1/usage`）。"""

from __future__ import annotations

from collections.abc import Callable, Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Depends, Query, Request

from ello.services.realtime.session_bus import HarnessId
from ello.services.usage import UsageReportResponse, UsageService, UsageWindow

from ..deps import require_auth
from ..errors import Fault

type UsageServiceProvider = UsageService | Callable[[], UsageService]


def _resolve_usage_service(request: Request, provider: UsageServiceProvider | None) -> UsageService:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "usage_service", None)
    if isinstance(direct, UsageService):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_svc = getattr(cp, "usage_service", None)
    if isinstance(cp_svc, UsageService):
        return cp_svc
    raise Fault(503, "SERVICE_UNAVAILABLE", "UsageService is not configured on app.state.")


def create_usage_router(
    *,
    usage_service: UsageServiceProvider | None = None,
    prefix: str = "",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可注入 `UsageService` 的全局 FinOps 用量 FastAPI 路由。"""
    effective_deps = list(dependencies) if dependencies is not None else []
    api_router = APIRouter(prefix=prefix, tags=["usage"], dependencies=effective_deps)

    @api_router.get("/usage", response_model=UsageReportResponse)
    async def get_usage(
        request: Request,
        window: Annotated[UsageWindow, Query()] = "30d",
        bot_id: Annotated[str | None, Query(min_length=1, max_length=128)] = None,
        harness: Annotated[HarnessId | None, Query()] = None,
    ) -> UsageReportResponse:
        """按时间窗口、Bot 与 Harness 过滤并聚合全局费用、缓存节省、Token、日趋势与热力图。"""
        service = _resolve_usage_service(request, usage_service)
        return await service.get_usage(window=window, bot_id=bot_id, harness=harness)

    return api_router


router = create_usage_router(dependencies=[Depends(require_auth)])

__all__ = [
    "UsageServiceProvider",
    "create_usage_router",
    "router",
]
