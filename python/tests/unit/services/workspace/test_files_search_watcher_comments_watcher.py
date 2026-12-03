"""`FsWatcher` 引用计数、250ms 防抖聚合、Global SSE 广播、热加载回调与零泄漏停机测试。"""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Sequence
from pathlib import Path

import pytest

from ello.services.realtime import GlobalDeltaEvent, RealtimeHub
from ello.services.workspace.watcher import FsChangeBatch, FsWatcher, FsWatcherConfig, RawFsChange


async def _wait_until(predicate: object, *, timeout: float = 2.0) -> None:
    assert callable(predicate)
    loop = asyncio.get_running_loop()
    deadline = loop.time() + timeout
    while not predicate():
        if loop.time() >= deadline:
            raise TimeoutError("Timed out waiting for watcher condition")
        await asyncio.sleep(0.01)


async def test_watcher_250ms_debounce_coalesces_burst_and_handles_overflow(tmp_path: Path) -> None:
    repo = tmp_path / "repo"
    repo.mkdir()
    (repo / "src").mkdir()
    (repo / ".git").mkdir()

    hub = RealtimeHub()
    received_batches: list[FsChangeBatch] = []

    async def _idle_backend(_root: Path, stop_event: asyncio.Event) -> AsyncIterator[Sequence[RawFsChange]]:
        await stop_event.wait()
        if False:
            yield ()

    watcher = FsWatcher(
        hub,
        config=FsWatcherConfig(debounce_ms=250, max_paths_per_batch=64),
        backend_factory=_idle_backend,
    )
    watcher.register_callback(lambda batch: received_batches.append(batch))

    baseline_tasks = set(asyncio.all_tasks())
    try:
        async with hub.subscribe_global() as sub:
            assert await watcher.watch_worktree("wt_burst", repo, project_id="proj_1") == 1
            assert await watcher.watch_worktree("wt_burst", repo, project_id="proj_1") == 2
            assert watcher.ref_count("wt_burst") == 2

            # 模拟 80ms 内爆发 80 个路径变更（其中包含应过滤的噪声目录与超过 64 上限的真实文件）
            for idx in range(70):
                await watcher.notify_changes(
                    "wt_burst",
                    [
                        ("modified", f"src/file_{idx:03d}.py"),
                        ("modified", f"node_modules/pkg_{idx}/index.js"),
                        ("modified", f".git/objects/ab/obj_{idx}"),
                        ("modified", "__pycache__/cache.pyc"),
                    ],
                )
                if idx % 20 == 0:
                    await asyncio.sleep(0.015)

            # 250ms 防抖窗口内尚未提前刷出
            assert len(received_batches) == 0

            # 等待 250ms 窗口结束后精确收到 1 次聚合批次
            await _wait_until(lambda: len(received_batches) == 1, timeout=1.5)
            await asyncio.sleep(0.08)
            assert len(received_batches) == 1

            batch = received_batches[0]
            assert batch.worktree_id == "wt_burst"
            assert batch.overflow is True
            assert len(batch.changes) == 64
            assert batch.total_count == 70
            assert all("node_modules" not in c.path for c in batch.changes)
            assert all("__pycache__" not in c.path for c in batch.changes)

            # 验证 Global SSE 精确收到 1 条 fs.changed + 1 条 git.status_dirty
            ev1 = await asyncio.wait_for(sub.next_item(), timeout=1.0)
            second_ev = await asyncio.wait_for(sub.next_item(), timeout=1.0)
            assert isinstance(ev1, GlobalDeltaEvent)
            assert isinstance(second_ev, GlobalDeltaEvent)
            assert {ev1.event, second_ev.event} == {"fs.changed", "git.status_dirty"}
            fs_ev = ev1 if ev1.event == "fs.changed" else second_ev
            assert fs_ev.entity == "fs"
            assert fs_ev.entity_id == "wt_burst"
            assert fs_ev.scope == {"worktree_id": "wt_burst", "project_id": "proj_1"}
            assert fs_ev.payload["overflow"] is True
            assert fs_ev.payload["total_count"] == 70

            # 仅 .git/index 变更只发 git.status_dirty，不发 fs.changed
            await watcher.notify_changes("wt_burst", [("modified", ".git/index")])
            ev3 = await asyncio.wait_for(sub.next_item(), timeout=1.5)
            assert isinstance(ev3, GlobalDeltaEvent)
            assert ev3.event == "git.status_dirty"
            assert ev3.entity == "git"

            # 引用计数释放：2 -> 1 保持活跃，1 -> 0 彻底回收任务
            assert await watcher.unwatch_worktree("wt_burst") == 1
            assert watcher.active_task_count > 0
            assert await watcher.unwatch_worktree("wt_burst") == 0
            assert watcher.active_task_count == 0
            assert await watcher.unwatch_worktree("wt_burst") == 0
    finally:
        await watcher.close()
        await watcher.close()  # 幂等关闭
        await hub.close()

    assert watcher.is_closed is True
    assert watcher.active_task_count == 0
    with pytest.raises(RuntimeError, match="closed"):
        await watcher.watch_worktree("wt_after_close", repo)

    # 确认 0 游离 asyncio.Task
    leaked_tasks = [t for t in asyncio.all_tasks() - baseline_tasks if not t.done()]
    assert leaked_tasks == []


