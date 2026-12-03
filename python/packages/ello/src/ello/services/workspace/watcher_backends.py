# pyright: strict
"""文件系统监听底层流后端（`watchfiles` 与轮询快照流）与 Global SSE 广播辅助函数。"""

from __future__ import annotations

import asyncio
import contextlib
import importlib
from collections.abc import AsyncIterator, Sequence
from pathlib import Path

from pydantic import JsonValue

from ello.services.realtime import RealtimeHub
from ello.services.workspace.watcher_models import (
    FsChangeBatch,
    FsPathChange,
    FsWatcherConfig,
    RawFsChange,
    WatchEntry,
    diff_snapshots,
    is_git_internal_path,
    snapshot_tree_sync,
    translate_watchfiles_change,
)


async def watchfiles_stream(
    root_path: Path,
    stop_event: asyncio.Event,
    *,
    config: FsWatcherConfig,
) -> AsyncIterator[Sequence[RawFsChange]]:
    """基于 `watchfiles.awatch` 产出原始文件变更流。"""
    watchfiles_mod = importlib.import_module("watchfiles")
    awatch_fn = watchfiles_mod.awatch
    stream_debounce = min(50, config.debounce_ms)
    async for raw_batch in awatch_fn(
        str(root_path),
        stop_event=stop_event,
        debounce=stream_debounce,
        step=min(25, stream_debounce),
    ):
        translated: list[RawFsChange] = [
            (translate_watchfiles_change(kind), str(changed_path)) for kind, changed_path in raw_batch
        ]
        if translated:
            yield translated


async def polling_stream(
    root_path: Path,
    stop_event: asyncio.Event,
    *,
    config: FsWatcherConfig,
    ignore_dirs: frozenset[str],
    ignore_git: tuple[str, ...],
    initial_snapshot: dict[str, tuple[int, int, int]] | None = None,
) -> AsyncIterator[Sequence[RawFsChange]]:
    """纯 Python 定时目录快照对比降级后端流。"""
    poll_seconds = config.poll_interval_ms / 1000.0
    previous = (
        initial_snapshot
        if initial_snapshot is not None
        else await asyncio.to_thread(
            snapshot_tree_sync,
            root_path,
            ignore_dir_names=ignore_dirs,
            ignore_git_subpaths=ignore_git,
            max_entries=config.max_scan_entries,
        )
    )
    while not stop_event.is_set():
        with contextlib.suppress(TimeoutError):
            await asyncio.wait_for(stop_event.wait(), timeout=poll_seconds)
        if stop_event.is_set():
            break
        current = await asyncio.to_thread(
            snapshot_tree_sync,
            root_path,
            ignore_dir_names=ignore_dirs,
            ignore_git_subpaths=ignore_git,
            max_entries=config.max_scan_entries,
        )
        diff = diff_snapshots(previous, current)
        previous = current
        if diff:
            yield diff


def publish_batch_to_hub(
    hub: RealtimeHub | None,
    batch: FsChangeBatch,
    *,
    worktree_id: str,
    has_fs_changes: bool,
) -> None:
    """将防抖聚合后的文件变更批次广播到全局实时总线（`fs.changed` / `git.status_dirty`）。"""
    if hub is None or hub.is_closed:
        return
    scope: dict[str, str] = {"worktree_id": worktree_id}
    if batch.project_id is not None:
        scope["project_id"] = batch.project_id

    paths: list[JsonValue] = [item.path for item in batch.changes]
    changes_payload: list[JsonValue] = [{"path": item.path, "kind": item.kind} for item in batch.changes]

    if has_fs_changes:
        hub.publish_global(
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
        hub.publish_global(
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


def record_normalized_changes(
    entry: WatchEntry,
    normalized_changes: Sequence[RawFsChange],
    *,
    config: FsWatcherConfig,
    now: float,
) -> None:
    """将规范化后的变更记入防抖缓冲并更新截止刷新时间戳。"""
    if not normalized_changes:
        return
    for kind, rel_posix in normalized_changes:
        entry.git_dirty = True
        if is_git_internal_path(rel_posix):
            continue
        entry.has_workspace_fs_change = True
        if rel_posix in entry.pending or len(entry.pending) < config.max_paths_per_batch:
            entry.pending[rel_posix] = kind
        else:
            entry.overflow = True
            entry.pending_seen_overflow_paths += 1

    if entry.first_event_at is None:
        entry.first_event_at = now
    next_flush = now + (config.debounce_ms / 1000.0)
    if config.max_debounce_ms is not None:
        next_flush = min(next_flush, entry.first_event_at + (config.max_debounce_ms / 1000.0))
    entry.flush_at = next_flush
    entry.wake_debouncer.set()


def drain_pending_changes(entry: WatchEntry) -> tuple[FsChangeBatch, bool] | None:
    """排空并重置监听条目的待发布防抖缓冲，产出不可变变更批次。"""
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


__all__ = [
    "drain_pending_changes",
    "polling_stream",
    "publish_batch_to_hub",
    "record_normalized_changes",
    "watchfiles_stream",
]
