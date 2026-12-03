# pyright: strict
"""请求上下文与访问日志中间件：绑定 request_id 并在请求边界输出结构化完成日志。"""

from __future__ import annotations

import time
from collections.abc import Sequence
from typing import cast
from uuid import uuid4

from starlette.types import ASGIApp, Message, Receive, Scope, Send

from ello.core.logging import log, log_context


def _get_header(scope: Scope, name: bytes) -> str | None:
    raw_headers = scope.get("headers")
    if not isinstance(raw_headers, Sequence):
        return None
    for key, value in cast(Sequence[tuple[bytes, bytes]], raw_headers):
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
        if isinstance(state, dict):
            state["request_id"] = request_id

        async def send_with_header(message: Message) -> None:
            if message["type"] == "http.response.start":
                raw = message.get("headers")
                headers: list[tuple[bytes, bytes]] = (
                    list(cast(Sequence[tuple[bytes, bytes]], raw)) if isinstance(raw, Sequence) else []
                )
                headers.append((b"x-request-id", request_id.encode("latin-1")))
                message = {**message, "headers": headers}
            await send(message)

        with log_context(request_id=request_id):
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
            method = str(scope.get("method", ""))
            path = str(scope.get("path", ""))
            log.info(
                f"{method} {path} -> {status_code} ({elapsed_ms:.1f}ms)",
                event_name="http_request_completed",
                method=method,
                path=path,
                status_code=status_code,
                duration_ms=round(elapsed_ms, 1),
            )


__all__ = ["AccessLogMiddleware", "RequestIDMiddleware"]
