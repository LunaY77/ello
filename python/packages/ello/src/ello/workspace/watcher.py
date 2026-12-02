# pyright: strict
"""按 Worktree 引用计数的文件系统监听服务（250ms 防抖聚合、Global SSE 广播与热加载回调）。"""

from __future__ import annotations

import asyncio
import contextlib
import fnmatch
import importlib
import importlib.util
import os
import stat
import time
from collections.abc import AsyncGenerator, AsyncIterator, Awaitable, Callable, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from pathlib import Path
from types import TracebackType
from typing import Any, Literal, Self
from uuid import uuid4

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.realtime import RealtimeHub
from ello.workspace.files import is_within_root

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
class _CallbackRegistration:
    callback_id: str
    callback: FsChangeCallback
    watch_key: str | None
    path_globs: tuple[str, ...] | None


def _empty_pending() -> dict[str, FsChangeKind]:
    return {}


@dataclass
class _WatchEntry:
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


def _resolve_dir_sync(root: Path) -> Path:
    resolved_str = os.path.realpath(str(root))
    if not os.path.isdir(resolved_str):
        raise FileNotFoundError(f"Watch directory does not exist: {root}")
    return Path(resolved_str)


def _normalize_watch_rel_path(root_real_str: str, raw_path: str) -> str | None:
    if not raw_path or "\x00" in raw_path:
        return None
    if os.path.isabs(raw_path):
        candidate = os.path.realpath(raw_path)
    else:
        candidate = os.path.realpath(os.path.join(root_real_str, raw_path))
    if not is_within_root(root_real_str, candidate):
        return None
    if candidate == root_real_str:
        return None
    rel = os.path.relpath(candidate, root_real_str).replace(os.sep, "/")
    if rel in ("", ".") or rel.startswith("../"):
        return None
    return rel


def _is_ignored_watch_path(
    rel_posix: str,
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
) -> bool:
    parts = rel_posix.split("/")
    if any(part in ignore_dir_names for part in parts):
        return True
    return any(rel_posix == prefix or rel_posix.startswith(f"{prefix}/") for prefix in ignore_git_subpaths)


def _is_git_internal_path(rel_posix: str) -> bool:
    return rel_posix == ".git" or rel_posix.startswith(".git/")


def _normalize_raw_changes_sync(
    root_real_str: str,
    raw_changes: Sequence[RawFsChange],
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
) -> list[RawFsChange]:
    normalized: list[RawFsChange] = []
    for kind, raw_path in raw_changes:
        rel_posix = _normalize_watch_rel_path(root_real_str, raw_path)
        if rel_posix is None:
            continue
        if _is_ignored_watch_path(
            rel_posix,
            ignore_dir_names=ignore_dir_names,
            ignore_git_subpaths=ignore_git_subpaths,
        ):
            continue
        normalized.append((kind, rel_posix))
    return normalized


def _matches_path_globs(rel_posix: str, globs: tuple[str, ...]) -> bool:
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


