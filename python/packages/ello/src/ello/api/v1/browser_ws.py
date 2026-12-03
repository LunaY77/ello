# pyright: strict
"""Desktop HostBridge 列表与双向 JSON-RPC 2.0 WebSocket 通道（`/v1/hosts`、`WS /v1/hosts/bridge`）。"""

from __future__ import annotations

from typing import cast

from fastapi import APIRouter, Depends, WebSocket

from ello.api.deps import HostBridgeDep, require_auth, require_not_draining
from ello.core.lifespan import LifespanCoordinator
from ello.core.logging import log
from ello.core.runtime import AppRuntime
from ello.schemas.browser import HostListResponse
from ello.services.host_bridge import HostBridge
from ello.services.realtime.ws import (
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_NORMAL,
    TokenVerifier,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketDrainingError,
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


def _resolve_ws_host_bridge(websocket: WebSocket) -> HostBridge | None:
    runtime = getattr(websocket.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime.registries.host_bridge
    bridge = getattr(websocket.app.state, "host_bridge", None)
    return bridge if isinstance(bridge, HostBridge) else None


def _is_ws_draining(websocket: WebSocket) -> bool:
    runtime = getattr(websocket.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime) and runtime.lifespan.is_draining:
        return True
    lifespan = getattr(websocket.app.state, "lifespan", None)
    if isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining:
        return True
    return bool(getattr(websocket.app.state, "draining", False))


router = APIRouter(tags=["browser"])


@router.get(
    "/hosts",
    response_model=HostListResponse,
    dependencies=[Depends(require_auth), Depends(require_not_draining)],
)
async def list_hosts(bridge: HostBridgeDep) -> HostListResponse:
    """返回当前在线的桌面宿主清单。"""
    return HostListResponse(items=bridge.registry.list_hosts(only_alive=True))


@router.websocket("/hosts/bridge")
async def ws_host_bridge_endpoint(websocket: WebSocket) -> None:
    """`WS /v1/hosts/bridge` 双向 JSON-RPC 2.0 桌面宿主桥接入口（常时鉴权 + 停机排水保护）。"""
    if _is_ws_draining(websocket):
        await websocket.close(code=WS_CLOSE_GOING_AWAY, reason="Server draining")
        return

    bridge = _resolve_ws_host_bridge(websocket)
    if bridge is None:
        await websocket.close(code=WS_CLOSE_GOING_AWAY, reason="HostBridge not configured")
        return

    raw_token = getattr(websocket.app.state, "token", None)
    expected_token: str | bytes | None = raw_token if isinstance(raw_token, (str, bytes)) else None
    raw_verifier = getattr(websocket.app.state, "ws_token_verifier", None)
    verifier = cast(TokenVerifier | None, raw_verifier if callable(raw_verifier) else None)
    enable_heartbeat = bool(getattr(websocket.app.state, "ws_enable_heartbeat", True))

    adapter = _StarletteWebSocketAdapter(websocket)
    try:
        await bridge.serve_connection(
            adapter,
            headers=dict(websocket.headers.items()),
            query_params=dict(websocket.query_params.items()),
            expected_token=expected_token,
            verifier=verifier,
            enable_heartbeat=enable_heartbeat,
        )
    except (WebSocketAuthError, WebSocketDrainingError, WebSocketCapacityError) as exc:
        log.debug("HostBridge WebSocket 握手被拒绝", event_name="host_bridge_ws_rejected", reason=exc.message)


__all__ = ["router"]
