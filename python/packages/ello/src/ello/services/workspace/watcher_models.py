# pyright: strict
"""文件系统监听模型、路径过滤、目录快照对比与 `watchfiles` 事件转换原语。"""

from __future__ import annotations

import asyncio
import fnmatch
import importlib.util
import os
import stat
from collections.abc import AsyncIterator, Awaitable, Callable, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.services.workspace.gitignore import is_within_root

type FsChangeKind = Literal["created", "modified", "deleted"]
type RawFsChange = tuple[FsChangeKind, str]
type WatchBackendFactory = Callable[[Path, asyncio.Event], AsyncIterator[Sequence[RawFsChange]]]
type FsChangeCallback = Callable[["FsChangeBatch"], Awaitable[None] | None]

DEFAULT_DEBOUNCE_MS = 250
DEFAULT_MAX_DEBOUNCE_MS = 2000
DEFAULT_POLL_INTERVAL_MS = 50
DEFAULT_MAX_PATHS_PER_BATCH = 64
DEFAULT_MAX_WATCHED_TARGETS = 256
DEFAULT_MAX_CALLBACKS = 256
DEFAULT_MAX_SCAN_ENTRIES = 50_000

DEFAULT_IGNORE_DIR_NAMES: tuple[str, ...] = (
    "node_modules",
    ".venv",
    "venv",
    "dist",
    "build",
    "__pycache__",
    ".mypy_cache",
    ".pytest_cache",
    ".ruff_cache",
    "target",
    ".next",
    ".turbo",
)

DEFAULT_IGNORE_GIT_SUBPATHS: tuple[str, ...] = (
    ".git/objects",
    ".git/logs",
    ".git/hooks",
    ".git/info",
    ".git/packed-refs",
    ".git/rr-cache",
)

_WATCHFILES_KIND_MAP: dict[int, FsChangeKind] = {
    1: "created",
    2: "modified",
    3: "deleted",
}


class FsWatcherConfig(BaseModel):
    """`FsWatcher` 不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    debounce_ms: int = Field(default=DEFAULT_DEBOUNCE_MS, ge=10, le=10_000)
    max_debounce_ms: int | None = Field(default=DEFAULT_MAX_DEBOUNCE_MS, ge=50, le=30_000)
    poll_interval_ms: int = Field(default=DEFAULT_POLL_INTERVAL_MS, ge=10, le=5_000)
    max_paths_per_batch: int = Field(default=DEFAULT_MAX_PATHS_PER_BATCH, ge=1, le=1024)
    max_watched_targets: int = Field(default=DEFAULT_MAX_WATCHED_TARGETS, ge=1, le=4096)
    max_callbacks: int = Field(default=DEFAULT_MAX_CALLBACKS, ge=1, le=4096)
    max_scan_entries: int = Field(default=DEFAULT_MAX_SCAN_ENTRIES, ge=100, le=500_000)
    ignore_dir_names: tuple[str, ...] = DEFAULT_IGNORE_DIR_NAMES
    ignore_git_subpaths: tuple[str, ...] = DEFAULT_IGNORE_GIT_SUBPATHS
    prefer_watchfiles: bool = True


class FsPathChange(BaseModel):
    """单条规范化工作区路径变更。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    kind: FsChangeKind


