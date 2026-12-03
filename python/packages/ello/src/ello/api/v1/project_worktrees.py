# pyright: strict
"""项目嵌套子仓与项目级 Worktree 子路由（挂载于 `/v1/projects/{pid}/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Header, Query

from ello.api.deps import GitServiceDep, IdempotencyRepoDep
from ello.api.errors import request_payload_hash
from ello.schemas.projects import (
    GitWorktreeListResponse,
    ProjectReposResponse,
    WorktreeCreateRequest,
    WorktreeCreateResponse,
    WorktreeListResponse,
    WorktreePruneRequest,
    WorktreePruneResponse,
)

router = APIRouter()


@router.get("/{pid}/repos", response_model=ProjectReposResponse)
async def list_project_repos(pid: str, svc: GitServiceDep) -> ProjectReposResponse:
    """列出 Project 根仓与嵌套子仓的分支、远端与脏状态。"""
    project = await svc.get_project(pid)
    repos = await svc.list_project_repos(pid)
    return ProjectReposResponse(project_id=project.id, revision=project.revision, items=repos)


@router.post("/{pid}/repos/rescan", response_model=ProjectReposResponse)
async def rescan_project_repos(pid: str, svc: GitServiceDep) -> ProjectReposResponse:
    """重新递归扫描 Project 下的全部嵌套 Git 子仓并持久化 `nested_repos_json`。"""
    project, repos = await svc.rescan_project_repos(pid)
    return ProjectReposResponse(project_id=project.id, revision=project.revision, items=repos)


@router.get("/{pid}/worktrees", response_model=WorktreeListResponse)
async def list_project_worktrees(
    pid: str,
    svc: GitServiceDep,
    hide_bot_workspaces: Annotated[bool, Query()] = False,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> WorktreeListResponse:
    """游标分页列举 Project 下 Worktree，支持 `hide_bot_workspaces` 去重。"""
    items, next_cursor, has_more = await svc.list_worktrees(
        pid,
        hide_bot_workspaces=hide_bot_workspaces,
        cursor=cursor,
        limit=limit,
    )
    return WorktreeListResponse(items=items, next_cursor=next_cursor, has_more=has_more)


@router.post("/{pid}/worktrees", status_code=201, response_model=WorktreeCreateResponse)
async def create_project_worktree(
    pid: str,
    payload: WorktreeCreateRequest,
    svc: GitServiceDep,
    idem_repo: IdempotencyRepoDep,
    idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
) -> WorktreeCreateResponse:
    """为 Project 创建单仓或多仓协调 Git Worktree（支持 `Idempotency-Key` 幂等键）。"""
    route_key = f"/v1/projects/{pid}/worktrees"
    req_hash = request_payload_hash(payload)
    if idempotency_key:
        cached = await idem_repo.lookup(
            idem_key=idempotency_key,
            method="POST",
            route=route_key,
            request_hash=req_hash,
        )
        if cached is not None:
            return WorktreeCreateResponse.model_validate_json(cached.response_json)

    created = await svc.create_worktree(
        pid,
        branch=payload.branch,
        base_branch=payload.base_branch,
        create_branch=payload.create_branch,
        start_from_remote=payload.start_from_remote,
        repo_rel_paths=payload.repo_rel_paths,
        display_name=payload.display_name,
        emoji=payload.emoji,
        owner_bot_id=payload.owner_bot_id,
        parent_worktree_id=payload.parent_worktree_id,
    )
    resp = WorktreeCreateResponse(worktree=created[0], items=created)
    if idempotency_key:
        await idem_repo.insert(
            idem_key=idempotency_key,
            method="POST",
            route=route_key,
            request_hash=req_hash,
            status_code=201,
            response=resp.model_dump(mode="json"),
        )
    return resp


@router.get("/{pid}/worktrees/git", response_model=GitWorktreeListResponse)
async def list_git_worktrees(
    pid: str,
    svc: GitServiceDep,
    repo_rel_path: Annotated[str, Query()] = "",
) -> GitWorktreeListResponse:
    """执行 `git worktree list --porcelain` 返回仓库真实磁盘 Worktree 清单。"""
    items = await svc.list_git_worktrees(pid, repo_rel_path=repo_rel_path)
    return GitWorktreeListResponse(project_id=pid, repo_rel_path=repo_rel_path, items=items)


@router.post("/{pid}/worktrees/prune", response_model=WorktreePruneResponse)
async def prune_project_worktrees(
    pid: str,
    svc: GitServiceDep,
    payload: WorktreePruneRequest | None = None,
) -> WorktreePruneResponse:
    """执行 `git worktree prune` 清理已失效 Worktree 管理元数据。"""
    rel = payload.repo_rel_path if payload is not None else None
    pruned = await svc.prune_worktrees(pid, repo_rel_path=rel)
    return WorktreePruneResponse(project_id=pid, pruned_repos=pruned)


__all__ = ["router"]
