"""api/errors.py 唯一 HTTP 异常出口与 middleware/* 请求链路中间件单元测试。"""

from __future__ import annotations

import io
import json

import httpx
from fastapi import FastAPI
from pydantic import BaseModel
from starlette.exceptions import HTTPException as StarletteHTTPException

from ello.api.errors import register_exception_handlers
from ello.core.errors import ForbiddenError, RateLimitedError, ResourceNotFoundError
from ello.core.logging import configure_logging, shutdown_logging
from ello.middleware import (
    AccessLogMiddleware,
    BodyLimitMiddleware,
    RequestIDMiddleware,
    TraceContextMiddleware,
)
from ello_agent.errors import ElloError, ErrorCode


class _BodyInput(BaseModel):
    count: int


class _KernelParamError(ElloError):
    code = ErrorCode.INVALID_PARAMETER


def _build_test_app(*, max_body: int = 128) -> FastAPI:
    app = FastAPI()
    register_exception_handlers(app)
    app.add_middleware(BodyLimitMiddleware, max_bytes=max_body)
    app.add_middleware(AccessLogMiddleware)
    app.add_middleware(TraceContextMiddleware)
    app.add_middleware(RequestIDMiddleware)

    @app.get("/domain-not-found")
    async def domain_not_found() -> dict[str, str]:
        raise ResourceNotFoundError(entity="bot", entity_id="bot_missing")

    @app.get("/rate-limited")
    async def rate_limited() -> dict[str, str]:
        raise RateLimitedError(details={"retry_after_ms": 2300})

    @app.get("/ello-error")
    async def ello_error() -> dict[str, str]:
        raise _KernelParamError("kernel rejected parameter")

    @app.get("/custom-forbidden")
    async def custom_forbidden() -> dict[str, str]:
        raise ForbiddenError("Access denied", code="CUSTOM_FORBIDDEN", details={"scope": "admin"})

    @app.get("/http-error")
    async def http_error() -> dict[str, str]:
        raise StarletteHTTPException(status_code=405, detail="Method Not Allowed")

    @app.get("/unhandled")
    async def unhandled() -> dict[str, str]:
        raise RuntimeError("sensitive internal secret")

    @app.post("/validate")
    async def validate(body: _BodyInput) -> dict[str, int]:
        return {"count": body.count}

    return app


async def test_register_exception_handlers_maps_all_error_categories_and_logs_once() -> None:
    app = _build_test_app()
    sink = io.StringIO()
    configure_logging(sink, level="INFO", log_format="json")

    transport = httpx.ASGITransport(app=app, raise_app_exceptions=False)
    try:
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            r_not_found = await client.get("/domain-not-found")
            assert r_not_found.status_code == 404
            assert r_not_found.json()["error"]["code"] == "RESOURCE_NOT_FOUND"
            assert r_not_found.headers["x-request-id"]
            assert r_not_found.headers["x-trace-id"]

            r_rate = await client.get("/rate-limited")
            assert r_rate.status_code == 429
            assert r_rate.headers["retry-after"] == "3"
            assert r_rate.json()["error"]["code"] == "RATE_LIMITED"
            assert r_rate.json()["error"]["retryable"] is True

            r_ello = await client.get("/ello-error")
            assert r_ello.status_code == 400
            assert r_ello.json()["error"]["code"] == ErrorCode.INVALID_PARAMETER.value

            r_forbidden = await client.get("/custom-forbidden")
            assert r_forbidden.status_code == 403
            assert r_forbidden.json()["error"]["code"] == "CUSTOM_FORBIDDEN"
            assert r_forbidden.json()["error"]["details"] == {"scope": "admin"}

            r_http = await client.get("/http-error")
            assert r_http.status_code == 405
            assert r_http.json()["error"]["code"] == "HTTP_ERROR"

            r_val = await client.post("/validate", json={"count": "not-an-int"})
            assert r_val.status_code == 422
            assert r_val.json()["error"]["code"] == "VALIDATION_ERROR"
            assert isinstance(r_val.json()["error"]["details"]["errors"], list)

            r_boom = await client.get("/unhandled")
            assert r_boom.status_code == 500
            body = r_boom.json()
            assert body["error"]["code"] == "INTERNAL_ERROR"
            assert body["error"]["message"] == "Internal error"
            assert "sensitive" not in r_boom.text
    finally:
        shutdown_logging()

    records = [json.loads(line)["record"]["extra"] for line in sink.getvalue().splitlines()]
    unhandled_logs = [item for item in records if item.get("event_name") == "api_unhandled_error"]
    assert len(unhandled_logs) == 1
    assert unhandled_logs[0]["exception_type"] == "RuntimeError"


async def test_body_limit_middleware_rejects_oversized_and_malformed_requests() -> None:
    app = _build_test_app(max_body=32)
    transport = httpx.ASGITransport(app=app, raise_app_exceptions=False)
    async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
        r_big = await client.post("/validate", content=b"x" * 64, headers={"content-type": "application/json"})
        assert r_big.status_code == 413
        assert r_big.json()["error"]["code"] == "PAYLOAD_TOO_LARGE"

        r_bad = await client.post(
            "/validate",
            content=b"{}",
            headers={"content-type": "application/json", "content-length": "not-a-number"},
        )
        assert r_bad.status_code == 400
        assert r_bad.json()["error"]["code"] == "INVALID_REQUEST"
