# pyright: strict
"""Ello 控制面 HTTP/SSE/WebSocket 公开路由聚合（统一挂载于 `/v1`）。"""

from __future__ import annotations

from fastapi import APIRouter

from .bootstrap import router as bootstrap_router
from .bot_folders import router as bot_folders_router
from .bots import router as bots_router
from .browser import router as browser_router
from .comments import router as comments_router
from .connectors import router as connectors_router
from .connectors import webhook_router as connectors_webhook_router
from .devices import router as devices_router
from .events import router as events_router
from .fs import router as fs_router
from .harnesses import router as harnesses_router
from .host_artifacts import router as host_artifacts_router
from .inbox import router as inbox_router
from .items import router as items_router
from .memory import router as memory_router
from .observability import router as observability_router
from .pairing import router as pairing_router
from .projects import router as projects_router
from .sessions import router as sessions_router
from .settings import router as settings_router
from .skills import router as skills_router
from .swarm import router as swarm_router
from .terminals import router as terminals_router
from .usage import router as usage_router
from .workbench import router as workbench_router
from .workflows import router as workflows_router
from .workspace_files import router as workspace_files_router
from .worktrees import router as worktrees_router

v1_router = APIRouter(prefix="/v1")
v1_router.include_router(bootstrap_router)
v1_router.include_router(pairing_router)
v1_router.include_router(devices_router)
v1_router.include_router(usage_router)
v1_router.include_router(settings_router)
v1_router.include_router(events_router)
v1_router.include_router(bots_router)
v1_router.include_router(bot_folders_router)
v1_router.include_router(memory_router)
v1_router.include_router(projects_router)
v1_router.include_router(worktrees_router)
v1_router.include_router(fs_router)
v1_router.include_router(workspace_files_router)
v1_router.include_router(comments_router)
v1_router.include_router(terminals_router)
v1_router.include_router(sessions_router)
v1_router.include_router(inbox_router)
v1_router.include_router(items_router)
v1_router.include_router(harnesses_router)
v1_router.include_router(skills_router)
v1_router.include_router(connectors_router)
v1_router.include_router(connectors_webhook_router)
v1_router.include_router(workflows_router)
v1_router.include_router(browser_router)
v1_router.include_router(host_artifacts_router)
v1_router.include_router(workbench_router)
v1_router.include_router(swarm_router)
v1_router.include_router(observability_router)

__all__ = ["v1_router"]
