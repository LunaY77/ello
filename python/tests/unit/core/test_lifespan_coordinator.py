"""LifespanCoordinator 与 RunTaskRegistry 单宽限期 5 步有序停机测试。"""

from __future__ import annotations

import asyncio
import time
from datetime import UTC, datetime
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.errors import DomainErrorCode, ServerDrainingError
from ello.core.lifespan import (
    DEFAULT_SHUTDOWN_GRACE_SEC,
    SUBSYSTEM_ORDER_CONNECTORS,
    SUBSYSTEM_ORDER_FS_WATCHER,
    SUBSYSTEM_ORDER_HEADLESS_BROWSER,
    SUBSYSTEM_ORDER_HOST_BRIDGE,
    SUBSYSTEM_ORDER_MODEL_POOL,
    SUBSYSTEM_ORDER_TRACING,
    LifespanCoordinator,
    ShutdownPhase,
)


async def test_lifespan_executes_exact_5_step_sequence_with_zero_stray_tasks(tmp_path: Path) -> None:
    events: list[str] = []
    coord = LifespanCoordinator(shutdown_grace_sec=2.0)
    assert coord.shutdown_grace_sec == 2.0
    assert DEFAULT_SHUTDOWN_GRACE_SEC == 15.0
    assert coord.phase == ShutdownPhase.RUNNING

    db = Database(tmp_path, lambda: datetime(2026, 12, 1, 12, 0, tzinfo=UTC))
    await db.init()

    # Step 1: ingress stoppers
    coord.register_ingress_stopper("http", lambda: events.append("step1:http_stop"))
    coord.register_ingress_stopper("connectors_ingress", lambda: events.append("step1:conn_ingress_stop"))

    # Step 2: active run, PTY group, background task
    run_started = asyncio.Event()

    async def _active_run() -> None:
        run_started.set()
        try:
            await asyncio.sleep(60)
        except asyncio.CancelledError:
            events.append("step2:run_cancelled")
            raise

    async def _bg_worker() -> None:
        try:
            await asyncio.sleep(60)
        except asyncio.CancelledError:
            events.append("step2:bg_cancelled")
            raise

    coord.registry.spawn_run("run_01", _active_run(), on_cancel=lambda: events.append("step2:run_on_cancel"))
    coord.registry.spawn_background("poller", _bg_worker())
    coord.registry.register_pty_group("pty_01", on_graceful_stop=lambda: events.append("step2:pty_stop"))
    await run_started.wait()
    assert coord.registry.active_run_count == 1
    assert coord.registry.active_pty_count == 1
    assert coord.registry.active_task_count == 2

    # Step 3: JSONL flusher & DB background notify drainer
    db.schedule("bg_notify", db.notify("session", "updated", "sess_01"))
    coord.register_jsonl_flusher("jsonl_v4", lambda: events.append("step3:jsonl_flush"))

    async def _drain_db_bg() -> None:
        await db.drain_background_tasks()
        events.append("step3:db_notify_drained")

    coord.register_db_notify_drainer("db_bg", _drain_db_bg)

    # Step 4: subsystems in deliberate scrambled registration order -> must close by order priority!
    coord.register_subsystem("tracing", lambda: events.append("step4:tracing"), order=SUBSYSTEM_ORDER_TRACING)
    coord.register_subsystem("model_pool", lambda: events.append("step4:model_pool"), order=SUBSYSTEM_ORDER_MODEL_POOL)
    coord.register_subsystem(
        "headless_browser",
        lambda: events.append("step4:headless_browser"),
        order=SUBSYSTEM_ORDER_HEADLESS_BROWSER,
    )
    coord.register_subsystem("fs_watcher", lambda: events.append("step4:fs_watcher"), order=SUBSYSTEM_ORDER_FS_WATCHER)
    coord.register_subsystem(
        "host_bridge", lambda: events.append("step4:host_bridge"), order=SUBSYSTEM_ORDER_HOST_BRIDGE
    )
    coord.register_subsystem("connectors", lambda: events.append("step4:connectors"), order=SUBSYSTEM_ORDER_CONNECTORS)

    # Step 5: DB close LAST
    async def _close_db() -> None:
        await db.close()
        events.append("step5:db_closed")

    coord.register_database(_close_db)

    baseline_tasks = {t for t in asyncio.all_tasks() if not t.done()}
    report = await coord.shutdown()

    assert coord.phase == ShutdownPhase.STOPPED
    assert coord.is_stopped is True
    assert coord.is_draining is True
    assert report.phases_executed == (
        ShutdownPhase.DRAINING,
        ShutdownPhase.CANCELLING_RUNS,
        ShutdownPhase.FLUSHING_PERSISTENCE,
        ShutdownPhase.CLOSING_SUBSYSTEMS,
        ShutdownPhase.CLOSING_DATABASE,
        ShutdownPhase.STOPPED,
    )
    assert report.grace_exceeded is False
    assert report.cancelled_runs == 1
    assert report.stopped_ptys == 1
    assert report.cancelled_background == 1
    assert report.force_killed_handles == 0
    assert report.flushed_writers == 1
    assert report.closed_subsystems == (
        "connectors",
        "host_bridge",
        "fs_watcher",
        "headless_browser",
        "model_pool",
        "tracing",
    )
    assert report.db_closed is True
    assert report.remaining_tasks == 0
    assert report.errors == ()

    # 验证严格阶段顺序：Step 1 < Step 2 < Step 3 < Step 4 < Step 5
    idx_step1_end = events.index("step1:conn_ingress_stop")
    idx_step2_end = max(
        events.index("step2:run_cancelled"), events.index("step2:bg_cancelled"), events.index("step2:pty_stop")
    )
    idx_step3_jsonl = events.index("step3:jsonl_flush")
    idx_step3_db = events.index("step3:db_notify_drained")
    idx_step4_start = events.index("step4:connectors")
    idx_step4_end = events.index("step4:tracing")
    idx_step5_db = events.index("step5:db_closed")

    assert (
        idx_step1_end < idx_step2_end < idx_step3_jsonl < idx_step3_db < idx_step4_start < idx_step4_end < idx_step5_db
    )
    assert idx_step5_db == len(events) - 1

    # 停机后拒绝任何新入口、Run 或后台任务（503 draining）。
    with pytest.raises(ServerDrainingError) as exc_info:
        coord.assert_accepting()
    assert exc_info.value.http_status == 503
    assert exc_info.value.code == DomainErrorCode.SERVER_DRAINING

    with pytest.raises(ServerDrainingError):
        coord.registry.spawn_run("run_after", asyncio.sleep(0))

    with pytest.raises(ServerDrainingError):
        coord.registry.spawn_background("bg_after", asyncio.sleep(0))

    # 幂等重入返回同一报告。
    second_report = await coord.shutdown()
    assert second_report == report

    # 断言当前事件循环无任何新增游离 Task。
    current_tasks = {t for t in asyncio.all_tasks() if not t.done()}
    assert current_tasks <= baseline_tasks


