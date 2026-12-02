"""FastAPI 应用工厂与 OpenAPI 3.1 Schema 构造器。"""

import asyncio
from collections.abc import Sequence
from weakref import WeakValueDictionary

from fastapi import FastAPI
from fastapi.middleware.cors import CORSMiddleware
from starlette.routing import BaseRoute
from starlette.types import Lifespan

from ello import __version__
from ello.services.shell import Shell

from .errors import JSONResponse, register_exception_handlers
from .middleware import AccessLogMiddleware, BodyLimitMiddleware, RequestIDMiddleware
from .v1 import v1_router
from .v1.observability import TraceContextMiddleware


def create_openapi_app(*, lifespan: Lifespan[FastAPI] | None = None) -> FastAPI:
    """构造挂载全部 v1 路由的 FastAPI 应用（可用于导出 OpenAPI 3.1 Schema）。"""
    app = FastAPI(
        title="Ello Control Plane API",
        version=__version__,
        lifespan=lifespan,
        default_response_class=JSONResponse,
    )
    app.include_router(v1_router)
    register_exception_handlers(app)
    return app


def create_app(
    shell: Shell,
    token: str,
    extra_routes: Sequence[BaseRoute] = (),
    *,
    lifespan: Lifespan[FastAPI] | None = None,
) -> FastAPI:
    """构造绑定 Shell、Bearer 鉴权、中间件与异常处理的 FastAPI 应用。"""
    app = create_openapi_app(lifespan=lifespan)
    app.state.shell = shell
    app.state.token = token.encode()
    app.state.message_locks = WeakValueDictionary[str, asyncio.Lock]()

    if extra_routes:
        app.router.routes.extend(extra_routes)

    # 中间件按外层到内层逆序注册：CORS -> RequestID -> TraceContext -> AccessLog -> BodyLimit
    app.add_middleware(BodyLimitMiddleware)
    app.add_middleware(AccessLogMiddleware)
    app.add_middleware(TraceContextMiddleware)
    app.add_middleware(RequestIDMiddleware)
    app.add_middleware(
        CORSMiddleware,
        allow_origins=shell.config.api.cors_origins,
        allow_methods=["GET", "POST", "PATCH", "PUT", "DELETE"],
        allow_headers=["Authorization", "Content-Type", "traceparent", "tracestate"],
        expose_headers=["x-trace-id", "traceparent", "tracestate"],
    )
    return app
