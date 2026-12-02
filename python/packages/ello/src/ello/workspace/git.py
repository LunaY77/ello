# pyright: strict
"""Git 与 Project/Worktree 控制面服务：嵌套多仓发现、多仓 Worktree、5 维 Diff、AI 署名剥离与 D4 Checkpoint。"""

from __future__ import annotations

import asyncio
import json
import os
import re
import stat
from collections.abc import Awaitable, Callable, Sequence
from pathlib import Path
from typing import Any, Literal, cast

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue
from sqlalchemy import select, tuple_

from ello.api.pagination import decode_cursor_parts, decode_pair_cursor, encode_cursor
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, ProjectRow, SessionNodeRow, SessionRow, WorktreeRow
from ello.db.v2_schema import KanbanStatus, SleepState
from ello.realtime import RealtimeHub
from ello.repositories.v2._base import UNSET, Unset, UnsetType
from ello.repositories.v2.projects import ProjectRepository, WorktreeRepository

from ._common import (
    CommandResult,
    GitCommandError,
    GitProvider,
    InvalidWorkspacePathError,
    NotAGitRepositoryError,
    PathAccessDeniedError,
    SubprocessRunner,
    WorkspaceConflictError,
    WorktreeDirtyError,
    classify_git_error,
    detect_git_provider,
    is_test_file_path,
    is_within_roots,
    redact_url_credentials,
    resolve_contained_path_sync,
    run_subprocess,
    strip_agent_coauthors,
    utc_iso_now,
    validate_git_pathspec,
    validate_git_ref_arg,
)
from .dirs import DirectoryBrowser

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

_HUNK_HEADER_RE = re.compile(r"^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$")
_SLUG_SAFE_RE = re.compile(r"[^A-Za-z0-9._-]+")
_BINARY_SNIFF_BYTES = 8192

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


def _decode_json_list_str(raw: str) -> list[str]:
    try:
        parsed = json.loads(raw)
    except json.JSONDecodeError:
        return []
    if not isinstance(parsed, list):
        return []
    return [item for item in cast(list[Any], parsed) if isinstance(item, str)]


def _decode_linked_refs(raw: str) -> list[LinkedRef]:
    try:
        parsed = json.loads(raw)
    except json.JSONDecodeError:
        return []
    if not isinstance(parsed, list):
        return []
    refs: list[LinkedRef] = []
    for item in cast(list[Any], parsed):
        if isinstance(item, dict):
            try:
                refs.append(LinkedRef.model_validate(item))
            except ValueError:
                continue
    return refs


def _expand_and_realpath_sync(raw_path: str) -> str:
    return os.path.realpath(os.path.expanduser(raw_path))


def _exists_and_is_dir_sync(path: str) -> tuple[bool, bool]:
    return (os.path.exists(path), os.path.isdir(path))


def _json_str_list(values: Sequence[str]) -> list[JsonValue]:
    return list(values)


