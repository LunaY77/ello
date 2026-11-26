"""HTTP API v1 路由聚合。"""

from fastapi import APIRouter

from .activity import router as activity_router
from .approvals import router as approvals_router
from .delegations import router as delegations_router
from .memory import router as memory_router
from .sessions import router as sessions_router
from .system import router as system_router

v1_router = APIRouter(prefix="/v1")
v1_router.include_router(system_router)
v1_router.include_router(sessions_router)
v1_router.include_router(activity_router)
v1_router.include_router(approvals_router)
v1_router.include_router(delegations_router)
v1_router.include_router(memory_router)

__all__ = ["v1_router"]
