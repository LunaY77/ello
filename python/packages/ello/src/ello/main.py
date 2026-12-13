# pyright: strict
"""FastAPI 控制面应用工厂、AppRuntime 生命周期、中间件与统一异常响应装配入口。"""

from __future__ import annotations

from collections.abc import AsyncGenerator, Sequence
from contextlib import asynccontextmanager

from fastapi import FastAPI
from fastapi.middleware.cors import CORSMiddleware
from starlette.routing import BaseRoute
from starlette.types import Lifespan

from ello import __version__
from ello.api.errors import JSONResponse, register_exception_handlers
from ello.api.v1 import v1_router
from ello.assembly.runtime import AppRuntime
from ello.middleware import (
    AccessLogMiddleware,
    BodyLimitMiddleware,
    NetworkBoundaryMiddleware,
    RequestIDMiddleware,
    TraceContextMiddleware,
)


def make_lifespan(runtime: AppRuntime) -> Lifespan[FastAPI]:
    """构造绑定 ``AppRuntime`` 的 FastAPI lifespan，退出时按反向顺序关闭资源并聚合异常。"""

    @asynccontextmanager
    async def _lifespan(application: FastAPI) -> AsyncGenerator[None]:
        failures: list[BaseException] = []
        application.state.runtime = runtime
        try:
            await runtime.start()
            yield
        except BaseException as exc:  # noqa: BLE001  # 聚合生命周期启动、运行与清理全部异常
            failures.append(exc)
        finally:
            try:
                await runtime.stop()
            except BaseException as exc:  # noqa: BLE001  # 聚合停机清理异常至 BaseExceptionGroup
                failures.append(exc)

        if len(failures) == 1:
            raise failures[0]
        if failures:
            raise BaseExceptionGroup("application lifecycle failed", failures)

    return _lifespan


def create_openapi_app(*, lifespan: Lifespan[FastAPI] | None = None) -> FastAPI:
    """构造挂载全部公开路由的 FastAPI 应用（用于导出权威 OpenAPI 3.1 Schema）。"""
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
    runtime: AppRuntime,
    token: str,
    extra_routes: Sequence[BaseRoute] = (),
    *,
    lifespan: Lifespan[FastAPI] | None = None,
    manage_lifespan: bool = False,
) -> FastAPI:
    """构造绑定 ``AppRuntime``、Bearer 鉴权、全链路中间件与统一异常出口的 FastAPI 应用。"""
    effective_lifespan = lifespan if lifespan is not None else (make_lifespan(runtime) if manage_lifespan else None)
    app = create_openapi_app(lifespan=effective_lifespan)
    runtime.configure_api_token(token)
    # app.state 仅挂唯一组合根引用，彻底禁止 40+ 散装属性平铺与请求期隐式兜底构造
    app.state.runtime = runtime

    if extra_routes:
        app.router.routes.extend(extra_routes)

    # Starlette 中间件按注册逆序包裹：NetworkBoundary -> CORS -> RequestID -> TraceContext -> AccessLog -> BodyLimit
    app.add_middleware(BodyLimitMiddleware)
    app.add_middleware(AccessLogMiddleware)
    app.add_middleware(TraceContextMiddleware)
    app.add_middleware(RequestIDMiddleware)
    app.add_middleware(
        CORSMiddleware,
        allow_origins=list(runtime.settings.api.cors_origins),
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
    app.add_middleware(
        NetworkBoundaryMiddleware,
        allow_public=runtime.settings.api.allow_public,
        refuse_public=runtime.settings.api.refuse_public,
    )
    return app


__all__ = ["create_app", "create_openapi_app", "make_lifespan"]
