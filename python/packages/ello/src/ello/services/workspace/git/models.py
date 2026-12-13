# pyright: strict
"""Git 与 Project/Worktree 领域数据模型、常量及 ORM 视图映射纯函数。"""

from __future__ import annotations

import json
import os
import re
from collections.abc import Awaitable, Callable, Sequence
from typing import Any, Literal, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models.enums import KanbanStatus, SleepState
from ello.models.workspace import ProjectRow, WorktreeRow
from ello.services.github.models import GitHubAccountBinding
from ello.services.workspace._subprocess import GitProvider

MAX_DIFF_FILE_BYTES = 2 * 1024 * 1024
EMPTY_TREE_SHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
DEFAULT_SKIP_DIRS: frozenset[str] = frozenset(
    {
        "node_modules",
        ".venv",
        "venv",
        "target",
        ".git",
        "__pycache__",
        "dist",
        "build",
        ".tox",
        ".mypy_cache",
        ".pytest_cache",
        ".ruff_cache",
        ".next",
        ".nuxt",
        "vendor",
        ".cargo",
    }
)

_SLUG_SAFE_RE = re.compile(r"[^A-Za-z0-9._-]+")

type HandoverHarnessPolicy = Literal["keep_current", "switch_on_next_turn", "fork_new_session"]
type MergeStrategy = Literal["merge", "squash", "ff_only"]
type DiffFileStatus = Literal["added", "modified", "deleted", "renamed", "copied", "untracked"]
type GitFileStatus = Literal["added", "modified", "deleted", "renamed", "copied", "typechanged", "unmerged"]
type OnWorktreeSleepCallback = Callable[[str], Awaitable[None]]


class LinkedRef(BaseModel):
    """Worktree 关联的外部 PR 或 Issue 引用。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["pr", "issue"]
    url: str = Field(min_length=1)
    number: int | None = None
    title: str | None = None


class NestedRepoInfo(BaseModel):
    """项目目录树中自动发现的单个 Git 仓库（根仓或嵌套子仓）状态视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    rel_path: str
    path: str = Field(min_length=1)
    branch: str = ""
    default_branch: str | None = None
    remote_url: str | None = None
    git_provider: GitProvider | None = None
    is_dirty: bool = False
    is_worktree: bool = False


class ProjectInfo(BaseModel):
    """受管 Project 资源对外视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    name: str = Field(min_length=1)
    root_path: str = Field(min_length=1)
    host_id: str = "local"
    is_git_repo: bool
    nested_repos: list[str] = Field(default_factory=list)
    default_branch: str | None = None
    repo_remote: str | None = None
    git_provider: GitProvider | None = None
    default_bot_id: str | None = None
    gh_account: GitHubAccountBinding | None = None
    archived_at: str | None = None
    revision: int = Field(ge=1)
    created_at: str = Field(min_length=1)
    updated_at: str = Field(min_length=1)


class WorktreeInfo(BaseModel):
    """受管 Worktree 资源对外视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    project_id: str = Field(min_length=1)
    repo_rel_path: str = ""
    path: str = Field(min_length=1)
    branch: str = ""
    base_branch: str | None = None
    is_primary: bool = False
    owner_bot_id: str | None = None
    parent_worktree_id: str | None = None
    display_name: str | None = None
    emoji: str | None = None
    kanban_status: KanbanStatus = "in_progress"
    sleep_state: SleepState = "active"
    notes_md: str = ""
    pr_url: str | None = None
    linked_refs: list[LinkedRef] = Field(default_factory=list[LinkedRef])
    revision: int = Field(ge=1)
    created_at: str = Field(min_length=1)
    updated_at: str = Field(min_length=1)


class GitWorktreeListItem(BaseModel):
    """`git worktree list --porcelain` 结构化条目。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    head: str | None = None
    branch: str | None = None
    is_bare: bool = False
    is_detached: bool = False
    is_locked: bool = False
    is_prunable: bool = False


class WorktreeHandoverResult(BaseModel):
    """零中断 Worktree 移交结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree: WorktreeInfo
    target_bot_id: str = Field(min_length=1)
    transferred_session_ids: list[str] = Field(default_factory=list)
    harness_policy: HandoverHarnessPolicy = "keep_current"
    instruction: str | None = None


class GitStatusEntry(BaseModel):
    """单条 Git 变更状态记录。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    orig_path: str | None = None
    status: GitFileStatus
    index_code: str
    worktree_code: str


class GitStatusResult(BaseModel):
    """`git status --porcelain=v2 --branch` 结构化结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    branch: str = ""
    head_oid: str | None = None
    upstream: str | None = None
    ahead: int = 0
    behind: int = 0
    is_clean: bool
    staged: list[GitStatusEntry] = Field(default_factory=list[GitStatusEntry])
    unstaged: list[GitStatusEntry] = Field(default_factory=list[GitStatusEntry])
    untracked: list[str] = Field(default_factory=list)
    conflicted: list[GitStatusEntry] = Field(default_factory=list[GitStatusEntry])


