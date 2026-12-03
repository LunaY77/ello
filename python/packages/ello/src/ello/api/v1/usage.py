# pyright: strict
"""全局 Usage FinOps HTTP 路由（`GET /v1/usage`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query

from ello.api.deps import UsageServiceDep, require_auth
from ello.services.realtime.session_bus import HarnessId
from ello.services.usage import UsageReportResponse, UsageWindow

router = APIRouter(tags=["usage"], dependencies=[Depends(require_auth)])


@router.get("/usage", response_model=UsageReportResponse)
async def get_usage(
    service: UsageServiceDep,
    window: Annotated[UsageWindow, Query()] = "30d",
    bot_id: Annotated[str | None, Query(min_length=1, max_length=128)] = None,
    harness: Annotated[HarnessId | None, Query()] = None,
) -> UsageReportResponse:
    """按时间窗口、Bot 与 Harness 过滤并聚合全局费用、缓存节省、Token、日趋势与热力图。"""
    return await service.get_usage(window=window, bot_id=bot_id, harness=harness)


__all__ = ["router"]
