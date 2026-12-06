# pyright: strict
"""工作区目录懒加载树、强 ETag 文件读写、安全 CRUD 与检索 HTTP 路由。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query, Response

from ello.api.deps import FileServiceDep, SearchServiceDep, require_auth, require_write_not_draining
from ello.schemas.workspace_files import (
    CreateDirRequest,
    CreateFileRequest,
    DirectoryCreateResponse,
    FileContentResponse,
    RenamePathRequest,
    RenamePathResponse,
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
from ello.services.workspace.search import (
    DEFAULT_SEARCH_LIMIT,
    MAX_SEARCH_LIMIT,
    MAX_SEARCH_QUERY_LENGTH,
)

router = APIRouter(
    tags=["workspace-files"],
    dependencies=[Depends(require_auth), Depends(require_write_not_draining)],
)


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
    q: Annotated[str, Query(max_length=MAX_SEARCH_QUERY_LENGTH)] = "",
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


@router.post("/worktrees/{worktree_id}/files", response_model=FileContentResponse, status_code=201)
async def create_worktree_file(
    worktree_id: str,
    payload: CreateFileRequest,
    file_service: FileServiceDep,
) -> FileContentResponse:
    """在 Worktree 内安全新建文件（硬阻断 `.git`/`.hg`/`.svn`/`.jj` 与越界路径）。"""
    return await file_service.create_file(
        worktree_id,
        payload.path,
        payload.content,
        create_parents=payload.create_parents,
    )


@router.post("/worktrees/{worktree_id}/dirs", response_model=DirectoryCreateResponse, status_code=201)
async def create_worktree_dir(
    worktree_id: str,
    payload: CreateDirRequest,
    file_service: FileServiceDep,
) -> DirectoryCreateResponse:
    """在 Worktree 内安全新建目录（硬阻断 `.git`/`.hg`/`.svn`/`.jj` 与越界路径）。"""
    return await file_service.create_dir(
        worktree_id,
        payload.path,
        parents=payload.parents,
    )


@router.post("/worktrees/{worktree_id}/files/rename", response_model=RenamePathResponse)
async def rename_worktree_path(
    worktree_id: str,
    payload: RenamePathRequest,
    file_service: FileServiceDep,
) -> RenamePathResponse:
    """双向边界与 VCS 校验后重命名或移动 Worktree 内文件/目录。"""
    return await file_service.rename_path(
        worktree_id,
        payload.src_path,
        payload.dst_path,
        overwrite=payload.overwrite,
    )


@router.delete("/worktrees/{worktree_id}/files", status_code=204)
async def delete_worktree_path(
    worktree_id: str,
    file_service: FileServiceDep,
    path: Annotated[str, Query(min_length=1)],
    recursive: Annotated[bool, Query()] = False,
    expected_etag: Annotated[str | None, Query()] = None,
) -> Response:
    """安全删除文件、软链或目录（禁删根目录、软链只 unlink 自身、文件强验 ETag、非空目录需 `recursive=true`）。"""
    await file_service.delete_path(
        worktree_id,
        path,
        recursive=recursive,
        expected_etag=expected_etag,
    )
    return Response(status_code=204)


__all__ = ["router"]
