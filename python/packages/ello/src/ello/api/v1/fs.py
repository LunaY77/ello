# pyright: strict
"""安全本地目录浏览 FastAPI 路由（`GET /v1/fs/dirs`，严格遵守 A9 不暴露 Open in 远程命令执行接口）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query

from ello.api.deps import DirectoryBrowserDep, require_auth
from ello.services.workspace.dirs import DEFAULT_MAX_LIST_ENTRIES, DirectoryListing

router = APIRouter(prefix="/fs", tags=["fs"], dependencies=[Depends(require_auth)])


@router.get("/dirs", response_model=DirectoryListing)
async def list_directories(
    browser: DirectoryBrowserDep,
    path: Annotated[str | None, Query(description="待浏览路径，支持 ~ 展开，默认用户主目录")] = None,
    include_hidden: Annotated[bool, Query(description="是否包含以 . 开头的隐藏目录")] = False,
    limit: Annotated[int, Query(ge=1, le=DEFAULT_MAX_LIST_ENTRIES)] = DEFAULT_MAX_LIST_ENTRIES,
) -> DirectoryListing:
    """安全列举本机允许根目录下的子目录并并发标识 Git 仓库与 Worktree。"""
    return await browser.list_dirs(path, include_hidden=include_hidden, limit=limit)


__all__ = ["router"]
