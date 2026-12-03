# pyright: strict
"""Worktree 生命周期、5 维 Git Status/Diff、Commit/Merge/Checkpoint 与 PR 查询 FastAPI 路由。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Annotated, Self

from fastapi import APIRouter, Depends, Query, Request, Response, params
from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

from ello.api.deps import require_auth
from ello.api.errors import WorkspaceRoute, register_workspace_exception_handlers
from ello.models.enums import KanbanStatus
from ello.services.workspace._common import WorkspaceServiceUnavailableError
from ello.services.workspace.git import (
    GitCheckpointRestoreResult,
    GitCheckpointResult,
    GitCommitResult,
    GitDiffResult,
    GitMergeResult,
    GitPushResult,
    GitService,
    GitStatusResult,
    HandoverHarnessPolicy,
    LinkedRef,
    MergeStrategy,
    WorktreeHandoverResult,
    WorktreeInfo,
)
from ello.services.workspace.pr import PrListResult, PrService
from ello.services.workspace.repository import UNSET


class WorktreePatchRequest(BaseModel):
    """按乐观锁 `expected_revision` 更新 Worktree 元数据的严格 PATCH 请求体。"""

    model_config = ConfigDict(extra="forbid")

    expected_revision: int = Field(ge=1)
    display_name: str | None = None
    emoji: str | None = None
    kanban_status: KanbanStatus | None = None
    notes_md: str | None = None
    notes: str | None = None
    pr_url: str | None = None
    linked_refs: list[LinkedRef] | None = None
    parent_worktree_id: str | None = None

    @field_validator("pr_url")
    @classmethod
    def _validate_pr_url(cls, value: str | None) -> str | None:
        if value is None:
            return None
        cleaned = value.strip()
        if cleaned and not cleaned.startswith(("https://", "http://")):
            raise ValueError("pr_url must start with http:// or https://.")
        return cleaned or None

    @model_validator(mode="after")
    def _check_notes_alias(self) -> Self:
        fields = self.model_fields_set
        if "notes_md" in fields and "notes" in fields and self.notes_md != self.notes:
            raise ValueError("Provide either 'notes_md' or 'notes', not conflicting values for both.")
        return self


class WorktreeRevisionRequest(BaseModel):
    """休眠/唤醒等状态切换接口的可选乐观锁请求体。"""

    model_config = ConfigDict(extra="forbid")

    expected_revision: int | None = Field(default=None, ge=1)


class WorktreeHandoverRequest(BaseModel):
    """零中断将 Worktree 及活跃会话移交指定 Bot 的请求体。"""

    model_config = ConfigDict(extra="forbid")

    target_bot_id: str = Field(min_length=1)
    instruction: str | None = None
    harness_policy: HandoverHarnessPolicy = "keep_current"
    expected_revision: int | None = Field(default=None, ge=1)

    @field_validator("target_bot_id")
    @classmethod
    def _validate_bot_id(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("target_bot_id must not be blank.")
        return cleaned


class GitStageRequest(BaseModel):
    """Git 暂存或取消暂存请求体。"""

    model_config = ConfigDict(extra="forbid")

    paths: list[str] | None = None
    all_files: bool = False
    repo_path: str | None = None

    @model_validator(mode="after")
    def _validate_selection(self) -> Self:
        if not self.all_files and not self.paths:
            raise ValueError("Either 'all_files=true' or non-empty 'paths' is required.")
        return self


class GitCommitRequest(BaseModel):
    """Git 提交请求体（默认 `strip_agent_coauthors=true` 自动剥离 AI 署名行）。"""

    model_config = ConfigDict(extra="forbid")

    message: str = Field(min_length=1)
    strip_agent_coauthors: bool = True
    amend: bool = False
    allow_empty: bool = False
    repo_path: str | None = None

    @field_validator("message")
    @classmethod
    def _validate_message(cls, value: str) -> str:
        if not value.strip():
            raise ValueError("Commit message must not be blank.")
        return value


class GitMergeRequest(BaseModel):
    """Git 合并或 Squash 请求体（默认 `strip_agent_coauthors=true`）。"""

    model_config = ConfigDict(extra="forbid")

    source_branch: str = Field(min_length=1)
    strategy: MergeStrategy = "merge"
    message: str | None = None
    strip_agent_coauthors: bool = True
    no_ff: bool = False
    repo_path: str | None = None

    @field_validator("source_branch")
    @classmethod
    def _validate_source_branch(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("source_branch must not be blank.")
        return cleaned


class GitPushRequest(BaseModel):
    """显式 Git Push 请求体。"""

    model_config = ConfigDict(extra="forbid")

    remote: str = Field(default="origin", min_length=1)
    branch: str | None = None
    set_upstream: bool = False
    force_with_lease: bool = False
    repo_path: str | None = None


class GitCheckpointCreateRequest(BaseModel):
    """创建轻量非侵入 `git stash create` Checkpoint 的请求体。"""

    model_config = ConfigDict(extra="forbid")

    message: str = Field(default="ello-checkpoint", min_length=1)
    repo_path: str | None = None


class GitCheckpointRestoreRequest(BaseModel):
    """回滚工作区至指定 Checkpoint 的请求体（支撑 D4 `revert_files=true`）。"""

    model_config = ConfigDict(extra="forbid")

    checkpoint_ref: str = Field(min_length=1)
    create_backup: bool = True
    clean_untracked: bool = False
    repo_path: str | None = None

    @field_validator("checkpoint_ref")
    @classmethod
    def _validate_ref(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("checkpoint_ref must not be blank.")
        return cleaned


def _resolve_git_service(request: Request, injected: GitService | None) -> GitService:
    if injected is not None:
        return injected
    candidate = getattr(request.app.state, "git_service", None)
    if isinstance(candidate, GitService):
        return candidate
    raise WorkspaceServiceUnavailableError("GitService is not configured on app.state.")


def _resolve_pr_service(request: Request, injected: PrService | None) -> PrService:
    if injected is not None:
        return injected
    candidate = getattr(request.app.state, "pr_service", None)
    if isinstance(candidate, PrService):
        return candidate
    raise WorkspaceServiceUnavailableError("PrService is not configured on app.state.")


def _register_worktree_lifecycle_routes(
    api_router: APIRouter,
    *,
    git_service: GitService | None,
) -> None:
    @api_router.get("/{wid}", response_model=WorktreeInfo)
    async def get_worktree(request: Request, wid: str) -> WorktreeInfo:
        """获取单个 Worktree 详情。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.get_worktree(wid)

    @api_router.patch("/{wid}", response_model=WorktreeInfo)
    async def patch_worktree(
        request: Request,
        wid: str,
        payload: WorktreePatchRequest,
    ) -> WorktreeInfo:
        """按乐观锁 `expected_revision` 更新 Worktree 元数据（display_name/emoji/pr_url/notes/kanban_status）。"""
        svc = _resolve_git_service(request, git_service)
        fields = payload.model_fields_set
        notes_value = UNSET
        if "notes_md" in fields:
            notes_value = payload.notes_md or ""
        elif "notes" in fields:
            notes_value = payload.notes or ""

        return await svc.update_worktree(
            wid,
            expected_revision=payload.expected_revision,
            display_name=payload.display_name if "display_name" in fields else UNSET,
            emoji=payload.emoji if "emoji" in fields else UNSET,
            kanban_status=(
                payload.kanban_status if ("kanban_status" in fields and payload.kanban_status is not None) else UNSET
            ),
            notes_md=notes_value,
            pr_url=payload.pr_url if "pr_url" in fields else UNSET,
            linked_refs=(
                payload.linked_refs if ("linked_refs" in fields and payload.linked_refs is not None) else UNSET
            ),
            parent_worktree_id=payload.parent_worktree_id if "parent_worktree_id" in fields else UNSET,
        )

    @api_router.delete("/{wid}", status_code=204)
    async def delete_worktree(
        request: Request,
        wid: str,
        force: Annotated[bool, Query()] = False,
        delete_branch: Annotated[bool, Query()] = False,
    ) -> Response:
        """删除非主 Git Worktree；存在未提交改动时返回 409 `WORKTREE_DIRTY`（除非 `force=true`）。"""
        svc = _resolve_git_service(request, git_service)
        await svc.delete_worktree(wid, force=force, delete_branch=delete_branch)
        return Response(status_code=204)

    @api_router.post("/{wid}/sleep", response_model=WorktreeInfo)
    async def sleep_worktree(
        request: Request,
        wid: str,
        payload: WorktreeRevisionRequest | None = None,
    ) -> WorktreeInfo:
        """休眠指定 Worktree（触发资源回收钩子并保留磁盘目录）。"""
        svc = _resolve_git_service(request, git_service)
        expected_rev = payload.expected_revision if payload is not None else None
        return await svc.sleep_worktree(wid, expected_revision=expected_rev)

    @api_router.post("/{wid}/wake", response_model=WorktreeInfo)
    async def wake_worktree(
        request: Request,
        wid: str,
        payload: WorktreeRevisionRequest | None = None,
    ) -> WorktreeInfo:
        """唤醒指定 Worktree。"""
        svc = _resolve_git_service(request, git_service)
        expected_rev = payload.expected_revision if payload is not None else None
        return await svc.wake_worktree(wid, expected_revision=expected_rev)

    @api_router.post("/{wid}/handover", response_model=WorktreeHandoverResult)
    async def handover_worktree(
        request: Request,
        wid: str,
        payload: WorktreeHandoverRequest,
    ) -> WorktreeHandoverResult:
        """零中断将 Worktree 及其活跃会话移交目标 Bot。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.handover_worktree(
            wid,
            target_bot_id=payload.target_bot_id,
            instruction=payload.instruction,
            harness_policy=payload.harness_policy,
            expected_revision=payload.expected_revision,
        )


def _register_worktree_git_read_and_write_routes(
    api_router: APIRouter,
    *,
    git_service: GitService | None,
) -> None:
    @api_router.get("/{wid}/git/status", response_model=GitStatusResult)
    async def get_git_status(
        request: Request,
        wid: str,
        repo_path: Annotated[str | None, Query()] = None,
    ) -> GitStatusResult:
        """返回 `git status --porcelain=v2 --branch` 结构化工作区状态。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.get_status(wid, repo_path=repo_path)

    @api_router.get("/{wid}/git/diff", response_model=GitDiffResult)
    async def get_git_diff(
        request: Request,
        wid: str,
        scope: Annotated[str, Query()] = "uncommitted",
        repo_path: Annotated[str | None, Query()] = None,
        base_ref: Annotated[str | None, Query()] = None,
        exclude_tests: Annotated[bool, Query()] = False,
        path: Annotated[str | None, Query()] = None,
        include_hunks: Annotated[bool, Query()] = False,
    ) -> GitDiffResult:
        """返回 5 维作用域结构化 Diff（`branch | uncommitted | latest_turn | turn:{id} | commit:{sha}`）。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.get_diff(
            wid,
            scope=scope,
            repo_path=repo_path,
            base_ref=base_ref,
            exclude_tests=exclude_tests,
            path=path,
            include_hunks=include_hunks,
        )

    @api_router.post("/{wid}/git/stage", response_model=GitStatusResult)
    async def git_stage(
        request: Request,
        wid: str,
        payload: GitStageRequest,
    ) -> GitStatusResult:
        """暂存指定文件或全部改动。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.stage_files(
            wid,
            paths=payload.paths,
            all_files=payload.all_files,
            repo_path=payload.repo_path,
        )

    @api_router.post("/{wid}/git/unstage", response_model=GitStatusResult)
    async def git_unstage(
        request: Request,
        wid: str,
        payload: GitStageRequest,
    ) -> GitStatusResult:
        """取消暂存指定文件或全部改动。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.unstage_files(
            wid,
            paths=payload.paths,
            all_files=payload.all_files,
            repo_path=payload.repo_path,
        )

    @api_router.post("/{wid}/git/commit", response_model=GitCommitResult)
    async def git_commit(
        request: Request,
        wid: str,
        payload: GitCommitRequest,
    ) -> GitCommitResult:
        """提交暂存改动（默认自动剥离 AI `Co-Authored-By:` 署名行）。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.commit(
            wid,
            message=payload.message,
            strip_agent_coauthors=payload.strip_agent_coauthors,
            amend=payload.amend,
            allow_empty=payload.allow_empty,
            repo_path=payload.repo_path,
        )

    @api_router.post("/{wid}/git/merge", response_model=GitMergeResult)
    async def git_merge(
        request: Request,
        wid: str,
        payload: GitMergeRequest,
    ) -> GitMergeResult:
        """合并或 Squash 目标分支（默认自动剥离 AI `Co-Authored-By:` 署名行）。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.merge(
            wid,
            source_branch=payload.source_branch,
            strategy=payload.strategy,
            message=payload.message,
            strip_agent_coauthors=payload.strip_agent_coauthors,
            no_ff=payload.no_ff,
            repo_path=payload.repo_path,
        )


def _register_worktree_checkpoint_and_pr_routes(
    api_router: APIRouter,
    *,
    git_service: GitService | None,
    pr_service: PrService | None,
) -> None:
    @api_router.post("/{wid}/git/push", response_model=GitPushResult)
    async def git_push(
        request: Request,
        wid: str,
        payload: GitPushRequest | None = None,
    ) -> GitPushResult:
        """显式触发 `git push`。"""
        svc = _resolve_git_service(request, git_service)
        body = payload or GitPushRequest()
        return await svc.push(
            wid,
            remote=body.remote,
            branch=body.branch,
            set_upstream=body.set_upstream,
            force_with_lease=body.force_with_lease,
            repo_path=body.repo_path,
        )

    @api_router.post("/{wid}/git/checkpoints", status_code=201, response_model=GitCheckpointResult)
    async def git_create_checkpoint(
        request: Request,
        wid: str,
        payload: GitCheckpointCreateRequest | None = None,
    ) -> GitCheckpointResult:
        """基于 `git stash create` 创建非侵入轻量轮次快照（不污染分支历史）。"""
        svc = _resolve_git_service(request, git_service)
        body = payload or GitCheckpointCreateRequest()
        return await svc.create_checkpoint(wid, message=body.message, repo_path=body.repo_path)

    @api_router.post("/{wid}/git/restore", response_model=GitCheckpointRestoreResult)
    async def git_restore_checkpoint(
        request: Request,
        wid: str,
        payload: GitCheckpointRestoreRequest,
    ) -> GitCheckpointRestoreResult:
        """将工作区恢复至指定 Checkpoint（支持 D4 `revert_files=true` 并自动留存回滚前备份）。"""
        svc = _resolve_git_service(request, git_service)
        return await svc.restore_checkpoint(
            wid,
            checkpoint_ref=payload.checkpoint_ref,
            create_backup=payload.create_backup,
            clean_untracked=payload.clean_untracked,
            repo_path=payload.repo_path,
        )

    @api_router.get("/{wid}/prs", response_model=PrListResult)
    async def list_worktree_prs(
        request: Request,
        wid: str,
        repo_path: Annotated[str | None, Query()] = None,
        refresh: Annotated[bool, Query()] = False,
    ) -> PrListResult:
        """查询关联 PR 与 CI Checks 状态（60s TTL 缓存 + 优雅降级，永不 500）。"""
        svc = _resolve_pr_service(request, pr_service)
        return await svc.list_prs(wid, repo_path=repo_path, refresh=refresh)


def create_worktrees_router(
    *,
    git_service: GitService | None = None,
    pr_service: PrService | None = None,
    prefix: str = "/worktrees",
    dependencies: Sequence[params.Depends] | None = None,
) -> APIRouter:
    """构造 Worktree 元数据、休眠/移交、5 维 Git Status/Diff、Commit/Merge/Checkpoint 与 PR 查询路由。"""
    api_router = APIRouter(
        prefix=prefix,
        tags=["worktrees"],
        dependencies=list(dependencies) if dependencies is not None else None,
        route_class=WorkspaceRoute,
    )
    _register_worktree_lifecycle_routes(api_router, git_service=git_service)
    _register_worktree_git_read_and_write_routes(api_router, git_service=git_service)
    _register_worktree_checkpoint_and_pr_routes(api_router, git_service=git_service, pr_service=pr_service)
    return api_router


router = create_worktrees_router(dependencies=[Depends(require_auth)])

__all__ = [
    "GitCheckpointCreateRequest",
    "GitCheckpointRestoreRequest",
    "GitCommitRequest",
    "GitMergeRequest",
    "GitPushRequest",
    "GitStageRequest",
    "WorktreeHandoverRequest",
    "WorktreePatchRequest",
    "WorktreeRevisionRequest",
    "create_worktrees_router",
    "register_workspace_exception_handlers",
    "router",
]
