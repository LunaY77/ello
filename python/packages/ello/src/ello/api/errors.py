"""HTTP API 统一异常类型与全局异常处理器。"""

from typing import Any

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse as FastAPIJSONResponse
from loguru import logger
from pydantic import BaseModel
from starlette.exceptions import HTTPException as StarletteHTTPException


class JSONResponse(FastAPIJSONResponse):
    """带 UTF-8 字符集的 JSON 响应。"""

    media_type = "application/json; charset=utf-8"


class ErrorDetail(BaseModel):
    """统一错误载荷体。"""

    code: str
    message: str
    details: dict[str, Any] = {}


class ErrorResponse(BaseModel):
    """HTTP 错误响应外层结构。"""

    error: ErrorDetail


class Fault(StarletteHTTPException):
    """携带 Ello 错误码与安全文案的 HTTP 业务异常。"""

    def __init__(
        self,
        status_code: int = 400,
        code: str = "A0004",
        detail: str = "Invalid request",
        details: dict[str, Any] | None = None,
    ) -> None:
        super().__init__(status_code=status_code, detail=detail)
        self.code = code
        self.details = details or {}


def error_response(
    status_code: int,
    code: str,
    message: str,
    details: dict[str, Any] | None = None,
) -> JSONResponse:
    """构造标准 ElloError JSON 响应。"""
    payload = ErrorResponse(error=ErrorDetail(code=code, message=message, details=details or {}))
    return JSONResponse(content=payload.model_dump(mode="json"), status_code=status_code)


async def _handle_fault(request: Request, exc: Exception) -> JSONResponse:
    fault = exc if isinstance(exc, Fault) else Fault(500, "A0001", "Internal error")
    logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, fault.status_code, fault.code)
    return error_response(fault.status_code, fault.code, str(fault.detail), fault.details)


async def _handle_validation(request: Request, _exc: Exception) -> JSONResponse:
    logger.warning("HTTP {} {} -> 400 A0004 (validation)", request.method, request.url.path)
    return error_response(400, "A0004", "Invalid request")


async def _handle_http(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, StarletteHTTPException):
        logger.warning("HTTP {} {} -> {}", request.method, request.url.path, exc.status_code)
        return error_response(exc.status_code, "A0007", str(exc.detail))
    return await _handle_unhandled(request, exc)


async def _handle_unhandled(request: Request, _exc: Exception) -> JSONResponse:
    logger.exception("Unhandled HTTP error on {} {}", request.method, request.url.path)
    return error_response(500, "A0001", "Internal error")


def register_exception_handlers(app: FastAPI) -> None:
    """在 FastAPI 应用上注册业务异常、参数校验与全局 500 处理器。"""
    app.add_exception_handler(Fault, _handle_fault)
    app.add_exception_handler(RequestValidationError, _handle_validation)
    app.add_exception_handler(StarletteHTTPException, _handle_http)
    app.add_exception_handler(Exception, _handle_unhandled)
