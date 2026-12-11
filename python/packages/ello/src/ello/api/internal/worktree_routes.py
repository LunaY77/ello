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
    """内部 Bot 释放自身 Worktree 租约（并可选安全移除非主 Worktree）请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    delete_worktree: bool = False
    delete_branch: bool = False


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


def _assert_project_in_scope(scope: RunScopeDep, requested_project_id: str | None) -> str:
    """校验调用方 RunToken 绑定的项目边界，拒绝跨项目越权访问。"""
    if scope.project_id and requested_project_id is not None and requested_project_id != scope.project_id:
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "WORKTREE_SCOPE_FORBIDDEN",
            f"Run scope is bound to project '{scope.project_id}' and cannot access '{requested_project_id}'.",
        )
    resolved = requested_project_id or scope.project_id
    if not resolved:
        raise InternalBridgeHttpError(
            status.HTTP_400_BAD_REQUEST,
            "PROJECT_ID_REQUIRED",
            "project_id is required when run scope has no bound project.",
        )
    return resolved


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
    """列举指定项目下的 Worktree 及其活跃租约状态（单次批量查询零 N+1）。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    resolved_project = _assert_project_in_scope(scope, project_id)
    items, next_cursor, has_more = await service.list_worktrees(
        resolved_project,
        hide_bot_workspaces=hide_bot_workspaces,
        cursor=cursor,
        limit=limit,
    )
    leases_by_wt = await service.get_worktree_leases_batch([item.id for item in items])
    enriched: list[JsonValue] = []
    for item in items:
        wt_leases = leases_by_wt.get(item.id, [])
        first_lease = wt_leases[0] if wt_leases else None
        entry: dict[str, JsonValue] = dict(item.model_dump(mode="json"))
        entry["lease"] = (
            {
                "mode": first_lease.mode,
                "holder_dispatch_id": first_lease.holder_dispatch_id,
                "holder_session_id": first_lease.holder_session_id,
                "acquired_at": first_lease.acquired_at,
                "expires_at": first_lease.expires_at,
            }
            if first_lease is not None
            else None
        )
        entry["leases"] = [
            {
                "mode": lease.mode,
                "holder_dispatch_id": lease.holder_dispatch_id,
                "holder_session_id": lease.holder_session_id,
                "acquired_at": lease.acquired_at,
                "expires_at": lease.expires_at,
            }
            for lease in wt_leases
        ]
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
    resolved_project = _assert_project_in_scope(scope, body.project_id)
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
    """释放当前持有方的 Worktree 租约并可选安全清理非主 Worktree（严禁 Bot 越权或 force 强抢/强删）。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    wt = await service.get_worktree(body.worktree_id)
    if scope.project_id and wt.project_id != scope.project_id:
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "WORKTREE_SCOPE_FORBIDDEN",
            f"Worktree '{body.worktree_id}' belongs to project '{wt.project_id}', not '{scope.project_id}'.",
        )
    released = await service.release_worktree_lease(
        body.worktree_id,
        holder_dispatch_id=scope.dispatch_id,
        holder_session_id=scope.session_id,
        force=False,
    )
    deleted = False
    if body.delete_worktree:
        if not released and wt.owner_bot_id != scope.bot_id:
            raise InternalBridgeHttpError(
                status.HTTP_403_FORBIDDEN,
                "WORKTREE_SCOPE_FORBIDDEN",
                f"Bot '{scope.bot_id}' does not own or hold a lease on worktree '{body.worktree_id}'.",
            )
        await service.delete_worktree(
            body.worktree_id,
            force=False,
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
    """将归属当前 Bot 或当前持有租约的 Worktree 零中断移交至目标 Bot。"""
    assert_scope_headers_match(request, scope)
    service = _require_git_service(deps)
    wt = await service.get_worktree(body.worktree_id)
    if scope.project_id and wt.project_id != scope.project_id:
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "WORKTREE_SCOPE_FORBIDDEN",
            f"Worktree '{body.worktree_id}' belongs to project '{wt.project_id}', not '{scope.project_id}'.",
        )
    active_leases = await service.list_worktree_leases(body.worktree_id)
    holds_lease = any(
        (scope.dispatch_id is not None and lease.holder_dispatch_id == scope.dispatch_id)
        or (lease.holder_session_id == scope.session_id)
        for lease in active_leases
    )
    if wt.owner_bot_id != scope.bot_id and not holds_lease:
        raise InternalBridgeHttpError(
            status.HTTP_403_FORBIDDEN,
            "WORKTREE_SCOPE_FORBIDDEN",
            f"Bot '{scope.bot_id}' cannot hand over worktree '{body.worktree_id}' owned by '{wt.owner_bot_id}'.",
        )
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
