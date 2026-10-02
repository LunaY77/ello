"""异常到 JSON-RPC 错误响应的唯一映射点。"""

from loguru import logger

from ello_server.errors import ElloError, ErrorInfo, InternalError

from .envelope import ErrorResponse


def error_response(exc: BaseException, request_id: str | int | None) -> ErrorResponse:
    """ElloError 原样给出错误码、文案与 data；其他异常记录 traceback，对外只是 InternalError。"""
    if isinstance(exc, ElloError):
        return ErrorResponse(id=request_id, error=ErrorInfo.of(exc))
    logger.opt(exception=exc).error("Request failed unexpectedly")
    return ErrorResponse(id=request_id, error=ErrorInfo.of(InternalError(exc)))
