# pyright: strict
"""W3C Trace Context 入站中间件：提取或生成 traceparent、绑定日志上下文并回传响应头。

本模块不导入 ``opentelemetry.sdk``，可在 ``[tracing] exporter = "none"`` 时零开销加载。
"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import cast

from starlette.types import ASGIApp, Message, Receive, Scope, Send

from ello.observability import log_context_scope
from ello.tracing.context import (
    W3CTraceContext,
    extract_trace_context,
    new_trace_context,
    trace_context_scope,
)


def _extract_request_id(headers: Sequence[tuple[bytes, bytes]], scope: Scope) -> str | None:
    raw_state = scope.get("state")
    if isinstance(raw_state, Mapping):
        state_req_id = cast(Mapping[str, object], raw_state).get("request_id")
        if isinstance(state_req_id, str) and state_req_id:
            return state_req_id
    for key, value in headers:
        if key.lower() == b"x-request-id":
            decoded = value.decode("latin-1").strip()
            if decoded:
                return decoded
    return None


class TraceContextMiddleware:
    """ASGI 3.0 入站中间件：提取或生成 W3C Trace Context，绑定 tracing 与日志上下文，并回传 ``x-trace-id``。"""

    def __init__(
        self,
        app: ASGIApp,
        *,
        create_if_missing: bool = True,
        expose_response_headers: bool = True,
    ) -> None:
        self._app = app
        self._create_if_missing = create_if_missing
        self._expose_response_headers = expose_response_headers

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        """为 HTTP/WebSocket 请求绑定 tracing 与日志 ``contextvars``，并在响应头回传 ``x-trace-id``。"""
        scope_type = scope.get("type")
        if scope_type not in ("http", "websocket"):
            await self._app(scope, receive, send)
            return

        raw_headers = scope.get("headers")
        header_pairs = cast(Sequence[tuple[bytes, bytes]], raw_headers) if isinstance(raw_headers, Sequence) else ()
        incoming = extract_trace_context(header_pairs)
        active = self._resolve_context(incoming)
        if active is None:
            await self._app(scope, receive, send)
            return

        state = scope.setdefault("state", {})
        if isinstance(state, dict):
            state["trace_id"] = active.trace_id
            state["span_id"] = active.span_id

        request_id = _extract_request_id(header_pairs, scope)
        send_fn = self._wrap_send(send, active) if (scope_type == "http" and self._expose_response_headers) else send

        with (
            trace_context_scope(active),
            log_context_scope(
                trace_id=active.trace_id,
                span_id=active.span_id,
                request_id=request_id,
            ),
        ):
            await self._app(scope, receive, send_fn)

    def _resolve_context(self, incoming: W3CTraceContext | None) -> W3CTraceContext | None:
        if incoming is not None:
            return incoming.child()
        if self._create_if_missing:
            return new_trace_context()
        return None

    def _wrap_send(self, send: Send, ctx: W3CTraceContext) -> Send:
        async def send_with_trace(message: Message) -> None:
            if message.get("type") == "http.response.start":
                raw = message.get("headers")
                headers: list[tuple[bytes, bytes]] = (
                    list(cast(Sequence[tuple[bytes, bytes]], raw)) if isinstance(raw, Sequence) else []
                )
                existing_keys = {key.lower() for key, _ in headers}
                if b"x-trace-id" not in existing_keys:
                    headers.append((b"x-trace-id", ctx.trace_id.encode("ascii")))
                if b"traceparent" not in existing_keys:
                    headers.append((b"traceparent", ctx.traceparent.encode("ascii")))
                if ctx.tracestate and b"tracestate" not in existing_keys:
                    headers.append((b"tracestate", ctx.tracestate.encode("ascii")))
                message = {**message, "headers": headers}
            await send(message)

        return send_with_trace


__all__ = ["TraceContextMiddleware"]
