# pyright: strict
"""通道三：可复用异步 WebSocket 连接管理骨架、常时 Token 鉴权、心跳/空闲超时与 JSON-RPC 2.0 关联器。"""

from __future__ import annotations

import asyncio
import contextlib
import hmac
import inspect
import json
import time
from collections.abc import Awaitable, Callable, Mapping, Sequence
from typing import Literal, Protocol, Self
from uuid import uuid4

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue, TypeAdapter, ValidationError, model_validator

from ello_agent.errors import ElloError, ErrorCode

_JSON_OBJECT_ADAPTER: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])


def _parse_json_object(raw_text: str) -> dict[str, JsonValue] | None:
    try:
        return _JSON_OBJECT_ADAPTER.validate_json(raw_text)
    except ValidationError:
        return None


WS_CLOSE_NORMAL = 1000
WS_CLOSE_GOING_AWAY = 1001
WS_CLOSE_POLICY_VIOLATION = 1008
WS_CLOSE_UNAUTHORIZED = 4401
WS_CLOSE_IDLE_TIMEOUT = 4408
WS_CLOSE_TOO_MANY_CONNECTIONS = 4429

JSONRPC_PARSE_ERROR = -32700
JSONRPC_INVALID_REQUEST = -32600
JSONRPC_METHOD_NOT_FOUND = -32601
JSONRPC_INVALID_PARAMS = -32602
JSONRPC_INTERNAL_ERROR = -32603

type JsonRpcId = str | int
type JsonRpcParams = dict[str, JsonValue] | list[JsonValue] | None
type JsonRpcHandler = Callable[[JsonRpcParams], Awaitable[JsonValue]]
type TokenVerifier = Callable[[str | None], bool | Awaitable[bool]]
type MonotonicClockFn = Callable[[], float]
type SendTextFn = Callable[[str], Awaitable[None]]


class WebSocketAuthError(ElloError):
    """WebSocket 握手令牌缺失或校验失败。"""

    code = ErrorCode.UNAUTHORIZED
    default_message = "WebSocket authentication failed"


class WebSocketDrainingError(ElloError):
    """服务处于停机排空阶段，拒绝新建 WebSocket 连接。"""

    code = ErrorCode.SERVER_DRAINING
    default_message = "WebSocket server is draining"


class WebSocketCapacityError(ElloError):
    """活跃 WebSocket 连接数已达上限。"""

    code = ErrorCode.SERVER_BUSY
    default_message = "WebSocket connection limit reached"


class JsonRpcCallError(ElloError):
    """JSON-RPC 2.0 远程调用返回错误或连接提前中断。"""

    code = ErrorCode.SYSTEM_ERROR
    default_message = "JSON-RPC call failed"

    def __init__(self, rpc_code: int, message: str, *, data: JsonValue = None) -> None:
        super().__init__(message, data=data)
        self.rpc_code = rpc_code
        self.rpc_message = message


class WebSocketTransport(Protocol):
    """异步 WebSocket 底层传输协议，兼容 Starlette/FastAPI WebSocket 与测试替身。"""

    async def accept(self, subprotocol: str | None = None) -> None:
        """完成 WebSocket 握手接受连接。"""
        ...

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str | None = None) -> None:
        """发送关闭帧并结束传输。"""
        ...

    async def send_text(self, data: str) -> None:
        """发送 UTF-8 文本帧。"""
        ...

    async def send_bytes(self, data: bytes) -> None:
        """发送原始二进制帧。"""
        ...

    async def receive_text(self) -> str:
        """接收下一条 UTF-8 文本帧。"""
        ...

    async def receive_bytes(self) -> bytes:
        """接收下一条二进制帧。"""
        ...


