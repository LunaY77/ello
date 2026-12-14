# pyright: strict
"""WebSocket 传输协议、常时 Token 鉴权、领域异常与 JSON-RPC 2.0 关联器。"""

from __future__ import annotations

import hmac
import json
from collections.abc import Awaitable, Callable, Mapping, Sequence
from typing import Literal, Protocol, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, TypeAdapter, ValidationError, model_validator

from ello.core.errors import DomainError, DomainErrorCode

_JSON_OBJECT_ADAPTER: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])


def parse_json_object(raw_text: str) -> dict[str, JsonValue] | None:
    """将原始文本解析为 JSON 对象字典，格式非法或非对象时返回 None。"""
    try:
        return _JSON_OBJECT_ADAPTER.validate_json(raw_text)
    except ValidationError:
        return None


WS_CLOSE_NORMAL = 1000
WS_CLOSE_GOING_AWAY = 1001
WS_CLOSE_POLICY_VIOLATION = 1008
WS_CLOSE_UNAUTHORIZED = 4401
WS_CLOSE_FORBIDDEN = 4403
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


class WebSocketAuthError(DomainError):
    """WebSocket 握手令牌缺失或校验失败。"""

    code = DomainErrorCode.UNAUTHORIZED
    http_status = 401
    retryable = False
    default_message = "WebSocket authentication failed"


class WebSocketDrainingError(DomainError):
    """服务处于停机排空阶段，拒绝新建 WebSocket 连接。"""

    code = DomainErrorCode.SERVER_DRAINING
    http_status = 503
    retryable = True
    default_message = "WebSocket server is draining"


class WebSocketCapacityError(DomainError):
    """活跃 WebSocket 连接数已达上限。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    http_status = 503
    retryable = True
    default_message = "WebSocket connection limit reached"


class JsonRpcCallError(DomainError):
    """JSON-RPC 2.0 远程调用返回错误或连接提前中断。"""

    code = DomainErrorCode.INTERNAL_ERROR
    http_status = 502
    retryable = False
    default_message = "JSON-RPC call failed"

    def __init__(self, rpc_code: int, message: str, *, data: JsonValue = None) -> None:
        details: dict[str, JsonValue] = {"rpc_code": rpc_code}
        if data is not None:
            details["rpc_data"] = data
        super().__init__(message, details=details)
        self.data = data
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
    """将字符串或字节统一归一化为 UTF-8 字节串。"""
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
    """从大小写无关的 HTTP Header 映射中提取 Bearer 令牌。"""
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


_DEFAULT_WS_VERIFIER_ATTR = "_ello_default_ws_token_verifier"


def mark_default_ws_token_verifier(verifier: TokenVerifier) -> TokenVerifier:
    """标记由运行时默认工厂 `make_ws_token_verifier` 构造的校验器，供鉴权层与自定义校验器区分。"""
    setattr(verifier, _DEFAULT_WS_VERIFIER_ATTR, True)
    return verifier


def is_default_ws_token_verifier(verifier: TokenVerifier | None) -> bool:
    """判断给定校验器是否为运行时默认工厂构造的 WebSocket 令牌校验器。"""
    return verifier is not None and bool(getattr(verifier, _DEFAULT_WS_VERIFIER_ATTR, False))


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
