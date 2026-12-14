# pyright: strict
"""Multi-Node HostBridge：基于 WebSocketManager + JsonRpcCorrelator 的双向 JSON-RPC 2.0 桥接与跨机流式执行通道。"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from uuid import uuid4

from pydantic import JsonValue, ValidationError
from starlette.websockets import WebSocketDisconnect

from ello.core.errors import ResourceNotFoundError
from ello.core.lifespan import SUBSYSTEM_ORDER_HOST_BRIDGE, LifespanCoordinator
from ello.core.logging import log
from ello.services.realtime.global_bus import BrowserTabUpdatedPayload
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello.services.realtime.session_bus import HarnessId, SessionEventType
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

from .errors import DesktopHostUnavailableError, HostDisconnectedError
from .models import (
    DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
    DesktopHostInfo,
    HostBridgeConfig,
    HostCapability,
    HostExecCancelParams,
    HostExecCancelResult,
    HostExecChunkParams,
    HostExecFinishParams,
    HostExecOutcome,
    HostExecStartParams,
    HostExecStartResult,
    HostHeartbeatParams,
    HostRegisterParams,
    HostUnregisterParams,
)
from .registry import ExecutionHostRegistry

type HostEventHook = Callable[[str, dict[str, JsonValue]], Awaitable[None] | None]
type ExecChunkHook = Callable[[HostExecChunkParams], Awaitable[None] | None]


def _require_params_dict(params: JsonRpcParams) -> dict[str, JsonValue]:
    """校验 JSON-RPC 入参为对象字典并返回浅拷贝。"""
    if not isinstance(params, Mapping):
        raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, "JSON-RPC params must be a JSON object")
    return dict(params)


def _empty_chunks() -> list[HostExecChunkParams]:
    return []


def _empty_strs() -> list[str]:
    return []


@dataclass(slots=True)
class _ActiveExecCall:
    """主脑侧跟踪的单个在途跨机执行上下文（绑定 `connection_id` 与 `lease_epoch`）。"""

    call_id: str
    host_id: str
    connection_id: str
    lease_epoch: int
    capability: HostCapability
    action: str
    session_id: str | None
    run_id: str | None
    harness: HarnessId
    on_chunk: ExecChunkHook | None
    future: asyncio.Future[HostExecOutcome]
    chunks: list[HostExecChunkParams] = field(default_factory=_empty_chunks)
    stdout_parts: list[str] = field(default_factory=_empty_strs)
    stderr_parts: list[str] = field(default_factory=_empty_strs)
    last_seq: int = 0


class HostBridge:
    """管理 `WS /v1/hosts/bridge` 双向 JSON-RPC 2.0 通道、多节点租约心跳与跨机流式执行。"""

    def __init__(
        self,
        *,
        ws_manager: WebSocketManager,
        registry: ExecutionHostRegistry | None = None,
        config: HostBridgeConfig | None = None,
        hub: RealtimeHub | None = None,
        lifespan: LifespanCoordinator | None = None,
        redactor: SecretRedactor | None = None,
        on_host_event: HostEventHook | None = None,
        artifacts_root: Path | None = None,
    ) -> None:
        self._config = config or HostBridgeConfig()
        self._ws_manager = ws_manager
        self._hub = hub
        self._lifespan = lifespan
        self._redactor = redactor if redactor is not None else (hub.redactor if hub is not None else SecretRedactor())
        self._on_host_event = on_host_event
        self._artifacts_root = artifacts_root
        self._registry = registry if registry is not None else ExecutionHostRegistry(config=self._config, hub=hub)
        self._active_execs: dict[str, _ActiveExecCall] = {}
        self._closed = False

    @property
    def config(self) -> HostBridgeConfig:
        """当前 HostBridge 配置。"""
        return self._config

    @property
    def registry(self) -> ExecutionHostRegistry:
        """关联的执行宿主注册表。"""
        return self._registry

    @property
    def ws_manager(self) -> WebSocketManager:
        """底层复用的 `WebSocketManager`。"""
        return self._ws_manager

    @property
    def redactor(self) -> SecretRedactor:
        """用于清洗跨机执行流式输出与结果载荷的敏感脱敏器。"""
        return self._redactor

    @property
    def artifacts_root(self) -> Path | None:
        """可选覆盖的远端产物落盘根目录（未设置时由路由回退 `$ELLO_HOME/artifacts/remote/`）。"""
        return self._artifacts_root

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

    def _fail_active_execs(
        self,
        *,
        host_id: str | None = None,
        connection_id: str | None = None,
        reason: str = "Execution host disconnected.",
    ) -> int:
        """将挂在指定连接或宿主上的所有在途执行立即失败为 `HostDisconnectedError` 并保留已收输出。"""
        matched_ids: list[str] = []
        for call_id, active in list(self._active_execs.items()):
            if connection_id is not None and active.connection_id != connection_id:
                continue
            if host_id is not None and active.host_id != host_id:
                continue
            matched_ids.append(call_id)

        failed_count = 0
        for call_id in matched_ids:
            active = self._active_execs.pop(call_id, None)
            if active is None:
                continue
            self._registry.adjust_active_jobs(active.host_id, -1, lease_epoch=active.lease_epoch)
            if not active.future.done():
                active.future.set_exception(
                    HostDisconnectedError(
                        reason,
                        host_id=active.host_id,
                        call_id=active.call_id,
                        partial_chunks=tuple(active.chunks),
                        partial_stdout="".join(active.stdout_parts),
                        partial_stderr="".join(active.stderr_parts),
                    )
                )
                failed_count += 1
        return failed_count

    async def prune_stale_hosts(self) -> list[DesktopHostInfo]:
        """主动摘除超过心跳超时（默认 45s）的失联宿主、广播 `host_bridge.deleted` 并失败其全部在途调用。"""
        removed = self._registry.prune_stale()
        for info in removed:
            self._fail_active_execs(
                connection_id=info.connection_id,
                reason=f"Execution host '{info.host_id}' heartbeat timed out.",
            )
            await self._ws_manager.disconnect(
                info.connection_id,
                code=WS_CLOSE_GOING_AWAY,
                reason="host_heartbeat_timeout",
            )
        return removed

    async def _handle_register(self, conn: ManagedWebSocket, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostRegisterParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.register params: {exc.errors(include_url=False)}",
            ) from exc
        prev_info = self._registry.get(parsed.host_id, include_stale=True)
        try:
            info = self._registry.register(parsed, conn)
        except ValueError as exc:
            raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, str(exc)) from exc
        if prev_info is not None and prev_info.connection_id != conn.connection_id:
            self._fail_active_execs(
                connection_id=prev_info.connection_id,
                reason=f"Execution host '{info.host_id}' re-registered on a new lease epoch ({info.lease_epoch}).",
            )
        conn.metadata["host_id"] = info.host_id
        conn.metadata["lease_epoch"] = info.lease_epoch
        return {
            "host_id": info.host_id,
            "connection_id": info.connection_id,
            "capabilities": list(info.capabilities),
            "status": "registered",
            "connected_at": info.connected_at,
            "lease_epoch": info.lease_epoch,
            "node_kind": info.node_kind,
            "transport": info.transport,
        }

    async def _handle_heartbeat(self, conn: ManagedWebSocket, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostHeartbeatParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.heartbeat params: {exc.errors(include_url=False)}",
            ) from exc
        try:
            info = self._registry.heartbeat(parsed, connection_id=conn.connection_id)
        except ResourceNotFoundError as exc:
            raise JsonRpcCallError(JSONRPC_INVALID_PARAMS, exc.message) from exc
        if info is None:
            return {
                "ok": False,
                "ignored": True,
                "reason": "stale_lease_epoch",
                "host_id": parsed.host_id,
            }
        return {
            "ok": True,
            "host_id": info.host_id,
            "lease_epoch": info.lease_epoch,
            "last_heartbeat_at": info.last_heartbeat_at,
        }

    async def _handle_unregister(self, conn: ManagedWebSocket, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostUnregisterParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.unregister params: {exc.errors(include_url=False)}",
            ) from exc
        removed = self._registry.unregister(
            parsed.host_id,
            lease_epoch=parsed.lease_epoch,
            connection_id=conn.connection_id,
        )
        if removed is None:
            return {
                "ok": False,
                "ignored": True,
                "reason": "stale_lease_epoch",
                "host_id": parsed.host_id,
            }
        self._fail_active_execs(
            connection_id=conn.connection_id,
            reason=f"Execution host '{parsed.host_id}' unregistered ({parsed.reason or 'normal'}).",
        )
        return {"ok": True, "host_id": parsed.host_id, "lease_epoch": removed.lease_epoch}

    def _resolve_active_exec_for_lease(
        self,
        *,
        call_id: str,
        lease_epoch: int,
        conn: ManagedWebSocket,
        event_label: str,
    ) -> tuple[_ActiveExecCall | None, str | None]:
        active = self._active_execs.get(call_id)
        if active is None or active.future.done():
            return None, "unknown_or_finished_call"
        if conn.connection_id != active.connection_id or lease_epoch != active.lease_epoch:
            log.warning(
                f"丢弃过期 lease_epoch 或连接不匹配的 {event_label}",
                event_name=f"host_bridge_stale_{event_label.replace('.', '_')}_dropped",
                call_id=call_id,
                presented_lease_epoch=lease_epoch,
                expected_lease_epoch=active.lease_epoch,
            )
            return None, "stale_lease_epoch"
        if not self._registry.is_current_lease(
            active.host_id,
            lease_epoch=lease_epoch,
            connection_id=conn.connection_id,
        ):
            return None, "stale_lease_epoch"
        return active, None

    def _publish_exec_chunk_to_session(self, active: _ActiveExecCall, chunk: HostExecChunkParams) -> None:
        if active.session_id is None or self._hub is None or self._hub.is_closed:
            return
        self._hub.publish_session(
            active.session_id,
            SessionEventType.TOOL_DELTA,
            harness=active.harness,
            run_id=active.run_id,
            payload={
                "call_id": active.call_id,
                "host_id": active.host_id,
                "lease_epoch": active.lease_epoch,
                "capability": active.capability,
                "action": active.action,
                "seq": chunk.seq,
                "stream": chunk.stream,
                "data": chunk.data,
            },
        )

    async def _handle_exec_chunk(self, conn: ManagedWebSocket, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostExecChunkParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.exec.chunk params: {exc.errors(include_url=False)}",
            ) from exc

        active, ignore_reason = self._resolve_active_exec_for_lease(
            call_id=parsed.call_id,
            lease_epoch=parsed.lease_epoch,
            conn=conn,
            event_label="host.exec.chunk",
        )
        if active is None:
            return {"ok": False, "ignored": True, "reason": ignore_reason or "unknown_or_finished_call"}
        if parsed.seq <= active.last_seq:
            return {"ok": False, "ignored": True, "reason": "duplicate_seq"}

        # 强制经 SecretRedactor 脱敏后再落盘缓存与推送 Session SSE tool.delta
        safe_data = self._redactor.redact_text(parsed.data)
        safe_chunk = parsed.model_copy(update={"data": safe_data})
        active.last_seq = safe_chunk.seq
        active.chunks.append(safe_chunk)
        if safe_chunk.stream == "stdout":
            active.stdout_parts.append(safe_data)
        elif safe_chunk.stream == "stderr":
            active.stderr_parts.append(safe_data)

        self._publish_exec_chunk_to_session(active, safe_chunk)
        if active.on_chunk is not None:
            res = active.on_chunk(safe_chunk)
            if inspect.isawaitable(res):
                await res
        return {"ok": True}

    async def _handle_exec_finish(self, conn: ManagedWebSocket, params: JsonRpcParams) -> JsonValue:
        raw = _require_params_dict(params)
        try:
            parsed = HostExecFinishParams.model_validate(raw)
        except ValidationError as exc:
            raise JsonRpcCallError(
                JSONRPC_INVALID_PARAMS,
                f"Invalid host.exec.finish params: {exc.errors(include_url=False)}",
            ) from exc

        active, ignore_reason = self._resolve_active_exec_for_lease(
            call_id=parsed.call_id,
            lease_epoch=parsed.lease_epoch,
            conn=conn,
            event_label="host.exec.finish",
        )
        if active is None:
            return {"ok": False, "ignored": True, "reason": ignore_reason or "unknown_or_finished_call"}

        self._active_execs.pop(parsed.call_id, None)
        self._registry.adjust_active_jobs(active.host_id, -1, lease_epoch=active.lease_epoch)
        safe_result = self._redactor.redact_value(parsed.result) if parsed.result is not None else None
        outcome = HostExecOutcome(
            call_id=active.call_id,
            host_id=active.host_id,
            lease_epoch=active.lease_epoch,
            status=parsed.status,
            exit_code=parsed.exit_code,
            result=safe_result,
            artifacts=parsed.artifacts,
            duration_ms=parsed.duration_ms,
            chunks=tuple(active.chunks),
            stdout="".join(active.stdout_parts),
            stderr="".join(active.stderr_parts),
        )
        if not active.future.done():
            active.future.set_result(outcome)
        return {"ok": True}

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

        async def _heartbeat(params: JsonRpcParams) -> JsonValue:
            return await self._handle_heartbeat(conn, params)

        async def _unregister(params: JsonRpcParams) -> JsonValue:
            return await self._handle_unregister(conn, params)

        async def _exec_chunk(params: JsonRpcParams) -> JsonValue:
            return await self._handle_exec_chunk(conn, params)

        async def _exec_finish(params: JsonRpcParams) -> JsonValue:
            return await self._handle_exec_finish(conn, params)

        conn.correlator.register_handler("host.register", _register)
        conn.correlator.register_handler("host.heartbeat", _heartbeat)
        conn.correlator.register_handler("host.unregister", _unregister)
        conn.correlator.register_handler("host.exec.chunk", _exec_chunk)
        conn.correlator.register_handler("host.exec.finish", _exec_finish)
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
        """持续接收并分发单个宿主连接上的心跳与 JSON-RPC 2.0 帧；心跳超时或断开时自动摘除并 fail 在途调用。"""
        poll_interval = min(5.0, max(0.05, self._config.heartbeat_timeout_sec / 3.0))
        try:
            while not conn.is_closed and not self._closed:
                receive_task = asyncio.create_task(self._receive_next_frame(conn))
                try:
                    raw_text = await asyncio.wait_for(receive_task, timeout=poll_interval)
                except TimeoutError:
                    receive_task.cancel()
                    with contextlib.suppress(asyncio.CancelledError):
                        await receive_task
                    if self._registry.is_connection_stale(conn.connection_id):
                        log.warning(
                            "执行宿主心跳超时，自动摘除连接",
                            event_name="host_bridge_heartbeat_timeout_evicted",
                            connection_id=conn.connection_id,
                        )
                        break
                    continue
                if raw_text is None:
                    break
                await conn.handle_control_text(raw_text)
        finally:
            self._fail_active_execs(
                connection_id=conn.connection_id,
                reason="Execution host disconnected.",
            )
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
        """一站式接入并服务一条 `WS /v1/hosts/bridge` 宿主连接直至断开。"""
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
        """向指定在线宿主发起 JSON-RPC 2.0 调用；在途断连时抛出 `HostDisconnectedError`（`HOST_DISCONNECTED`）。"""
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
            self._fail_active_execs(connection_id=conn.connection_id, reason=f"Host '{host_id}' disconnected.")
            self._registry.unregister(host_id, connection_id=conn.connection_id)
            raise HostDisconnectedError(
                f"Execution host '{host_id}' disconnected during RPC '{method}'.",
                host_id=host_id,
                method=method,
                details={"reason": "disconnected"},
            ) from exc
        except JsonRpcCallError as exc:
            if conn.is_closed or "closed" in exc.rpc_message.lower():
                self._fail_active_execs(connection_id=conn.connection_id, reason=f"Host '{host_id}' closed.")
                self._registry.unregister(host_id, connection_id=conn.connection_id)
                raise HostDisconnectedError(
                    f"Execution host '{host_id}' connection closed during RPC '{method}'.",
                    host_id=host_id,
                    method=method,
                    details={"reason": "connection_closed"},
                ) from exc
            raise

    async def call_capable_host(
        self,
        capability: HostCapability,
        method: str,
        params: JsonRpcParams = None,
        *,
        preferred_host_id: str | None = None,
        strict_preferred: bool = False,
        timeout: float | None = None,
    ) -> tuple[DesktopHostInfo, JsonValue]:
        """查找具备指定能力的在线宿主并执行 JSON-RPC 2.0 调用。"""
        match = self._registry.find_capable_host(
            capability,
            preferred_host_id=preferred_host_id,
            strict_preferred=strict_preferred,
        )
        if match is None:
            raise DesktopHostUnavailableError(
                f"No online host advertises required capability '{capability}'.",
                details={
                    "required_capability": capability,
                    "method": method,
                    "preferred_host_id": preferred_host_id,
                },
            )
        info, _ = match
        result = await self.call_host(info.host_id, method, params, timeout=timeout)
        return info, result

    async def exec_on_host(
        self,
        host_id: str,
        *,
        capability: HostCapability,
        action: str,
        args: Mapping[str, JsonValue] | None = None,
        call_id: str | None = None,
        idempotency_key: str | None = None,
        cwd: str | None = None,
        env_overrides: Mapping[str, str] | None = None,
        timeout_sec: float = 60.0,
        stream: bool = True,
        max_inline_bytes: int = DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
        session_id: str | None = None,
        run_id: str | None = None,
        harness: HarnessId = "native",
        on_chunk: ExecChunkHook | None = None,
    ) -> HostExecOutcome:
        """通过 `host.exec.start` 在指定在线宿主执行跨机任务并聚合脱敏流式输出与终态回执。"""
        info = self._registry.get(host_id)
        conn = self._registry.get_connection(host_id)
        if info is None or conn is None or conn.is_closed:
            raise DesktopHostUnavailableError(
                f"Execution host '{host_id}' is offline or heartbeat expired.",
                details={"host_id": host_id, "required_capability": capability},
            )
        if not info.has_capability(capability):
            raise DesktopHostUnavailableError(
                f"Execution host '{host_id}' does not advertise capability '{capability}'.",
                details={"host_id": host_id, "required_capability": capability},
            )

        effective_call_id = call_id or f"exec_{uuid4().hex[:16]}"
        effective_idem_key = idempotency_key or effective_call_id
        start_params = HostExecStartParams(
            call_id=effective_call_id,
            idempotency_key=effective_idem_key,
            capability=capability,
            action=action,
            args=dict(args) if args is not None else {},
            cwd=cwd,
            env_overrides=dict(env_overrides) if env_overrides is not None else None,
            timeout_sec=timeout_sec,
            stream=stream,
            max_inline_bytes=max_inline_bytes,
        )

        loop = asyncio.get_running_loop()
        active = _ActiveExecCall(
            call_id=effective_call_id,
            host_id=info.host_id,
            connection_id=conn.connection_id,
            lease_epoch=info.lease_epoch,
            capability=capability,
            action=action,
            session_id=session_id,
            run_id=run_id,
            harness=harness,
            on_chunk=on_chunk,
            future=loop.create_future(),
        )
        self._active_execs[effective_call_id] = active
        self._registry.adjust_active_jobs(info.host_id, 1, lease_epoch=info.lease_epoch)

        try:
            start_raw = await self.call_host(
                info.host_id,
                "host.exec.start",
                start_params.model_dump(mode="json", exclude_none=True),
                timeout=min(self._config.rpc_timeout_sec, timeout_sec),
            )
            start_result = HostExecStartResult.model_validate(normalize_rpc_result_dict(start_raw))
        except BaseException:
            popped = self._active_execs.pop(effective_call_id, None)
            if popped is not None:
                self._registry.adjust_active_jobs(info.host_id, -1, lease_epoch=info.lease_epoch)
            raise

        if not start_result.accepted:
            popped = self._active_execs.pop(effective_call_id, None)
            if popped is not None:
                self._registry.adjust_active_jobs(info.host_id, -1, lease_epoch=info.lease_epoch)
            raise RuntimeError(f"Host '{info.host_id}' rejected host.exec.start for call '{effective_call_id}'.")

        try:
            return await asyncio.wait_for(active.future, timeout=timeout_sec + 5.0)
        except TimeoutError:
            with contextlib.suppress(Exception):
                await self.cancel_exec(info.host_id, effective_call_id, reason="brain_timeout")
            self._active_execs.pop(effective_call_id, None)
            self._registry.adjust_active_jobs(info.host_id, -1, lease_epoch=info.lease_epoch)
            return HostExecOutcome(
                call_id=effective_call_id,
                host_id=info.host_id,
                lease_epoch=info.lease_epoch,
                status="timeout",
                chunks=tuple(active.chunks),
                stdout="".join(active.stdout_parts),
                stderr="".join(active.stderr_parts),
            )

    async def cancel_exec(
        self,
        host_id: str,
        call_id: str,
        *,
        reason: str | None = "cancelled",
        timeout: float | None = None,
    ) -> HostExecCancelResult:
        """向目标宿主发起幂等 `host.exec.cancel` 取消请求。"""
        params = HostExecCancelParams(call_id=call_id, reason=reason)
        raw = await self.call_host(
            host_id,
            "host.exec.cancel",
            params.model_dump(mode="json", exclude_none=True),
            timeout=timeout,
        )
        return HostExecCancelResult.model_validate(normalize_rpc_result_dict(raw))

    async def close(self) -> None:
        """幂等关闭所有 HostBridge 通道连接、失败全部在途执行并清空宿主注册表。"""
        if self._closed:
            return
        self._closed = True
        self._fail_active_execs(reason="HostBridge is closing.")
        conns = self._ws_manager.list_connections(channel=self._config.channel)
        for conn in conns:
            await self._ws_manager.disconnect(conn.connection_id, code=WS_CLOSE_GOING_AWAY, reason="HostBridge closing")
        self._registry.clear()
        log.info("HostBridge 已关闭所有宿主连接", event_name="host_bridge_closed", closed_count=len(conns))


def normalize_rpc_result_dict(value: JsonValue) -> dict[str, JsonValue]:
    """将 JSON-RPC 返回值安全归一化为字典视图，非对象时包装为 `{"value": ...}`。"""
    if isinstance(value, Mapping):
        return dict(value)
    return {"value": value}


__all__ = ["ExecChunkHook", "HostBridge", "HostEventHook", "normalize_rpc_result_dict"]
