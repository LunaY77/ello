# pyright: strict
"""受管 Project、异步 Clone/Init、嵌套多仓与项目级 Worktree HTTP DTO（`/v1/projects/*`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, field_validator

from ello.services.github.models import GitHubAccountBinding
from ello.services.workspace._common import reject_null_bytes
from ello.services.workspace.dirs import CloneJob
from ello.services.workspace.git import (
    GitWorktreeListItem,
    NestedRepoInfo,
    ProjectInfo,
    WorktreeInfo,
)


class ProjectCreateRequest(BaseModel):
    """注册已有本地目录为受管 Project 的请求体。"""

    model_config = ConfigDict(extra="forbid")

    root_path: str = Field(min_length=1)
    name: str | None = None
    default_bot_id: str | None = None
    host_id: str = Field(default="local", min_length=1)

    @field_validator("root_path")
    @classmethod
    def _validate_root_path(cls, value: str) -> str:
        reject_null_bytes(value, label="root_path")
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("root_path must not be blank.")
        return cleaned

    @field_validator("name")
    @classmethod
    def _validate_name(cls, value: str | None) -> str | None:
        if value is None:
            return None
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("name must not be blank when provided.")
        return cleaned


class ProjectPatchRequest(BaseModel):
    """按乐观锁 `expected_revision` 更新 Project 元数据的严格 PATCH 请求体。"""

    model_config = ConfigDict(extra="forbid")

    expected_revision: int = Field(ge=1)
    name: str | None = None
    default_bot_id: str | None = None
    default_branch: str | None = None
    gh_account: GitHubAccountBinding | None = None

    @field_validator("name")
    @classmethod
    def _validate_name(cls, value: str | None) -> str | None:
        if value is None:
            return None
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("name must not be blank.")
        return cleaned


class ProjectListResponse(BaseModel):
    """受管 Project 游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[ProjectInfo]
    next_cursor: str | None = None
    has_more: bool = False


class ProjectCloneRequest(BaseModel):
    """异步 `git clone` 请求体。"""

    model_config = ConfigDict(extra="forbid")

    git_url: str = Field(min_length=1)
    parent_dir: str = Field(min_length=1)
    name: str | None = None
    default_bot_id: str | None = None

    @field_validator("git_url", "parent_dir")
    @classmethod
    def _validate_non_blank(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("Field must not be blank.")
        return cleaned


class ProjectInitRequest(BaseModel):
    """创建本地新目录并初始化 Git 仓库的请求体。"""

    model_config = ConfigDict(extra="forbid")

    parent_dir: str = Field(min_length=1)
    name: str = Field(min_length=1)
    default_branch: str = Field(default="main", min_length=1)
    create_gitignore: bool = False
    gitignore_content: str | None = None
    create_readme: bool = False
    readme_content: str | None = None
    default_bot_id: str | None = None

    @field_validator("parent_dir", "name", "default_branch")
    @classmethod
    def _validate_non_blank(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("Field must not be blank.")
        return cleaned


class ProjectInitResponse(BaseModel):
    """本地 `git init` 并完成项目注册的响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project: ProjectInfo
    branch: str = Field(min_length=1)
    created_files: list[str] = Field(default_factory=list)


class ProjectReposResponse(BaseModel):
    """项目目录树下的全部 Git 仓库（根仓与嵌套子仓）视图响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str = Field(min_length=1)
    revision: int = Field(ge=1)
    items: list[NestedRepoInfo]


class WorktreeListResponse(BaseModel):
    """项目 Worktree 游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[WorktreeInfo]
    next_cursor: str | None = None
    has_more: bool = False


class WorktreeCreateRequest(BaseModel):
    """单仓或多仓协调创建 Git Worktree 请求体。"""

    model_config = ConfigDict(extra="forbid")

    branch: str = Field(min_length=1)
    base_branch: str | None = None
    create_branch: bool = True
    start_from_remote: bool = False
    repo_rel_paths: list[str] | None = None
    display_name: str | None = None
    emoji: str | None = None
    owner_bot_id: str | None = None
    parent_worktree_id: str | None = None

    @field_validator("branch")
    @classmethod
    def _validate_branch(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned:
            raise ValueError("branch must not be blank.")
        return cleaned


class WorktreeCreateResponse(BaseModel):
    """Worktree 创建响应（单仓便捷字段 + 多仓全量列表）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree: WorktreeInfo
    items: list[WorktreeInfo]


class WorktreePruneRequest(BaseModel):
    """清理项目下失效 Git Worktree 记录请求体。"""

    model_config = ConfigDict(extra="forbid")

    repo_rel_path: str | None = None


class WorktreePruneResponse(BaseModel):
    """`git worktree prune` 执行结果响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str = Field(min_length=1)
    pruned_repos: list[str]


class GitWorktreeListResponse(BaseModel):
    """底层 `git worktree list --porcelain` 结构化响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    project_id: str = Field(min_length=1)
    repo_rel_path: str
    items: list[GitWorktreeListItem]


__all__ = [
    "CloneJob",
    "GitWorktreeListResponse",
    "ProjectCloneRequest",
    "ProjectCreateRequest",
    "ProjectInfo",
    "ProjectInitRequest",
    "ProjectInitResponse",
    "ProjectListResponse",
    "ProjectPatchRequest",
    "ProjectReposResponse",
    "WorktreeCreateRequest",
    "WorktreeCreateResponse",
    "WorktreeInfo",
    "WorktreeListResponse",
    "WorktreePruneRequest",
    "WorktreePruneResponse",
]
