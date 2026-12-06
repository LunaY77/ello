# pyright: strict
"""Worktree 生命周期、5 维 Git Status/Diff、Commit/Merge/Checkpoint 与 PR 查询 FastAPI 路由。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query, Response

from ello.api.deps import GitServiceDep, PrServiceDep, require_auth
from ello.schemas.worktrees import (
    GitCheckpointCreateRequest,
    GitCheckpointRestoreRequest,
    GitCheckpointRestoreResult,
    GitCheckpointResult,
    GitCommitMessageDraftRequest,
    GitCommitMessageDraftResult,
    GitCommitRequest,
    GitCommitResult,
    GitDiffResult,
    GitDiscardRequest,
    GitDiscardResult,
    GitHunkPatchRequest,
    GitMergeRequest,
    GitMergeResult,
    GitPushRequest,
    GitPushResult,
    GitStageRequest,
    GitStatusResult,
    PrListResult,
    WorktreeHandoverRequest,
    WorktreeHandoverResult,
    WorktreeInfo,
    WorktreePatchRequest,
    WorktreeRevisionRequest,
)
from ello.services.workspace.repository import UNSET

router = APIRouter(prefix="/worktrees", tags=["worktrees"], dependencies=[Depends(require_auth)])


@router.get("/{wid}", response_model=WorktreeInfo)
async def get_worktree(wid: str, svc: GitServiceDep) -> WorktreeInfo:
    """获取单个 Worktree 详情。"""
    return await svc.get_worktree(wid)


@router.patch("/{wid}", response_model=WorktreeInfo)
async def patch_worktree(wid: str, payload: WorktreePatchRequest, svc: GitServiceDep) -> WorktreeInfo:
    """按乐观锁 `expected_revision` 更新 Worktree 元数据（display_name/emoji/pr_url/notes/kanban_status）。"""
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
        linked_refs=(payload.linked_refs if ("linked_refs" in fields and payload.linked_refs is not None) else UNSET),
        parent_worktree_id=payload.parent_worktree_id if "parent_worktree_id" in fields else UNSET,
    )


@router.delete("/{wid}", status_code=204)
async def delete_worktree(
    wid: str,
    svc: GitServiceDep,
    force: Annotated[bool, Query()] = False,
    delete_branch: Annotated[bool, Query()] = False,
) -> Response:
    """删除非主 Git Worktree；存在未提交改动时返回 409 `WORKTREE_DIRTY`（除非 `force=true`）。"""
    await svc.delete_worktree(wid, force=force, delete_branch=delete_branch)
    return Response(status_code=204)


@router.post("/{wid}/sleep", response_model=WorktreeInfo)
async def sleep_worktree(
    wid: str,
    svc: GitServiceDep,
    payload: WorktreeRevisionRequest | None = None,
) -> WorktreeInfo:
    """休眠指定 Worktree（触发资源回收钩子并保留磁盘目录）。"""
    expected_rev = payload.expected_revision if payload is not None else None
    return await svc.sleep_worktree(wid, expected_revision=expected_rev)


@router.post("/{wid}/wake", response_model=WorktreeInfo)
async def wake_worktree(
    wid: str,
    svc: GitServiceDep,
    payload: WorktreeRevisionRequest | None = None,
) -> WorktreeInfo:
    """唤醒指定 Worktree。"""
    expected_rev = payload.expected_revision if payload is not None else None
    return await svc.wake_worktree(wid, expected_revision=expected_rev)


@router.post("/{wid}/handover", response_model=WorktreeHandoverResult)
async def handover_worktree(
    wid: str,
    payload: WorktreeHandoverRequest,
    svc: GitServiceDep,
) -> WorktreeHandoverResult:
    """零中断将 Worktree 及其活跃会话移交目标 Bot。"""
    return await svc.handover_worktree(
        wid,
        target_bot_id=payload.target_bot_id,
        instruction=payload.instruction,
        harness_policy=payload.harness_policy,
        expected_revision=payload.expected_revision,
    )


@router.get("/{wid}/git/status", response_model=GitStatusResult)
async def get_git_status(
    wid: str,
    svc: GitServiceDep,
    repo_path: Annotated[str | None, Query()] = None,
) -> GitStatusResult:
    """返回 `git status --porcelain=v2 --branch` 结构化工作区状态。"""
    return await svc.get_status(wid, repo_path=repo_path)


@router.get("/{wid}/git/diff", response_model=GitDiffResult)
async def get_git_diff(
    wid: str,
    svc: GitServiceDep,
    scope: Annotated[str, Query()] = "uncommitted",
    repo_path: Annotated[str | None, Query()] = None,
    base_ref: Annotated[str | None, Query()] = None,
    exclude_tests: Annotated[bool, Query()] = False,
    path: Annotated[str | None, Query()] = None,
    include_hunks: Annotated[bool, Query()] = False,
) -> GitDiffResult:
    """返回 5 维作用域结构化 Diff（`branch | uncommitted | latest_turn | turn:{id} | commit:{sha}`）。"""
    return await svc.get_diff(
        wid,
        scope=scope,
        repo_path=repo_path,
        base_ref=base_ref,
        exclude_tests=exclude_tests,
        path=path,
        include_hunks=include_hunks,
    )


@router.post("/{wid}/git/stage", response_model=GitStatusResult)
async def git_stage(wid: str, payload: GitStageRequest, svc: GitServiceDep) -> GitStatusResult:
    """暂存指定文件或全部改动。"""
    return await svc.stage_files(
        wid,
        paths=payload.paths,
        all_files=payload.all_files,
        repo_path=payload.repo_path,
    )


@router.post("/{wid}/git/unstage", response_model=GitStatusResult)
async def git_unstage(wid: str, payload: GitStageRequest, svc: GitServiceDep) -> GitStatusResult:
    """取消暂存指定文件或全部改动。"""
    return await svc.unstage_files(
        wid,
        paths=payload.paths,
        all_files=payload.all_files,
        repo_path=payload.repo_path,
    )


@router.post("/{wid}/git/commit", response_model=GitCommitResult)
async def git_commit(wid: str, payload: GitCommitRequest, svc: GitServiceDep) -> GitCommitResult:
    """提交暂存改动（默认自动剥离 AI `Co-Authored-By:` 署名行）。"""
    return await svc.commit(
        wid,
        message=payload.message,
        strip_agent_coauthors=payload.strip_agent_coauthors,
        amend=payload.amend,
        allow_empty=payload.allow_empty,
        repo_path=payload.repo_path,
    )


@router.post("/{wid}/git/merge", response_model=GitMergeResult)
async def git_merge(wid: str, payload: GitMergeRequest, svc: GitServiceDep) -> GitMergeResult:
    """合并或 Squash 目标分支（默认自动剥离 AI `Co-Authored-By:` 署名行）。"""
    return await svc.merge(
        wid,
        source_branch=payload.source_branch,
        strategy=payload.strategy,
        message=payload.message,
        strip_agent_coauthors=payload.strip_agent_coauthors,
        no_ff=payload.no_ff,
        repo_path=payload.repo_path,
    )


@router.post("/{wid}/git/push", response_model=GitPushResult)
async def git_push(
    wid: str,
    svc: GitServiceDep,
    payload: GitPushRequest | None = None,
) -> GitPushResult:
    """显式触发 `git push`。"""
    body = payload or GitPushRequest()
    return await svc.push(
        wid,
        remote=body.remote,
        branch=body.branch,
        set_upstream=body.set_upstream,
        force_with_lease=body.force_with_lease,
        repo_path=body.repo_path,
    )


@router.post("/{wid}/git/checkpoints", status_code=201, response_model=GitCheckpointResult)
async def git_create_checkpoint(
    wid: str,
    svc: GitServiceDep,
    payload: GitCheckpointCreateRequest | None = None,
) -> GitCheckpointResult:
    """基于 `git stash create` 创建非侵入轻量轮次快照（不污染分支历史）。"""
    body = payload or GitCheckpointCreateRequest()
    return await svc.create_checkpoint(wid, message=body.message, repo_path=body.repo_path)


@router.post("/{wid}/git/restore", response_model=GitCheckpointRestoreResult)
async def git_restore_checkpoint(
    wid: str,
    payload: GitCheckpointRestoreRequest,
    svc: GitServiceDep,
) -> GitCheckpointRestoreResult:
    """将工作区恢复至指定 Checkpoint（支持 D4 `revert_files=true` 并自动留存回滚前备份）。"""
    return await svc.restore_checkpoint(
        wid,
        checkpoint_ref=payload.checkpoint_ref,
        create_backup=payload.create_backup,
        clean_untracked=payload.clean_untracked,
        repo_path=payload.repo_path,
    )


@router.post("/{wid}/git/hunks/stage", response_model=GitStatusResult)
async def git_stage_hunk(wid: str, payload: GitHunkPatchRequest, svc: GitServiceDep) -> GitStatusResult:
    """校验补丁路径、软链与新鲜度后暂存单个 Hunk。"""
    return await svc.stage_hunk(wid, patch=payload.patch, repo_path=payload.repo_path)


@router.post("/{wid}/git/hunks/unstage", response_model=GitStatusResult)
async def git_unstage_hunk(wid: str, payload: GitHunkPatchRequest, svc: GitServiceDep) -> GitStatusResult:
    """校验补丁路径、软链与新鲜度后取消暂存单个 Hunk。"""
    return await svc.unstage_hunk(wid, patch=payload.patch, repo_path=payload.repo_path)


@router.post("/{wid}/git/hunks/discard", response_model=GitDiscardResult)
async def git_discard_hunk(wid: str, payload: GitHunkPatchRequest, svc: GitServiceDep) -> GitDiscardResult:
    """校验无活跃 Run 并强制创建备份 Checkpoint 后丢弃单个 Hunk。"""
    return await svc.discard_hunk(wid, patch=payload.patch, repo_path=payload.repo_path)


@router.post("/{wid}/git/discard", response_model=GitDiscardResult)
async def git_discard_files(wid: str, payload: GitDiscardRequest, svc: GitServiceDep) -> GitDiscardResult:
    """校验无活跃 Run 并强制创建备份 Checkpoint 后丢弃指定或全部文件改动。"""
    return await svc.discard_files(
        wid,
        paths=payload.paths,
        all_files=payload.all_files,
        include_untracked=payload.include_untracked,
        repo_path=payload.repo_path,
    )


@router.post("/{wid}/git/commit-message", response_model=GitCommitMessageDraftResult)
async def git_draft_commit_message(
    wid: str,
    svc: GitServiceDep,
    payload: GitCommitMessageDraftRequest | None = None,
) -> GitCommitMessageDraftResult:
    """基于 <= 64KB 暂存 Diff 生成 Conventional Commit 草稿（仅出草稿，不自动提交，强制剥离 AI 署名行）。"""
    body = payload or GitCommitMessageDraftRequest()
    return await svc.draft_commit_message(wid, hint=body.hint, repo_path=body.repo_path)


@router.get("/{wid}/prs", response_model=PrListResult)
async def list_worktree_prs(
    wid: str,
    svc: PrServiceDep,
    repo_path: Annotated[str | None, Query()] = None,
    refresh: Annotated[bool, Query()] = False,
) -> PrListResult:
    """查询关联 PR 与 CI Checks 状态（60s TTL 缓存 + 优雅降级，永不 500）。"""
    return await svc.list_prs(wid, repo_path=repo_path, refresh=refresh)


__all__ = ["router"]
