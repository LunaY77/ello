# pyright: strict
"""FastAPI v2 控制面应用工厂与权威 OpenAPI 3.1 Schema 构造器（零遗留 v1 与零 MCP）。"""

from __future__ import annotations

from collections.abc import AsyncGenerator, Sequence
from contextlib import asynccontextmanager

from fastapi import FastAPI
from fastapi.middleware.cors import CORSMiddleware
from starlette.routing import BaseRoute
from starlette.types import Lifespan

from ello import __version__
from ello.assembly import ControlPlaneV2, bind_control_plane_state

from .errors import JSONResponse, register_exception_handlers
from .middleware import AccessLogMiddleware, BodyLimitMiddleware, RequestIDMiddleware
from .v1 import v1_router
from .v1.observability import TraceContextMiddleware


def create_openapi_app(*, lifespan: Lifespan[FastAPI] | None = None) -> FastAPI:
    """构造挂载全部 v2 公开路由的 FastAPI 应用（用于导出权威 OpenAPI 3.1 Schema）。"""
    app = FastAPI(
        title="Ello Control Plane API",
        version=__version__,
        lifespan=lifespan,
        default_response_class=JSONResponse,
    )
    app.include_router(v1_router)
    register_exception_handlers(app)
    return app


def _make_default_lifespan(control_plane: ControlPlaneV2) -> Lifespan[FastAPI]:
    @asynccontextmanager
    async def _lifespan(_app: FastAPI) -> AsyncGenerator[None]:
        await control_plane.start()
        try:
            yield
        finally:
            await control_plane.close()

    return _lifespan


def create_app(
    control_plane: ControlPlaneV2,
    token: str,
    extra_routes: Sequence[BaseRoute] = (),
    *,
    lifespan: Lifespan[FastAPI] | None = None,
    manage_lifespan: bool = False,
) -> FastAPI:
    """构造绑定 `ControlPlaneV2`、Bearer 鉴权、TraceContext 中间件与统一错误信封的 FastAPI 应用。"""
    effective_lifespan = (
        lifespan if lifespan is not None else (_make_default_lifespan(control_plane) if manage_lifespan else None)
    )
    app = create_openapi_app(lifespan=effective_lifespan)
    bind_control_plane_state(app.state, control_plane, token=token)

    if extra_routes:
        app.router.routes.extend(extra_routes)

    # 中间件按外层到内层逆序注册：CORS -> RequestID -> TraceContext -> AccessLog -> BodyLimit
    app.add_middleware(BodyLimitMiddleware)
    app.add_middleware(AccessLogMiddleware)
    app.add_middleware(TraceContextMiddleware)
    app.add_middleware(RequestIDMiddleware)
    app.add_middleware(
        CORSMiddleware,
        allow_origins=list(control_plane.config.api.cors_origins),
        allow_methods=["GET", "POST", "PATCH", "PUT", "DELETE", "OPTIONS"],
        allow_headers=[
            "Authorization",
            "Content-Type",
            "Idempotency-Key",
            "Last-Event-ID",
            "X-Request-ID",
            "traceparent",
            "tracestate",
        ],
        expose_headers=["x-request-id", "x-trace-id", "traceparent", "tracestate"],
    )
    return app


__all__ = ["create_app", "create_openapi_app"]
