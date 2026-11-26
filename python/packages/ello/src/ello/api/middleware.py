"""HTTP 请求链路中间件：RequestID、AccessLog 与请求体大小限制。"""

import time
from uuid import uuid4

from loguru import logger
from starlette.types import ASGIApp, Message, Receive, Scope, Send

from .errors import error_response

MAX_BODY = 25 * 1024 * 1024


class _BodyTooLarge(Exception):
    """流式读取请求体超过 MAX_BODY 限制。"""


def _get_header(scope: Scope, name: bytes) -> str | None:
    for key, value in scope.get("headers", ()):
        if key.lower() == name:
            return value.decode("latin-1")
    return None


class RequestIDMiddleware:
    """为每个 HTTP 请求绑定 request_id 日志上下文并回传 X-Request-ID 响应头。"""

    def __init__(self, app: ASGIApp) -> None:
        self.app = app

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        request_id = _get_header(scope, b"x-request-id") or uuid4().hex[:12]
        state = scope.setdefault("state", {})
        state["request_id"] = request_id

        async def send_with_header(message: Message) -> None:
            if message["type"] == "http.response.start":
                headers = list(message.get("headers", ()))
                headers.append((b"x-request-id", request_id.encode("latin-1")))
                message = {**message, "headers": headers}
            await send(message)

        with logger.contextualize(request_id=request_id):
            await self.app(scope, receive, send_with_header)


class AccessLogMiddleware:
    """记录每个 HTTP 请求的方法、路径、状态码与耗时。"""

    def __init__(self, app: ASGIApp) -> None:
        self.app = app

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        start = time.perf_counter()
        status_code = 500

        async def capture_status(message: Message) -> None:
            nonlocal status_code
            if message["type"] == "http.response.start":
                status_code = int(message["status"])
            await send(message)

        try:
            await self.app(scope, receive, capture_status)
        finally:
            elapsed_ms = (time.perf_counter() - start) * 1000
            logger.info("{} {} -> {} ({:.1f}ms)", scope["method"], scope["path"], status_code, elapsed_ms)


class BodyLimitMiddleware:
    """限制 HTTP 请求体不超过 MAX_BODY（25 MB）。"""

    def __init__(self, app: ASGIApp, max_bytes: int = MAX_BODY) -> None:
        self.app = app
        self.max_bytes = max_bytes

    def _check_content_length(self, scope: Scope) -> tuple[int, str] | None:
        raw_length = _get_header(scope, b"content-length")
        if raw_length is None:
            return None
        try:
            content_length = int(raw_length)
        except ValueError:
            return (400, "Invalid request")
        if content_length < 0:
            return (400, "Invalid request")
        if content_length > self.max_bytes:
            return (413, "Request too large")
        return None

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        if error := self._check_content_length(scope):
            await error_response(error[0], "A0004", error[1])(scope, receive, send)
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
                await error_response(413, "A0004", "Request too large")(scope, receive, send)
