# pyright: strict
"""HTTP 请求体大小限制中间件。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import cast

from starlette.responses import JSONResponse
from starlette.types import ASGIApp, Message, Receive, Scope, Send

from ello.core.errors import DomainError, InvalidRequestError, PayloadTooLargeError

MAX_BODY = 25 * 1024 * 1024


class _BodyTooLarge(Exception):
    """流式读取请求体超过 MAX_BODY 限制。"""


def _get_header(scope: Scope, name: bytes) -> str | None:
    raw_headers = scope.get("headers")
    if not isinstance(raw_headers, Sequence):
        return None
    for key, value in cast(Sequence[tuple[bytes, bytes]], raw_headers):
        if key.lower() == name:
            return value.decode("latin-1")
    return None


def _domain_json_response(error: DomainError) -> JSONResponse:
    return JSONResponse(
        content=error.to_envelope(),
        status_code=error.http_status,
        media_type="application/json; charset=utf-8",
    )


class BodyLimitMiddleware:
    """限制 HTTP 请求体不超过 MAX_BODY（25 MB）。"""

    def __init__(self, app: ASGIApp, max_bytes: int = MAX_BODY) -> None:
        self.app = app
        self.max_bytes = max_bytes

    def _check_content_length(self, scope: Scope) -> DomainError | None:
        raw_length = _get_header(scope, b"content-length")
        if raw_length is None:
            return None
        try:
            content_length = int(raw_length)
        except ValueError:
            return InvalidRequestError("Invalid Content-Length header.")
        if content_length < 0:
            return InvalidRequestError("Invalid Content-Length header.")
        if content_length > self.max_bytes:
            return PayloadTooLargeError(details={"max_bytes": self.max_bytes, "content_length": content_length})
        return None

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        if error := self._check_content_length(scope):
            await _domain_json_response(error)(scope, receive, send)
            return

        total = 0
        response_started = False

        async def limited_receive() -> Message:
            nonlocal total
            message = await receive()
            if message["type"] == "http.request":
                total += len(message.get("body", b""))
                if total > self.max_bytes:
                    raise _BodyTooLarge
            return message

        async def tracked_send(message: Message) -> None:
            nonlocal response_started
            if message["type"] == "http.response.start":
                response_started = True
            await send(message)

        try:
            await self.app(scope, limited_receive, tracked_send)
        except _BodyTooLarge:
            if not response_started:
                error = PayloadTooLargeError(details={"max_bytes": self.max_bytes})
                await _domain_json_response(error)(scope, receive, send)


__all__ = ["MAX_BODY", "BodyLimitMiddleware"]