class DiffLine(BaseModel):
    """结构化 Diff 单行记录。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["ctx", "add", "del"]
    old_line: int | None = None
    new_line: int | None = None
    text: str


class DiffHunk(BaseModel):
    """结构化 Unified Diff Hunk。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    header: str
    old_start: int = Field(ge=0)
    old_count: int = Field(ge=0)
    new_start: int = Field(ge=0)
    new_count: int = Field(ge=0)
    lines: list[DiffLine] = Field(default_factory=list[DiffLine])


class DiffFileEntry(BaseModel):
    """单文件 Diff 统计与可选懒加载 Hunk。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    old_path: str | None = None
    status: DiffFileStatus
    added: int = Field(default=0, ge=0)
    deleted: int = Field(default=0, ge=0)
    is_binary: bool = False
    truncated: bool = False
    size_bytes: int | None = Field(default=None, ge=0)
    hunks: list[DiffHunk] = Field(default_factory=list[DiffHunk])


class GitDiffResult(BaseModel):
    """5 维作用域结构化 Diff 响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    scope: str = Field(min_length=1)
    base_ref: str | None = None
    target_ref: str | None = None
    exclude_tests: bool = False
    excluded_test_files: int = Field(default=0, ge=0)
    total_files: int = Field(default=0, ge=0)
    total_added: int = Field(default=0, ge=0)
    total_deleted: int = Field(default=0, ge=0)
    files: list[DiffFileEntry] = Field(default_factory=list[DiffFileEntry])


class GitCommitResult(BaseModel):
    """Git 提交结果（含剥离的 AI 署名计数）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    commit_sha: str = Field(min_length=1)
    short_sha: str = Field(min_length=1)
    branch: str = ""
    message: str
    stripped_coauthors_count: int = Field(default=0, ge=0)


class GitMergeResult(BaseModel):
    """Git 合并/Squash 结果（含剥离的 AI 署名计数）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    commit_sha: str = Field(min_length=1)
    source_branch: str = Field(min_length=1)
    target_branch: str = ""
    strategy: MergeStrategy
    fast_forward: bool = False
    stripped_coauthors_count: int = Field(default=0, ge=0)


class GitPushResult(BaseModel):
    """显式 Git Push 执行结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    remote: str = Field(min_length=1)
    branch: str = Field(min_length=1)
    output: str = ""


class GitCheckpointResult(BaseModel):
    """基于 `git stash create` 的非侵入轻量轮次快照结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    checkpoint_ref: str = Field(min_length=1)
    head_oid: str = Field(min_length=1)
    has_local_changes: bool
    created_at: str = Field(min_length=1)


class GitCheckpointRestoreResult(BaseModel):
    """工作区 Checkpoint 代码回滚结果（附回滚前安全备份 ref 支撑 Restore 撤销）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    restored_ref: str = Field(min_length=1)
    backup_checkpoint_ref: str | None = None
    restored_at: str = Field(min_length=1)


class GitDiscardResult(BaseModel):
    """文件级或 Hunk 级破坏性丢弃结果（强制包含操作前备份 Checkpoint 引用）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    backup_checkpoint_ref: str = Field(min_length=1)
    status: GitStatusResult


