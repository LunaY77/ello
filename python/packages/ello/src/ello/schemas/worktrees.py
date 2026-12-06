# pyright: strict
"""Worktree 生命周期、5 维 Git Status/Diff、Commit/Merge/Checkpoint 与 PR 查询 HTTP DTO（`/v1/worktrees/*`）。"""

from __future__ import annotations

from typing import Self

from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

from ello.models.enums import KanbanStatus
from ello.services.workspace.git import (
    GitCheckpointRestoreResult,
    GitCheckpointResult,
    GitCommitMessageDraftResult,
    GitCommitResult,
    GitDiffResult,
    GitDiscardResult,
    GitMergeResult,
    GitPushResult,
    GitStatusResult,
    HandoverHarnessPolicy,
    LinkedRef,
    MergeStrategy,
    WorktreeHandoverResult,
    WorktreeInfo,
)
from ello.services.workspace.pr import PrListResult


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


class GitHunkPatchRequest(BaseModel):
    """Git Hunk 级暂存/取消暂存/丢弃请求体（Unified Diff 补丁）。"""

    model_config = ConfigDict(extra="forbid")

    patch: str = Field(min_length=1)
    repo_path: str | None = None


class GitDiscardRequest(BaseModel):
    """文件级安全丢弃请求体（执行前强制创建备份 Checkpoint）。"""

    model_config = ConfigDict(extra="forbid")

    paths: list[str] | None = None
    all_files: bool = False
    include_untracked: bool = False
    repo_path: str | None = None

    @model_validator(mode="after")
    def _validate_selection(self) -> Self:
        if not self.all_files and not self.paths:
            raise ValueError("Either 'all_files=true' or non-empty 'paths' is required.")
        return self


class GitCommitMessageDraftRequest(BaseModel):
    """AI Commit 草稿生成请求体（仅生成草稿，绝不执行提交）。"""

    model_config = ConfigDict(extra="forbid")

    hint: str | None = Field(default=None, max_length=240)
    repo_path: str | None = None


__all__ = [
    "GitCheckpointCreateRequest",
    "GitCheckpointRestoreRequest",
    "GitCheckpointRestoreResult",
    "GitCheckpointResult",
    "GitCommitMessageDraftRequest",
    "GitCommitMessageDraftResult",
    "GitCommitRequest",
    "GitCommitResult",
    "GitDiffResult",
    "GitDiscardRequest",
    "GitDiscardResult",
    "GitHunkPatchRequest",
    "GitMergeRequest",
    "GitMergeResult",
    "GitPushRequest",
    "GitPushResult",
    "GitStageRequest",
    "GitStatusResult",
    "PrListResult",
    "WorktreeHandoverRequest",
    "WorktreeHandoverResult",
    "WorktreeInfo",
    "WorktreePatchRequest",
    "WorktreeRevisionRequest",
]
