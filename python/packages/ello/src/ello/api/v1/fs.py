# pyright: strict
"""安全本地目录浏览 FastAPI 路由（`GET /v1/fs/dirs`，严格遵守 A9 不暴露 Open in 远程命令执行接口）。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Annotated

from fastapi import APIRouter, Depends, Query, Request, params

from ello.api.deps import require_auth
from ello.api.errors import WorkspaceRoute, register_workspace_exception_handlers
from ello.services.workspace._common import WorkspaceServiceUnavailableError
from ello.services.workspace.dirs import DEFAULT_MAX_LIST_ENTRIES, DirectoryBrowser, DirectoryListing


def _resolve_browser(request: Request, injected: DirectoryBrowser | None) -> DirectoryBrowser:
    if injected is not None:
        return injected
    candidate = getattr(request.app.state, "directory_browser", None)
    if isinstance(candidate, DirectoryBrowser):
        return candidate
    raise WorkspaceServiceUnavailableError("DirectoryBrowser is not configured on app.state.")


def create_fs_router(
    *,
    browser: DirectoryBrowser | None = None,
    prefix: str = "/fs",
    dependencies: Sequence[params.Depends] | None = None,
) -> APIRouter:
    """构造本地安全目录浏览路由工厂（支持依赖注入与自定义鉴权依赖）。"""
    api_router = APIRouter(
        prefix=prefix,
        tags=["fs"],
        dependencies=list(dependencies) if dependencies is not None else None,
        route_class=WorkspaceRoute,
    )

    @api_router.get("/dirs", response_model=DirectoryListing)
    async def list_directories(
        request: Request,
        path: Annotated[str | None, Query(description="待浏览路径，支持 ~ 展开，默认用户主目录")] = None,
        include_hidden: Annotated[bool, Query(description="是否包含以 . 开头的隐藏目录")] = False,
        limit: Annotated[int, Query(ge=1, le=DEFAULT_MAX_LIST_ENTRIES)] = DEFAULT_MAX_LIST_ENTRIES,
    ) -> DirectoryListing:
        """安全列举本机允许根目录下的子目录并并发标识 Git 仓库与 Worktree。"""
        svc = _resolve_browser(request, browser)
        return await svc.list_dirs(path, include_hidden=include_hidden, limit=limit)

    return api_router


router = create_fs_router(dependencies=[Depends(require_auth)])

__all__ = [
    "create_fs_router",
    "register_workspace_exception_handlers",
    "router",
]