class GitCommitMessageDraftResult(BaseModel):
    """AI Commit 草稿生成结果（仅出草稿，绝不自动提交，强制剥离 AI 署名行）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str = Field(min_length=1)
    repo_path: str = ""
    message: str = Field(min_length=1)
    subject: str = Field(min_length=1)
    body: str = ""
    source: Literal["model", "heuristic"]
    diff_bytes: int = Field(ge=0)
    diff_truncated: bool = False
    stripped_coauthors_count: int = Field(default=0, ge=0)


def decode_json_list_str(raw: str) -> list[str]:
    """安全反序列化 JSON 字符串列表，异常时降级为空列表。"""
    try:
        parsed = json.loads(raw)
    except json.JSONDecodeError:
        return []
    if not isinstance(parsed, list):
        return []
    return [item for item in cast(list[Any], parsed) if isinstance(item, str)]


def _try_parse_linked_ref(item: Any) -> LinkedRef | None:
    if not isinstance(item, dict):
        return None
    try:
        return LinkedRef.model_validate(item)
    except ValueError:
        return None


def decode_linked_refs(raw: str) -> list[LinkedRef]:
    """安全反序列化 Worktree 关联外部引用列表。"""
    try:
        parsed = json.loads(raw)
    except json.JSONDecodeError:
        return []
    if not isinstance(parsed, list):
        return []
    refs: list[LinkedRef] = []
    for item in cast(list[Any], parsed):
        validated = _try_parse_linked_ref(item)
        if validated is not None:
            refs.append(validated)
    return refs


def expand_and_realpath_sync(raw_path: str) -> str:
    """展开波浪号并解析真实规范绝对路径。"""
    return os.path.realpath(os.path.expanduser(raw_path))


def exists_and_is_dir_sync(path: str) -> tuple[bool, bool]:
    """同时检测路径是否存在及是否为目录。"""
    return (os.path.exists(path), os.path.isdir(path))


def json_str_list(values: Sequence[str]) -> list[JsonValue]:
    """将字符串序列转换为 `list[JsonValue]` 供结构化事件载荷使用。"""
    return list(values)


def slugify_segment(value: str) -> str:
    """将分支或相对路径规范化为安全的 Worktree 目录名片段。"""
    cleaned = _SLUG_SAFE_RE.sub("-", value.strip()).strip("-.")
    return cleaned or "worktree"


def merge_pr_url_into_refs(existing: list[LinkedRef], pr_url: str | None) -> list[dict[str, Any]]:
    """将便捷 `pr_url` 合并进 `linked_refs` 列表并保持非 PR 引用不变。"""
    kept = [ref.model_dump(exclude_none=True) for ref in existing if ref.kind != "pr"]
    if pr_url is not None and pr_url.strip():
        kept.insert(0, {"kind": "pr", "url": pr_url.strip()})
    return kept


def _decode_gh_account(raw: str | None) -> GitHubAccountBinding | None:
    if not raw or not raw.strip():
        return None
    try:
        parsed: object = json.loads(raw)
    except json.JSONDecodeError:
        return None
    if not isinstance(parsed, dict):
        return None
    try:
        return GitHubAccountBinding.model_validate(parsed)
    except ValueError:
        return None


def project_row_to_info(row: ProjectRow) -> ProjectInfo:
    """将 ORM `ProjectRow` 映射为对外领域模型 `ProjectInfo`。"""
    provider_raw = row.git_provider
    provider: GitProvider | None = provider_raw if provider_raw in ("github", "gitlab", "other") else None
    return ProjectInfo(
        id=row.id,
        name=row.name,
        root_path=row.root_path,
        host_id=row.host_id,
        is_git_repo=bool(row.is_git_repo),
        nested_repos=decode_json_list_str(row.nested_repos_json),
        default_branch=row.default_branch,
        repo_remote=row.repo_remote,
        git_provider=provider,
        default_bot_id=row.default_bot_id,
        gh_account=_decode_gh_account(row.gh_account_json),
        archived_at=row.archived_at,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def worktree_row_to_info(row: WorktreeRow) -> WorktreeInfo:
    """将 ORM `WorktreeRow` 映射为对外领域模型 `WorktreeInfo`。"""
    refs = decode_linked_refs(row.linked_refs_json)
    pr_url = next((ref.url for ref in refs if ref.kind == "pr"), None)
    kanban: KanbanStatus = (
        row.kanban_status if row.kanban_status in ("todo", "in_progress", "in_review", "done") else "in_progress"
    )
    sleep: SleepState = row.sleep_state if row.sleep_state in ("active", "sleeping") else "active"
    return WorktreeInfo(
        id=row.id,
        project_id=row.project_id,
        repo_rel_path=row.repo_rel_path,
        path=row.path,
        branch=row.branch,
        base_branch=row.base_branch,
        is_primary=bool(row.is_primary),
        owner_bot_id=row.owner_bot_id,
        parent_worktree_id=row.parent_worktree_id,
        display_name=row.display_name,
        emoji=row.emoji,
        kanban_status=kanban,
        sleep_state=sleep,
        notes_md=row.notes_md,
        pr_url=pr_url,
        linked_refs=refs,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


__all__ = [
    "DEFAULT_SKIP_DIRS",
    "EMPTY_TREE_SHA",
    "MAX_DIFF_FILE_BYTES",
    "DiffFileEntry",
    "DiffFileStatus",
    "DiffHunk",
    "DiffLine",
    "GitCheckpointRestoreResult",
    "GitCheckpointResult",
    "GitCommitResult",
    "GitDiffResult",
    "GitFileStatus",
    "GitMergeResult",
    "GitPushResult",
    "GitStatusEntry",
    "GitStatusResult",
    "GitWorktreeListItem",
    "HandoverHarnessPolicy",
    "LinkedRef",
    "MergeStrategy",
    "NestedRepoInfo",
    "OnWorktreeSleepCallback",
    "ProjectInfo",
    "WorktreeHandoverResult",
    "WorktreeInfo",
    "decode_json_list_str",
    "decode_linked_refs",
    "exists_and_is_dir_sync",
    "expand_and_realpath_sync",
    "json_str_list",
    "merge_pr_url_into_refs",
    "project_row_to_info",
    "slugify_segment",
    "worktree_row_to_info",
]