class WebSocketConfig(BaseModel):
    """WebSocket 连接管理器的不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    max_connections: int = Field(default=256, ge=1)
    ping_interval: float = Field(default=20.0, gt=0)
    pong_timeout: float = Field(default=10.0, gt=0)
    idle_timeout: float = Field(default=60.0, gt=0)
    drain_timeout: float = Field(default=5.0, gt=0)
    max_pending_rpc: int = Field(default=256, ge=1)


def _to_utf8_bytes(value: str | bytes) -> bytes:
    return value.encode("utf-8") if isinstance(value, str) else value


def verify_ws_token(
    presented: str | bytes | None,
    expected: str | bytes | Sequence[str | bytes],
) -> bool:
    """使用 `hmac.compare_digest` 执行常时 WebSocket 令牌校验，防止时序侧信道泄漏。"""
    if presented is None:
        return False
    presented_bytes = _to_utf8_bytes(presented)
    if not presented_bytes:
        return False

    if isinstance(expected, (str, bytes)):
        expected_bytes = _to_utf8_bytes(expected)
        if not expected_bytes:
            return False
        return hmac.compare_digest(presented_bytes, expected_bytes)

    matched = False
    for candidate in expected:
        candidate_bytes = _to_utf8_bytes(candidate)
        if not candidate_bytes:
            continue
        matched = matched | hmac.compare_digest(presented_bytes, candidate_bytes)
    return matched


def _extract_bearer_header(headers: Mapping[str, str]) -> str | None:
    for key, value in headers.items():
        if key.lower() != "authorization":
            continue
        scheme, _, credential = value.strip().partition(" ")
        if scheme.lower() == "bearer" and credential.strip():
            return credential.strip()
    return None


def extract_ws_token(
    headers: Mapping[str, str] | None = None,
    query_params: Mapping[str, str] | None = None,
) -> str | None:
    """从 `Authorization: Bearer <token>` 请求头或 `?ticket=<short_ticket>` 查询参数提取凭据。"""
    if headers is not None:
        bearer = _extract_bearer_header(headers)
        if bearer is not None:
            return bearer
    if query_params is not None:
        ticket = query_params.get("ticket", "").strip()
        if ticket:
            return ticket
    return None


class ConstantTimeTokenVerifier:
    """基于 `hmac.compare_digest` 的可复用常时令牌验证器。"""

    def __init__(self, expected: str | bytes | Sequence[str | bytes]) -> None:
        if isinstance(expected, (str, bytes)):
            self._expected: tuple[bytes, ...] = (_to_utf8_bytes(expected),)
        else:
            self._expected = tuple(_to_utf8_bytes(item) for item in expected)

    def __call__(self, presented: str | None) -> bool:
        """校验给定令牌是否命中预期集合。"""
        return verify_ws_token(presented, self._expected)


class JsonRpcRequest(BaseModel):
    """JSON-RPC 2.0 请求帧。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    jsonrpc: Literal["2.0"] = "2.0"
    id: JsonRpcId
    method: str = Field(min_length=1)
    params: JsonRpcParams = None

    def to_wire_json(self) -> str:
        """序列化为紧凑 JSON-RPC 2.0 请求文本。"""
        data: dict[str, JsonValue] = {"jsonrpc": self.jsonrpc, "id": self.id, "method": self.method}
        if self.params is not None:
            data["params"] = self.params
        return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


class JsonRpcNotification(BaseModel):
    """JSON-RPC 2.0 单向通知帧（无 `id`，无需响应）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    jsonrpc: Literal["2.0"] = "2.0"
    method: str = Field(min_length=1)
    params: JsonRpcParams = None

    def to_wire_json(self) -> str:
        """序列化为紧凑 JSON-RPC 2.0 通知文本。"""
        data: dict[str, JsonValue] = {"jsonrpc": self.jsonrpc, "method": self.method}
        if self.params is not None:
            data["params"] = self.params
        return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


class JsonRpcErrorObject(BaseModel):
    """JSON-RPC 2.0 标准错误对象。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    code: int
    message: str = Field(min_length=1)
    data: JsonValue = None


