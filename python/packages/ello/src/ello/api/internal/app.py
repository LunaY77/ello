# pyright: strict
"""Internal Agent Bridge 静态路由聚合与独立 FastAPI 应用构造入口。"""

from __future__ import annotations

from collections.abc import Sequence

from fastapi import APIRouter, FastAPI

from ello.middleware.trace_context import TraceContextMiddleware

from .bot_offer_routes import router as bot_offer_router
from .bridge_routes import router as bridge_routes_router
from .browser_routes import router as browser_routes_router
from .computer_routes import router as computer_router
from .deps import INTERNAL_API_PREFIX, InternalBridgeDependencies, register_bridge_exception_handlers
from .github_routes import router as github_router
from .items_routes import router as items_router
from .mail_routes import router as mail_router
from .swarm_routes import router as swarm_router
from .workbench_routes import router as workbench_router
from .worktree_routes import router as worktree_router

internal_router = APIRouter(prefix=INTERNAL_API_PREFIX, tags=["internal-bridge"])
internal_router.include_router(bridge_routes_router)
internal_router.include_router(browser_routes_router)


def mount_internal_subrouter(
    app: FastAPI,
    subrouter: APIRouter,
    *,
    prefix: str = "",
) -> None:
    """向已创建的 Internal Bridge FastAPI 应用零冲突挂载扩展子路由（如 `/swarm`、`/mail`）。"""
    effective_prefix = f"{INTERNAL_API_PREFIX}{prefix}" if prefix else INTERNAL_API_PREFIX
    app.include_router(subrouter, prefix=effective_prefix)


def mount_swarm_internal_routers(app: FastAPI) -> None:
    """将 `/internal/v1/swarm/*` 与 `/internal/v1/mail/*` 静态子路由挂载到内部桥接应用。"""
    mount_internal_subrouter(app, swarm_router)
    mount_internal_subrouter(app, mail_router)


def create_internal_bridge_app(
    deps: InternalBridgeDependencies,
    *,
    extra_routers: Sequence[APIRouter] = (),
) -> FastAPI:
    """创建仅面向本机内部 Agent CLI 通信的独立 FastAPI 应用（不暴露 OpenAPI 文档）。"""
    app = FastAPI(
        title="Ello Internal Agent Bridge",
        docs_url=None,
        redoc_url=None,
        openapi_url=None,
    )
    app.state.internal_bridge_deps = deps
    app.add_middleware(TraceContextMiddleware)
    register_bridge_exception_handlers(app)
    app.include_router(internal_router)
    for subrouter in (*deps.extra_routers, *extra_routers):
        mount_internal_subrouter(app, subrouter)
    if deps.swarm_port is not None:
        mount_internal_subrouter(app, swarm_router)
    if deps.mailbox_port is not None:
        mount_internal_subrouter(app, mail_router)
    if deps.work_item_service is not None:
        mount_internal_subrouter(app, items_router)
    if deps.git_service is not None:
        mount_internal_subrouter(app, worktree_router)
    if deps.bot_offer_port is not None:
        mount_internal_subrouter(app, bot_offer_router)
    if deps.workbench_stage_service is not None:
        mount_internal_subrouter(app, workbench_router)
    if deps.github_service is not None:
        mount_internal_subrouter(app, github_router)
    if deps.computer_service is not None:
        mount_internal_subrouter(app, computer_router)
    return app


__all__ = [
    "bot_offer_router",
    "computer_router",
    "create_internal_bridge_app",
    "github_router",
    "internal_router",
    "items_router",
    "mail_router",
    "mount_internal_subrouter",
    "mount_swarm_internal_routers",
    "swarm_router",
    "workbench_router",
    "worktree_router",
]