def _snapshot_tree_sync(
    root_real: Path,
    *,
    ignore_dir_names: frozenset[str],
    ignore_git_subpaths: tuple[str, ...],
    max_entries: int,
) -> dict[str, tuple[int, int, int]]:
    root_str = str(root_real)
    snapshot: dict[str, tuple[int, int, int]] = {}
    visited_dirs: set[str] = {root_str}
    stack: list[tuple[Path, str]] = [(root_real, "")]

    while stack:
        current_dir, rel_dir = stack.pop()
        try:
            with os.scandir(current_dir) as iterator:
                dirents = list(iterator)
        except OSError:
            continue

        for dirent in dirents:
            rel_posix = f"{rel_dir}/{dirent.name}" if rel_dir else dirent.name
            if _is_ignored_watch_path(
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
                    return snapshot
    return snapshot


def _diff_snapshots(
    previous: dict[str, tuple[int, int, int]],
    current: dict[str, tuple[int, int, int]],
) -> list[RawFsChange]:
    changes: list[RawFsChange] = []
    for rel_path, meta in current.items():
        prev_meta = previous.get(rel_path)
        if prev_meta is None:
            changes.append(("created", rel_path))
        elif prev_meta != meta:
            changes.append(("modified", rel_path))
    changes.extend(("deleted", rel_path) for rel_path in previous if rel_path not in current)
    return changes


def _watchfiles_available() -> bool:
    return importlib.util.find_spec("watchfiles") is not None


def _translate_watchfiles_change(raw_change: Any) -> FsChangeKind:
    raw_val = getattr(raw_change, "value", raw_change)
    if isinstance(raw_val, int):
        return _WATCHFILES_KIND_MAP.get(raw_val, "modified")
    name = str(raw_val).lower()
    if "add" in name or "create" in name:
        return "created"
    if "del" in name or "remove" in name:
        return "deleted"
    return "modified"


class FsWatcher:
    """按 Worktree 引用计数的异步文件监听服务，支持 250ms 防抖、SSE 广播与热加载回调。"""

    def __init__(
        self,
        realtime_hub: RealtimeHub | None = None,
        *,
        config: FsWatcherConfig | None = None,
        backend_factory: WatchBackendFactory | None = None,
        monotonic: Callable[[], float] = time.monotonic,
    ) -> None:
        self._hub = realtime_hub
        self._config = config or FsWatcherConfig()
        self._monotonic = monotonic
        self._ignore_dirs: frozenset[str] = frozenset(self._config.ignore_dir_names)
        self._ignore_git: tuple[str, ...] = self._config.ignore_git_subpaths

        if backend_factory is not None:
            self._backend_factory = backend_factory
            self._backend_name = "custom"
        elif self._config.prefer_watchfiles and _watchfiles_available():
            self._backend_factory = self._watchfiles_stream
            self._backend_name = "watchfiles"
        else:
            self._backend_factory = self._polling_stream
            self._backend_name = "polling"

        self._lock = asyncio.Lock()
        self._entries: dict[str, _WatchEntry] = {}
        self._callbacks: dict[str, _CallbackRegistration] = {}
        self._tasks: set[asyncio.Task[None]] = set()
        self._closed = False

    @property
    def config(self) -> FsWatcherConfig:
        """返回当前监听器配置。"""
        return self._config

    @property
    def backend_name(self) -> str:
        """返回当前生效的底层监听后端名称（`watchfiles` / `polling` / `custom`）。"""
        return self._backend_name

    @property
    def is_closed(self) -> bool:
        """监听器是否已关闭。"""
        return self._closed

    @property
    def active_task_count(self) -> int:
        """当前仍处于运行态的内部异步任务数（关闭后应严格为 0）。"""
        return len(self._tasks)

    def ref_count(self, watch_key: str) -> int:
        """返回指定 `worktree_id` 或 `watch_key` 当前引用计数。"""
        entry = self._entries.get(watch_key)
        return entry.ref_count if entry is not None else 0

    def active_keys(self) -> tuple[str, ...]:
        """返回当前处于活跃监听状态的全部键。"""
        return tuple(self._entries.keys())

    def register_callback(
        self,
        callback: FsChangeCallback,
        *,
        watch_key: str | None = None,
        path_globs: Sequence[str] | None = None,
    ) -> str:
        """注册文件热加载回调（例如监听 Bot `SOUL.md` / `MEMORY.md` 变更），返回回调句柄 ID。"""
        if self._closed:
            raise RuntimeError("FsWatcher is closed")
        if len(self._callbacks) >= self._config.max_callbacks:
            raise RuntimeError(f"FsWatcher callback limit reached ({self._config.max_callbacks})")
        callback_id = f"fscb_{uuid4().hex[:12]}"
        globs_tuple = tuple(path_globs) if path_globs is not None else None
        self._callbacks[callback_id] = _CallbackRegistration(
            callback_id=callback_id,
            callback=callback,
            watch_key=watch_key,
            path_globs=globs_tuple,
        )
        return callback_id

    def unregister_callback(self, callback_id: str) -> bool:
        """注销已注册的热加载回调。"""
        return self._callbacks.pop(callback_id, None) is not None

    async def watch_worktree(
        self,
        worktree_id: str,
        root_path: Path | str,
        *,
        project_id: str | None = None,
    ) -> int:
        """按 `worktree_id` 增加监听引用计数（0->1 时启动监听并推送 `fs.changed` / `git.status_dirty`）。"""
        return await self.watch_path(
            worktree_id,
            root_path,
            worktree_id=worktree_id,
            project_id=project_id,
            emit_global_events=True,
        )

    async def unwatch_worktree(self, worktree_id: str) -> int:
        """按 `worktree_id` 递减引用计数，归零时停止监听并回收全部任务。"""
        return await self.unwatch_path(worktree_id)

    async def watch_path(
        self,
        watch_key: str,
        root_path: Path | str,
        *,
        worktree_id: str | None = None,
        project_id: str | None = None,
        emit_global_events: bool = False,
    ) -> int:
        """按任意 `watch_key` 增加目录监听引用计数（支持 Bot 记忆目录热加载等场景）。"""
        if not watch_key:
            raise ValueError("watch_key must not be empty")
        resolved = await asyncio.to_thread(_resolve_dir_sync, Path(root_path))
        initial_snapshot: dict[str, tuple[int, int, int]] | None = None
        if self._backend_name == "polling" and watch_key not in self._entries:
            initial_snapshot = await asyncio.to_thread(
                _snapshot_tree_sync,
                resolved,
                ignore_dir_names=self._ignore_dirs,
                ignore_git_subpaths=self._ignore_git,
                max_entries=self._config.max_scan_entries,
            )

        async with self._lock:
            if self._closed:
                raise RuntimeError("FsWatcher is closed")
            existing = self._entries.get(watch_key)
            if existing is not None:
                if existing.root_path != resolved:
                    raise ValueError(
                        f"watch_key '{watch_key}' already bound to {existing.root_path}, cannot rebind to {resolved}"
                    )
                existing.ref_count += 1
                logger.debug("FsWatcher 增加引用计数 key={} ref_count={}", watch_key, existing.ref_count)
                return existing.ref_count

            if len(self._entries) >= self._config.max_watched_targets:
                raise RuntimeError(f"FsWatcher active target limit reached ({self._config.max_watched_targets})")

            entry = _WatchEntry(
                watch_key=watch_key,
                root_path=resolved,
                worktree_id=worktree_id,
                project_id=project_id,
                emit_global_events=emit_global_events,
                ref_count=1,
                initial_snapshot=initial_snapshot,
            )
            entry.debouncer_task = self._spawn_task(self._debounce_loop(entry), name=f"fswatch:debounce:{watch_key}")
            entry.producer_task = self._spawn_task(self._producer_loop(entry), name=f"fswatch:prod:{watch_key}")
            self._entries[watch_key] = entry
            logger.info(
                "FsWatcher 启动目录监听 key={} root={} backend={} debounce_ms={}",
                watch_key,
                resolved,
                self._backend_name,
                self._config.debounce_ms,
            )
            return 1

    async def unwatch_path(self, watch_key: str) -> int:
        """按 `watch_key` 递减引用计数；计数归零时确定性停止并回收关联任务。"""
        entry_to_stop: _WatchEntry | None = None
        async with self._lock:
            entry = self._entries.get(watch_key)
            if entry is None:
                return 0
            entry.ref_count -= 1
            if entry.ref_count > 0:
                logger.debug("FsWatcher 递减引用计数 key={} ref_count={}", watch_key, entry.ref_count)
                return entry.ref_count
            entry_to_stop = self._entries.pop(watch_key)

        await self._stop_entry(entry_to_stop)
        logger.info("FsWatcher 已停止目录监听 key={} root={}", watch_key, entry_to_stop.root_path)
        return 0

    @asynccontextmanager
    async def watch_scope(
        self,
        worktree_id: str,
        root_path: Path | str,
        *,
        project_id: str | None = None,
    ) -> AsyncGenerator[None]:
        """RAII 上下文管理器：进入时挂载 Worktree 监听，退出时自动释放引用计数。"""
        await self.watch_worktree(worktree_id, root_path, project_id=project_id)
        try:
            yield
        finally:
            await self.unwatch_worktree(worktree_id)

    async def notify_changes(self, watch_key: str, raw_changes: Sequence[RawFsChange]) -> None:
        """向指定监听目标注入一批原始变更（进入相同的过滤与 250ms 防抖聚合管线）。"""
        entry = self._entries.get(watch_key)
        if entry is None or entry.stop_event.is_set():
            return
        normalized = await asyncio.to_thread(
            _normalize_raw_changes_sync,
            str(entry.root_path),
            raw_changes,
            ignore_dir_names=self._ignore_dirs,
            ignore_git_subpaths=self._ignore_git,
        )
        if not entry.stop_event.is_set():
            self._record_normalized_changes(entry, normalized)

    def _spawn_task(self, coro: Awaitable[None], *, name: str) -> asyncio.Task[None]:
        async def _runner() -> None:
            await coro

        task = asyncio.create_task(_runner(), name=name)
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)
        return task

    async def _stop_entry(self, entry: _WatchEntry) -> None:
        entry.stop_event.set()
        entry.wake_debouncer.set()
        tasks = [task for task in (entry.producer_task, entry.debouncer_task) if task is not None]
        for task in tasks:
            if not task.done():
                task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    async def _watchfiles_stream(
        self,
        root_path: Path,
        stop_event: asyncio.Event,
    ) -> AsyncIterator[Sequence[RawFsChange]]:
        watchfiles_mod = importlib.import_module("watchfiles")
        awatch_fn = watchfiles_mod.awatch
        stream_debounce = min(50, self._config.debounce_ms)
        async for raw_batch in awatch_fn(
            str(root_path),
            stop_event=stop_event,
            debounce=stream_debounce,
            step=min(25, stream_debounce),
        ):
            translated: list[RawFsChange] = [
                (_translate_watchfiles_change(kind), str(changed_path)) for kind, changed_path in raw_batch
            ]
            if translated:
                yield translated

    async def _polling_stream(
        self,
        root_path: Path,
        stop_event: asyncio.Event,
        *,
        initial_snapshot: dict[str, tuple[int, int, int]] | None = None,
    ) -> AsyncIterator[Sequence[RawFsChange]]:
        poll_seconds = self._config.poll_interval_ms / 1000.0
        previous = (
            initial_snapshot
            if initial_snapshot is not None
            else await asyncio.to_thread(
                _snapshot_tree_sync,
                root_path,
                ignore_dir_names=self._ignore_dirs,
                ignore_git_subpaths=self._ignore_git,
                max_entries=self._config.max_scan_entries,
            )
        )
        while not stop_event.is_set():
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(stop_event.wait(), timeout=poll_seconds)
            if stop_event.is_set():
                break
            current = await asyncio.to_thread(
                _snapshot_tree_sync,
                root_path,
                ignore_dir_names=self._ignore_dirs,
                ignore_git_subpaths=self._ignore_git,
                max_entries=self._config.max_scan_entries,
            )
            diff = _diff_snapshots(previous, current)
            previous = current
            if diff:
                yield diff

    async def _producer_loop(self, entry: _WatchEntry) -> None:
        root_str = str(entry.root_path)
        stream = (
            self._polling_stream(
                entry.root_path,
                entry.stop_event,
                initial_snapshot=entry.initial_snapshot,
            )
            if self._backend_name == "polling"
            else self._backend_factory(entry.root_path, entry.stop_event)
        )
        entry.initial_snapshot = None
        try:
            async for raw_changes in stream:
                if entry.stop_event.is_set():
                    break
                normalized = await asyncio.to_thread(
                    _normalize_raw_changes_sync,
                    root_str,
                    raw_changes,
                    ignore_dir_names=self._ignore_dirs,
                    ignore_git_subpaths=self._ignore_git,
                )
                if entry.stop_event.is_set():
                    break
                self._record_normalized_changes(entry, normalized)
        except asyncio.CancelledError:
            raise
        except Exception:  # noqa: BLE001 — 隔离底层文件监听后端异常，避免未捕获任务异常静默泄漏
            logger.exception("FsWatcher 监听循环异常退出 key={} root={}", entry.watch_key, entry.root_path)

    def _record_normalized_changes(self, entry: _WatchEntry, normalized_changes: Sequence[RawFsChange]) -> None:
        if not normalized_changes:
            return
        for kind, rel_posix in normalized_changes:
            entry.git_dirty = True
            if _is_git_internal_path(rel_posix):
                continue
            entry.has_workspace_fs_change = True

            if rel_posix in entry.pending or len(entry.pending) < self._config.max_paths_per_batch:
                entry.pending[rel_posix] = kind
            else:
                entry.overflow = True
                entry.pending_seen_overflow_paths += 1

        now = self._monotonic()
        if entry.first_event_at is None:
            entry.first_event_at = now
        next_flush = now + (self._config.debounce_ms / 1000.0)
        if self._config.max_debounce_ms is not None:
            max_deadline = entry.first_event_at + (self._config.max_debounce_ms / 1000.0)
            next_flush = min(next_flush, max_deadline)
        entry.flush_at = next_flush
        entry.wake_debouncer.set()

    def _drain_pending(self, entry: _WatchEntry) -> tuple[FsChangeBatch, bool] | None:
        if not entry.pending and not entry.git_dirty:
            return None
        changes = tuple(FsPathChange(path=path, kind=kind) for path, kind in sorted(entry.pending.items()))
        total_count = len(changes) + entry.pending_seen_overflow_paths
        batch = FsChangeBatch(
            watch_key=entry.watch_key,
            worktree_id=entry.worktree_id,
            project_id=entry.project_id,
            root_path=str(entry.root_path),
            changes=changes,
            overflow=entry.overflow,
            total_count=total_count,
            git_dirty=entry.git_dirty,
        )
        has_fs = entry.has_workspace_fs_change

        entry.pending.clear()
        entry.pending_seen_overflow_paths = 0
        entry.overflow = False
        entry.has_workspace_fs_change = False
        entry.git_dirty = False
        entry.first_event_at = None
        entry.flush_at = 0.0
        return batch, has_fs

    async def _debounce_loop(self, entry: _WatchEntry) -> None:
        while not entry.stop_event.is_set():
            await entry.wake_debouncer.wait()
            entry.wake_debouncer.clear()
            if entry.stop_event.is_set():
                break

            while not entry.stop_event.is_set() and (entry.pending or entry.git_dirty):
                remaining = entry.flush_at - self._monotonic()
                if remaining <= 0:
                    break
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(entry.stop_event.wait(), timeout=remaining)

            if entry.stop_event.is_set():
                break
            drained = self._drain_pending(entry)
            if drained is not None:
                batch, has_fs_changes = drained
                await self._dispatch_batch(entry, batch, has_fs_changes=has_fs_changes)

    async def _dispatch_batch(
        self,
        entry: _WatchEntry,
        batch: FsChangeBatch,
        *,
        has_fs_changes: bool,
    ) -> None:
        if entry.emit_global_events and entry.worktree_id is not None:
            self._publish_to_hub(batch, worktree_id=entry.worktree_id, has_fs_changes=has_fs_changes)
        await self._invoke_callbacks(batch)

    def _publish_to_hub(
        self,
        batch: FsChangeBatch,
        *,
        worktree_id: str,
        has_fs_changes: bool,
    ) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        scope: dict[str, str] = {"worktree_id": worktree_id}
        if batch.project_id is not None:
            scope["project_id"] = batch.project_id

        paths: list[JsonValue] = [item.path for item in batch.changes]
        changes_payload: list[JsonValue] = [{"path": item.path, "kind": item.kind} for item in batch.changes]

        if has_fs_changes:
            self._hub.publish_global(
                entity="fs",
                entity_id=worktree_id,
                op="updated",
                event="fs.changed",
                scope=scope,
                payload={
                    "worktree_id": worktree_id,
                    "paths": paths,
                    "changes": changes_payload,
                    "overflow": batch.overflow,
                    "total_count": batch.total_count,
                },
            )
        if batch.git_dirty:
            self._hub.publish_global(
                entity="git",
                entity_id=worktree_id,
                op="updated",
                event="git.status_dirty",
                scope=scope,
                payload={
                    "worktree_id": worktree_id,
                    "paths": paths,
                    "overflow": batch.overflow,
                },
            )

    async def _invoke_callbacks(self, batch: FsChangeBatch) -> None:
        registrations = list(self._callbacks.values())
        for reg in registrations:
            if reg.watch_key is not None and reg.watch_key != batch.watch_key:
                continue
            target_batch = batch
            if reg.path_globs is not None:
                matched = tuple(item for item in batch.changes if _matches_path_globs(item.path, reg.path_globs))
                if not matched:
                    continue
                target_batch = batch.model_copy(
                    update={"changes": matched, "total_count": len(matched), "overflow": False}
                )
            try:
                maybe_awaitable = reg.callback(target_batch)
                if maybe_awaitable is not None:
                    await maybe_awaitable
            except asyncio.CancelledError:
                raise
            except Exception:  # noqa: BLE001 — 隔离外部热加载回调异常，不阻断其余监听者与 SSE 广播
                logger.exception(
                    "FsWatcher 热加载回调执行失败 callback_id={} key={}",
                    reg.callback_id,
                    batch.watch_key,
                )

    async def close(self) -> None:
        """幂等关闭全部监听任务与热加载回调，确保停机后零游离任务。"""
        async with self._lock:
            if self._closed:
                return
            self._closed = True
            entries = list(self._entries.values())
            self._entries.clear()
            self._callbacks.clear()

        for entry in entries:
            await self._stop_entry(entry)

        remaining = list(self._tasks)
        for task in remaining:
            if not task.done():
                task.cancel()
        if remaining:
            await asyncio.gather(*remaining, return_exceptions=True)
        logger.info("FsWatcher 已关闭并回收 {} 个监听目标", len(entries))

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self,
        _exc_type: type[BaseException] | None,
        _exc_val: BaseException | None,
        _exc_tb: TracebackType | None,
    ) -> None:
        await self.close()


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
    "FsChangeBatch",
    "FsChangeCallback",
    "FsChangeKind",
    "FsPathChange",
    "FsWatcher",
    "FsWatcherConfig",
    "RawFsChange",
    "WatchBackendFactory",
]
