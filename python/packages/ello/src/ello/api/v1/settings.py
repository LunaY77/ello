# pyright: strict
"""全局设置控制面 HTTP 路由（`GET /v1/settings`、`PATCH /v1/settings`）。"""

from __future__ import annotations

from fastapi import APIRouter, Depends

from ello.api.deps import SettingsServiceDep, require_auth
from ello.schemas.settings import AppSettingsPatchRequest, AppSettingsView

router = APIRouter(tags=["settings"], dependencies=[Depends(require_auth)])


@router.get("/settings", response_model=AppSettingsView)
async def get_settings(service: SettingsServiceDep) -> AppSettingsView:
    """读取全局控制面偏好设置与当前乐观锁版本号。"""
    return await service.get_settings()


@router.patch("/settings", response_model=AppSettingsView)
async def patch_settings(
    body: AppSettingsPatchRequest,
    service: SettingsServiceDep,
) -> AppSettingsView:
    """按乐观锁 `expected_revision` 原子更新全局控制面偏好设置。"""
    return await service.patch_settings(body)


__all__ = ["router"]
