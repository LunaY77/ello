# pyright: strict
"""HTTP API 单一异常映射出口与统一错误信封。

领域与基础设施层只抛出结构化异常（``DomainError`` / ``ElloError``），不感知 HTTP 响应细节。
本模块是唯一负责 HTTP 状态码映射、统一错误信封构造与请求边界单次异常记日志的出口。
"""

from __future__ import annotations

import hashlib
import json
from collections.abc import Callable, Coroutine
from typing import Any, cast

from fastapi import FastAPI, Request, Response
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse as FastAPIJSONResponse
from fastapi.routing import APIRoute
from pydantic import BaseModel, ConfigDict, Field
from starlette.exceptions import HTTPException as StarletteHTTPException

from ello.core.errors import DomainError, DomainErrorCode, RateLimitedError, ServerDrainingError
from ello.core.logging import log
from ello_agent.errors import ElloError


class JSONResponse(FastAPIJSONResponse):
    """带 UTF-8 字符集的 JSON 响应。"""

    media_type = "application/json; charset=utf-8"


class ErrorDetail(BaseModel):
    """统一错误载荷体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    code: str
    message: str
    retryable: bool = False
    details: dict[str, Any] = Field(default_factory=dict)


class ErrorResponse(BaseModel):
    """HTTP 错误响应外层结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    error: ErrorDetail


class Fault(StarletteHTTPException):
    """携带 Ello 错误码与安全文案的 HTTP 业务异常。"""

    def __init__(
        self,
        status_code: int = 400,
        code: str = "INVALID_REQUEST",
        detail: str = "Invalid request",
        details: dict[str, Any] | None = None,
        *,
        retryable: bool = False,
    ) -> None:
        super().__init__(status_code=status_code, detail=detail)
        self.code = code
        self.details = details or {}
        self.retryable = retryable


def error_response(
    status_code: int,
    code: str,
    message: str,
    details: dict[str, Any] | None = None,
    *,
    retryable: bool = False,
    headers: dict[str, str] | None = None,
) -> JSONResponse:
    """构造标准控制面错误信封 JSON 响应。"""
    payload = ErrorResponse(
        error=ErrorDetail(
            code=code,
            message=message,
            retryable=retryable,
            details=details or {},
        )
    )
    return JSONResponse(
        content=payload.model_dump(mode="json"),
        status_code=status_code,
        headers=headers,
    )


