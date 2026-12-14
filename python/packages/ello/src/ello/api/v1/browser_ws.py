# pyright: strict
"""Desktop HostBridge 列表与双向 JSON-RPC 2.0 WebSocket 通道（`/v1/hosts`、`WS /v1/hosts/bridge`）。"""

from __future__ import annotations

import contextlib
from typing import cast

from fastapi import APIRouter, Depends, WebSocket

from ello.api.auth import authenticate_ws_credentials
from ello.api.deps import HostBridgeDep, require_auth, require_not_draining
from ello.api.runtime_protocol import RuntimeProtocol
from ello.core.logging import log
from ello.schemas.browser import HostListResponse
from ello.services.host_bridge import HostBridge
from ello.services.realtime.ws import (
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_NORMAL,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketDrainingError,
    extract_ws_token,
)


class _StarletteWebSocketAdapter:
    """将 FastAPI/Starlette `WebSocket` 适配为 `WebSocketTransport` 协议。"""

    def __init__(self, websocket: WebSocket) -> None:
        self._ws = websocket

    async def accept(self, subprotocol: str | None = None) -> None:
        await self._ws.accept(subprotocol=subprotocol)

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str | None = None) -> None:
        await self._ws.close(code=code, reason=reason or "")

    async def send_text(self, data: str) -> None:
        await self._ws.send_text(data)

    async def send_bytes(self, data: bytes) -> None:
        await self._ws.send_bytes(data)

    async def receive_text(self) -> str:
        return await self._ws.receive_text()

    async def receive_bytes(self) -> bytes:
        return await self._ws.receive_bytes()


def _resolve_ws_runtime(websocket: WebSocket) -> RuntimeProtocol | None:
    runtime = getattr(websocket.app.state, "runtime", None)
    return cast(RuntimeProtocol, runtime) if runtime is not None else None


def _resolve_ws_host_bridge(runtime: RuntimeProtocol | None) -> HostBridge | None:
    return runtime.registries.host_bridge if runtime is not None else None


def _is_ws_draining(runtime: RuntimeProtocol | None) -> bool:
    return runtime is not None and runtime.lifespan.is_draining


router = APIRouter(tags=["browser"])


@router.get(
    "/hosts",
    response_model=HostListResponse,
    dependencies=[Depends(require_auth), Depends(require_not_draining)],
)
async def list_hosts(bridge: HostBridgeDep) -> HostListResponse:
    """返回当前在线的执行宿主清单（含能力清单、`lease_epoch` 与多节点元数据）。"""
    await bridge.prune_stale_hosts()
    return HostListResponse(items=bridge.registry.list_hosts(only_alive=True))


@router.websocket("/hosts/bridge")
async def ws_host_bridge_endpoint(websocket: WebSocket) -> None:
    """`WS /v1/hosts/bridge` 双向 JSON-RPC 2.0 宿主桥接入口（双通道鉴权、角色硬隔离与停机排水保护）。"""
    runtime = _resolve_ws_runtime(websocket)
    if _is_ws_draining(runtime):
        await websocket.close(code=WS_CLOSE_GOING_AWAY, reason="Server draining")
        return

    bridge = _resolve_ws_host_bridge(runtime)
    if bridge is None or runtime is None:
        await websocket.close(code=WS_CLOSE_GOING_AWAY, reason="HostBridge not configured")
        return

    headers = dict(websocket.headers.items())
    query_params = dict(websocket.query_params.items())
    presented_token = extract_ws_token(headers, query_params)
    client_ip = websocket.client.host if websocket.client is not None else None
    principal, close_code, close_reason = await authenticate_ws_credentials(
        runtime,
        presented_token,
        channel="host_bridge",
        client_ip=client_ip,
    )
    if principal is None:
        log.warning(
            "HostBridge WebSocket 鉴权或角色校验被拒绝",
            event_name="host_bridge_ws_auth_rejected",
            close_code=close_code,
            reason=close_reason,
        )
        with contextlib.suppress(OSError, RuntimeError):
            await websocket.close(code=close_code, reason=close_reason)
        return

    adapter = _StarletteWebSocketAdapter(websocket)
    try:
        await bridge.serve_connection(
            adapter,
            presented_token=presented_token,
            verifier=lambda _tok: True,
            device_id=principal.device_id,
            metadata={"role": principal.role},
            enable_heartbeat=runtime.ws_enable_heartbeat,
        )
    except (WebSocketAuthError, WebSocketDrainingError, WebSocketCapacityError) as exc:
        log.debug("HostBridge WebSocket 握手被拒绝", event_name="host_bridge_ws_rejected", reason=exc.message)


__all__ = ["router"]