def _project_row_to_info(row: ProjectRow) -> ProjectInfo:
    provider_raw = row.git_provider
    provider: GitProvider | None = provider_raw if provider_raw in ("github", "gitlab", "other") else None
    return ProjectInfo(
        id=row.id,
        name=row.name,
        root_path=row.root_path,
        host_id=row.host_id,
        is_git_repo=bool(row.is_git_repo),
        nested_repos=_decode_json_list_str(row.nested_repos_json),
        default_branch=row.default_branch,
        repo_remote=row.repo_remote,
        git_provider=provider,
        default_bot_id=row.default_bot_id,
        archived_at=row.archived_at,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def _worktree_row_to_info(row: WorktreeRow) -> WorktreeInfo:
    refs = _decode_linked_refs(row.linked_refs_json)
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


def _detect_git_marker_sync(dir_path: str) -> tuple[bool, bool]:
    """判断目录是否含 `.git` 目录或 `gitdir:` 文件，返回 `(is_git_repo, is_worktree)`。"""
    marker = os.path.join(dir_path, ".git")
    try:
        st = os.lstat(marker)
    except OSError:
        return (False, False)
    if stat.S_ISDIR(st.st_mode):
        return (True, False)
    if stat.S_ISREG(st.st_mode):
        try:
            with open(marker, "rb") as fh:
                head = fh.read(256)
            if head.lstrip().lower().startswith(b"gitdir:"):
                return (True, True)
        except OSError:
            return (False, False)
    return (False, False)


def _scan_child_dirs_sync(
    cur_real: str,
    cur_rel: str,
    depth: int,
    root_real: str,
    skip_dirs: frozenset[str],
) -> list[tuple[str, str, int]]:
    children: list[tuple[str, str, int]] = []
    try:
        with os.scandir(cur_real) as it:
            for entry in it:
                if entry.name in skip_dirs:
                    continue
                try:
                    if not entry.is_dir(follow_symlinks=True):
                        continue
                except OSError:
                    continue
                child_real = os.path.realpath(entry.path)
                if not is_within_roots(child_real, (root_real,)):
                    continue
                child_rel = f"{cur_rel}/{entry.name}" if cur_rel else entry.name
                children.append((child_real, child_rel, depth + 1))
    except OSError:
        return []
    children.sort(key=lambda item: item[1], reverse=True)
    return children


def _discover_git_dirs_sync(
    root_real: str,
    *,
    skip_dirs: frozenset[str],
    max_depth: int,
    max_repos: int,
) -> list[tuple[str, str, bool]]:
    """递归扫描根目录下所有嵌套 Git 仓库，跳过噪声目录与逃逸符号链接。"""
    found: list[tuple[str, str, bool]] = []
    visited_inodes: set[tuple[int, int]] = set()
    stack: list[tuple[str, str, int]] = [(root_real, "", 0)]

    while stack and len(found) < max_repos:
        cur_real, cur_rel, depth = stack.pop()
        try:
            st = os.stat(cur_real)
        except OSError:
            continue
        inode_key = (st.st_dev, st.st_ino)
        if inode_key in visited_inodes:
            continue
        visited_inodes.add(inode_key)

        is_git, is_wt = _detect_git_marker_sync(cur_real)
        if is_git:
            found.append((cur_rel, cur_real, is_wt))

        if depth < max_depth:
            stack.extend(_scan_child_dirs_sync(cur_real, cur_rel, depth, root_real, skip_dirs))

    found.sort(key=lambda item: item[0])
    return found


def _map_status_char(code: str) -> GitFileStatus:
    mapping: dict[str, GitFileStatus] = {
        "A": "added",
        "M": "modified",
        "D": "deleted",
        "R": "renamed",
        "C": "copied",
        "T": "typechanged",
        "U": "unmerged",
    }
    return mapping.get(code, "modified")


def _map_diff_status_char(code: str) -> DiffFileStatus:
    mapping: dict[str, DiffFileStatus] = {
        "A": "added",
        "M": "modified",
        "D": "deleted",
        "R": "renamed",
        "C": "copied",
    }
    return mapping.get(code[:1], "modified")


def _apply_branch_header(
    line: str,
    meta: dict[str, Any],
) -> None:
    if line.startswith("# branch.oid "):
        val = line[len("# branch.oid ") :].strip()
        meta["head_oid"] = None if val == "(initial)" else val
    elif line.startswith("# branch.head "):
        val = line[len("# branch.head ") :].strip()
        meta["branch"] = "" if val == "(detached)" else val
    elif line.startswith("# branch.upstream "):
        meta["upstream"] = line[len("# branch.upstream ") :].strip() or None
    elif line.startswith("# branch.ab "):
        ab_parts = line[len("# branch.ab ") :].split()
        if len(ab_parts) >= 2:
            meta["ahead"] = abs(int(ab_parts[0]))
            meta["behind"] = abs(int(ab_parts[1]))


def _handle_porcelain_v2_entry(
    line: str,
    tokens: list[bytes],
    idx: int,
    staged: list[GitStatusEntry],
    unstaged: list[GitStatusEntry],
    untracked: list[str],
    conflicted: list[GitStatusEntry],
) -> int:
    if line.startswith("? "):
        untracked.append(line[2:])
    elif line.startswith("1 "):
        parts = line.split(" ", 8)
        if len(parts) >= 9:
            _append_xy_entry(parts[1], parts[8], None, staged, unstaged)
    elif line.startswith("2 "):
        parts = line.split(" ", 9)
        orig_path = tokens[idx].decode("utf-8", errors="replace") if idx < len(tokens) else None
        idx += 1
        if len(parts) >= 10:
            _append_xy_entry(parts[1], parts[9], orig_path, staged, unstaged)
    elif line.startswith("u "):
        parts = line.split(" ", 10)
        if len(parts) >= 11:
            xy = parts[1]
            conflicted.append(
                GitStatusEntry(path=parts[10], status="unmerged", index_code=xy[:1], worktree_code=xy[1:2])
            )
    return idx


def _parse_porcelain_v2_z(
    raw: bytes,
    *,
    worktree_id: str,
    repo_path: str,
) -> GitStatusResult:
    """解析 `git status --porcelain=v2 --branch -z -uall` 原始输出。"""
    tokens = raw.split(b"\x00")
    meta: dict[str, Any] = {"branch": "", "head_oid": None, "upstream": None, "ahead": 0, "behind": 0}
    staged: list[GitStatusEntry] = []
    unstaged: list[GitStatusEntry] = []
    untracked: list[str] = []
    conflicted: list[GitStatusEntry] = []

    idx = 0
    while idx < len(tokens):
        token_bytes = tokens[idx]
        idx += 1
        if not token_bytes:
            continue
        line = token_bytes.decode("utf-8", errors="replace")
        if line.startswith("# "):
            _apply_branch_header(line, meta)
        else:
            idx = _handle_porcelain_v2_entry(line, tokens, idx, staged, unstaged, untracked, conflicted)

    is_clean = not (staged or unstaged or untracked or conflicted)
    return GitStatusResult(
        worktree_id=worktree_id,
        repo_path=repo_path,
        branch=str(meta["branch"]),
        head_oid=cast(str | None, meta["head_oid"]),
        upstream=cast(str | None, meta["upstream"]),
        ahead=int(meta["ahead"]),
        behind=int(meta["behind"]),
        is_clean=is_clean,
        staged=staged,
        unstaged=unstaged,
        untracked=untracked,
        conflicted=conflicted,
    )


def _append_xy_entry(
    xy: str,
    path: str,
    orig_path: str | None,
    staged: list[GitStatusEntry],
    unstaged: list[GitStatusEntry],
) -> None:
    x_code = xy[:1] if len(xy) >= 1 else "."
    y_code = xy[1:2] if len(xy) >= 2 else "."
    if x_code != ".":
        staged.append(
            GitStatusEntry(
                path=path,
                orig_path=orig_path,
                status=_map_status_char(x_code),
                index_code=x_code,
                worktree_code=y_code,
            )
        )
    if y_code != ".":
        unstaged.append(
            GitStatusEntry(
                path=path,
                orig_path=orig_path,
                status=_map_status_char(y_code),
                index_code=x_code,
                worktree_code=y_code,
            )
        )


def _apply_worktree_porcelain_line(cur: dict[str, Any], line: str) -> None:
    if line.startswith("worktree "):
        cur["path"] = line[len("worktree ") :].strip()
    elif line.startswith("HEAD "):
        cur["head"] = line[len("HEAD ") :].strip()
    elif line.startswith("branch "):
        cur["branch"] = line[len("branch ") :].strip().removeprefix("refs/heads/")
    elif line == "bare":
        cur["is_bare"] = True
    elif line == "detached":
        cur["is_detached"] = True
    elif line.startswith("locked"):
        cur["is_locked"] = True
    elif line.startswith("prunable"):
        cur["is_prunable"] = True


def _parse_worktree_porcelain(output: str) -> list[GitWorktreeListItem]:
    """解析 `git worktree list --porcelain` 输出为结构化列表。"""
    items: list[GitWorktreeListItem] = []
    cur: dict[str, Any] = {}
    for line in output.splitlines():
        if not line.strip():
            if "path" in cur:
                items.append(GitWorktreeListItem(**cur))
                cur = {}
            continue
        _apply_worktree_porcelain_line(cur, line)
    if "path" in cur:
        items.append(GitWorktreeListItem(**cur))
    return items


def _parse_numstat_z(raw: bytes) -> list[tuple[str, str | None, int, int, bool]]:
    """解析 `git diff --numstat -z` 输出，返回 `(path, old_path, added, deleted, is_binary)` 列表。"""
    entries: list[tuple[str, str | None, int, int, bool]] = []
    tokens = raw.split(b"\x00")
    idx = 0
    while idx < len(tokens):
        tok = tokens[idx]
        idx += 1
        if not tok:
            continue
        text = tok.decode("utf-8", errors="replace")
        parts = text.split("\t", 2)
        if len(parts) < 3:
            continue
        added_raw, deleted_raw, path_field = parts
        is_binary = added_raw == "-" or deleted_raw == "-"
        added = 0 if is_binary else int(added_raw)
        deleted = 0 if is_binary else int(deleted_raw)
        if path_field == "":
            # Rename/copy record in -z mode: next two NUL-separated tokens are old_path, new_path.
            old_path = tokens[idx].decode("utf-8", errors="replace") if idx < len(tokens) else ""
            new_path = tokens[idx + 1].decode("utf-8", errors="replace") if idx + 1 < len(tokens) else ""
            idx += 2
            entries.append((new_path, old_path or None, added, deleted, is_binary))
        else:
            entries.append((path_field, None, added, deleted, is_binary))
    return entries


def _parse_name_status_z(raw: bytes) -> dict[str, tuple[DiffFileStatus, str | None]]:
    """解析 `git diff --name-status -z` 输出，返回 `path -> (status, old_path)` 映射。"""
    mapping: dict[str, tuple[DiffFileStatus, str | None]] = {}
    tokens = raw.split(b"\x00")
    idx = 0
    while idx < len(tokens):
        code_bytes = tokens[idx]
        idx += 1
        if not code_bytes:
            continue
        code = code_bytes.decode("utf-8", errors="replace")
        status = _map_diff_status_char(code)
        if code.startswith(("R", "C")):
            if idx + 1 >= len(tokens):
                break
            old_path = tokens[idx].decode("utf-8", errors="replace")
            new_path = tokens[idx + 1].decode("utf-8", errors="replace")
            idx += 2
            mapping[new_path] = (status, old_path)
        else:
            if idx >= len(tokens):
                break
            path = tokens[idx].decode("utf-8", errors="replace")
            idx += 1
            mapping[path] = (status, None)
    return mapping


class _UnifiedDiffParser:
    """增量状态机：将 Unified Diff 文本解析为结构化 `DiffHunk` 列表并强制 2MB 截断守卫。"""

    def __init__(self) -> None:
        self.result: dict[str, tuple[list[DiffHunk], bool]] = {}
        self._path: str | None = None
        self._hunks: list[DiffHunk] = []
        self._hunk: DiffHunk | None = None
        self._lines: list[DiffLine] = []
        self._old_ln = 0
        self._new_ln = 0
        self._file_bytes = 0
        self._truncated = False

    def _flush_hunk(self) -> None:
        if self._hunk is not None:
            self._hunks.append(self._hunk.model_copy(update={"lines": self._lines}))
            self._hunk = None
            self._lines = []

    def _flush_file(self) -> None:
        self._flush_hunk()
        if self._path is not None:
            self.result[self._path] = (self._hunks, self._truncated)
        self._path = None
        self._hunks = []
        self._file_bytes = 0
        self._truncated = False

    def _handle_hunk_header(self, match: re.Match[str], line: str) -> None:
        self._flush_hunk()
        if self._truncated:
            return
        old_start = int(match.group(1))
        old_count = int(match.group(2)) if match.group(2) is not None else 1
        new_start = int(match.group(3))
        new_count = int(match.group(4)) if match.group(4) is not None else 1
        self._old_ln = old_start
        self._new_ln = new_start
        self._hunk = DiffHunk(
            header=line,
            old_start=old_start,
            old_count=old_count,
            new_start=new_start,
            new_count=new_count,
            lines=[],
        )

    def _handle_body_line(self, line: str) -> None:
        if self._hunk is None or self._truncated or line.startswith("\\ No newline at end of file"):
            return
        line_size = len(line.encode("utf-8", errors="replace")) + 1
        if self._file_bytes + line_size > MAX_DIFF_FILE_BYTES:
            self._truncated = True
            return
        self._file_bytes += line_size
        if line.startswith("+"):
            self._lines.append(DiffLine(kind="add", old_line=None, new_line=self._new_ln, text=line[1:]))
            self._new_ln += 1
        elif line.startswith("-"):
            self._lines.append(DiffLine(kind="del", old_line=self._old_ln, new_line=None, text=line[1:]))
            self._old_ln += 1
        elif line.startswith(" "):
            self._lines.append(DiffLine(kind="ctx", old_line=self._old_ln, new_line=self._new_ln, text=line[1:]))
            self._old_ln += 1
            self._new_ln += 1

    def feed(self, line: str) -> None:
        if line.startswith("diff --git "):
            self._flush_file()
            return
        if line.startswith("+++ "):
            target = line[4:]
            if target != "/dev/null":
                self._path = target[2:] if target.startswith("b/") else target
            return
        if line.startswith("--- "):
            if self._path is None:
                source = line[4:]
                if source != "/dev/null":
                    self._path = source[2:] if source.startswith("a/") else source
            return
        if self._path is None:
            return
        hunk_match = _HUNK_HEADER_RE.match(line)
        if hunk_match is not None:
            self._handle_hunk_header(hunk_match, line)
            return
        self._handle_body_line(line)

    def finish(self) -> dict[str, tuple[list[DiffHunk], bool]]:
        self._flush_file()
        return self.result


def _parse_unified_diff_hunks(raw_diff: str) -> dict[str, tuple[list[DiffHunk], bool]]:
    """将 `git diff --unified=3` 文本解析为 `path -> (hunks, truncated)` 映射。"""
    parser = _UnifiedDiffParser()
    for line in raw_diff.splitlines():
        parser.feed(line)
    return parser.finish()


def _inspect_untracked_file_sync(
    repo_dir: str,
    rel_path: str,
    *,
    include_hunks: bool,
) -> DiffFileEntry | None:
    """读取单个未跟踪文件的大小、二进制特征与可选新增 Hunk（遵循 2MB 截断阈值与路径 containment）。"""
    resolved = resolve_contained_path_sync(repo_dir, rel_path, label="path")
    try:
        st = os.stat(resolved)
    except OSError:
        return None
    if not stat.S_ISREG(st.st_mode):
        return None
    size_bytes = st.st_size
    try:
        with open(resolved, "rb") as fh:
            sample = fh.read(_BINARY_SNIFF_BYTES)
    except OSError:
        return None
    if b"\x00" in sample:
        return DiffFileEntry(
            path=rel_path,
            status="untracked",
            added=0,
            deleted=0,
            is_binary=True,
            truncated=False,
            size_bytes=size_bytes,
            hunks=[],
        )
    if size_bytes > MAX_DIFF_FILE_BYTES:
        return DiffFileEntry(
            path=rel_path,
            status="untracked",
            added=0,
            deleted=0,
            is_binary=False,
            truncated=True,
            size_bytes=size_bytes,
            hunks=[],
        )
    try:
        with open(resolved, "rb") as fh:
            raw_bytes = fh.read(MAX_DIFF_FILE_BYTES + 1)
    except OSError:
        return None
    text = raw_bytes.decode("utf-8", errors="replace")
    lines = text.splitlines()
    hunks: list[DiffHunk] = []
    if include_hunks and lines:
        hunks = [
            DiffHunk(
                header=f"@@ -0,0 +1,{len(lines)} @@",
                old_start=0,
                old_count=0,
                new_start=1,
                new_count=len(lines),
                lines=[DiffLine(kind="add", old_line=None, new_line=i + 1, text=line) for i, line in enumerate(lines)],
            )
        ]
    return DiffFileEntry(
        path=rel_path,
        status="untracked",
        added=len(lines),
        deleted=0,
        is_binary=False,
        truncated=False,
        size_bytes=size_bytes,
        hunks=hunks,
    )


def _slugify_segment(value: str) -> str:
    cleaned = _SLUG_SAFE_RE.sub("-", value.strip()).strip("-.")
    return cleaned or "worktree"


def _merge_pr_url_into_refs(existing: list[LinkedRef], pr_url: str | None) -> list[dict[str, Any]]:
    kept = [ref.model_dump(exclude_none=True) for ref in existing if ref.kind != "pr"]
    if pr_url is not None and pr_url.strip():
        kept.insert(0, {"kind": "pr", "url": pr_url.strip()})
    return kept


class GitService:
    """Ello v2 Project/Worktree 与 Git 研发基础设施服务（全异步子进程 + 零长事务）。"""

    def __init__(
        self,
        db: V2Database,
        *,
        browser: DirectoryBrowser | None = None,
        hub: RealtimeHub | None = None,
        worktrees_base_dir: str | Path | None = None,
        runner: SubprocessRunner | None = None,
        on_worktree_sleep: OnWorktreeSleepCallback | None = None,
    ) -> None:
        self._db = db
        self._projects = ProjectRepository(db)
        self._worktrees = WorktreeRepository(db)
        self._browser = browser
        self._hub = hub
        self._worktrees_base_dir = Path(worktrees_base_dir) if worktrees_base_dir is not None else None
        self._runner: SubprocessRunner = runner or run_subprocess
        self._on_worktree_sleep = on_worktree_sleep

    @property
    def db(self) -> V2Database:
        """返回绑定的控制面 v2 数据库实例。"""
        return self._db

    async def _run_git(
        self,
        cwd: str | Path,
        args: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
        check: bool = True,
    ) -> CommandResult:
        argv = ["git", "-c", "core.quotepath=false", *args]
        try:
            result = await self._runner(argv, cwd=cwd, stdin_data=stdin_data, timeout=timeout)
        except TimeoutError as exc:
            raise GitCommandError(
                f"Git command timed out after {timeout:.0f}s.",
                error_code="GIT_TIMEOUT",
                http_status=504,
                retryable=True,
                details={"command": args[0] if args else "git"},
            ) from exc
        if check and result.returncode != 0:
            stderr = result.stderr_text.strip()
            code, status, retryable = classify_git_error(stderr)
            raise GitCommandError(
                stderr or f"git {' '.join(args[:2])} failed with exit code {result.returncode}.",
                error_code=code,
                http_status=status,
                retryable=retryable,
                details={"returncode": result.returncode, "stderr": stderr},
            )
        return result

    def _emit_global(
        self,
        entity: str,
        entity_id: str,
        op: Literal["created", "updated", "deleted"],
        *,
        revision: int | None = None,
        payload: dict[str, JsonValue] | None = None,
        scope: dict[str, str] | None = None,
        event: str = "entity.changed",
    ) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        self._hub.publish_global(
            entity,
            entity_id,
            op,
            revision=revision,
            payload=payload,
            scope=scope,
            event=event,
        )

    async def _inspect_repo(self, rel_path: str, repo_real: str, is_worktree: bool) -> NestedRepoInfo:
        branch_res = await self._run_git(repo_real, ["symbolic-ref", "--short", "HEAD"], check=False, timeout=10.0)
        branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""
        if not branch:
            short_res = await self._run_git(repo_real, ["rev-parse", "--short", "HEAD"], check=False, timeout=10.0)
            branch = short_res.stdout_text.strip() if short_res.returncode == 0 else ""

        default_branch = await self._detect_default_branch(repo_real, fallback_branch=branch or None)

        remote_res = await self._run_git(repo_real, ["remote", "get-url", "origin"], check=False, timeout=10.0)
        raw_remote = remote_res.stdout_text.strip() if remote_res.returncode == 0 else ""
        remote_url = redact_url_credentials(raw_remote) if raw_remote else None
        provider = detect_git_provider(remote_url)

        dirty_res = await self._run_git(repo_real, ["status", "--porcelain"], check=False, timeout=10.0)
        is_dirty = dirty_res.returncode == 0 and bool(dirty_res.stdout_text.strip())

        return NestedRepoInfo(
            rel_path=rel_path,
            path=repo_real,
            branch=branch,
            default_branch=default_branch,
            remote_url=remote_url,
            git_provider=provider,
            is_dirty=is_dirty,
            is_worktree=is_worktree,
        )

    async def _detect_default_branch(self, repo_real: str, *, fallback_branch: str | None = None) -> str | None:
        sym = await self._run_git(
            repo_real,
            ["symbolic-ref", "--short", "refs/remotes/origin/HEAD"],
            check=False,
            timeout=10.0,
        )
        if sym.returncode == 0:
            raw = sym.stdout_text.strip()
            if raw.startswith("origin/"):
                return raw[len("origin/") :]
            if raw:
                return raw
        for candidate in ("main", "master"):
            check_ref = await self._run_git(
                repo_real,
                ["rev-parse", "--verify", f"refs/heads/{candidate}"],
                check=False,
                timeout=10.0,
            )
            if check_ref.returncode == 0:
                return candidate
        return fallback_branch

    async def discover_nested_repos(
        self,
        root_path: str | Path,
        *,
        max_depth: int = 8,
        max_repos: int = 200,
    ) -> list[NestedRepoInfo]:
        """递归发现项目目录树中的全部 Git 仓库（自动跳过噪声目录与逃逸符号链接）。"""
        root_real = await asyncio.to_thread(os.path.realpath, str(root_path))
        candidates = await asyncio.to_thread(
            _discover_git_dirs_sync,
            root_real,
            skip_dirs=DEFAULT_SKIP_DIRS,
            max_depth=max_depth,
            max_repos=max_repos,
        )
        sem = asyncio.Semaphore(16)

        async def _probe(rel: str, path: str, is_wt: bool) -> NestedRepoInfo:
            async with sem:
                return await self._inspect_repo(rel, path, is_wt)

        return list(await asyncio.gather(*(_probe(rel, path, is_wt) for rel, path, is_wt in candidates)))

    async def register_project(
        self,
        *,
        root_path: str,
        name: str | None = None,
        default_bot_id: str | None = None,
        host_id: str = "local",
    ) -> ProjectInfo:
        """注册本地目录为受管 Project，自动发现嵌套多仓并原子创建主 Worktree。"""
        if self._browser is not None:
            real_root = await self._browser.normalize_dir_path(root_path)
        else:
            real_root = await asyncio.to_thread(_expand_and_realpath_sync, root_path)
            exists, is_dir = await asyncio.to_thread(_exists_and_is_dir_sync, real_root)
            if not exists:
                raise ResourceNotFoundError(entity="directory", entity_id=real_root)
            if not is_dir:
                raise InvalidWorkspacePathError("Project root_path must be a directory.", details={"path": real_root})

        existing = await self._projects.get_by_root_path(real_root)
        if existing is not None:
            raise WorkspaceConflictError(
                f"Project already registered for path: {real_root}",
                details={"project_id": existing.id, "root_path": real_root},
            )

        if default_bot_id is not None:
            await self._require_active_bot(default_bot_id)

        discovered = await self.discover_nested_repos(real_root)
        root_repo = next((repo for repo in discovered if repo.rel_path == ""), None)
        nested_rel_paths = [repo.rel_path for repo in discovered if repo.rel_path != ""]
        project_name = (name.strip() if name else "") or os.path.basename(real_root) or real_root

        async with self._db.uow():
            project_row = await self._projects.create(
                name=project_name,
                root_path=real_root,
                host_id=host_id,
                is_git_repo=root_repo is not None,
                nested_repos=nested_rel_paths,
                default_branch=root_repo.default_branch if root_repo is not None else None,
                repo_remote=root_repo.remote_url if root_repo is not None else None,
                git_provider=root_repo.git_provider if root_repo is not None else None,
                default_bot_id=default_bot_id,
            )
            wt_row = await self._worktrees.create(
                project_id=project_row.id,
                repo_rel_path="",
                path=real_root,
                branch=root_repo.branch if root_repo is not None else "",
                base_branch=root_repo.default_branch if root_repo is not None else None,
                is_primary=True,
            )

        info = _project_row_to_info(project_row)
        self._emit_global(
            "project",
            info.id,
            "created",
            revision=info.revision,
            payload={"name": info.name, "nested_repos_count": len(info.nested_repos)},
            scope={"project_id": info.id},
        )
        self._emit_global(
            "worktree",
            wt_row.id,
            "created",
            revision=wt_row.revision,
            payload={"branch": wt_row.branch, "is_primary": True},
            scope={"project_id": info.id, "worktree_id": wt_row.id},
        )
        logger.info(
            "已注册 Project project_id={} path={} nested_repos={}",
            info.id,
            info.root_path,
            len(info.nested_repos),
        )
        return info

    async def get_project(self, project_id: str) -> ProjectInfo:
        """查询单个受管 Project，不存在时抛出 404。"""
        row = await self._projects.get(project_id)
        if row is None:
            raise ResourceNotFoundError(entity="project", entity_id=project_id)
        return _project_row_to_info(row)

    async def list_projects(
        self,
        *,
        include_archived: bool = False,
        cursor: str | None = None,
        limit: int = 50,
    ) -> tuple[list[ProjectInfo], str | None, bool]:
        """按 `(updated_at DESC, id DESC)` 游标分页列举受管 Project。"""
        decoded = decode_pair_cursor(cursor)
        async with self._db.read_session() as session:
            stmt = select(ProjectRow)
            if not include_archived:
                stmt = stmt.where(ProjectRow.archived_at.is_(None))
            if decoded is not None:
                stmt = stmt.where(tuple_(ProjectRow.updated_at, ProjectRow.id) < (decoded[0], decoded[1]))
            stmt = stmt.order_by(ProjectRow.updated_at.desc(), ProjectRow.id.desc()).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        has_more = len(rows) > limit
        page_rows = rows[:limit]
        next_cursor = encode_cursor(page_rows[-1].updated_at, page_rows[-1].id) if has_more and page_rows else None
        return ([_project_row_to_info(r) for r in page_rows], next_cursor, has_more)

    async def update_project(
        self,
        project_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        default_bot_id: str | Unset | None = UNSET,
        default_branch: str | Unset | None = UNSET,
        archived_at: str | Unset | None = UNSET,
    ) -> ProjectInfo:
        """按乐观锁 `expected_revision` 更新 Project 元数据。"""
        if not isinstance(default_bot_id, UnsetType) and default_bot_id is not None:
            await self._require_active_bot(default_bot_id)
        row = await self._projects.update(
            project_id,
            expected_revision=expected_revision,
            name=name,
            default_bot_id=default_bot_id,
            default_branch=default_branch,
            archived_at=archived_at,
        )
        info = _project_row_to_info(row)
        self._emit_global(
            "project",
            info.id,
            "updated",
            revision=info.revision,
            payload={"name": info.name, "default_bot_id": info.default_bot_id},
            scope={"project_id": info.id},
        )
        return info

    async def delete_project(self, project_id: str) -> None:
        """仅从控制面取消托管指定 Project，绝不删除磁盘上的仓库文件。"""
        await self._projects.delete(project_id)
        self._emit_global("project", project_id, "deleted", scope={"project_id": project_id})

    async def list_project_repos(self, project_id: str) -> list[NestedRepoInfo]:
        """检查并返回 Project 根仓与已发现嵌套子仓的实时分支、远端与脏状态。"""
        project = await self._require_project_row(project_id)
        rel_paths: list[str] = []
        if project.is_git_repo:
            rel_paths.append("")
        rel_paths.extend(_decode_json_list_str(project.nested_repos_json))
        if not rel_paths:
            return await self.discover_nested_repos(project.root_path)

        sem = asyncio.Semaphore(16)

        async def _probe_rel(rel: str) -> NestedRepoInfo | None:
            async with sem:
                target = await asyncio.to_thread(resolve_contained_path_sync, project.root_path, rel, label="repo_path")
                is_git, is_wt = await asyncio.to_thread(_detect_git_marker_sync, target)
                if not is_git:
                    return None
                return await self._inspect_repo(rel, target, is_wt)

        probed = await asyncio.gather(*(_probe_rel(rel) for rel in rel_paths))
        return [item for item in probed if item is not None]

    async def rescan_project_repos(self, project_id: str) -> tuple[ProjectInfo, list[NestedRepoInfo]]:
        """重新递归扫描项目目录树中的全部嵌套 Git 仓库并持久化 `projects.nested_repos_json`。"""
        project = await self._require_project_row(project_id)
        discovered = await self.discover_nested_repos(project.root_path)
        root_repo = next((repo for repo in discovered if repo.rel_path == ""), None)
        nested_rel_paths = [repo.rel_path for repo in discovered if repo.rel_path != ""]

        updated = await self._projects.update(
            project_id,
            expected_revision=project.revision,
            is_git_repo=root_repo is not None,
            nested_repos=nested_rel_paths,
            default_branch=root_repo.default_branch if root_repo is not None else None,
            repo_remote=root_repo.remote_url if root_repo is not None else None,
            git_provider=root_repo.git_provider if root_repo is not None else None,
        )
        info = _project_row_to_info(updated)
        self._emit_global(
            "project",
            info.id,
            "updated",
            revision=info.revision,
            payload={"nested_repos": _json_str_list(info.nested_repos)},
            scope={"project_id": info.id},
        )
        return (info, discovered)

    async def list_worktrees(
        self,
        project_id: str,
        *,
        hide_bot_workspaces: bool = False,
        cursor: str | None = None,
        limit: int = 50,
    ) -> tuple[list[WorktreeInfo], str | None, bool]:
        """按 Project 游标分页查询 Worktree 列表，支持 `hide_bot_workspaces` 去重。"""
        await self._require_project_row(project_id)
        cursor_parts = decode_cursor_parts(cursor, 3)
        decoded_key: tuple[int, str, str] | None = None
        if cursor_parts is not None:
            if cursor_parts[0] not in ("0", "1"):
                raise InvalidWorkspacePathError("Invalid worktree pagination cursor.")
            decoded_key = (int(cursor_parts[0]), cursor_parts[1], cursor_parts[2])
        async with self._db.read_session() as session:
            stmt = select(WorktreeRow).where(WorktreeRow.project_id == project_id)
            if hide_bot_workspaces:
                stmt = stmt.where(WorktreeRow.owner_bot_id.is_(None))
            if decoded_key is not None:
                stmt = stmt.where(tuple_(WorktreeRow.is_primary, WorktreeRow.updated_at, WorktreeRow.id) < decoded_key)
            stmt = stmt.order_by(
                WorktreeRow.is_primary.desc(),
                WorktreeRow.updated_at.desc(),
                WorktreeRow.id.desc(),
            ).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        has_more = len(rows) > limit
        page_rows = rows[:limit]
        next_cursor = (
            encode_cursor(page_rows[-1].is_primary, page_rows[-1].updated_at, page_rows[-1].id)
            if has_more and page_rows
            else None
        )
        return ([_worktree_row_to_info(r) for r in page_rows], next_cursor, has_more)

    async def get_worktree(self, worktree_id: str) -> WorktreeInfo:
        """查询单个 Worktree 详情。"""
        row = await self._require_worktree_row(worktree_id)
        return _worktree_row_to_info(row)

    async def list_git_worktrees(self, project_id: str, *, repo_rel_path: str = "") -> list[GitWorktreeListItem]:
        """执行 `git worktree list --porcelain` 返回底层 Git Worktree 列表。"""
        project = await self._require_project_row(project_id)
        repo_dir = await self._resolve_project_repo_dir(project, repo_rel_path)
        res = await self._run_git(repo_dir, ["worktree", "list", "--porcelain"])
        return _parse_worktree_porcelain(res.stdout_text)

    async def prune_worktrees(self, project_id: str, *, repo_rel_path: str | None = None) -> list[str]:
        """对单仓或项目内全部仓库执行 `git worktree prune`，返回已清理的仓库相对路径列表。"""
        project = await self._require_project_row(project_id)
        targets: list[str]
        if repo_rel_path is not None:
            targets = [repo_rel_path]
        else:
            targets = []
            if project.is_git_repo:
                targets.append("")
            targets.extend(_decode_json_list_str(project.nested_repos_json))
        pruned: list[str] = []
        for rel in targets:
            repo_dir = await self._resolve_project_repo_dir(project, rel)
            await self._run_git(repo_dir, ["worktree", "prune"])
            pruned.append(rel)
        return pruned

    async def create_worktree(
        self,
        project_id: str,
        *,
        branch: str,
        base_branch: str | None = None,
        create_branch: bool = True,
        start_from_remote: bool = False,
        repo_rel_paths: Sequence[str] | None = None,
        display_name: str | None = None,
        emoji: str | None = None,
        owner_bot_id: str | None = None,
        parent_worktree_id: str | None = None,
    ) -> list[WorktreeInfo]:
        """单仓或多仓协调创建 Git Worktree，失败时自动回滚磁盘半成品并原子写库。"""
        project = await self._require_project_row(project_id)
        safe_branch = validate_git_ref_arg(branch, label="branch")
        safe_base = validate_git_ref_arg(base_branch, label="base_branch") if base_branch else None
        if owner_bot_id is not None:
            await self._require_active_bot(owner_bot_id)
        if parent_worktree_id is not None:
            await self._require_worktree_row(parent_worktree_id)

        targets = self._resolve_create_targets(project, repo_rel_paths)
        created_on_disk: list[tuple[str, str, str, str | None]] = []

        try:
            for rel_path in targets:
                repo_dir = await self._resolve_project_repo_dir(project, rel_path)
                wt_path = await self._allocate_worktree_path(project, rel_path, safe_branch)
                start_point = await self._resolve_start_point(
                    repo_dir,
                    base_branch=safe_base,
                    start_from_remote=start_from_remote,
                )
                await self._git_worktree_add(
                    repo_dir=repo_dir,
                    wt_path=wt_path,
                    branch=safe_branch,
                    create_branch=create_branch,
                    start_point=start_point,
                )
                real_wt_path = await asyncio.to_thread(os.path.realpath, wt_path)
                created_on_disk.append((rel_path, repo_dir, real_wt_path, start_point))
        except Exception:
            for _rel, repo_dir, real_wt_path, _sp in reversed(created_on_disk):
                await self._run_git(repo_dir, ["worktree", "remove", "--force", "--", real_wt_path], check=False)
                await self._run_git(repo_dir, ["worktree", "prune"], check=False)
            raise

        created_rows: list[WorktreeRow] = []
        async with self._db.uow():
            for rel_path, _repo_dir, real_wt_path, start_point in created_on_disk:
                wt_name = display_name
                if wt_name and len(created_on_disk) > 1 and rel_path:
                    wt_name = f"{wt_name} ({rel_path})"
                row = await self._worktrees.create(
                    project_id=project_id,
                    repo_rel_path=rel_path,
                    path=real_wt_path,
                    branch=safe_branch,
                    base_branch=safe_base or start_point,
                    is_primary=False,
                    owner_bot_id=owner_bot_id,
                    parent_worktree_id=parent_worktree_id,
                    display_name=wt_name,
                    emoji=emoji,
                )
                created_rows.append(row)

        infos = [_worktree_row_to_info(row) for row in created_rows]
        for info in infos:
            scope: dict[str, str] = {"project_id": project_id, "worktree_id": info.id}
            if info.owner_bot_id is not None:
                scope["bot_id"] = info.owner_bot_id
            self._emit_global(
                "worktree",
                info.id,
                "created",
                revision=info.revision,
                payload={"branch": info.branch, "repo_rel_path": info.repo_rel_path},
                scope=scope,
            )
        return infos

    async def update_worktree(
        self,
        worktree_id: str,
        *,
        expected_revision: int,
        display_name: str | Unset | None = UNSET,
        emoji: str | Unset | None = UNSET,
        kanban_status: KanbanStatus | Unset = UNSET,
        notes_md: str | Unset = UNSET,
        pr_url: str | Unset | None = UNSET,
        linked_refs: Sequence[LinkedRef] | Unset = UNSET,
        parent_worktree_id: str | Unset | None = UNSET,
    ) -> WorktreeInfo:
        """按乐观锁 `expected_revision` 更新 Worktree 元数据（支持 `pr_url` 便捷写入 `linked_refs`）。"""
        if not isinstance(parent_worktree_id, UnsetType) and parent_worktree_id is not None:
            if parent_worktree_id == worktree_id:
                raise InvalidWorkspacePathError("Worktree cannot be its own parent.")
            await self._require_worktree_row(parent_worktree_id)

        resolved_refs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(linked_refs, UnsetType):
            resolved_refs = [ref.model_dump(exclude_none=True) for ref in linked_refs]
            if not isinstance(pr_url, UnsetType):
                existing_models = [LinkedRef.model_validate(item) for item in resolved_refs]
                resolved_refs = _merge_pr_url_into_refs(existing_models, pr_url)
        elif not isinstance(pr_url, UnsetType):
            current = await self._require_worktree_row(worktree_id)
            resolved_refs = _merge_pr_url_into_refs(_decode_linked_refs(current.linked_refs_json), pr_url)

        row = await self._worktrees.update(
            worktree_id,
            expected_revision=expected_revision,
            display_name=display_name,
            emoji=emoji,
            kanban_status=kanban_status,
            notes_md=notes_md,
            linked_refs=resolved_refs,
            parent_worktree_id=parent_worktree_id,
        )
        info = _worktree_row_to_info(row)
        self._emit_global(
            "worktree",
            info.id,
            "updated",
            revision=info.revision,
            payload={"display_name": info.display_name, "kanban_status": info.kanban_status, "pr_url": info.pr_url},
            scope={"project_id": info.project_id, "worktree_id": info.id},
        )
        return info

    async def delete_worktree(
        self,
        worktree_id: str,
        *,
        force: bool = False,
        delete_branch: bool = False,
    ) -> None:
        """移除非主 Git Worktree；删除前执行脏工作区检查（除非显式 `force=True`）。"""
        wt = await self._require_worktree_row(worktree_id)
        if wt.is_primary:
            raise WorkspaceConflictError(
                "Primary project worktree cannot be deleted directly; unregister the project instead.",
                details={"worktree_id": worktree_id},
            )
        project = await self._require_project_row(wt.project_id)
        repo_dir = await self._resolve_project_repo_dir(project, wt.repo_rel_path)

        wt_exists = await asyncio.to_thread(os.path.isdir, wt.path)
        if wt_exists and not force:
            status_res = await self._run_git(wt.path, ["status", "--porcelain"], check=False, timeout=15.0)
            dirty_lines = [line for line in status_res.stdout_text.splitlines() if line.strip()]
            if dirty_lines:
                raise WorktreeDirtyError(
                    f"Worktree '{worktree_id}' has {len(dirty_lines)} uncommitted change(s); "
                    "pass force=true to delete.",
                    details={
                        "worktree_id": worktree_id,
                        "dirty_count": len(dirty_lines),
                        "sample_entries": _json_str_list(dirty_lines[:10]),
                    },
                )

        if wt_exists:
            remove_args = ["worktree", "remove"]
            if force:
                remove_args.append("--force")
            remove_args.extend(["--", wt.path])
            await self._run_git(repo_dir, remove_args)
        await self._run_git(repo_dir, ["worktree", "prune"], check=False)

        if delete_branch and wt.branch:
            flag = "-D" if force else "-d"
            await self._run_git(repo_dir, ["branch", flag, "--", wt.branch], check=False)

        await self._worktrees.delete(worktree_id)
        self._emit_global(
            "worktree",
            worktree_id,
            "deleted",
            scope={"project_id": wt.project_id, "worktree_id": worktree_id},
        )

    async def sleep_worktree(self, worktree_id: str, *, expected_revision: int | None = None) -> WorktreeInfo:
        """休眠 Worktree（调用可选停机钩子清理空闲 PTY/Watcher，完整保留磁盘目录）。"""
        wt = await self._require_worktree_row(worktree_id)
        rev = wt.revision if expected_revision is None else expected_revision
        if wt.sleep_state != "sleeping" and self._on_worktree_sleep is not None:
            await self._on_worktree_sleep(worktree_id)
        row = await self._worktrees.update(worktree_id, expected_revision=rev, sleep_state="sleeping")
        info = _worktree_row_to_info(row)
        self._emit_global(
            "worktree",
            info.id,
            "updated",
            revision=info.revision,
            payload={"sleep_state": info.sleep_state},
            scope={"project_id": info.project_id, "worktree_id": info.id},
        )
        return info

    async def wake_worktree(self, worktree_id: str, *, expected_revision: int | None = None) -> WorktreeInfo:
        """唤醒处于休眠态的 Worktree。"""
        wt = await self._require_worktree_row(worktree_id)
        rev = wt.revision if expected_revision is None else expected_revision
        row = await self._worktrees.update(worktree_id, expected_revision=rev, sleep_state="active")
        info = _worktree_row_to_info(row)
        self._emit_global(
            "worktree",
            info.id,
            "updated",
            revision=info.revision,
            payload={"sleep_state": info.sleep_state},
            scope={"project_id": info.project_id, "worktree_id": info.id},
        )
        return info

    async def handover_worktree(
        self,
        worktree_id: str,
        *,
        target_bot_id: str,
        instruction: str | None = None,
        harness_policy: HandoverHarnessPolicy = "keep_current",
        expected_revision: int | None = None,
    ) -> WorktreeHandoverResult:
        """零中断移交 Worktree 及其绑定活跃会话至目标 Bot（单短事务原子更新，不中断运行中 Run）。"""
        target_bot = await self._require_active_bot(target_bot_id)
        now = self._db.now()
        transferred_ids: list[str] = []

        async with self._db.uow() as uow:
            wt = await uow.session.get(WorktreeRow, worktree_id)
            if wt is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
            if expected_revision is not None and wt.revision != expected_revision:
                raise RevisionConflictError(
                    entity="worktree",
                    entity_id=worktree_id,
                    expected_revision=expected_revision,
                    current_revision=wt.revision,
                )
            wt.owner_bot_id = target_bot_id
            wt.revision += 1
            wt.updated_at = now

            sess_stmt = select(SessionRow).where(
                SessionRow.worktree_id == worktree_id,
                SessionRow.archived_at.is_(None),
                SessionRow.session_kind != "home",
            )
            sessions = list((await uow.session.execute(sess_stmt)).scalars().all())
            for sess in sessions:
                sess.bot_id = target_bot_id
                if harness_policy == "switch_on_next_turn" and target_bot.default_harness_id != sess.harness_id:
                    sess.pending_harness_switch = target_bot.default_harness_id
                sess.revision += 1
                sess.updated_at = now
                transferred_ids.append(sess.id)
                uow.track(
                    "session",
                    "updated",
                    sess.id,
                    scope={
                        "bot_id": target_bot_id,
                        "project_id": wt.project_id,
                        "worktree_id": worktree_id,
                        "session_id": sess.id,
                    },
                    revision=sess.revision,
                    patch={"bot_id": target_bot_id, "harness_policy": harness_policy},
                )
            await uow.session.flush()
            uow.track(
                "worktree",
                "updated",
                worktree_id,
                scope={"project_id": wt.project_id, "worktree_id": worktree_id, "bot_id": target_bot_id},
                revision=wt.revision,
                patch={"owner_bot_id": target_bot_id, "transferred_session_ids": transferred_ids},
            )
            wt_info = _worktree_row_to_info(wt)

        self._emit_global(
            "worktree",
            wt_info.id,
            "updated",
            revision=wt_info.revision,
            payload={
                "owner_bot_id": target_bot_id,
                "transferred_session_ids": _json_str_list(transferred_ids),
            },
            scope={"project_id": wt_info.project_id, "worktree_id": wt_info.id, "bot_id": target_bot_id},
        )
        return WorktreeHandoverResult(
            worktree=wt_info,
            target_bot_id=target_bot_id,
            transferred_session_ids=transferred_ids,
            harness_policy=harness_policy,
            instruction=instruction,
        )

    async def get_status(self, worktree_id: str, *, repo_path: str | None = None) -> GitStatusResult:
        """执行 `git status --porcelain=v2 --branch -z -uall` 并返回结构化状态。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        res = await self._run_git(repo_dir, ["status", "--porcelain=v2", "--branch", "-z", "-uall"])
        return _parse_porcelain_v2_z(res.stdout, worktree_id=worktree_id, repo_path=norm_rel)

    async def get_diff(
        self,
        worktree_id: str,
        *,
        scope: str = "uncommitted",
        repo_path: str | None = None,
        base_ref: str | None = None,
        exclude_tests: bool = False,
        path: str | None = None,
        include_hunks: bool = False,
    ) -> GitDiffResult:
        """计算 5 维作用域 Diff（branch/uncommitted/latest_turn/turn:{id}/commit:{sha}），支持测试过滤与 2MB 截断。"""
        wt = await self._require_worktree_row(worktree_id)
        project = await self._require_project_row(wt.project_id)
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        filter_path = validate_git_pathspec(path, label="path") if path is not None else None
        want_hunks = include_hunks or (filter_path is not None)

        resolved_base, resolved_target, include_untracked, empty_result = await self._resolve_diff_scope(
            wt=wt,
            project=project,
            repo_dir=repo_dir,
            scope=scope,
            base_ref=base_ref,
        )
        if empty_result:
            return GitDiffResult(
                worktree_id=worktree_id,
                repo_path=norm_rel,
                scope=scope,
                base_ref=resolved_base,
                target_ref=resolved_target,
                exclude_tests=exclude_tests,
            )

        diff_refs = self._build_diff_ref_args(resolved_base, resolved_target)
        tracked_entries, excluded_tests = await self._collect_tracked_diff_entries(
            repo_dir=repo_dir,
            diff_refs=diff_refs,
            base_ref=resolved_base,
            target_ref=resolved_target,
            exclude_tests=exclude_tests,
            filter_path=filter_path,
            want_hunks=want_hunks,
        )

        untracked_entries: list[DiffFileEntry] = []
        if include_untracked:
            untracked_entries, untracked_excluded = await self._collect_untracked_diff_entries(
                repo_dir=repo_dir,
                exclude_tests=exclude_tests,
                filter_path=filter_path,
                want_hunks=want_hunks,
            )
            excluded_tests += untracked_excluded

        all_files = sorted([*tracked_entries, *untracked_entries], key=lambda f: f.path)
        return GitDiffResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            scope=scope,
            base_ref=resolved_base,
            target_ref=resolved_target,
            exclude_tests=exclude_tests,
            excluded_test_files=excluded_tests,
            total_files=len(all_files),
            total_added=sum(f.added for f in all_files),
            total_deleted=sum(f.deleted for f in all_files),
            files=all_files,
        )

    async def stage_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """暂存指定路径或全部改动。"""
        repo_dir, _ = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        if all_files:
            await self._run_git(repo_dir, ["add", "-A"])
        else:
            if not paths:
                raise InvalidWorkspacePathError("paths must not be empty when all_files=false.")
            safe_paths = [validate_git_pathspec(p, label="paths") for p in paths]
            await self._run_git(repo_dir, ["add", "--", *safe_paths])
        return await self.get_status(worktree_id, repo_path=repo_path)

    async def unstage_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """取消暂存指定路径或全部改动。"""
        repo_dir, _ = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        has_head = (await self._run_git(repo_dir, ["rev-parse", "--verify", "HEAD"], check=False)).returncode == 0
        if all_files:
            if has_head:
                await self._run_git(repo_dir, ["reset", "HEAD"])
            else:
                await self._run_git(repo_dir, ["rm", "--cached", "-r", "--quiet", "--", "."], check=False)
        else:
            if not paths:
                raise InvalidWorkspacePathError("paths must not be empty when all_files=false.")
            safe_paths = [validate_git_pathspec(p, label="paths") for p in paths]
            if has_head:
                await self._run_git(repo_dir, ["reset", "HEAD", "--", *safe_paths])
            else:
                await self._run_git(repo_dir, ["rm", "--cached", "--quiet", "--", *safe_paths])
        return await self.get_status(worktree_id, repo_path=repo_path)

    async def commit(
        self,
        worktree_id: str,
        *,
        message: str,
        strip_agent_coauthors: bool = True,
        amend: bool = False,
        allow_empty: bool = False,
        repo_path: str | None = None,
    ) -> GitCommitResult:
        """执行 Git 提交，默认自动剥离 AI `Co-Authored-By:` 署名行并保留人类协作者。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        final_message = message
        stripped_count = 0
        if strip_agent_coauthors:
            final_message, stripped_count = strip_agent_coauthors_fn(message)
        if not final_message.strip():
            raise InvalidWorkspacePathError("Commit message must not be empty.")

        args = ["commit", "-F", "-"]
        if amend:
            args.append("--amend")
        if allow_empty:
            args.append("--allow-empty")
        await self._run_git(repo_dir, args, stdin_data=final_message.encode("utf-8"))

        sha = (await self._run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        short_sha = (await self._run_git(repo_dir, ["rev-parse", "--short", "HEAD"])).stdout_text.strip()
        branch_res = await self._run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"], check=False)
        branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""

        self._emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "commit", "commit_sha": sha, "branch": branch},
            scope={"worktree_id": worktree_id},
        )
        return GitCommitResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            commit_sha=sha,
            short_sha=short_sha,
            branch=branch,
            message=final_message,
            stripped_coauthors_count=stripped_count,
        )

    async def merge(
        self,
        worktree_id: str,
        *,
        source_branch: str,
        strategy: MergeStrategy = "merge",
        message: str | None = None,
        strip_agent_coauthors: bool = True,
        no_ff: bool = False,
        repo_path: str | None = None,
    ) -> GitMergeResult:
        """合并或 Squash 指定分支，默认自动剥离 AI `Co-Authored-By:` 署名行。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        safe_source = validate_git_ref_arg(source_branch, label="source_branch")
        branch_res = await self._run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"], check=False)
        target_branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""

        if strategy == "ff_only":
            await self._run_git(repo_dir, ["merge", "--ff-only", "--", safe_source])
            sha = (await self._run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
            return GitMergeResult(
                worktree_id=worktree_id,
                repo_path=norm_rel,
                commit_sha=sha,
                source_branch=safe_source,
                target_branch=target_branch,
                strategy=strategy,
                fast_forward=True,
                stripped_coauthors_count=0,
            )

        if strategy == "squash":
            return await self._merge_squash(
                worktree_id=worktree_id,
                repo_dir=repo_dir,
                norm_rel=norm_rel,
                safe_source=safe_source,
                target_branch=target_branch,
                message=message,
                strip_coauthors=strip_agent_coauthors,
            )

        return await self._merge_regular(
            worktree_id=worktree_id,
            repo_dir=repo_dir,
            norm_rel=norm_rel,
            safe_source=safe_source,
            target_branch=target_branch,
            message=message,
            strip_coauthors=strip_agent_coauthors,
            no_ff=no_ff,
        )

    async def push(
        self,
        worktree_id: str,
        *,
        remote: str = "origin",
        branch: str | None = None,
        set_upstream: bool = False,
        force_with_lease: bool = False,
        repo_path: str | None = None,
    ) -> GitPushResult:
        """显式触发 `git push`（永不自动调用，禁用交互式凭据弹窗）。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        safe_remote = validate_git_ref_arg(remote, label="remote")
        if branch is not None:
            safe_branch = validate_git_ref_arg(branch, label="branch")
        else:
            sym = await self._run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"])
            safe_branch = sym.stdout_text.strip()

        args = ["push"]
        if set_upstream:
            args.append("--set-upstream")
        if force_with_lease:
            args.append("--force-with-lease")
        args.extend(["--", safe_remote, safe_branch])
        res = await self._run_git(repo_dir, args, timeout=60.0)
        return GitPushResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            remote=safe_remote,
            branch=safe_branch,
            output=(res.stdout_text + res.stderr_text).strip(),
        )

    async def create_checkpoint(
        self,
        worktree_id: str,
        *,
        message: str = "ello-checkpoint",
        repo_path: str | None = None,
    ) -> GitCheckpointResult:
        """通过 `git stash create` 生成非侵入轻量快照，不污染用户分支历史与 stash 列表。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        head_res = await self._run_git(repo_dir, ["rev-parse", "--verify", "HEAD"], check=False)
        if head_res.returncode != 0:
            raise GitCommandError(
                "Cannot create checkpoint in a repository with no commits yet.",
                error_code="GIT_UNBORN_HEAD",
                http_status=400,
            )
        head_oid = head_res.stdout_text.strip()

        identity_args = await self._checkpoint_identity_args(repo_dir)
        stash_res = await self._run_git(repo_dir, [*identity_args, "stash", "create", message])
        stash_oid = stash_res.stdout_text.strip()
        has_local_changes = bool(stash_oid)
        checkpoint_ref = stash_oid if has_local_changes else head_oid

        # 将快照对象固定在私有命名空间 refs/ello/checkpoints/ 下，防 gc 回收且不出现在 branch/tag/stash 中。
        await self._run_git(
            repo_dir,
            ["update-ref", f"refs/ello/checkpoints/{checkpoint_ref}", checkpoint_ref],
            check=False,
        )
        return GitCheckpointResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            checkpoint_ref=checkpoint_ref,
            head_oid=head_oid,
            has_local_changes=has_local_changes,
            created_at=utc_iso_now(),
        )

    async def restore_checkpoint(
        self,
        worktree_id: str,
        *,
        checkpoint_ref: str,
        create_backup: bool = True,
        clean_untracked: bool = False,
        repo_path: str | None = None,
    ) -> GitCheckpointRestoreResult:
        """将工作区精准回滚到指定 Checkpoint 快照（支持 D4 `revert_files=true` 且自动留存回滚前备份）。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        safe_ref = validate_git_ref_arg(checkpoint_ref, label="checkpoint_ref")
        verify = await self._run_git(repo_dir, ["rev-parse", "--verify", f"{safe_ref}^{{commit}}"], check=False)
        if verify.returncode != 0:
            raise ResourceNotFoundError(entity="git_checkpoint", entity_id=safe_ref)
        resolved_ref = verify.stdout_text.strip()

        backup_ref: str | None = None
        if create_backup:
            backup = await self.create_checkpoint(worktree_id, message="ello-pre-restore", repo_path=repo_path)
            backup_ref = backup.checkpoint_ref

        await self._run_git(repo_dir, ["read-tree", "--reset", "-u", f"{resolved_ref}^{{tree}}"])

        # 仅当快照为 `git stash create` 产生的索引父提交（subject 以 `index on ` 开头）时恢复暂存区；
        # 否则（例如洁净仓库或普通合并提交）将索引对齐 HEAD，避免误用普通 merge commit 的第 2 父提交。
        index_tree = await self._resolve_stash_index_tree(repo_dir, resolved_ref)
        if index_tree is not None:
            await self._run_git(repo_dir, ["read-tree", index_tree])
        else:
            await self._run_git(repo_dir, ["read-tree", "HEAD"])

        if clean_untracked:
            await self._run_git(repo_dir, ["clean", "-fd"])

        self._emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "checkpoint_restored", "restored_ref": resolved_ref},
            scope={"worktree_id": worktree_id},
        )
        return GitCheckpointRestoreResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            restored_ref=resolved_ref,
            backup_checkpoint_ref=backup_ref,
            restored_at=utc_iso_now(),
        )

    async def get_worktree_repo_context(
        self,
        worktree_id: str,
        *,
        repo_path: str | None = None,
    ) -> tuple[str, str, str, str | None, GitProvider | None]:
        """供 `PrService` 等协作服务查询 Worktree 对应仓库的 `(repo_dir, repo_rel, branch, remote_url, provider)`。"""
        repo_dir, norm_rel = await self._resolve_worktree_repo_dir(worktree_id, repo_path)
        branch_res = await self._run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"], check=False, timeout=10.0)
        branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""
        remote_res = await self._run_git(repo_dir, ["remote", "get-url", "origin"], check=False, timeout=10.0)
        raw_remote = remote_res.stdout_text.strip() if remote_res.returncode == 0 else ""
        remote_url = redact_url_credentials(raw_remote) if raw_remote else None
        provider = detect_git_provider(remote_url)
        return (repo_dir, norm_rel, branch, remote_url, provider)

    # ==================== 内部辅助方法 ====================

    async def _checkpoint_identity_args(self, repo_dir: str) -> list[str]:
        """当仓库与全局均未配置 Git 身份时，为非侵入 `git stash create` 快照提供兜底 `-c` 参数。"""
        args: list[str] = []
        name_res = await self._run_git(repo_dir, ["config", "--get", "user.name"], check=False, timeout=10.0)
        if name_res.returncode != 0 or not name_res.stdout_text.strip():
            args.extend(["-c", "user.name=Ello Checkpoint"])
        email_res = await self._run_git(repo_dir, ["config", "--get", "user.email"], check=False, timeout=10.0)
        if email_res.returncode != 0 or not email_res.stdout_text.strip():
            args.extend(["-c", "user.email=checkpoint@ello.local"])
        return args

    async def _resolve_stash_index_tree(self, repo_dir: str, resolved_ref: str) -> str | None:
        parent2 = await self._run_git(repo_dir, ["rev-parse", "--verify", f"{resolved_ref}^2"], check=False)
        if parent2.returncode != 0:
            return None
        subject_res = await self._run_git(repo_dir, ["log", "-1", "--format=%s", f"{resolved_ref}^2"], check=False)
        if subject_res.returncode != 0 or not subject_res.stdout_text.strip().startswith("index on "):
            return None
        tree_res = await self._run_git(repo_dir, ["rev-parse", "--verify", f"{resolved_ref}^2^{{tree}}"], check=False)
        return tree_res.stdout_text.strip() if tree_res.returncode == 0 else None

    async def _require_project_row(self, project_id: str) -> ProjectRow:
        row = await self._projects.get(project_id)
        if row is None:
            raise ResourceNotFoundError(entity="project", entity_id=project_id)
        return row

    async def _require_worktree_row(self, worktree_id: str) -> WorktreeRow:
        row = await self._worktrees.get(worktree_id)
        if row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        return row

    async def _require_active_bot(self, bot_id: str) -> BotRow:
        async with self._db.read_session() as session:
            bot = await session.get(BotRow, bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        if bot.archived_at is not None:
            raise WorkspaceConflictError(
                f"Target bot '{bot_id}' is archived.",
                details={"bot_id": bot_id},
            )
        return bot

    async def _resolve_project_repo_dir(self, project: ProjectRow, repo_rel_path: str) -> str:
        target = await asyncio.to_thread(
            resolve_contained_path_sync,
            project.root_path,
            repo_rel_path,
            label="repo_path",
        )
        is_git, _ = await asyncio.to_thread(_detect_git_marker_sync, target)
        if not is_git:
            raise NotAGitRepositoryError(
                f"Directory is not a Git repository: {repo_rel_path or '.'}",
                details={"repo_path": repo_rel_path},
            )
        return target

    async def _resolve_worktree_repo_dir(self, worktree_id: str, repo_path: str | None) -> tuple[str, str]:
        wt = await self._require_worktree_row(worktree_id)
        rel = "" if repo_path is None else repo_path.strip().replace("\\", "/").strip("/")
        if rel:
            target = await asyncio.to_thread(resolve_contained_path_sync, wt.path, rel, label="repo_path")
        else:
            target = wt.path
        is_git, _ = await asyncio.to_thread(_detect_git_marker_sync, target)
        if not is_git:
            raise NotAGitRepositoryError(
                f"Worktree path is not a Git repository: {rel or '.'}",
                details={"worktree_id": worktree_id, "repo_path": rel},
            )
        return (target, rel)

    def _resolve_create_targets(self, project: ProjectRow, repo_rel_paths: Sequence[str] | None) -> list[str]:
        if repo_rel_paths:
            seen: list[str] = []
            for raw in repo_rel_paths:
                norm = raw.strip().replace("\\", "/").strip("/")
                if norm not in seen:
                    seen.append(norm)
            return seen
        if project.is_git_repo:
            return [""]
        nested = _decode_json_list_str(project.nested_repos_json)
        if len(nested) == 1:
            return [nested[0]]
        if not nested:
            raise NotAGitRepositoryError(
                "Project has no Git repositories to create a worktree from.",
                details={"project_id": project.id},
            )
        raise InvalidWorkspacePathError(
            "Multi-repo project requires explicit repo_rel_paths.",
            details={"project_id": project.id, "available_repos": _json_str_list(nested)},
        )

    async def _allocate_worktree_path(self, project: ProjectRow, repo_rel_path: str, branch: str) -> str:
        base_root = (
            self._worktrees_base_dir
            if self._worktrees_base_dir is not None
            else Path(project.root_path).parent / ".ello-worktrees"
        )
        branch_slug = _slugify_segment(branch)
        repo_slug = _slugify_segment(repo_rel_path) if repo_rel_path else "root"
        parent_dir = base_root / project.id
        await asyncio.to_thread(parent_dir.mkdir, parents=True, exist_ok=True)
        candidate = parent_dir / f"{branch_slug}-{repo_slug}"
        suffix = 1
        while await asyncio.to_thread(os.path.lexists, str(candidate)):
            suffix += 1
            candidate = parent_dir / f"{branch_slug}-{repo_slug}-{suffix}"
        return str(candidate)

    async def _resolve_start_point(
        self,
        repo_dir: str,
        *,
        base_branch: str | None,
        start_from_remote: bool,
    ) -> str | None:
        if base_branch is None:
            return None
        if start_from_remote and not base_branch.startswith("origin/"):
            remote_ref = f"origin/{base_branch}"
            check = await self._run_git(repo_dir, ["rev-parse", "--verify", remote_ref], check=False)
            if check.returncode == 0:
                return remote_ref
        return base_branch

    async def _git_worktree_add(
        self,
        *,
        repo_dir: str,
        wt_path: str,
        branch: str,
        create_branch: bool,
        start_point: str | None,
    ) -> None:
        args = ["worktree", "add"]
        if create_branch:
            args.extend(["-b", branch, "--", wt_path])
            if start_point is not None:
                args.append(start_point)
        else:
            args.extend(["--", wt_path, branch])
        await self._run_git(repo_dir, args)

    async def _resolve_diff_scope(
        self,
        *,
        wt: WorktreeRow,
        project: ProjectRow,
        repo_dir: str,
        scope: str,
        base_ref: str | None,
    ) -> tuple[str | None, str | None, bool, bool]:
        """解析 5 维 Diff scope，返回 `(base_ref, target_ref, include_untracked, is_empty)`。"""
        if scope == "uncommitted":
            has_head = (await self._run_git(repo_dir, ["rev-parse", "--verify", "HEAD"], check=False)).returncode == 0
            return ("HEAD" if has_head else EMPTY_TREE_SHA, None, True, False)

        if scope == "branch":
            return await self._resolve_branch_scope(wt, project, repo_dir, base_ref)

        if scope == "latest_turn":
            return await self._resolve_latest_turn_scope(wt.id)

        if scope.startswith("turn:"):
            return await self._resolve_turn_scope(wt.id, scope[5:])

        if scope.startswith("commit:"):
            return await self._resolve_commit_scope(repo_dir, scope[7:])

        raise InvalidWorkspacePathError(
            f"Unsupported diff scope: {scope}",
            details={"scope": scope},
        )

    async def _resolve_branch_scope(
        self,
        wt: WorktreeRow,
        project: ProjectRow,
        repo_dir: str,
        base_ref: str | None,
    ) -> tuple[str | None, str | None, bool, bool]:
        if base_ref is not None:
            safe_base = validate_git_ref_arg(base_ref, label="base_ref")
            verify = await self._run_git(repo_dir, ["rev-parse", "--verify", f"{safe_base}^{{commit}}"], check=False)
            if verify.returncode != 0:
                raise GitCommandError(
                    f"Unknown base_ref: {safe_base}",
                    error_code="GIT_INVALID_REF",
                    http_status=400,
                    details={"base_ref": safe_base},
                )
            effective_base = safe_base
        else:
            effective_base = wt.base_branch or project.default_branch
            if effective_base is None:
                effective_base = await self._detect_default_branch(repo_dir)
        if effective_base is None:
            return (EMPTY_TREE_SHA, None, True, False)

        mb = await self._run_git(repo_dir, ["merge-base", effective_base, "HEAD"], check=False)
        if mb.returncode == 0 and mb.stdout_text.strip():
            return (mb.stdout_text.strip(), None, True, False)
        return (effective_base, None, True, False)

    async def _resolve_latest_turn_scope(self, worktree_id: str) -> tuple[str | None, str | None, bool, bool]:
        async with self._db.read_session() as session:
            stmt = (
                select(SessionNodeRow)
                .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                .where(
                    SessionRow.worktree_id == worktree_id,
                    SessionNodeRow.is_on_active_branch == 1,
                    SessionNodeRow.git_checkpoint_ref.is_not(None),
                )
                .order_by(SessionNodeRow.created_at.desc(), SessionNodeRow.seq.desc())
                .limit(1)
            )
            node = (await session.execute(stmt)).scalar_one_or_none()
        if node is None or not node.git_checkpoint_ref:
            return (None, None, False, True)
        return (node.git_checkpoint_ref, None, True, False)

    async def _resolve_turn_scope(
        self,
        worktree_id: str,
        turn_id: str,
    ) -> tuple[str | None, str | None, bool, bool]:
        cleaned = turn_id.strip()
        if not cleaned:
            raise InvalidWorkspacePathError("turn scope requires a non-empty turn/node ID.")
        async with self._db.read_session() as session:
            by_node = (
                select(SessionNodeRow)
                .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                .where(
                    SessionRow.worktree_id == worktree_id,
                    SessionNodeRow.node_id == cleaned,
                    SessionNodeRow.git_checkpoint_ref.is_not(None),
                )
                .limit(1)
            )
            node = (await session.execute(by_node)).scalar_one_or_none()
            matched_by_run = False
            if node is None:
                by_run = (
                    select(SessionNodeRow)
                    .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                    .where(
                        SessionRow.worktree_id == worktree_id,
                        SessionNodeRow.run_id == cleaned,
                        SessionNodeRow.git_checkpoint_ref.is_not(None),
                    )
                    .order_by(SessionNodeRow.seq.asc())
                    .limit(1)
                )
                node = (await session.execute(by_run)).scalar_one_or_none()
                matched_by_run = node is not None
            if node is None or not node.git_checkpoint_ref:
                raise ResourceNotFoundError(entity="turn_checkpoint", entity_id=cleaned)

            next_stmt = select(SessionNodeRow).where(
                SessionNodeRow.session_id == node.session_id,
                SessionNodeRow.is_on_active_branch == 1,
                SessionNodeRow.seq > node.seq,
                SessionNodeRow.git_checkpoint_ref.is_not(None),
            )
            if matched_by_run and node.run_id is not None:
                next_stmt = next_stmt.where(SessionNodeRow.run_id != node.run_id)
            next_stmt = next_stmt.order_by(SessionNodeRow.seq.asc()).limit(1)
            next_node = (await session.execute(next_stmt)).scalar_one_or_none()

        if next_node is not None and next_node.git_checkpoint_ref:
            return (node.git_checkpoint_ref, next_node.git_checkpoint_ref, False, False)
        return (node.git_checkpoint_ref, None, True, False)

    async def _resolve_commit_scope(
        self,
        repo_dir: str,
        raw_sha: str,
    ) -> tuple[str | None, str | None, bool, bool]:
        safe_sha = validate_git_ref_arg(raw_sha, label="commit")
        verify = await self._run_git(repo_dir, ["rev-parse", "--verify", f"{safe_sha}^{{commit}}"], check=False)
        if verify.returncode != 0:
            raise ResourceNotFoundError(entity="commit", entity_id=safe_sha)
        commit_sha = verify.stdout_text.strip()
        parent = await self._run_git(repo_dir, ["rev-parse", "--verify", f"{commit_sha}^"], check=False)
        base_sha = parent.stdout_text.strip() if parent.returncode == 0 else EMPTY_TREE_SHA
        return (base_sha, commit_sha, False, False)

    @staticmethod
    def _build_diff_ref_args(base_ref: str | None, target_ref: str | None) -> list[str]:
        if base_ref is not None and target_ref is not None:
            return [base_ref, target_ref]
        if base_ref is not None:
            return [base_ref]
        return []

    async def _collect_tracked_diff_entries(
        self,
        *,
        repo_dir: str,
        diff_refs: list[str],
        base_ref: str | None,
        target_ref: str | None,
        exclude_tests: bool,
        filter_path: str | None,
        want_hunks: bool,
    ) -> tuple[list[DiffFileEntry], int]:
        path_tail = ["--", filter_path] if filter_path is not None else []
        numstat_res = await self._run_git(repo_dir, ["diff", "--numstat", "-z", *diff_refs, *path_tail])
        status_res = await self._run_git(repo_dir, ["diff", "--name-status", "-z", *diff_refs, *path_tail])

        numstats = _parse_numstat_z(numstat_res.stdout)
        status_map = _parse_name_status_z(status_res.stdout)

        excluded_tests = 0
        candidates: list[tuple[str, str | None, DiffFileStatus, int, int, bool, bool, int | None]] = []
        hunk_eligible_paths: list[str] = []

        for file_path, old_path, added, deleted, is_binary in numstats:
            if exclude_tests and is_test_file_path(file_path):
                excluded_tests += 1
                continue
            status, mapped_old = status_map.get(file_path, ("modified", old_path))
            final_old = old_path or mapped_old
            size_bytes = await self._probe_diff_file_size(
                repo_dir=repo_dir,
                file_path=file_path,
                status=status,
                base_ref=base_ref,
                target_ref=target_ref,
            )
            truncated = (size_bytes is not None) and (size_bytes > MAX_DIFF_FILE_BYTES)
            candidates.append((file_path, final_old, status, added, deleted, is_binary, truncated, size_bytes))
            if want_hunks and not is_binary and not truncated:
                hunk_eligible_paths.append(file_path)

        hunks_map: dict[str, tuple[list[DiffHunk], bool]] = {}
        if want_hunks and hunk_eligible_paths:
            patch_res = await self._run_git(
                repo_dir,
                ["diff", "--unified=3", "--no-ext-diff", "--no-color", *diff_refs, "--", *hunk_eligible_paths],
            )
            hunks_map = _parse_unified_diff_hunks(patch_res.stdout_text)

        entries: list[DiffFileEntry] = []
        for file_path, final_old, status, added, deleted, is_binary, truncated, size_bytes in candidates:
            file_hunks, hunk_truncated = hunks_map.get(file_path, ([], False))
            entries.append(
                DiffFileEntry(
                    path=file_path,
                    old_path=final_old,
                    status=status,
                    added=added,
                    deleted=deleted,
                    is_binary=is_binary,
                    truncated=truncated or hunk_truncated,
                    size_bytes=size_bytes,
                    hunks=[] if (is_binary or truncated) else file_hunks,
                )
            )
        return (entries, excluded_tests)

    async def _probe_diff_file_size(
        self,
        *,
        repo_dir: str,
        file_path: str,
        status: DiffFileStatus,
        base_ref: str | None,
        target_ref: str | None,
    ) -> int | None:
        if status == "deleted":
            if base_ref is None or base_ref == EMPTY_TREE_SHA:
                return None
            res = await self._run_git(repo_dir, ["cat-file", "-s", f"{base_ref}:{file_path}"], check=False)
            return int(res.stdout_text.strip()) if res.returncode == 0 and res.stdout_text.strip().isdigit() else None
        if target_ref is not None:
            res = await self._run_git(repo_dir, ["cat-file", "-s", f"{target_ref}:{file_path}"], check=False)
            return int(res.stdout_text.strip()) if res.returncode == 0 and res.stdout_text.strip().isdigit() else None
        try:
            resolved = await asyncio.to_thread(resolve_contained_path_sync, repo_dir, file_path, label="path")
            return await asyncio.to_thread(os.path.getsize, resolved)
        except (OSError, PathAccessDeniedError, InvalidWorkspacePathError):
            return None

    async def _collect_untracked_diff_entries(
        self,
        *,
        repo_dir: str,
        exclude_tests: bool,
        filter_path: str | None,
        want_hunks: bool,
    ) -> tuple[list[DiffFileEntry], int]:
        ls_args = ["ls-files", "--others", "--exclude-standard", "-z"]
        if filter_path is not None:
            ls_args.extend(["--", filter_path])
        ls_res = await self._run_git(repo_dir, ls_args, check=False)
        if ls_res.returncode != 0:
            return ([], 0)
        paths = [p.decode("utf-8", errors="replace") for p in ls_res.stdout.split(b"\x00") if p]
        excluded_tests = 0
        entries: list[DiffFileEntry] = []
        for rel in paths:
            if exclude_tests and is_test_file_path(rel):
                excluded_tests += 1
                continue
            item = await asyncio.to_thread(_inspect_untracked_file_sync, repo_dir, rel, include_hunks=want_hunks)
            if item is not None:
                entries.append(item)
        return (entries, excluded_tests)

    async def _raise_if_merge_conflict(self, repo_dir: str, res: CommandResult) -> None:
        if res.returncode == 0:
            return
        conflicted_res = await self._run_git(repo_dir, ["diff", "--name-only", "--diff-filter=U"], check=False)
        conflicted = [line.strip() for line in conflicted_res.stdout_text.splitlines() if line.strip()]
        if conflicted:
            raise GitCommandError(
                f"Merge conflict in {len(conflicted)} file(s).",
                error_code="GIT_MERGE_CONFLICT",
                http_status=409,
                details={"conflicted_files": _json_str_list(conflicted)},
            )
        stderr = (res.stderr_text or res.stdout_text).strip()
        code, status, retryable = classify_git_error(stderr)
        raise GitCommandError(stderr or "git merge failed.", error_code=code, http_status=status, retryable=retryable)

    async def _read_git_file(self, repo_dir: str, filename: str) -> str | None:
        git_dir_res = await self._run_git(repo_dir, ["rev-parse", "--git-dir"], check=False)
        if git_dir_res.returncode != 0:
            return None
        git_dir_raw = git_dir_res.stdout_text.strip()
        git_dir = git_dir_raw if os.path.isabs(git_dir_raw) else os.path.join(repo_dir, git_dir_raw)
        target = os.path.join(git_dir, filename)

        def _read() -> str | None:
            if not os.path.isfile(target):
                return None
            with open(target, encoding="utf-8", errors="replace") as fh:
                return fh.read()

        return await asyncio.to_thread(_read)

    async def _merge_squash(
        self,
        *,
        worktree_id: str,
        repo_dir: str,
        norm_rel: str,
        safe_source: str,
        target_branch: str,
        message: str | None,
        strip_coauthors: bool,
    ) -> GitMergeResult:
        res = await self._run_git(repo_dir, ["merge", "--squash", "--", safe_source], check=False)
        await self._raise_if_merge_conflict(repo_dir, res)

        raw_msg = message
        if raw_msg is None:
            squash_msg = await self._read_git_file(repo_dir, "SQUASH_MSG")
            raw_msg = squash_msg or f"Squash merge branch '{safe_source}'"
        final_msg = raw_msg
        stripped_count = 0
        if strip_coauthors:
            final_msg, stripped_count = strip_agent_coauthors_fn(raw_msg)
        if not final_msg.strip():
            final_msg = f"Squash merge branch '{safe_source}'"

        await self._run_git(repo_dir, ["commit", "-F", "-"], stdin_data=final_msg.encode("utf-8"))
        sha = (await self._run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        self._emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "merge", "strategy": "squash", "commit_sha": sha},
            scope={"worktree_id": worktree_id},
        )
        return GitMergeResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            commit_sha=sha,
            source_branch=safe_source,
            target_branch=target_branch,
            strategy="squash",
            fast_forward=False,
            stripped_coauthors_count=stripped_count,
        )

    async def _merge_regular(
        self,
        *,
        worktree_id: str,
        repo_dir: str,
        norm_rel: str,
        safe_source: str,
        target_branch: str,
        message: str | None,
        strip_coauthors: bool,
        no_ff: bool,
    ) -> GitMergeResult:
        head_before = (await self._run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        force_commit = no_ff or (message is not None)
        args = ["merge", "--no-commit"]
        if force_commit:
            args.append("--no-ff")
        args.extend(["--", safe_source])
        res = await self._run_git(repo_dir, args, check=False)
        await self._raise_if_merge_conflict(repo_dir, res)

        merge_head = await self._read_git_file(repo_dir, "MERGE_HEAD")
        if merge_head is None:
            sha = (await self._run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
            return GitMergeResult(
                worktree_id=worktree_id,
                repo_path=norm_rel,
                commit_sha=sha,
                source_branch=safe_source,
                target_branch=target_branch,
                strategy="merge",
                fast_forward=(sha != head_before),
                stripped_coauthors_count=0,
            )

        raw_msg = message if message is not None else (await self._read_git_file(repo_dir, "MERGE_MSG"))
        if raw_msg is None or not raw_msg.strip():
            raw_msg = f"Merge branch '{safe_source}'"
        final_msg = raw_msg
        stripped_count = 0
        if strip_coauthors:
            final_msg, stripped_count = strip_agent_coauthors_fn(raw_msg)
        if not final_msg.strip():
            final_msg = f"Merge branch '{safe_source}'"

        await self._run_git(repo_dir, ["commit", "-F", "-"], stdin_data=final_msg.encode("utf-8"))
        sha = (await self._run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        self._emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "merge", "strategy": "merge", "commit_sha": sha},
            scope={"worktree_id": worktree_id},
        )
        return GitMergeResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            commit_sha=sha,
            source_branch=safe_source,
            target_branch=target_branch,
            strategy="merge",
            fast_forward=False,
            stripped_coauthors_count=stripped_count,
        )


strip_agent_coauthors_fn = strip_agent_coauthors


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
    "GitService",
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
    "strip_agent_coauthors",
]