def _retry_after_headers(exc: DomainError) -> dict[str, str] | None:
    if not isinstance(exc, RateLimitedError):
        return None
    retry_ms = exc.details.get("retry_after_ms")
    if isinstance(retry_ms, (int, float)) and not isinstance(retry_ms, bool):
        return {"Retry-After": str(max(1, (int(retry_ms) + 999) // 1000))}
    retry_sec = exc.details.get("retry_after_seconds")
    if isinstance(retry_sec, (int, float)) and not isinstance(retry_sec, bool):
        return {"Retry-After": str(max(1, int(retry_sec)))}
    return None


async def _handle_domain_error(request: Request, exc: Exception) -> JSONResponse:
    if not isinstance(exc, DomainError):
        return await _handle_unhandled(request, exc)
    envelope = exc.to_envelope()
    code = str(envelope["error"]["code"])
    log.warning(
        f"HTTP {request.method} {request.url.path} -> {exc.http_status} {code}",
        event_name="api_domain_error",
        method=request.method,
        path=request.url.path,
        status_code=exc.http_status,
        error_code=code,
        retryable=exc.retryable,
        exception_type=type(exc).__name__,
    )
    return JSONResponse(
        content=envelope,
        status_code=exc.http_status,
        headers=_retry_after_headers(exc),
    )


async def _handle_ello_error(request: Request, exc: Exception) -> JSONResponse:
    if not isinstance(exc, ElloError):
        return await _handle_unhandled(request, exc)
    to_envelope = getattr(exc, "to_envelope", None)
    http_status = getattr(exc, "http_status", 400)
    if callable(to_envelope) and isinstance(http_status, int):
        raw = to_envelope()
        if isinstance(raw, dict):
            raw_dict = cast(dict[str, Any], raw)
            error_obj = raw_dict.get("error")
            code = (
                str(cast(dict[str, Any], error_obj).get("code", exc.code.value))
                if isinstance(error_obj, dict)
                else exc.code.value
            )
            log.warning(
                f"HTTP {request.method} {request.url.path} -> {http_status} {code}",
                event_name="api_ello_error",
                method=request.method,
                path=request.url.path,
                status_code=http_status,
                error_code=code,
                exception_type=type(exc).__name__,
            )
            return JSONResponse(content=raw_dict, status_code=http_status)
    log.warning(
        f"HTTP {request.method} {request.url.path} -> 400 {exc.code.value}",
        event_name="api_ello_error",
        method=request.method,
        path=request.url.path,
        status_code=400,
        error_code=exc.code.value,
        exception_type=type(exc).__name__,
    )
    return error_response(400, exc.code.value, exc.message)


async def _handle_fault(request: Request, exc: Exception) -> JSONResponse:
    if not isinstance(exc, Fault):
        return await _handle_unhandled(request, exc)
    log.warning(
        f"HTTP {request.method} {request.url.path} -> {exc.status_code} {exc.code}",
        event_name="api_fault_error",
        method=request.method,
        path=request.url.path,
        status_code=exc.status_code,
        error_code=exc.code,
        retryable=exc.retryable,
        exception_type=type(exc).__name__,
    )
    return error_response(
        exc.status_code,
        exc.code,
        str(exc.detail),
        exc.details,
        retryable=exc.retryable,
    )


async def _handle_validation(request: Request, exc: Exception) -> JSONResponse:
    raw_errors = list(exc.errors()) if isinstance(exc, RequestValidationError) else []
    encoded = jsonable_encoder(raw_errors, custom_encoder={BaseException: str})
    log.warning(
        f"HTTP {request.method} {request.url.path} -> 422 VALIDATION_ERROR ({len(raw_errors)} errors)",
        event_name="api_validation_error",
        method=request.method,
        path=request.url.path,
        status_code=422,
        error_code=DomainErrorCode.VALIDATION_ERROR.value,
        error_count=len(raw_errors),
    )
    return error_response(
        422,
        DomainErrorCode.VALIDATION_ERROR.value,
        "Request validation failed.",
        {"errors": encoded},
    )


async def _handle_http(request: Request, exc: Exception) -> JSONResponse:
    if not isinstance(exc, StarletteHTTPException):
        return await _handle_unhandled(request, exc)
    log.warning(
        f"HTTP {request.method} {request.url.path} -> {exc.status_code} HTTP_ERROR",
        event_name="api_http_error",
        method=request.method,
        path=request.url.path,
        status_code=exc.status_code,
        error_code="HTTP_ERROR",
    )
    return error_response(exc.status_code, "HTTP_ERROR", str(exc.detail))


async def _handle_unhandled(request: Request, exc: Exception) -> JSONResponse:
    log.exception(
        f"Unhandled HTTP error on {request.method} {request.url.path}",
        event_name="api_unhandled_error",
        method=request.method,
        path=request.url.path,
        status_code=500,
        error_code=DomainErrorCode.INTERNAL_ERROR.value,
        exception_type=type(exc).__name__,
    )
    return error_response(500, DomainErrorCode.INTERNAL_ERROR.value, "Internal error")


def request_payload_hash(payload: Any) -> str:
    """计算请求体规范 JSON 的 SHA-256 摘要，用于 `Idempotency-Key` 参数一致性校验。"""
    encoded = jsonable_encoder(payload)
    canonical = json.dumps(encoded, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


class WorkspaceRoute(APIRoute):
    """工作区路由包装类（Wave 3A 薄路由改造前的过渡出口）：统一捕获领域/校验/鉴权异常与排水门禁。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        """包装原始路由处理协程，将已知业务/校验异常映射为规范 HTTP 状态与错误信封。"""
        original_handler = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            if request.method not in ("GET", "HEAD", "OPTIONS"):
                lifespan = getattr(request.app.state, "lifespan", None)
                if lifespan is not None and bool(getattr(lifespan, "is_draining", False)):
                    err = ServerDrainingError()
                    return JSONResponse(status_code=err.http_status, content=err.to_envelope())
            try:
                return await original_handler(request)
            except RequestValidationError as exc:
                return await _handle_validation(request, exc)
            except DomainError as exc:
                return await _handle_domain_error(request, exc)
            except Fault as exc:
                return await _handle_fault(request, exc)

        return _wrapped


def register_exception_handlers(app: FastAPI) -> None:
    """在 FastAPI 应用上注册唯一异常处理链（DomainError、ElloError、Validation 与兜底 500）。"""
    app.add_exception_handler(DomainError, _handle_domain_error)
    app.add_exception_handler(ElloError, _handle_ello_error)
    app.add_exception_handler(Fault, _handle_fault)
    app.add_exception_handler(RequestValidationError, _handle_validation)
    app.add_exception_handler(StarletteHTTPException, _handle_http)
    app.add_exception_handler(Exception, _handle_unhandled)


install_exception_handlers = register_exception_handlers
register_workspace_exception_handlers = register_exception_handlers


__all__ = [
    "ErrorDetail",
    "ErrorResponse",
    "Fault",
    "JSONResponse",
    "WorkspaceRoute",
    "error_response",
    "install_exception_handlers",
    "register_exception_handlers",
    "register_workspace_exception_handlers",
    "request_payload_hash",
]
