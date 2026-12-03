# pyright: strict
"""双向 JSON-RPC 2.0 请求/响应关联器与异常隔离边界。"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping

from pydantic import JsonValue, ValidationError

from ello.core.errors import DomainError
from ello.core.logging import log
from ello_agent.errors import ElloError

from .ws_protocol import (
    JSONRPC_INTERNAL_ERROR,
    JSONRPC_INVALID_PARAMS,
    JSONRPC_INVALID_REQUEST,
    JSONRPC_METHOD_NOT_FOUND,
    JsonRpcCallError,
    JsonRpcErrorObject,
    JsonRpcHandler,
    JsonRpcId,
    JsonRpcNotification,
    JsonRpcParams,
    JsonRpcRequest,
    JsonRpcResponse,
    SendTextFn,
    parse_json_object,
)


async def _run_isolated_handler(
    handler: JsonRpcHandler,
    params: JsonRpcParams,
) -> tuple[JsonValue, Exception | None]:
    """在隔离边界内执行 JSON-RPC 处理器：透传 CancelledError 等 BaseException，捕获任意 Exception。"""
    results = await asyncio.gather(handler(params), return_exceptions=True)
    outcome = results[0]
    if isinstance(outcome, Exception):
        return None, outcome
    if isinstance(outcome, BaseException):
        raise outcome
    return outcome, None


def _map_handler_exception(request: JsonRpcRequest, exc: Exception) -> JsonRpcResponse:
    """将入站 JSON-RPC 处理器抛出的异常映射为标准 JSON-RPC 错误响应。"""
    if isinstance(exc, JsonRpcCallError):
        return JsonRpcResponse(
            id=request.id,
            error=JsonRpcErrorObject(code=exc.rpc_code, message=exc.rpc_message, data=exc.data),
        )
    if isinstance(exc, DomainError):
        return JsonRpcResponse(
            id=request.id,
            error=JsonRpcErrorObject(
                code=JSONRPC_INTERNAL_ERROR,
                message=exc.message,
                data={"error_code": exc.public_code},
            ),
        )
    if isinstance(exc, ElloError):
        return JsonRpcResponse(
            id=request.id,
            error=JsonRpcErrorObject(
                code=JSONRPC_INTERNAL_ERROR,
                message=exc.message,
                data={"error_code": exc.code.value},
            ),
        )
    if isinstance(exc, (ValueError, TypeError)):
        log.warning(
            "JSON-RPC 方法参数校验失败",
            event_name="ws_jsonrpc_invalid_params",
            method=request.method,
            error=str(exc),
        )
        return JsonRpcResponse(
            id=request.id,
            error=JsonRpcErrorObject(code=JSONRPC_INVALID_PARAMS, message="Invalid params"),
        )
    log.error(
        "JSON-RPC 方法执行异常",
        event_name="ws_jsonrpc_handler_error",
        method=request.method,
        exc_info=(type(exc), exc, exc.__traceback__),
    )
    return JsonRpcResponse(
        id=request.id,
        error=JsonRpcErrorObject(code=JSONRPC_INTERNAL_ERROR, message="Internal error"),
    )


class JsonRpcCorrelator:
    """双向 JSON-RPC 2.0 请求/响应关联器，供终端控制与 HostBridge 复用。"""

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
            log.warning("收到非法 JSON-RPC 响应帧", event_name="ws_jsonrpc_invalid_response", error=str(exc))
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

        result, exc = await _run_isolated_handler(handler, request.params)
        response = (
            _map_handler_exception(request, exc) if exc is not None else JsonRpcResponse(id=request.id, result=result)
        )
        await send_text(response.to_wire_json())

    async def _dispatch_notification(self, payload: Mapping[str, JsonValue]) -> None:
        try:
            notification = JsonRpcNotification.model_validate(payload)
        except ValidationError:
            log.warning("收到非法 JSON-RPC 通知帧，已忽略", event_name="ws_jsonrpc_invalid_notification")
            return
        handler = self._handlers.get(notification.method)
        if handler is None:
            return
        _, exc = await _run_isolated_handler(handler, notification.params)
        if exc is not None:
            log.error(
                "JSON-RPC 通知处理失败",
                event_name="ws_jsonrpc_notification_error",
                method=notification.method,
                exc_info=(type(exc), exc, exc.__traceback__),
            )

    async def handle_text(self, raw_text: str, send_text: SendTextFn) -> bool:
        """解析并处理一条文本帧；若属于 JSON-RPC 2.0 协议则消费并返回 True，否则返回 False。"""
        payload = parse_json_object(raw_text)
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