class FsChangeBatch(BaseModel):
    """防抖聚合后的文件变更批次（供 Global SSE 与热加载回调共同消费）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    watch_key: str
    worktree_id: str | None = None
    project_id: str | None = None
    root_path: str
    changes: tuple[FsPathChange, ...]
    overflow: bool
    total_count: int = Field(ge=0)
    git_dirty: bool


@dataclass(frozen=True, slots=True)
class CallbackRegistration:
    """内部热加载回调注册记录。"""

    callback_id: str
    callback: FsChangeCallback
    watch_key: str | None
    path_globs: tuple[str, ...] | None


def _empty_pending() -> dict[str, FsChangeKind]:
    return {}


@dataclass
class WatchEntry:
    """单个活跃监听目标的引用计数、任务句柄与防抖缓冲状态。"""

    watch_key: str
    root_path: Path
    worktree_id: str | None
    project_id: str | None
    emit_global_events: bool
    ref_count: int = 1
    stop_event: asyncio.Event = field(default_factory=asyncio.Event)
    wake_debouncer: asyncio.Event = field(default_factory=asyncio.Event)
    producer_task: asyncio.Task[None] | None = None
    debouncer_task: asyncio.Task[None] | None = None
    pending: dict[str, FsChangeKind] = field(default_factory=_empty_pending)
    initial_snapshot: dict[str, tuple[int, int, int]] | None = None
    pending_seen_overflow_paths: int = 0
    overflow: bool = False
    has_workspace_fs_change: bool = False
    git_dirty: bool = False
    first_event_at: float | None = None
    flush_at: float = 0.0


def resolve_dir_sync(root: Path) -> Path:
    """解析监听目录真实路径并校验其存在。"""
    resolved_str = os.path.realpath(str(root))
    if not os.path.isdir(resolved_str):
        raise FileNotFoundError(f"Watch directory does not exist: {root}")
    return Path(resolved_str)


def _normalize_watch_rel_path(root_real_str: str, raw_path: str) -> str | None:
    if not raw_path or "\x00" in raw_path:
        return None
    candidate = (
        os.path.realpath(raw_path)
        if os.path.isabs(raw_path)
        else os.path.realpath(os.path.join(root_real_str, raw_path))
    )
    if not is_within_root(root_real_str, candidate) or candidate == root_real_str:
        return None
    rel = os.path.relpath(candidate, root_real_str).replace(os.sep, "/")
    if rel in ("", ".") or rel.startswith("../"):
        return None
    return rel


def is_ignored_watch_path(
    rel_posix: str,
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
) -> bool:
    """判断路径是否命中忽略目录名或 `.git` 内部高频噪声子路径。"""
    if any(part in ignore_dir_names for part in rel_posix.split("/")):
        return True
    return any(rel_posix == prefix or rel_posix.startswith(f"{prefix}/") for prefix in ignore_git_subpaths)


def is_git_internal_path(rel_posix: str) -> bool:
    """判断路径是否属于 `.git` 内部元数据路径。"""
    return rel_posix == ".git" or rel_posix.startswith(".git/")


def normalize_raw_changes_sync(
    root_real_str: str,
    raw_changes: Sequence[RawFsChange],
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
) -> list[RawFsChange]:
    """将原始监听路径规范化为工作区相对路径并过滤忽略规则。"""
    normalized: list[RawFsChange] = []
    for kind, raw_path in raw_changes:
        rel_posix = _normalize_watch_rel_path(root_real_str, raw_path)
        if rel_posix is None:
            continue
        if is_ignored_watch_path(
            rel_posix,
            ignore_dir_names=ignore_dir_names,
            ignore_git_subpaths=ignore_git_subpaths,
        ):
            continue
        normalized.append((kind, rel_posix))
    return normalized


def matches_path_globs(rel_posix: str, globs: tuple[str, ...]) -> bool:
    """判断相对路径或文件名是否命中任一 glob 过滤模式。"""
    basename = rel_posix.rsplit("/", 1)[-1]
    for pattern in globs:
        if "/" in pattern:
            if fnmatch.fnmatchcase(rel_posix, pattern):
                return True
        elif fnmatch.fnmatchcase(rel_posix, pattern) or fnmatch.fnmatchcase(basename, pattern):
            return True
    return False


def _stat_contained_dirent(root_str: str, dirent: os.DirEntry[str]) -> tuple[os.stat_result, str] | None:
    try:
        lst = dirent.stat(follow_symlinks=False)
    except OSError:
        return None
    if not stat.S_ISLNK(lst.st_mode):
        return lst, dirent.path
    resolved_str = os.path.realpath(dirent.path)
    if not is_within_root(root_str, resolved_str):
        return None
    try:
        return os.stat(resolved_str), resolved_str
    except OSError:
        return None


def _scan_snapshot_dir(
    root_str: str,
    current_dir: Path,
    rel_dir: str,
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
    visited_dirs: set[str],
    stack: list[tuple[Path, str]],
    snapshot: dict[str, tuple[int, int, int]],
    max_entries: int,
) -> bool:
    try:
        with os.scandir(current_dir) as iterator:
            dirents = list(iterator)
    except OSError:
        return False

    for dirent in dirents:
        rel_posix = f"{rel_dir}/{dirent.name}" if rel_dir else dirent.name
        if is_ignored_watch_path(
            rel_posix,
            ignore_dir_names=ignore_dir_names,
            ignore_git_subpaths=ignore_git_subpaths,
        ):
            continue
        stat_pair = _stat_contained_dirent(root_str, dirent)
        if stat_pair is None:
            continue
        st, resolved_str = stat_pair
        if stat.S_ISDIR(st.st_mode):
            if resolved_str not in visited_dirs:
                visited_dirs.add(resolved_str)
                stack.append((Path(resolved_str), rel_posix))
            continue
        if stat.S_ISREG(st.st_mode):
            snapshot[rel_posix] = (st.st_mtime_ns, st.st_size, st.st_ino)
            if len(snapshot) >= max_entries:
                return True
    return False


def snapshot_tree_sync(
    root_real: Path,
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
    max_entries: int,
) -> dict[str, tuple[int, int, int]]:
    """对目录树生成有界 `(mtime_ns, size, ino)` 文件元数据快照。"""
    root_str = str(root_real)
    snapshot: dict[str, tuple[int, int, int]] = {}
    visited_dirs: set[str] = {root_str}
    stack: list[tuple[Path, str]] = [(root_real, "")]

    while stack:
        current_dir, rel_dir = stack.pop()
        if _scan_snapshot_dir(
            root_str,
            current_dir,
            rel_dir,
            ignore_dir_names=ignore_dir_names,
            ignore_git_subpaths=ignore_git_subpaths,
            visited_dirs=visited_dirs,
            stack=stack,
            snapshot=snapshot,
            max_entries=max_entries,
        ):
            return snapshot
    return snapshot


def diff_snapshots(
    previous: dict[str, tuple[int, int, int]],
    current: dict[str, tuple[int, int, int]],
) -> list[RawFsChange]:
    """比较两次目录树快照并产出 created / modified / deleted 变更列表。"""
    changes: list[RawFsChange] = []
    for rel_path, meta in current.items():
        prev_meta = previous.get(rel_path)
        if prev_meta is None:
            changes.append(("created", rel_path))
        elif prev_meta != meta:
            changes.append(("modified", rel_path))
    changes.extend(("deleted", rel_path) for rel_path in previous if rel_path not in current)
    return changes


def watchfiles_available() -> bool:
    """探测当前环境是否已安装 `watchfiles` 扩展库。"""
    return importlib.util.find_spec("watchfiles") is not None


def translate_watchfiles_change(raw_change: Any) -> FsChangeKind:
    """将 `watchfiles.Change` 枚举值转换为统一 `FsChangeKind`。"""
    raw_val = getattr(raw_change, "value", raw_change)
    if isinstance(raw_val, int):
        return _WATCHFILES_KIND_MAP.get(raw_val, "modified")
    name = str(raw_val).lower()
    if "add" in name or "create" in name:
        return "created"
    if "del" in name or "remove" in name:
        return "deleted"
    return "modified"


__all__ = [
    "DEFAULT_DEBOUNCE_MS",
    "DEFAULT_IGNORE_DIR_NAMES",
    "DEFAULT_IGNORE_GIT_SUBPATHS",
    "DEFAULT_MAX_CALLBACKS",
    "DEFAULT_MAX_DEBOUNCE_MS",
    "DEFAULT_MAX_PATHS_PER_BATCH",
    "DEFAULT_MAX_SCAN_ENTRIES",
    "DEFAULT_MAX_WATCHED_TARGETS",
    "DEFAULT_POLL_INTERVAL_MS",
    "CallbackRegistration",
    "FsChangeBatch",
    "FsChangeCallback",
    "FsChangeKind",
    "FsPathChange",
    "FsWatcherConfig",
    "RawFsChange",
    "WatchBackendFactory",
    "WatchEntry",
    "diff_snapshots",
    "is_git_internal_path",
    "is_ignored_watch_path",
    "matches_path_globs",
    "normalize_raw_changes_sync",
    "resolve_dir_sync",
    "snapshot_tree_sync",
    "translate_watchfiles_change",
    "watchfiles_available",
]
