# pyright: strict
"""已配对设备清单、重命名与即时吊销管理路由（`/v1/devices/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Path, Query, Response, status

from ello.api.deps import DeviceAuthServiceDep, require_auth
from ello.schemas.devices import DeviceListResponse, DevicePatchRequest, DeviceView

router = APIRouter(
    prefix="/devices",
    tags=["devices"],
    dependencies=[Depends(require_auth)],
)


@router.get("", response_model=DeviceListResponse)
async def list_devices(
    service: DeviceAuthServiceDep,
    include_revoked: Annotated[bool, Query()] = False,
) -> DeviceListResponse:
    """返回已配对设备清单（不含密钥哈希与明文），附带实时在线状态与执行节点能力。"""
    return await service.list_devices(include_revoked=include_revoked)


@router.patch("/{device_id}", response_model=DeviceView)
async def rename_device(
    device_id: Annotated[str, Path(min_length=1)],
    body: DevicePatchRequest,
    service: DeviceAuthServiceDep,
) -> DeviceView:
    """更新已配对设备展示名称并广播 `device.updated` 全局事件。"""
    return await service.rename_device(device_id, body)


@router.delete("/{device_id}", status_code=status.HTTP_204_NO_CONTENT)
async def revoke_device(
    device_id: Annotated[str, Path(min_length=1)],
    service: DeviceAuthServiceDep,
) -> Response:
    """即时吊销目标设备：持久化 `revoked_at`、清理鉴权缓存、以 4401 踢断活跃 WS 并广播 `device.revoked`。"""
    await service.revoke_device(device_id)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


__all__ = ["router"]
