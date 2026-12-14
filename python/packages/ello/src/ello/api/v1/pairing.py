# pyright: strict
"""一次性配对码签发、作废与 Ed25519 挑战签名换发路由（`/v1/pairing/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Path, Request, Response, status

from ello.api.deps import (
    DeviceAuthServiceDep,
    get_real_client_ip,
    require_auth,
    require_write_not_draining,
)
from ello.schemas.devices import (
    CreatePairingCodeRequest,
    PairingCodeResponse,
    PairingExchangeRequest,
    PairingExchangeResponse,
)

router = APIRouter(prefix="/pairing", tags=["pairing"])


@router.post(
    "/codes",
    response_model=PairingCodeResponse,
    status_code=status.HTTP_201_CREATED,
    dependencies=[Depends(require_auth)],
)
async def create_pairing_code(
    body: CreatePairingCodeRequest,
    service: DeviceAuthServiceDep,
) -> PairingCodeResponse:
    """签发一次性短链接配对码（仅 `local_admin` 与 `ui_client` 可调用）。"""
    return await service.create_pairing_code(body)


@router.delete(
    "/codes/{pair_id}",
    status_code=status.HTTP_204_NO_CONTENT,
    dependencies=[Depends(require_auth)],
)
async def revoke_pairing_code(
    pair_id: Annotated[str, Path(min_length=1)],
    service: DeviceAuthServiceDep,
) -> Response:
    """立即作废尚未消费的一次性配对码。"""
    await service.revoke_pairing_code(pair_id)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


@router.post(
    "/exchange",
    response_model=PairingExchangeResponse,
    dependencies=[Depends(require_write_not_draining)],
)
async def exchange_pairing_code(
    body: PairingExchangeRequest,
    request: Request,
    service: DeviceAuthServiceDep,
) -> PairingExchangeResponse:
    """免旧 Token 换发设备级可吊销 Token，并返回主脑 Ed25519 公钥指纹与挑战签名（按真实来源 IP 限流）。"""
    client_ip = get_real_client_ip(request)
    return await service.exchange_pairing_code(body, client_ip=client_ip)


__all__ = ["router"]
