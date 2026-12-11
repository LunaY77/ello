# pyright: strict
"""Internal Agent Bridge Worktree 路由（`/internal/v1/worktree/*`：创建、列举、释放租约与零中断移交）。"""

from __future__ import annotations

from typing import Annotated, Literal

from fastapi import APIRouter, Query, Request, status
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models.enums import WorktreeLeaseMode
from ello.services.workspace.git.models import HandoverHarnessPolicy
from ello.services.workspace.git.service import GitService

from .deps import (
    InternalBridgeHttpError,
    InternalDepsDep,
    RunScopeDep,
    assert_scope_headers_match,
)

router = APIRouter(prefix="/worktree", tags=["internal-worktree"])


class InternalCreateWorktreeRequest(BaseModel):
    """内部 Bot 创建隔离 Git Worktree 请求体（可选同时申请租约）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str | None = Field(default=None, min_length=1)
    branch: str = Field(min_length=1, max_length=256)
    base_branch: str | None = Field(default=None, max_length=256)
    create_branch: bool = True
    start_from_remote: bool = False
    repo_rel_paths: tuple[str, ...] | None = None
    display_name: str | None = Field(default=None, max_length=200)
    parent_worktree_id: str | None = None
    acquire_lease: bool = True
    lease_mode: WorktreeLeaseMode = "exclusive"


class InternalReleaseWorktreeRequest(BaseModel):
    """内部 Bot 释放 Worktree 租约（并可选移除磁盘 Worktree）请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    delete_worktree: bool = False
    delete_branch: bool = False
    force: bool = False


class InternalHandoverWorktreeRequest(BaseModel):
    """内部 Bot 移交 Worktree 给另一 Bot 请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    target_bot_id: str = Field(min_length=1)
    instruction: str | None = Field(default=None, max_length=4000)
    harness_policy: HandoverHarnessPolicy = "keep_current"
    expected_revision: int | None = Field(default=None, ge=1)


class InternalWorktreeResponse(BaseModel):
    """统一 Worktree 内部路由响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: Literal[True] = True
    data: dict[str, JsonValue]


def _require_git_service(deps: InternalDepsDep) -> GitService:
    service = deps.git_service
    if service is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "WORKTREE_SERVICE_UNAVAILABLE",
            "GitService is not configured on internal bridge.",
            retryable=True,
        )
    return service


@router.get("", response_model=InternalWorktreeResponse)
async def internal_list_worktrees(
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
    project_id: Annotated[str | None, Query()] = None,
    hide_bot_workspaces: Annotated[bool, Query()] = False,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> InternalWorktreeResponse:
    """列举指定项目下的 Worktree 及其活跃租约状态。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    resolved_project = project_id or scope.project_id
    if not resolved_project:
        raise InternalBridgeHttpError(
            status.HTTP_400_BAD_REQUEST,
            "PROJECT_ID_REQUIRED",
            "project_id is required when run scope has no bound project.",
        )
    items, next_cursor, has_more = await service.list_worktrees(
        resolved_project,
        hide_bot_workspaces=hide_bot_workspaces,
        cursor=cursor,
        limit=limit,
    )
    enriched: list[JsonValue] = []
    for item in items:
        lease = await service.get_worktree_lease(item.id)
        entry: dict[str, JsonValue] = dict(item.model_dump(mode="json"))
        entry["lease"] = (
            {
                "mode": lease.mode,
                "holder_dispatch_id": lease.holder_dispatch_id,
                "holder_session_id": lease.holder_session_id,
                "acquired_at": lease.acquired_at,
                "expires_at": lease.expires_at,
            }
            if lease is not None
            else None
        )
        enriched.append(entry)
    return InternalWorktreeResponse(
        data={
            "project_id": resolved_project,
            "items": enriched,
            "next_cursor": next_cursor,
            "has_more": has_more,
        }
    )


@router.post("/create", response_model=InternalWorktreeResponse, status_code=201)
async def internal_create_worktree(
    body: InternalCreateWorktreeRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalWorktreeResponse:
    """创建隔离 Git Worktree 并按需自动绑定排他/共享只读租约。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    resolved_project = body.project_id or scope.project_id
    if not resolved_project:
        raise InternalBridgeHttpError(
            status.HTTP_400_BAD_REQUEST,
            "PROJECT_ID_REQUIRED",
            "project_id is required when run scope has no bound project.",
        )
    created = await service.create_worktree(
        resolved_project,
        branch=body.branch,
        base_branch=body.base_branch,
        create_branch=body.create_branch,
        start_from_remote=body.start_from_remote,
        repo_rel_paths=body.repo_rel_paths,
        display_name=body.display_name,
        owner_bot_id=scope.bot_id,
        parent_worktree_id=body.parent_worktree_id,
    )
    leased_ids: list[JsonValue] = []
    if body.acquire_lease:
        for info in created:
            await service.acquire_worktree_lease(
                info.id,
                holder_dispatch_id=scope.dispatch_id,
                holder_session_id=scope.session_id,
                mode=body.lease_mode,
            )
            leased_ids.append(info.id)
    return InternalWorktreeResponse(
        data={
            "worktrees": [dict(info.model_dump(mode="json")) for info in created],
            "leased_worktree_ids": leased_ids,
            "lease_mode": body.lease_mode if body.acquire_lease else None,
        }
    )


@router.post("/release", response_model=InternalWorktreeResponse)
async def internal_release_worktree(
    body: InternalReleaseWorktreeRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalWorktreeResponse:
    """释放当前持有方的 Worktree 租约，并可选安全清理非主 Worktree。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    released = await service.release_worktree_lease(
        body.worktree_id,
        holder_dispatch_id=scope.dispatch_id,
        holder_session_id=scope.session_id,
        force=body.force,
    )
    deleted = False
    if body.delete_worktree:
        await service.delete_worktree(
            body.worktree_id,
            force=body.force,
            delete_branch=body.delete_branch,
        )
        deleted = True
    return InternalWorktreeResponse(
        data={
            "worktree_id": body.worktree_id,
            "lease_released": released,
            "worktree_deleted": deleted,
        }
    )


@router.post("/handover", response_model=InternalWorktreeResponse)
async def internal_handover_worktree(
    body: InternalHandoverWorktreeRequest,
    request: Request,
    scope: RunScopeDep,
    deps: InternalDepsDep,
) -> InternalWorktreeResponse:
    """将 Worktree 及其活跃上下文零中断移交至目标 Bot。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    result = await service.handover_worktree(
        body.worktree_id,
        target_bot_id=body.target_bot_id,
        instruction=body.instruction,
        harness_policy=body.harness_policy,
        expected_revision=body.expected_revision,
    )
    return InternalWorktreeResponse(data=dict(result.model_dump(mode="json")))


__all__ = [
    "InternalCreateWorktreeRequest",
    "InternalHandoverWorktreeRequest",
    "InternalReleaseWorktreeRequest",
    "InternalWorktreeResponse",
    "router",
]