class JsonRpcResponse(BaseModel):
    """JSON-RPC 2.0 响应帧（`result` 与 `error` 互斥）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    jsonrpc: Literal["2.0"] = "2.0"
    id: JsonRpcId | None
    result: JsonValue = None
    error: JsonRpcErrorObject | None = None

    @model_validator(mode="after")
    def _validate_result_or_error(self) -> Self:
        if self.error is not None and self.result is not None:
            raise ValueError("JSON-RPC response cannot include both 'result' and 'error'")
        return self

    def to_wire_json(self) -> str:
        """序列化为紧凑 JSON-RPC 2.0 响应文本，保留合法的 `result: null`。"""
        data: dict[str, JsonValue] = {"jsonrpc": self.jsonrpc, "id": self.id}
        if self.error is not None:
            data["error"] = self.error.model_dump(mode="json", exclude_none=True)
        else:
            data["result"] = self.result
        return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


class JsonRpcCorrelator:
    """双向 JSON-RPC 2.0 请求/响应关联器骨架，供 Wave 2 PTY 控制与 Wave 4 HostBridge 复用。"""

    def __init__(self, *, max_pending: int = 256) -> None:
        if max_pending < 1:
            raise ValueError("max_pending must be >= 1")
        self._max_pending = max_pending
        self._counter = 0
        self._pending: dict[JsonRpcId, asyncio.Future[JsonValue]] = {}
        self._handlers: dict[str, JsonRpcHandler] = {}

    @property
    def pending_count(self) -> int:
        """当前挂起等待响应的在途请求数。"""
        return len(self._pending)

    def register_handler(self, method: str, handler: JsonRpcHandler) -> None:
        """注册入站 JSON-RPC 方法处理器。"""
        if not method.strip():
            raise ValueError("JSON-RPC method name must not be empty")
        self._handlers[method] = handler

    def unregister_handler(self, method: str) -> None:
        """注销已注册的入站方法处理器。"""
        self._handlers.pop(method, None)

    def _allocate_id(self, request_id: JsonRpcId | None) -> JsonRpcId:
        if request_id is not None:
            if request_id in self._pending:
                raise ValueError(f"Duplicate in-flight JSON-RPC request id: {request_id!r}")
            return request_id
        self._counter += 1
        return f"rpc-{self._counter}"

    async def call(
        self,
        send_text: SendTextFn,
        method: str,
        params: JsonRpcParams = None,
        *,
        timeout: float = 30.0,
        request_id: JsonRpcId | None = None,
    ) -> JsonValue:
        """发送 JSON-RPC 2.0 请求并等待匹配 `id` 的响应；超时或取消时保证清理挂起 Future。"""
        if timeout <= 0:
            raise ValueError("timeout must be > 0")
        if len(self._pending) >= self._max_pending:
            raise JsonRpcCallError(JSONRPC_INTERNAL_ERROR, "Too many pending JSON-RPC requests")

        assigned_id = self._allocate_id(request_id)
        request = JsonRpcRequest(id=assigned_id, method=method, params=params)
        loop = asyncio.get_running_loop()
        future: asyncio.Future[JsonValue] = loop.create_future()
        self._pending[assigned_id] = future

        try:
            await send_text(request.to_wire_json())
            return await asyncio.wait_for(future, timeout=timeout)
        finally:
            self._pending.pop(assigned_id, None)

    async def notify(
        self,
        send_text: SendTextFn,
        method: str,
        params: JsonRpcParams = None,
    ) -> None:
        """发送无需响应的 JSON-RPC 2.0 通知帧。"""
        notification = JsonRpcNotification(method=method, params=params)
        await send_text(notification.to_wire_json())

    def resolve_response(self, payload: Mapping[str, JsonValue]) -> bool:
        """将入站响应对象按 `id` 关联并唤醒挂起调用方；未命中时返回 False。"""
        try:
            response = JsonRpcResponse.model_validate(payload)
        except ValidationError as exc:
            logger.warning("收到非法 JSON-RPC 响应帧: {}", exc)
            return False

        if response.id is None:
            return False
        future = self._pending.pop(response.id, None)
        if future is None or future.done():
            return False
        if response.error is not None:
            future.set_exception(
                JsonRpcCallError(
                    response.error.code,
                    response.error.message,
                    data=response.error.data,
                )
            )
            return True
        future.set_result(response.result)
        return True

    async def _dispatch_request(
        self,
        payload: Mapping[str, JsonValue],
        send_text: SendTextFn,
    ) -> None:
        raw_id = payload.get("id")
        req_id: JsonRpcId | None = raw_id if isinstance(raw_id, (str, int)) and not isinstance(raw_id, bool) else None
        try:
            request = JsonRpcRequest.model_validate(payload)
        except ValidationError:
            err = JsonRpcResponse(
                id=req_id,
                error=JsonRpcErrorObject(code=JSONRPC_INVALID_REQUEST, message="Invalid JSON-RPC request"),
            )
            await send_text(err.to_wire_json())
            return

        handler = self._handlers.get(request.method)
        if handler is None:
            missing = JsonRpcResponse(
                id=request.id,
                error=JsonRpcErrorObject(code=JSONRPC_METHOD_NOT_FOUND, message=f"Method not found: {request.method}"),
            )
            await send_text(missing.to_wire_json())
            return

        response = await self._invoke_handler(request, handler)
        await send_text(response.to_wire_json())

    async def _invoke_handler(self, request: JsonRpcRequest, handler: JsonRpcHandler) -> JsonRpcResponse:
        try:
            result = await handler(request.params)
            return JsonRpcResponse(id=request.id, result=result)
        except JsonRpcCallError as exc:
            return JsonRpcResponse(
                id=request.id,
                error=JsonRpcErrorObject(code=exc.rpc_code, message=exc.rpc_message, data=exc.data),
            )
        except ElloError as exc:
            return JsonRpcResponse(
                id=request.id,
                error=JsonRpcErrorObject(
                    code=JSONRPC_INTERNAL_ERROR,
                    message=exc.message,
                    data={"error_code": exc.code.value},
                ),
            )
        except (ValueError, TypeError) as exc:
            logger.warning("JSON-RPC 方法 {} 参数校验失败: {}", request.method, exc)
            return JsonRpcResponse(
                id=request.id,
                error=JsonRpcErrorObject(code=JSONRPC_INVALID_PARAMS, message="Invalid params"),
            )
        except Exception:  # noqa: BLE001 — JSON-RPC 服务边界隔离未预期异常为 -32603，不吞 CancelledError
            logger.exception("JSON-RPC 方法 {} 执行异常", request.method)
            return JsonRpcResponse(
                id=request.id,
                error=JsonRpcErrorObject(code=JSONRPC_INTERNAL_ERROR, message="Internal error"),
            )

    async def _dispatch_notification(self, payload: Mapping[str, JsonValue]) -> None:
        try:
            notification = JsonRpcNotification.model_validate(payload)
        except ValidationError:
            logger.warning("收到非法 JSON-RPC 通知帧，已忽略")
            return
        handler = self._handlers.get(notification.method)
        if handler is None:
            return
        try:
            await handler(notification.params)
        except Exception:  # noqa: BLE001 — JSON-RPC 通知边界隔离处理器异常，防止击穿接收循环
            logger.exception("JSON-RPC 通知 {} 处理失败", notification.method)

    async def handle_text(self, raw_text: str, send_text: SendTextFn) -> bool:
        """解析并处理一条文本帧；若属于 JSON-RPC 2.0 协议则消费并返回 True，否则返回 False。"""
        payload = _parse_json_object(raw_text)
        if payload is None or payload.get("jsonrpc") != "2.0":
            return False

        if "method" in payload:
            if "id" in payload:
                await self._dispatch_request(payload, send_text)
            else:
                await self._dispatch_notification(payload)
            return True
        if "id" in payload:
            self.resolve_response(payload)
            return True
        return False

    def cancel_all(self, reason: str = "WebSocket connection closed") -> int:
        """幂等取消全部在途请求 Future，防止连接关闭后协程永久挂起。"""
        pending = list(self._pending.values())
        self._pending.clear()
        cancelled = 0
        for future in pending:
            if not future.done():
                future.set_exception(JsonRpcCallError(JSONRPC_INTERNAL_ERROR, reason))
                cancelled += 1
        return cancelled


class ManagedWebSocket:
    """受管理的单个异步 WebSocket 连接，封装发送互斥锁、心跳状态与 JSON-RPC 关联器。"""

    def __init__(
        self,
        connection_id: str,
        channel: str,
        transport: WebSocketTransport,
        *,
        correlator: JsonRpcCorrelator,
        metadata: Mapping[str, JsonValue] | None = None,
        monotonic_clock: MonotonicClockFn = time.monotonic,
    ) -> None:
        self.connection_id = connection_id
        self.channel = channel
        self.metadata: dict[str, JsonValue] = dict(metadata) if metadata is not None else {}
        self.correlator = correlator

        self._transport = transport
        self._monotonic = monotonic_clock
        self._send_lock = asyncio.Lock()
        self._closed = False
        self._close_code: int | None = None
        self._close_reason: str | None = None

        now = monotonic_clock()
        self._connected_at = now
        self._last_activity_at = now
        self._last_ping_sent_at: float | None = None
        self._awaiting_pong_since: float | None = None

    @property
    def is_closed(self) -> bool:
        """连接是否已关闭。"""
        return self._closed

    @property
    def close_code(self) -> int | None:
        """关闭状态码（未关闭时为 None）。"""
        return self._close_code

    @property
    def close_reason(self) -> str | None:
        """关闭原因（未关闭时为 None）。"""
        return self._close_reason

    @property
    def connected_at(self) -> float:
        """建连时的单调时钟时间戳。"""
        return self._connected_at

    @property
    def last_activity_at(self) -> float:
        """最近一次入站活动或 pong 的单调时钟时间戳。"""
        return self._last_activity_at

    @property
    def last_ping_sent_at(self) -> float | None:
        """最近一次发送 ping 帧的单调时钟时间戳（未发送时为 None）。"""
        return self._last_ping_sent_at

    @property
    def awaiting_pong_since(self) -> float | None:
        """当前等待 pong 的起始时间戳（未等待时为 None）。"""
        return self._awaiting_pong_since

    def record_activity(self) -> None:
        """刷新入站活动时间戳。"""
        self._last_activity_at = self._monotonic()

    def record_pong(self) -> None:
        """收到对端 pong 心跳回执，刷新活跃时间并清除等待标记。"""
        self._last_activity_at = self._monotonic()
        self._awaiting_pong_since = None

    async def send_text(self, data: str) -> None:
        """串行发送 UTF-8 文本帧，避免多协程并发交错写破坏帧边界。"""
        async with self._send_lock:
            if self._closed:
                raise RuntimeError(f"WebSocket connection {self.connection_id} is closed")
            await self._transport.send_text(data)

    async def send_bytes(self, data: bytes) -> None:
        """串行发送原始二进制帧（如 PTY UTF-8 字节流）。"""
        async with self._send_lock:
            if self._closed:
                raise RuntimeError(f"WebSocket connection {self.connection_id} is closed")
            await self._transport.send_bytes(data)

    async def send_json(self, payload: Mapping[str, JsonValue]) -> None:
        """将结构化字典序列化为紧凑 JSON 并串行发送。"""
        await self.send_text(json.dumps(dict(payload), ensure_ascii=False, separators=(",", ":")))

    async def send_ping(self) -> None:
        """向对端发送应用层 ping 帧并记录 pong 等待起点。"""
        now = self._monotonic()
        await self.send_json({"type": "ping", "ts": now})
        self._last_ping_sent_at = now
        if self._awaiting_pong_since is None:
            self._awaiting_pong_since = now

    async def receive_text(self) -> str:
        """接收一条文本帧并自动刷新活跃时间。"""
        text = await self._transport.receive_text()
        self.record_activity()
        return text

    async def receive_bytes(self) -> bytes:
        """接收一条二进制帧并自动刷新活跃时间。"""
        data = await self._transport.receive_bytes()
        self.record_activity()
        return data

    async def handle_control_text(self, raw_text: str) -> bool:
        """处理 ping/pong 心跳帧与 JSON-RPC 2.0 协议帧；非控制帧返回 False 交由业务层消费。"""
        self.record_activity()
        payload = _parse_json_object(raw_text)
        if payload is None:
            return False

        msg_type = payload.get("type")
        if msg_type == "pong":
            self.record_pong()
            return True
        if msg_type == "ping":
            await self.send_json({"type": "pong"})
            return True
        if payload.get("jsonrpc") == "2.0":
            return await self.correlator.handle_text(raw_text, self.send_text)
        return False

    async def rpc_call(
        self,
        method: str,
        params: JsonRpcParams = None,
        *,
        timeout: float = 30.0,
        request_id: JsonRpcId | None = None,
    ) -> JsonValue:
        """经本连接发起 JSON-RPC 2.0 请求并等待对端结果。"""
        return await self.correlator.call(
            self.send_text,
            method,
            params,
            timeout=timeout,
            request_id=request_id,
        )

    async def rpc_notify(self, method: str, params: JsonRpcParams = None) -> None:
        """经本连接发送 JSON-RPC 2.0 单向通知。"""
        await self.correlator.notify(self.send_text, method, params)

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str = "") -> None:
        """幂等关闭连接、取消全部在途 JSON-RPC 请求并释放传输。"""
        if self._closed:
            return
        self._closed = True
        self._close_code = code
        self._close_reason = reason
        self.correlator.cancel_all(reason or f"WebSocket closed ({code})")
        async with self._send_lock:
            try:
                await self._transport.close(code=code, reason=reason)
            except (OSError, RuntimeError) as exc:
                logger.debug("关闭 WebSocket {} 传输时连接已断开: {}", self.connection_id, exc)


async def _evaluate_verifier(verifier: TokenVerifier, presented: str | None) -> bool:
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

    def get_connection(self, connection_id: str) -> ManagedWebSocket | None:
        """按连接 ID 查找活跃连接。"""
        return self._connections.get(connection_id)

    def list_connections(self, *, channel: str | None = None) -> tuple[ManagedWebSocket, ...]:
        """返回活跃连接快照，可按 `channel` 过滤（如 `terminal` / `host_bridge`）。"""
        if channel is None:
            return tuple(self._connections.values())
        return tuple(conn for conn in self._connections.values() if conn.channel == channel)

    async def _reject_before_accept(self, transport: WebSocketTransport, code: int, reason: str) -> None:
        try:
            await transport.close(code=code, reason=reason)
        except (OSError, RuntimeError) as exc:
            logger.debug("拒绝 WebSocket 握手关闭失败 ({}): {}", code, exc)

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
        metadata: Mapping[str, JsonValue] | None,
        enable_heartbeat: bool,
    ) -> ManagedWebSocket:
        correlator = JsonRpcCorrelator(max_pending=self._config.max_pending_rpc)
        managed = ManagedWebSocket(
            assigned_id,
            channel,
            transport,
            correlator=correlator,
            metadata=metadata,
            monotonic_clock=self._monotonic,
        )
        self._connections[assigned_id] = managed
        if enable_heartbeat:
            task = asyncio.create_task(
                self._heartbeat_loop(managed),
                name=f"ws-heartbeat-{assigned_id}",
            )
            self._heartbeat_tasks[assigned_id] = task
        logger.info("WebSocket 已建立连接 (id={}, channel={})", assigned_id, channel)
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
                logger.warning("拒绝未授权 WebSocket 连接 (channel={})", channel)
                await self._reject_before_accept(transport, WS_CLOSE_UNAUTHORIZED, "Unauthorized")
                raise WebSocketAuthError

            await transport.accept(subprotocol=subprotocol)
            if self._draining:
                await self._reject_before_accept(transport, WS_CLOSE_GOING_AWAY, "Server draining")
                raise WebSocketDrainingError

            return self._register_connection(assigned_id, channel, transport, metadata, enable_heartbeat)
        finally:
            self._pending_handshakes.discard(assigned_id)

    async def _check_connection_heartbeat(self, conn: ManagedWebSocket) -> bool:
        """执行单次心跳与空闲超时判定；连接保持存活返回 True，已触发关闭返回 False。"""
        if conn.is_closed:
            return False
        cfg = self._config
        now = self._monotonic()
        if now - conn.last_activity_at >= cfg.idle_timeout:
            logger.warning("WebSocket {} 触发空闲超时，主动断开", conn.connection_id)
            await self._close_from_heartbeat(conn, WS_CLOSE_IDLE_TIMEOUT, "Idle timeout")
            return False
        if conn.awaiting_pong_since is not None and now - conn.awaiting_pong_since >= cfg.pong_timeout:
            logger.warning("WebSocket {} 心跳 pong 超时，主动断开", conn.connection_id)
            await self._close_from_heartbeat(conn, WS_CLOSE_IDLE_TIMEOUT, "Pong timeout")
            return False
        last_ping = conn.last_ping_sent_at if conn.last_ping_sent_at is not None else conn.connected_at
        if now - last_ping >= cfg.ping_interval:
            try:
                await conn.send_ping()
            except (OSError, RuntimeError):
                logger.debug("WebSocket {} 发送 ping 失败，清理连接", conn.connection_id)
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
        self._connections.pop(conn.connection_id, None)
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
        await self._stop_heartbeat_task(connection_id)
        if conn is not None:
            await conn.close(code=code, reason=reason)
            logger.info("WebSocket 已断开连接 (id={}, code={})", connection_id, code)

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
            logger.warning("WebSocket 排空超时 ({:.1f}s)，仍有 {} 条连接强制结束", budget, len(connections))
        logger.info("WebSocket 管理器排空完成，已关闭 {} 条连接", len(connections))

    async def close(self) -> None:
        """幂等关闭 WebSocket 管理器（等同于默认宽限期的优雅排空）。"""
        await self.drain()
