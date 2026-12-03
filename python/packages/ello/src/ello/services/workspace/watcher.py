# pyright: strict
"""按 Worktree 引用计数的文件系统监听服务（250ms 防抖聚合、Global SSE 广播与热加载回调）。"""

from __future__ import annotations

import asyncio
import contextlib
import time
from collections.abc import AsyncGenerator, AsyncIterator, Awaitable, Callable, Sequence
from contextlib import asynccontextmanager
from pathlib import Path
from types import TracebackType
from typing import Self
from uuid import uuid4

from ello.core.logging import log
from ello.services.realtime import RealtimeHub
from ello.services.workspace.watcher_backends import (
    drain_pending_changes,
    polling_stream,
    publish_batch_to_hub,
    record_normalized_changes,
    watchfiles_stream,
)
from ello.services.workspace.watcher_models import (
    DEFAULT_DEBOUNCE_MS,
    DEFAULT_IGNORE_DIR_NAMES,
    DEFAULT_IGNORE_GIT_SUBPATHS,
    DEFAULT_MAX_CALLBACKS,
    DEFAULT_MAX_DEBOUNCE_MS,
    DEFAULT_MAX_PATHS_PER_BATCH,
    DEFAULT_MAX_SCAN_ENTRIES,
    DEFAULT_MAX_WATCHED_TARGETS,
    DEFAULT_POLL_INTERVAL_MS,
    CallbackRegistration,
    FsChangeBatch,
    FsChangeCallback,
    FsChangeKind,
    FsPathChange,
    FsWatcherConfig,
    RawFsChange,
    WatchBackendFactory,
    WatchEntry,
    matches_path_globs,
    normalize_raw_changes_sync,
    resolve_dir_sync,
    snapshot_tree_sync,
    watchfiles_available,
)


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
        elif self._config.prefer_watchfiles and watchfiles_available():
            self._backend_factory = self._watchfiles_stream
            self._backend_name = "watchfiles"
        else:
            self._backend_factory = self._polling_stream
            self._backend_name = "polling"

        self._lock = asyncio.Lock()
        self._entries: dict[str, WatchEntry] = {}
        self._callbacks: dict[str, CallbackRegistration] = {}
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
        self._callbacks[callback_id] = CallbackRegistration(
            callback_id=callback_id,
            callback=callback,
            watch_key=watch_key,
            path_globs=tuple(path_globs) if path_globs is not None else None,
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
        resolved = await asyncio.to_thread(resolve_dir_sync, Path(root_path))
        initial_snapshot: dict[str, tuple[int, int, int]] | None = None
        if self._backend_name == "polling" and watch_key not in self._entries:
            initial_snapshot = await asyncio.to_thread(
                snapshot_tree_sync,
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
                log.debug(
                    "FsWatcher 增加引用计数",
                    event_name="workspace_watcher_ref_inc",
                    key=watch_key,
                    ref_count=existing.ref_count,
                )
                return existing.ref_count

            if len(self._entries) >= self._config.max_watched_targets:
                raise RuntimeError(f"FsWatcher active target limit reached ({self._config.max_watched_targets})")

            entry = WatchEntry(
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
            log.info(
                "FsWatcher 启动目录监听",
                event_name="workspace_watcher_started",
                key=watch_key,
                root=str(resolved),
                backend=self._backend_name,
                debounce_ms=self._config.debounce_ms,
            )
            return 1

    async def unwatch_path(self, watch_key: str) -> int:
        """按 `watch_key` 递减引用计数；计数归零时确定性停止并回收关联任务。"""
        entry_to_stop: WatchEntry | None = None
        async with self._lock:
            entry = self._entries.get(watch_key)
            if entry is None:
                return 0
            entry.ref_count -= 1
            if entry.ref_count > 0:
                log.debug(
                    "FsWatcher 递减引用计数",
                    event_name="workspace_watcher_ref_dec",
                    key=watch_key,
                    ref_count=entry.ref_count,
                )
                return entry.ref_count
            entry_to_stop = self._entries.pop(watch_key)

        await self._stop_entry(entry_to_stop)
        log.info(
            "FsWatcher 已停止目录监听",
            event_name="workspace_watcher_stopped",
            key=watch_key,
            root=str(entry_to_stop.root_path),
        )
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
            normalize_raw_changes_sync,
            str(entry.root_path),
            raw_changes,
            ignore_dir_names=self._ignore_dirs,
            ignore_git_subpaths=self._ignore_git,
        )
        if not entry.stop_event.is_set():
            record_normalized_changes(entry, normalized, config=self._config, now=self._monotonic())

    def _spawn_task(self, coro: Awaitable[None], *, name: str) -> asyncio.Task[None]:
        async def _runner() -> None:
            await coro

        task = asyncio.create_task(_runner(), name=name)
        self._tasks.add(task)
        task.add_done_callback(self._tasks.discard)
        return task

    async def _stop_entry(self, entry: WatchEntry) -> None:
        entry.stop_event.set()
        entry.wake_debouncer.set()
        tasks = [task for task in (entry.producer_task, entry.debouncer_task) if task is not None]
        for task in tasks:
            if not task.done():
                task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)

    def _watchfiles_stream(self, root_path: Path, stop_event: asyncio.Event) -> AsyncIterator[Sequence[RawFsChange]]:
        return watchfiles_stream(root_path, stop_event, config=self._config)

    def _polling_stream(
        self,
        root_path: Path,
        stop_event: asyncio.Event,
        *,
        initial_snapshot: dict[str, tuple[int, int, int]] | None = None,
    ) -> AsyncIterator[Sequence[RawFsChange]]:
        return polling_stream(
            root_path,
            stop_event,
            config=self._config,
            ignore_dirs=self._ignore_dirs,
            ignore_git=self._ignore_git,
            initial_snapshot=initial_snapshot,
        )

    async def _consume_producer_stream(self, entry: WatchEntry) -> None:
        root_str = str(entry.root_path)
        stream = (
            self._polling_stream(entry.root_path, entry.stop_event, initial_snapshot=entry.initial_snapshot)
            if self._backend_name == "polling"
            else self._backend_factory(entry.root_path, entry.stop_event)
        )
        entry.initial_snapshot = None
        async for raw_changes in stream:
            if entry.stop_event.is_set():
                break
            normalized = await asyncio.to_thread(
                normalize_raw_changes_sync,
                root_str,
                raw_changes,
                ignore_dir_names=self._ignore_dirs,
                ignore_git_subpaths=self._ignore_git,
            )
            if entry.stop_event.is_set():
                break
            record_normalized_changes(entry, normalized, config=self._config, now=self._monotonic())

    async def _producer_loop(self, entry: WatchEntry) -> None:
        outcome = (await asyncio.gather(self._consume_producer_stream(entry), return_exceptions=True))[0]
        if isinstance(outcome, asyncio.CancelledError):
            raise outcome
        if isinstance(outcome, BaseException):
            log.error(
                "FsWatcher 监听循环异常退出",
                event_name="workspace_watcher_producer_failed",
                key=entry.watch_key,
                root=str(entry.root_path),
                error=str(outcome),
            )

    async def _wait_debounce_window(self, entry: WatchEntry) -> None:
        while not entry.stop_event.is_set() and (entry.pending or entry.git_dirty):
            remaining = entry.flush_at - self._monotonic()
            if remaining <= 0:
                break
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(entry.stop_event.wait(), timeout=remaining)

    async def _debounce_loop(self, entry: WatchEntry) -> None:
        while not entry.stop_event.is_set():
            await entry.wake_debouncer.wait()
            entry.wake_debouncer.clear()
            if entry.stop_event.is_set():
                break
            await self._wait_debounce_window(entry)
            if entry.stop_event.is_set():
                break
            drained = drain_pending_changes(entry)
            if drained is not None:
                batch, has_fs_changes = drained
                if entry.emit_global_events and entry.worktree_id is not None:
                    publish_batch_to_hub(
                        self._hub,
                        batch,
                        worktree_id=entry.worktree_id,
                        has_fs_changes=has_fs_changes,
                    )
                await self._invoke_callbacks(batch)

    @staticmethod
    async def _run_callback(callback: FsChangeCallback, batch: FsChangeBatch) -> None:
        maybe_awaitable = callback(batch)
        if maybe_awaitable is not None:
            await maybe_awaitable

    async def _invoke_callbacks(self, batch: FsChangeBatch) -> None:
        for reg in list(self._callbacks.values()):
            if reg.watch_key is not None and reg.watch_key != batch.watch_key:
                continue
            target_batch = batch
            if reg.path_globs is not None:
                matched = tuple(item for item in batch.changes if matches_path_globs(item.path, reg.path_globs))
                if not matched:
                    continue
                target_batch = batch.model_copy(
                    update={"changes": matched, "total_count": len(matched), "overflow": False}
                )
            outcome = (await asyncio.gather(self._run_callback(reg.callback, target_batch), return_exceptions=True))[0]
            if isinstance(outcome, asyncio.CancelledError):
                raise outcome
            if isinstance(outcome, BaseException):
                log.error(
                    "FsWatcher 热加载回调执行失败",
                    event_name="workspace_watcher_callback_failed",
                    callback_id=reg.callback_id,
                    key=batch.watch_key,
                    error=str(outcome),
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
        log.info("FsWatcher 已关闭并回收监听目标", event_name="workspace_watcher_closed", count=len(entries))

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
