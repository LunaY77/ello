# pyright: strict
"""Desktop HostBridge：基于 WebSocketManager + JsonRpcCorrelator 的双向 JSON-RPC 2.0 桥接通道。"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
from collections.abc import Awaitable, Callable, Mapping, Sequence

from pydantic import JsonValue, ValidationError
from starlette.websockets import WebSocketDisconnect

from ello.core.errors import ResourceNotFoundError
from ello.core.lifespan import SUBSYSTEM_ORDER_HOST_BRIDGE, LifespanCoordinator
from ello.core.logging import log
from ello.services.realtime.global_bus import BrowserTabUpdatedPayload
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.ws import (
    JSONRPC_INVALID_PARAMS,
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_NORMAL,
    JsonRpcCallError,
    JsonRpcParams,
    ManagedWebSocket,
    TokenVerifier,
    WebSocketDrainingError,
    WebSocketManager,
    WebSocketTransport,
    extract_ws_token,
)

from .errors import DesktopHostUnavailableError
from .models import (
    DesktopHostInfo,
    HostBridgeConfig,
    HostCapability,
    HostHeartbeatParams,
    HostRegisterParams,
    HostUnregisterParams,
)
from .registry import ExecutionHostRegistry

type HostEventHook = Callable[[str, dict[str, JsonValue]], Awaitable[None] | None]


def _require_params_dict(params: JsonRpcParams) -> dict[str, JsonValue]:
    """校验 JSON-RPC 入参为对象字典并返回浅拷贝。"""
    if not isinstance(params, Mapping):
        raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, "JSON-RPC params must be a JSON object")
    return dict(params)


class HostBridge:
    """管理 `WS /v1/hosts/bridge` 双向 JSON-RPC 2.0 通道、桌面宿主注册心跳与远程方法调用。"""

    def __init__(
        self,
        *,
        ws_manager: WebSocketManager,
        registry: ExecutionHostRegistry | None = None,
        config: HostBridgeConfig | None = None,
        hub: RealtimeHub | None = None,
        lifespan: LifespanCoordinator | None = None,
        on_host_event: HostEventHook | None = None,
    ) -> None:
        self._config = config or HostBridgeConfig()
        self._ws_manager = ws_manager
        self._hub = hub
        self._lifespan = lifespan
        self._on_host_event = on_host_event
        self._registry = registry if registry is not None else ExecutionHostRegistry(config=self._config, hub=hub)
        self._closed = False

    @property
    def config(self) -> HostBridgeConfig:
        """当前 HostBridge 配置。"""
        return self._config

    @property
    def registry(self) -> ExecutionHostRegistry:
        """关联的桌面宿主注册表。"""
        return self._registry

    @property
    def ws_manager(self) -> WebSocketManager:
        """底层复用的 `WebSocketManager`。"""
        return self._ws_manager

    @property
    def is_draining(self) -> bool:
        """判断桥接层、WebSocketManager 或 LifespanCoordinator 是否处于停机排水态。"""
        return (
            self._closed or self._ws_manager.is_draining or (self._lifespan is not None and self._lifespan.is_draining)
        )

    def register_with_lifespan(self, lifespan: LifespanCoordinator) -> None:
        """向 `LifespanCoordinator` 注册 `SUBSYSTEM_ORDER_HOST_BRIDGE` 有序停机钩子。"""
        self._lifespan = lifespan
        lifespan.register_subsystem("host_bridge", self.close, order=SUBSYSTEM_ORDER_HOST_BRIDGE)

    async def _handle_register(self, conn: ManagedWebSocket, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostRegisterParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.register params: {exc.errors(include_url=False)}",
            ) from exc
        try:
            info = self._registry.register(parsed, conn)
        except ValueError as exc:
            raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, str(exc)) from exc
        conn.metadata["host_id"] = info.host_id
        return {
            "host_id": info.host_id,
            "connection_id": info.connection_id,
            "capabilities": list(info.capabilities),
            "status": "registered",
            "connected_at": info.connected_at,
        }

    async def _handle_heartbeat(self, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostHeartbeatParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.heartbeat params: {exc.errors(include_url=False)}",
            ) from exc
        try:
            info = self._registry.heartbeat(parsed)
        except ResourceNotFoundError as exc:
            raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, exc.message) from exc
        return {
            "ok": True,
            "host_id": info.host_id,
            "last_heartbeat_at": info.last_heartbeat_at,
        }

    async def _handle_unregister(self, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostUnregisterParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.unregister params: {exc.errors(include_url=False)}",
            ) from exc
        self._registry.unregister(parsed.host_id)
        return {"ok": True, "host_id": parsed.host_id}

    def _publish_tab_updated_if_needed(self, event_name: str, raw: Mapping[str, JsonValue]) -> None:
        if event_name != "browser.tab_updated" or self._hub is None or self._hub.is_closed:
            return
        payload_obj = raw.get("payload")
        if not isinstance(payload_obj, Mapping):
            return
        try:
            tab_payload = BrowserTabUpdatedPayload.model_validate(dict(payload_obj))
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid browser.tab_updated payload: {exc.errors(include_url=False)}",
            ) from exc
        self._hub.publish_browser_tab_updated(tab_payload, authoritative=True)

    async def _handle_browser_event(self, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        if "browser_page_id" in raw:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                "Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).",
            )
        event_name = raw.get("event")
        if not isinstance(event_name, str) or not event_name.strip():
            raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, "browser.event requires non-empty 'event' string")
        self._publish_tab_updated_if_needed(event_name, raw)
        if self._on_host_event is not None:
            res = self._on_host_event(event_name, raw)
            if inspect.isawaitable(res):
                await res
        return {"ok": True}

    def _bind_rpc_handlers(self, conn: ManagedWebSocket) -> None:
        async def _register(params: JsonRpcParams) -> JsonValue:
            return await self._handle_register(conn, params)

        conn.correlator.register_handler("host.register", _register)
        conn.correlator.register_handler("host.heartbeat", self._handle_heartbeat)
        conn.correlator.register_handler("host.unregister", self._handle_unregister)
        conn.correlator.register_handler("browser.event", self._handle_browser_event)

    async def accept_connection(
        self,
        transport: WebSocketTransport,
        *,
        headers: Mapping[str, str] | None = None,
        query_params: Mapping[str, str] | None = None,
        presented_token: str | None = None,
        expected_token: str | bytes | Sequence[str | bytes] | None = None,
        verifier: TokenVerifier | None = None,
        connection_id: str | None = None,
        device_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        enable_heartbeat: bool = True,
    ) -> ManagedWebSocket:
        """执行停机排水校验、常时 Bearer/ticket 鉴权并绑定 JSON-RPC 2.0 处理器。"""
        if self.is_draining:
            with contextlib.suppress(OSError, RuntimeError):
                await transport.close(code=WS_CLOSE_GOING_AWAY, reason="Server draining")
            raise WebSocketDrainingError

        token = presented_token if presented_token is not None else extract_ws_token(headers, query_params)
        managed = await self._ws_manager.accept(
            transport,
            channel=self._config.channel,
            presented_token=token,
            expected_token=expected_token,
            verifier=verifier,
            connection_id=connection_id,
            device_id=device_id,
            metadata=metadata,
            enable_heartbeat=enable_heartbeat,
        )
        self._bind_rpc_handlers(managed)
        return managed

    async def _receive_next_frame(self, conn: ManagedWebSocket) -> str | None:
        try:
            return await conn.receive_text()
        except (OSError, RuntimeError, asyncio.CancelledError, WebSocketDisconnect, EOFError) as exc:
            log.debug(
                "HostBridge WebSocket 读取结束",
                event_name="host_bridge_ws_read_ended",
                connection_id=conn.connection_id,
                reason=type(exc).__name__,
            )
            return None

    async def run_connection_loop(self, conn: ManagedWebSocket) -> None:
        """持续接收并分发单个桌面宿主连接上的心跳与 JSON-RPC 2.0 帧，断开时自动注销宿主。"""
        try:
            while not conn.is_closed and not self._closed:
                raw_text = await self._receive_next_frame(conn)
                if raw_text is None:
                    break
                await conn.handle_control_text(raw_text)
        finally:
            self._registry.unregister_by_connection(conn.connection_id)
            await self._ws_manager.disconnect(conn.connection_id, code=WS_CLOSE_NORMAL, reason="bridge_closed")

    async def serve_connection(
        self,
        transport: WebSocketTransport,
        *,
        headers: Mapping[str, str] | None = None,
        query_params: Mapping[str, str] | None = None,
        presented_token: str | None = None,
        expected_token: str | bytes | Sequence[str | bytes] | None = None,
        verifier: TokenVerifier | None = None,
        connection_id: str | None = None,
        device_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        enable_heartbeat: bool = True,
    ) -> None:
        """一站式接入并服务一条 `WS /v1/hosts/bridge` 桌面宿主连接直至断开。"""
        conn = await self.accept_connection(
            transport,
            headers=headers,
            query_params=query_params,
            presented_token=presented_token,
            expected_token=expected_token,
            verifier=verifier,
            connection_id=connection_id,
            device_id=device_id,
            metadata=metadata,
            enable_heartbeat=enable_heartbeat,
        )
        await self.run_connection_loop(conn)

    async def call_host(
        self,
        host_id: str,
        method: str,
        params: JsonRpcParams = None,
        *,
        timeout: float | None = None,
    ) -> JsonValue:
        """向指定在线桌面宿主发起 JSON-RPC 2.0 调用；离线或断连时抛出 `DesktopHostUnavailableError`。"""
        conn = self._registry.get_connection(host_id)
        if conn is None or conn.is_closed:
            self._registry.unregister(host_id)
            raise DesktopHostUnavailableError(
                f"Desktop host '{host_id}' is offline or heartbeat expired.",
                details={"host_id": host_id, "method": method},
            )
        effective_timeout = timeout if timeout is not None else self._config.rpc_timeout_sec
        try:
            return await conn.rpc_call(method, params, timeout=effective_timeout)
        except TimeoutError as exc:
            raise DesktopHostUnavailableError(
                f"Desktop host '{host_id}' RPC '{method}' timed out after {effective_timeout:.1f}s.",
                details={"host_id": host_id, "method": method, "reason": "timeout"},
            ) from exc
        except (OSError, RuntimeError) as exc:
            self._registry.unregister(host_id)
            raise DesktopHostUnavailableError(
                f"Desktop host '{host_id}' disconnected during RPC '{method}'.",
                details={"host_id": host_id, "method": method, "reason": "disconnected"},
            ) from exc
        except JsonRpcCallError as exc:
            if conn.is_closed or "closed" in exc.rpc_message.lower():
                self._registry.unregister(host_id)
                raise DesktopHostUnavailableError(
                    f"Desktop host '{host_id}' connection closed during RPC '{method}'.",
                    details={"host_id": host_id, "method": method, "reason": "connection_closed"},
                ) from exc
            raise

    async def call_capable_host(
        self,
        capability: HostCapability,
        method: str,
        params: JsonRpcParams = None,
        *,
        preferred_host_id: str | None = None,
        timeout: float | None = None,
    ) -> tuple[DesktopHostInfo, JsonValue]:
        """查找具备指定能力的在线桌面宿主并执行 JSON-RPC 2.0 调用。"""
        match = self._registry.find_capable_host(capability, preferred_host_id=preferred_host_id)
        if match is None:
            raise DesktopHostUnavailableError(
                f"No online desktop host advertises required capability '{capability}'.",
                details={"required_capability": capability, "method": method},
            )
        info, _ = match
        result = await self.call_host(info.host_id, method, params, timeout=timeout)
        return info, result

    async def close(self) -> None:
        """幂等关闭所有 HostBridge 通道连接并清空宿主注册表。"""
        if self._closed:
            return
        self._closed = True
        conns = self._ws_manager.list_connections(channel=self._config.channel)
        for conn in conns:
            await self._ws_manager.disconnect(conn.connection_id, code=WS_CLOSE_GOING_AWAY, reason="HostBridge closing")
        self._registry.clear()
        log.info("HostBridge 已关闭桌面宿主连接", event_name="host_bridge_closed", closed_count=len(conns))


def normalize_rpc_result_dict(value: JsonValue) -> dict[str, JsonValue]:
    """将 JSON-RPC 返回值安全归一化为字典视图，非对象时包装为 `{"value": ...}`。"""
    if isinstance(value, Mapping):
        return dict(value)
    return {"value": value}


__all__ = ["HostBridge", "HostEventHook", "normalize_rpc_result_dict"]
