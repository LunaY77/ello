# pyright: strict
"""HTTP API 统一异常类型与全局异常处理器（严格遵循 v2 统一错误信封）。"""

from __future__ import annotations

from typing import Any

from fastapi import FastAPI, Request
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse as FastAPIJSONResponse
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field
from starlette.exceptions import HTTPException as StarletteHTTPException

from ello.core.errors import DomainError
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
) -> JSONResponse:
    """构造标准 Ello v2 错误信封 JSON 响应。"""
    payload = ErrorResponse(
        error=ErrorDetail(
            code=code,
            message=message,
            retryable=retryable,
            details=details or {},
        )
    )
    return JSONResponse(content=payload.model_dump(mode="json"), status_code=status_code)


async def _handle_domain_error(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, DomainError):
        envelope = exc.to_envelope()
        code = envelope["error"]["code"]
        logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.http_status, code)
        return JSONResponse(content=envelope, status_code=exc.http_status)
    return await _handle_unhandled(request, exc)


async def _handle_ello_error(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, ElloError):
        to_envelope = getattr(exc, "to_envelope", None)
        http_status = getattr(exc, "http_status", 400)
        if callable(to_envelope) and isinstance(http_status, int):
            raw = to_envelope()
            if isinstance(raw, dict):
                logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, http_status, exc.code.value)
                return JSONResponse(content=raw, status_code=http_status)
        logger.warning("HTTP {} {} -> 400 {}", request.method, request.url.path, exc.code.value)
        return error_response(400, exc.code.value, exc.message)
    return await _handle_unhandled(request, exc)


async def _handle_fault(request: Request, exc: Exception) -> JSONResponse:
    fault = exc if isinstance(exc, Fault) else Fault(500, "INTERNAL_ERROR", "Internal error")
    logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, fault.status_code, fault.code)
    return error_response(
        fault.status_code,
        fault.code,
        str(fault.detail),
        fault.details,
        retryable=fault.retryable,
    )


async def _handle_validation(request: Request, exc: Exception) -> JSONResponse:
    raw_errors = list(exc.errors()) if isinstance(exc, RequestValidationError) else []
    encoded = jsonable_encoder(raw_errors, custom_encoder={BaseException: str})
    logger.warning("HTTP {} {} -> 422 VALIDATION_ERROR ({} errors)", request.method, request.url.path, len(raw_errors))
    return error_response(
        422,
        "VALIDATION_ERROR",
        "Request validation failed.",
        {"errors": encoded},
    )


async def _handle_http(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, StarletteHTTPException):
        logger.warning("HTTP {} {} -> {}", request.method, request.url.path, exc.status_code)
        return error_response(exc.status_code, "HTTP_ERROR", str(exc.detail))
    return await _handle_unhandled(request, exc)


async def _handle_unhandled(request: Request, _exc: Exception) -> JSONResponse:
    logger.exception("Unhandled HTTP error on {} {}", request.method, request.url.path)
    return error_response(500, "INTERNAL_ERROR", "Internal error")


def register_exception_handlers(app: FastAPI) -> None:
    """在 FastAPI 应用上注册 v2 领域异常、业务异常、参数校验与全局 500 处理器。"""
    app.add_exception_handler(DomainError, _handle_domain_error)
    app.add_exception_handler(ElloError, _handle_ello_error)
    app.add_exception_handler(Fault, _handle_fault)
    app.add_exception_handler(RequestValidationError, _handle_validation)
    app.add_exception_handler(StarletteHTTPException, _handle_http)
    app.add_exception_handler(Exception, _handle_unhandled)


__all__ = [
    "ErrorDetail",
    "ErrorResponse",
    "Fault",
    "JSONResponse",
    "error_response",
    "register_exception_handlers",
]
