# pyright: strict
"""工作区目录懒加载树、强 ETag 文件读写与检索 HTTP 路由（`/v1/worktrees/{wid}/{tree,files/content,search}`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query

from ello.api.deps import FileServiceDep, SearchServiceDep, require_auth
from ello.schemas.workspace_files import (
    FileContentResponse,
    SearchMode,
    SearchResponse,
    TreeResponse,
    WriteFileContentRequest,
)
from ello.services.workspace.files import (
    DEFAULT_MAX_TREE_ENTRIES,
    DEFAULT_TREE_DEPTH,
    MAX_TREE_DEPTH,
    MAX_TREE_ENTRIES,
)
from ello.services.workspace.search import DEFAULT_SEARCH_LIMIT, MAX_SEARCH_LIMIT

router = APIRouter(tags=["workspace-files"], dependencies=[Depends(require_auth)])


@router.get("/worktrees/{worktree_id}/tree", response_model=TreeResponse)
async def get_worktree_tree(
    worktree_id: str,
    file_service: FileServiceDep,
    path: Annotated[str, Query()] = "",
    depth: Annotated[int, Query(ge=1, le=MAX_TREE_DEPTH)] = DEFAULT_TREE_DEPTH,
    include_ignored: Annotated[bool, Query()] = False,
    max_entries: Annotated[int, Query(ge=1, le=MAX_TREE_ENTRIES)] = DEFAULT_MAX_TREE_ENTRIES,
) -> TreeResponse:
    """懒加载指定 Worktree 的目录树（尊重 `.gitignore` 与真实路径边界）。"""
    return await file_service.get_tree(
        worktree_id,
        path=path,
        depth=depth,
        include_ignored=include_ignored,
        max_entries=max_entries,
    )


@router.get("/worktrees/{worktree_id}/search", response_model=SearchResponse)
async def search_worktree(
    worktree_id: str,
    search_service: SearchServiceDep,
    mode: Annotated[SearchMode, Query()] = "contents",
    q: Annotated[str, Query()] = "",
    case_sensitive: Annotated[bool, Query()] = False,
    whole_word: Annotated[bool, Query()] = False,
    limit: Annotated[int, Query(ge=1, le=MAX_SEARCH_LIMIT)] = DEFAULT_SEARCH_LIMIT,
) -> SearchResponse:
    """在指定 Worktree 内执行 `names` 或 `contents` 检索（支持 `rg` 与纯 Python 扫描）。"""
    return await search_service.search(
        worktree_id,
        mode=mode,
        query=q,
        case_sensitive=case_sensitive,
        whole_word=whole_word,
        limit=limit,
    )


@router.get("/worktrees/{worktree_id}/files/content", response_model=FileContentResponse)
async def read_worktree_file(
    worktree_id: str,
    file_service: FileServiceDep,
    path: Annotated[str, Query(min_length=1)],
    allow_truncated: Annotated[bool, Query()] = False,
) -> FileContentResponse:
    """读取单文件内容、强 ETag、语言标识与二进制标记（超 2MB 默认返回 413）。"""
    return await file_service.read_file(worktree_id, path, allow_truncated=allow_truncated)


@router.put("/worktrees/{worktree_id}/files/content", response_model=FileContentResponse)
async def write_worktree_file(
    worktree_id: str,
    payload: WriteFileContentRequest,
    file_service: FileServiceDep,
) -> FileContentResponse:
    """校验 `expected_etag` 并原子写入单文件（冲突返回 409 `ETAG_CONFLICT`）。"""
    return await file_service.write_file(
        worktree_id,
        payload.path,
        payload.content,
        expected_etag=payload.expected_etag,
    )


__all__ = ["router"]
