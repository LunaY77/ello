# pyright: strict
"""通道三：可复用异步 WebSocket 连接管理骨架、心跳/空闲超时与优雅排空。"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
import time
from collections.abc import Mapping, Sequence
from uuid import uuid4

from pydantic import JsonValue

from ello.core.logging import log

from .ws_connection import ManagedWebSocket
from .ws_jsonrpc import JsonRpcCorrelator
from .ws_protocol import (
    JSONRPC_INTERNAL_ERROR,
    JSONRPC_INVALID_PARAMS,
    JSONRPC_INVALID_REQUEST,
    JSONRPC_METHOD_NOT_FOUND,
    JSONRPC_PARSE_ERROR,
    WS_CLOSE_FORBIDDEN,
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_IDLE_TIMEOUT,
    WS_CLOSE_NORMAL,
    WS_CLOSE_POLICY_VIOLATION,
    WS_CLOSE_TOO_MANY_CONNECTIONS,
    WS_CLOSE_UNAUTHORIZED,
    ConstantTimeTokenVerifier,
    JsonRpcCallError,
    JsonRpcErrorObject,
    JsonRpcHandler,
    JsonRpcId,
    JsonRpcNotification,
    JsonRpcParams,
    JsonRpcRequest,
    JsonRpcResponse,
    MonotonicClockFn,
    SendTextFn,
    TokenVerifier,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketConfig,
    WebSocketDrainingError,
    WebSocketTransport,
    extract_ws_token,
    verify_ws_token,
)


async def _evaluate_verifier(verifier: TokenVerifier, presented: str | None) -> bool:
    """兼容同步与异步令牌验证器。"""
    result = verifier(presented)
    if inspect.isawaitable(result):
        return bool(await result)
    return bool(result)


class WebSocketManager:
    """通道三：可复用异步 WebSocket 连接管理器，提供常时鉴权、心跳看护、空闲淘汰与优雅排空。"""

    def __init__(
        self,
        *,
        config: WebSocketConfig | None = None,
        default_token: str | bytes | None = None,
        token_verifier: TokenVerifier | None = None,
        monotonic_clock: MonotonicClockFn = time.monotonic,
    ) -> None:
        self._config = config or WebSocketConfig()
        self._default_token = default_token
        self._token_verifier = token_verifier
        self._monotonic = monotonic_clock

        self._connections: dict[str, ManagedWebSocket] = {}
        self._device_connections: dict[str, set[str]] = {}
        self._pending_handshakes: set[str] = set()
        self._heartbeat_tasks: dict[str, asyncio.Task[None]] = {}
        self._draining = False

    @property
    def config(self) -> WebSocketConfig:
        """当前管理器配置。"""
        return self._config

    @property
    def active_count(self) -> int:
        """当前活跃连接数。"""
        return len(self._connections)

    @property
    def heartbeat_task_count(self) -> int:
        """当前受托管的心跳后台任务数。"""
        return len(self._heartbeat_tasks)

    @property
    def is_draining(self) -> bool:
        """是否已进入排空或关闭状态。"""
        return self._draining

    def configure_auth(
        self,
        *,
        default_token: str | bytes | None = None,
        token_verifier: TokenVerifier | None = None,
    ) -> None:
        """更新默认静态握手令牌与自定义校验器，供运行时绑定或轮换 API 令牌时同步生效。"""
        self._default_token = default_token
        self._token_verifier = token_verifier

    def get_connection(self, connection_id: str) -> ManagedWebSocket | None:
        """按连接 ID 查找活跃连接。"""
        return self._connections.get(connection_id)

    def list_connections(self, *, channel: str | None = None) -> tuple[ManagedWebSocket, ...]:
        """返回活跃连接快照，可按 `channel` 过滤（如 `terminal` / `host_bridge`）。"""
        if channel is None:
            return tuple(self._connections.values())
        return tuple(conn for conn in self._connections.values() if conn.channel == channel)

    def list_connections_by_device(self, device_id: str) -> tuple[ManagedWebSocket, ...]:
        """返回指定 `device_id` 当前持有的全部活跃 WebSocket 连接快照。"""
        conn_ids = self._device_connections.get(device_id)
        if not conn_ids:
            return ()
        return tuple(self._connections[cid] for cid in tuple(conn_ids) if cid in self._connections)

    def has_device_connections(self, device_id: str) -> bool:
        """判断指定 `device_id` 当前是否存在活跃 WebSocket 连接。"""
        return bool(self._device_connections.get(device_id))

    def _index_device_connection(self, conn: ManagedWebSocket) -> None:
        if conn.device_id is None:
            return
        self._device_connections.setdefault(conn.device_id, set()).add(conn.connection_id)

    def _unindex_device_connection(self, conn: ManagedWebSocket | None) -> None:
        if conn is None or conn.device_id is None:
            return
        bucket = self._device_connections.get(conn.device_id)
        if bucket is None:
            return
        bucket.discard(conn.connection_id)
        if not bucket:
            self._device_connections.pop(conn.device_id, None)

    async def _reject_before_accept(self, transport: WebSocketTransport, code: int, reason: str) -> None:
        try:
            await transport.close(code=code, reason=reason)
        except (OSError, RuntimeError) as exc:
            log.debug(
                "拒绝 WebSocket 握手关闭失败",
                event_name="ws_reject_close_failed",
                close_code=code,
                error=str(exc),
            )

    async def _verify_handshake_token(
        self,
        presented_token: str | None,
        expected_token: str | bytes | Sequence[str | bytes] | None,
        verifier: TokenVerifier | None,
    ) -> bool:
        if verifier is not None:
            return await _evaluate_verifier(verifier, presented_token)
        if expected_token is not None:
            return verify_ws_token(presented_token, expected_token)
        if self._token_verifier is not None:
            return await _evaluate_verifier(self._token_verifier, presented_token)
        if self._default_token is not None:
            return verify_ws_token(presented_token, self._default_token)
        return False

    async def _reserve_handshake(
        self,
        transport: WebSocketTransport,
        connection_id: str | None,
    ) -> str:
        if self._draining:
            await self._reject_before_accept(transport, WS_CLOSE_GOING_AWAY, "Server draining")
            raise WebSocketDrainingError

        if len(self._connections) + len(self._pending_handshakes) >= self._config.max_connections:
            await self._reject_before_accept(transport, WS_CLOSE_TOO_MANY_CONNECTIONS, "Too many connections")
            raise WebSocketCapacityError

        assigned_id = connection_id or f"ws_{uuid4().hex[:12]}"
        if assigned_id in self._connections or assigned_id in self._pending_handshakes:
            raise ValueError(f"Duplicate WebSocket connection_id: {assigned_id}")

        self._pending_handshakes.add(assigned_id)
        return assigned_id

    def _register_connection(
        self,
        assigned_id: str,
        channel: str,
        transport: WebSocketTransport,
        device_id: str | None,
        metadata: Mapping[str, JsonValue] | None,
        enable_heartbeat: bool,
    ) -> ManagedWebSocket:
        correlator = JsonRpcCorrelator(max_pending=self._config.max_pending_rpc)
        managed = ManagedWebSocket(
            assigned_id,
            channel,
            transport,
            correlator=correlator,
            device_id=device_id,
            metadata=metadata,
            monotonic_clock=self._monotonic,
        )
        self._connections[assigned_id] = managed
        self._index_device_connection(managed)
        if enable_heartbeat:
            task = asyncio.create_task(
                self._heartbeat_loop(managed),
                name=f"ws-heartbeat-{assigned_id}",
            )
            self._heartbeat_tasks[assigned_id] = task
        log.info(
            "WebSocket 已建立连接",
            event_name="ws_connected",
            connection_id=assigned_id,
            channel=channel,
            device_id=managed.device_id,
        )
        return managed

    async def accept(
        self,
        transport: WebSocketTransport,
        *,
        channel: str,
        presented_token: str | None,
        expected_token: str | bytes | Sequence[str | bytes] | None = None,
        verifier: TokenVerifier | None = None,
        connection_id: str | None = None,
        device_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        subprotocol: str | None = None,
        enable_heartbeat: bool = True,
    ) -> ManagedWebSocket:
        """原子预留槽位并校验排空态、容量与常时令牌后接受连接，跨 await 防 TOCTOU 竞态。"""
        assigned_id = await self._reserve_handshake(transport, connection_id)
        try:
            authorized = await self._verify_handshake_token(presented_token, expected_token, verifier)
            if self._draining:
                await self._reject_before_accept(transport, WS_CLOSE_GOING_AWAY, "Server draining")
                raise WebSocketDrainingError
            if not authorized:
                log.warning("拒绝未授权 WebSocket 连接", event_name="ws_auth_rejected", channel=channel)
                await self._reject_before_accept(transport, WS_CLOSE_UNAUTHORIZED, "Unauthorized")
                raise WebSocketAuthError

            await transport.accept(subprotocol=subprotocol)
            if self._draining:
                await self._reject_before_accept(transport, WS_CLOSE_GOING_AWAY, "Server draining")
                raise WebSocketDrainingError

            return self._register_connection(assigned_id, channel, transport, device_id, metadata, enable_heartbeat)
        finally:
            self._pending_handshakes.discard(assigned_id)

    async def _check_connection_heartbeat(self, conn: ManagedWebSocket) -> bool:
        """执行单次心跳与空闲超时判定；连接保持存活返回 True，已触发关闭返回 False。"""
        if conn.is_closed:
            return False
        cfg = self._config
        now = self._monotonic()
        if now - conn.last_activity_at >= cfg.idle_timeout:
            log.warning(
                "WebSocket 触发空闲超时，主动断开",
                event_name="ws_idle_timeout",
                connection_id=conn.connection_id,
            )
            await self._close_from_heartbeat(conn, WS_CLOSE_IDLE_TIMEOUT, "Idle timeout")
            return False
        if conn.awaiting_pong_since is not None and now - conn.awaiting_pong_since >= cfg.pong_timeout:
            log.warning(
                "WebSocket 心跳 pong 超时，主动断开",
                event_name="ws_pong_timeout",
                connection_id=conn.connection_id,
            )
            await self._close_from_heartbeat(conn, WS_CLOSE_IDLE_TIMEOUT, "Pong timeout")
            return False
        last_ping = conn.last_ping_sent_at if conn.last_ping_sent_at is not None else conn.connected_at
        if now - last_ping >= cfg.ping_interval:
            return await self._try_send_ping(conn)
        return True

    async def _try_send_ping(self, conn: ManagedWebSocket) -> bool:
        try:
            await conn.send_ping()
        except (OSError, RuntimeError):
            log.debug(
                "WebSocket 发送 ping 失败，清理连接",
                event_name="ws_ping_send_failed",
                connection_id=conn.connection_id,
            )
            await self._close_from_heartbeat(conn, WS_CLOSE_GOING_AWAY, "Ping send failed")
            return False
        return True

    async def check_heartbeats(self) -> int:
        """对全部活跃连接执行一次心跳发送与超时巡检，返回本次因超时/故障关闭的连接数。"""
        closed_count = 0
        for conn in list(self._connections.values()):
            alive = await self._check_connection_heartbeat(conn)
            if not alive:
                closed_count += 1
        return closed_count

    async def _heartbeat_loop(self, conn: ManagedWebSocket) -> None:
        cfg = self._config
        tick = min(cfg.ping_interval, cfg.pong_timeout, cfg.idle_timeout)
        try:
            while not conn.is_closed:
                await asyncio.sleep(tick)
                if not await self._check_connection_heartbeat(conn):
                    return
        finally:
            self._heartbeat_tasks.pop(conn.connection_id, None)

    async def _close_from_heartbeat(self, conn: ManagedWebSocket, code: int, reason: str) -> None:
        removed = self._connections.pop(conn.connection_id, None)
        self._unindex_device_connection(removed or conn)
        await conn.close(code=code, reason=reason)
        await self._stop_heartbeat_task(conn.connection_id)

    async def _stop_heartbeat_task(self, connection_id: str) -> None:
        task = self._heartbeat_tasks.pop(connection_id, None)
        if task is None or task is asyncio.current_task():
            return
        if not task.done():
            task.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await task

    async def disconnect(
        self,
        connection_id: str,
        *,
        code: int = WS_CLOSE_NORMAL,
        reason: str = "",
    ) -> None:
        """幂等断开指定 WebSocket 连接并彻底回收其心跳任务与在途 RPC。"""
        conn = self._connections.pop(connection_id, None)
        self._unindex_device_connection(conn)
        await self._stop_heartbeat_task(connection_id)
        if conn is not None:
            await conn.close(code=code, reason=reason)
            log.info(
                "WebSocket 已断开连接",
                event_name="ws_disconnected",
                connection_id=connection_id,
                close_code=code,
            )

    async def disconnect_device(
        self,
        device_id: str,
        *,
        code: int = WS_CLOSE_UNAUTHORIZED,
        reason: str = "Device revoked",
    ) -> int:
        """按 `device_id` 立即踢断该设备全部活跃 WebSocket 连接（默认 `4401 Device revoked`）。"""
        conn_ids = list(self._device_connections.pop(device_id, set()))
        closed = 0
        for conn_id in conn_ids:
            if conn_id in self._connections:
                await self.disconnect(conn_id, code=code, reason=reason)
                closed += 1
        return closed

    async def drain(
        self,
        *,
        timeout: float | None = None,
        code: int = WS_CLOSE_GOING_AWAY,
        reason: str = "Server shutting down",
    ) -> None:
        """进入排空态并并发优雅关闭全部活跃 WebSocket 连接，保证零游离任务残留。"""
        self._draining = True
        budget = self._config.drain_timeout if timeout is None else timeout
        connections = list(self._connections.values())
        self._connections.clear()
        self._device_connections.clear()

        tasks = list(self._heartbeat_tasks.values())
        self._heartbeat_tasks.clear()
        current = asyncio.current_task()
        for task in tasks:
            if task is not current and not task.done():
                task.cancel()
        if tasks:
            await asyncio.gather(*(t for t in tasks if t is not current), return_exceptions=True)

        if not connections:
            return
        try:
            await asyncio.wait_for(
                asyncio.gather(*(conn.close(code=code, reason=reason) for conn in connections), return_exceptions=True),
                timeout=budget,
            )
        except TimeoutError:
            log.warning(
                "WebSocket 排空超时，剩余连接强制结束",
                event_name="ws_drain_timeout",
                timeout_sec=round(budget, 1),
                remaining_connections=len(connections),
            )
        log.info("WebSocket 管理器排空完成", event_name="ws_drained", closed_count=len(connections))

    async def close(self) -> None:
        """幂等关闭 WebSocket 管理器（等同于默认宽限期的优雅排空）。"""
        await self.drain()


__all__ = [
    "JSONRPC_INTERNAL_ERROR",
    "JSONRPC_INVALID_PARAMS",
    "JSONRPC_INVALID_REQUEST",
    "JSONRPC_METHOD_NOT_FOUND",
    "JSONRPC_PARSE_ERROR",
    "WS_CLOSE_FORBIDDEN",
    "WS_CLOSE_GOING_AWAY",
    "WS_CLOSE_IDLE_TIMEOUT",
    "WS_CLOSE_NORMAL",
    "WS_CLOSE_POLICY_VIOLATION",
    "WS_CLOSE_TOO_MANY_CONNECTIONS",
    "WS_CLOSE_UNAUTHORIZED",
    "ConstantTimeTokenVerifier",
    "JsonRpcCallError",
    "JsonRpcCorrelator",
    "JsonRpcErrorObject",
    "JsonRpcHandler",
    "JsonRpcId",
    "JsonRpcNotification",
    "JsonRpcParams",
    "JsonRpcRequest",
    "JsonRpcResponse",
    "ManagedWebSocket",
    "MonotonicClockFn",
    "SendTextFn",
    "TokenVerifier",
    "WebSocketAuthError",
    "WebSocketCapacityError",
    "WebSocketConfig",
    "WebSocketDrainingError",
    "WebSocketManager",
    "WebSocketTransport",
    "extract_ws_token",
    "verify_ws_token",
]