async def test_watcher_real_fs_hot_reload_callbacks_for_bot_soul_and_memory(tmp_path: Path) -> None:
    bot_dir = tmp_path / "bots" / "bot_01TEST"
    (bot_dir / "memory").mkdir(parents=True)
    soul_path = bot_dir / "SOUL.md"
    memory_path = bot_dir / "MEMORY.md"
    topic_path = bot_dir / "memory" / "architecture.md"
    noise_path = bot_dir / "scratch.txt"
    soul_path.write_text("# v1\n", encoding="utf-8")
    memory_path.write_text("# mem\n", encoding="utf-8")

    received: list[FsChangeBatch] = []

    async def _on_hot_reload(batch: FsChangeBatch) -> None:
        received.append(batch)

    def _failing_callback(_batch: FsChangeBatch) -> None:
        raise RuntimeError("boom in external callback")

    watcher = FsWatcher(
        config=FsWatcherConfig(debounce_ms=80, poll_interval_ms=25, prefer_watchfiles=False),
    )
    watcher.register_callback(_failing_callback, watch_key="bot:bot_01TEST")
    cb_id = watcher.register_callback(
        _on_hot_reload,
        watch_key="bot:bot_01TEST",
        path_globs=("SOUL.md", "MEMORY.md", "memory/*.md"),
    )

    try:
        await watcher.watch_path("bot:bot_01TEST", bot_dir, emit_global_events=False)

        # 同时改动非匹配文件与匹配文件：回调只收到 SOUL.md 与 memory/architecture.md，且坏回调不阻断好回调
        noise_path.write_text("ignored by glob\n", encoding="utf-8")
        soul_path.write_text("# updated soul\n", encoding="utf-8")
        topic_path.write_text("# topic\n", encoding="utf-8")

        await _wait_until(lambda: len(received) >= 1, timeout=2.0)
        matched_paths = {change.path for batch in received for change in batch.changes}
        assert "SOUL.md" in matched_paths
        assert "memory/architecture.md" in matched_paths
        assert "scratch.txt" not in matched_paths

        assert watcher.unregister_callback(cb_id) is True
        assert watcher.unregister_callback(cb_id) is False
    finally:
        await watcher.close()

    assert watcher.active_task_count == 0


async def test_watcher_scope_and_close_mid_debounce_leaks_zero_tasks(tmp_path: Path) -> None:
    repo = tmp_path / "repo_mid_close"
    other = tmp_path / "other_dir"
    repo.mkdir()
    other.mkdir()

    baseline_tasks = set(asyncio.all_tasks())
    async with FsWatcher(config=FsWatcherConfig(debounce_ms=250, prefer_watchfiles=False)) as watcher:
        async with watcher.watch_scope("wt_scoped", repo):
            assert watcher.ref_count("wt_scoped") == 1
            with pytest.raises(ValueError, match="already bound"):
                await watcher.watch_worktree("wt_scoped", other)
        assert watcher.ref_count("wt_scoped") == 0
        assert watcher.active_task_count == 0

        # 触发防抖窗口期间立即关闭，确保确定性退出且 0 任务残留
        await watcher.watch_worktree("wt_pending", repo)
        await watcher.notify_changes("wt_pending", [("modified", "a.py")])
        assert watcher.active_task_count > 0

    assert watcher.is_closed is True
    assert watcher.active_task_count == 0
    leaked_tasks = [t for t in asyncio.all_tasks() - baseline_tasks if not t.done()]
    assert leaked_tasks == []