async def test_lifespan_single_grace_budget_and_force_kill_escalation() -> None:
    grace_sec = 0.08
    coord = LifespanCoordinator(shutdown_grace_sec=grace_sec)
    force_killed_ids: list[str] = []
    run_unblock = asyncio.Event()

    async def _stubborn_run() -> None:
        try:
            await asyncio.sleep(60)
        except asyncio.CancelledError:
            # 模拟子进程/句柄在首次取消后拖延超过宽限期，直到 on_force_kill 解除阻塞。
            await run_unblock.wait()
            raise

    async def _stubborn_pty_stop() -> None:
        await asyncio.sleep(60)

    def _force_kill_run() -> None:
        force_killed_ids.append("run_stubborn")
        run_unblock.set()

    def _force_kill_pty() -> None:
        force_killed_ids.append("pty_stubborn")

    coord.registry.spawn_run("run_stubborn", _stubborn_run(), on_force_kill=_force_kill_run)
    coord.registry.register_pty_group(
        "pty_stubborn",
        on_graceful_stop=_stubborn_pty_stop,
        on_force_kill=_force_kill_pty,
    )
    await asyncio.sleep(0)

    started = time.monotonic()
    report = await coord.shutdown()
    elapsed = time.monotonic() - started

    # 单一宽限期：多个超时项并发共享同一次 grace_sec（绝非 2x grace_sec）。
    assert report.grace_exceeded is True
    assert report.force_killed_handles == 2
    assert set(force_killed_ids) == {"run_stubborn", "pty_stubborn"}
    assert report.remaining_tasks == 0
    assert elapsed < grace_sec * 3.0


async def test_lifespan_subsystem_error_never_blocks_remaining_pools_or_db_close() -> None:
    coord = LifespanCoordinator(shutdown_grace_sec=1.0)
    closed: list[str] = []

    def _broken_connectors() -> None:
        raise RuntimeError("connector socket broken")

    coord.register_subsystem("connectors", _broken_connectors, order=SUBSYSTEM_ORDER_CONNECTORS)
    coord.register_subsystem("model_pool", lambda: closed.append("model_pool"), order=SUBSYSTEM_ORDER_MODEL_POOL)
    coord.register_database(lambda: closed.append("db"))

    r1, r2 = await asyncio.gather(coord.shutdown(), coord.shutdown())
    assert r1 == r2
    assert closed == ["model_pool", "db"]
    assert r1.db_closed is True
    assert len(r1.errors) == 1 and r1.errors[0][0] == "connectors"


async def test_register_background_task_idempotent_cleanup_no_keyerror() -> None:
    coord = LifespanCoordinator(shutdown_grace_sec=1.0)
    gate = asyncio.Event()

    async def _worker() -> None:
        await gate.wait()

    task = asyncio.create_task(_worker())
    coord.registry.register_background_task("worker", task)
    coord.registry.register_background_task("worker-renamed", task)
    assert coord.registry.active_task_count == 1

    gate.set()
    await task
    await asyncio.sleep(0)
    assert coord.registry.active_task_count == 0
