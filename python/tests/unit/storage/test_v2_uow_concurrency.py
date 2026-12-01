"""真 BEGIN IMMEDIATE 写锁、免锁 WAL 快照读、外部并发写零 SQLITE_BUSY 与慢事务告警压测。"""

from __future__ import annotations

import asyncio
import sqlite3
import threading
import time
from datetime import UTC, datetime
from pathlib import Path

import pytest
from sqlalchemy import event, select, text
from sqlalchemy.exc import OperationalError

from ello.db import Database, SlowTransactionError, V2Database
from ello.db.v2_models import AppSettingRow
from ello.repositories import SessionRepository
from ello.repositories.v2 import AppSettingRepository, BotRepository


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 1, 12, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        return self.now


async def test_v2_uow_issues_begin_immediate_and_read_session_is_lock_free(tmp_path: Path) -> None:
    db = V2Database(tmp_path, _Clock())
    bots = BotRepository(db)
    write_begins: list[str] = []
    read_begins: list[str] = []

    def _capture_write(_conn, _cursor, statement: str, _params, _ctx, _many) -> None:
        upper = statement.strip().upper()
        if upper.startswith("BEGIN"):
            write_begins.append(upper)

    def _capture_read(_conn, _cursor, statement: str, _params, _ctx, _many) -> None:
        upper = statement.strip().upper()
        if upper.startswith("BEGIN"):
            read_begins.append(upper)

    event.listen(db.write_engine.sync_engine, "before_cursor_execute", _capture_write)
    event.listen(db.read_engine.sync_engine, "before_cursor_execute", _capture_read)
    try:
        await db.init()
        bot = await bots.create(handle="alpha", display_name="Alpha")
        assert any(stmt == "BEGIN IMMEDIATE" for stmt in write_begins)

        fetched = await bots.get(bot.id)
        assert fetched is not None and fetched.handle == "alpha"
        assert read_begins and all(stmt == "BEGIN" for stmt in read_begins)
        assert not any("IMMEDIATE" in stmt for stmt in read_begins)

        # 验证读连接处于 PRAGMA query_only = ON，物理杜绝写操作。
        with pytest.raises(OperationalError):
            async with db.read_session() as session:
                await session.execute(
                    text("INSERT INTO app_settings (key, value_json, revision, updated_at) VALUES ('x', '1', 1, 't')")
                )

        # 验证写事务持锁期间，另一协程的 read_session() 完全不被阻塞（免锁 WAL 快照读）。
        tx_entered = asyncio.Event()
        release_tx = asyncio.Event()

        async def _hold_write_tx() -> None:
            async with db.uow():
                tx_entered.set()
                await release_tx.wait()

        holder = asyncio.create_task(_hold_write_tx())
        await tx_entered.wait()
        try:
            read_row = await asyncio.wait_for(bots.get(bot.id), timeout=1.0)
            assert read_row is not None and read_row.id == bot.id
        finally:
            release_tx.set()
            await holder
    finally:
        event.remove(db.write_engine.sync_engine, "before_cursor_execute", _capture_write)
        event.remove(db.read_engine.sync_engine, "before_cursor_execute", _capture_read)
        await db.close()


def _run_external_sqlite_writer(
    db_path: Path,
    worker_idx: int,
    writes: int,
    barrier: threading.Barrier,
    errors: list[Exception],
) -> None:
    conn = sqlite3.connect(str(db_path), timeout=5.0, isolation_level=None)
    try:
        conn.execute("PRAGMA busy_timeout = 5000")
        conn.execute("PRAGMA journal_mode = WAL")
        conn.execute("PRAGMA foreign_keys = ON")
        barrier.wait(timeout=5.0)
        for i in range(writes):
            key = f"ext:{worker_idx}:{i}"
            conn.execute("BEGIN IMMEDIATE")
            try:
                conn.execute(
                    "INSERT INTO app_settings (key, value_json, revision, updated_at) VALUES (?, ?, 1, ?)",
                    (key, str(i), "2026-12-01T12:00:00.000Z"),
                )
                conn.execute("COMMIT")
            except Exception:
                conn.execute("ROLLBACK")
                raise
    except Exception as exc:  # noqa: BLE001
        errors.append(exc)
    finally:
        conn.close()


async def test_v2_concurrent_external_sqlite_writes_zero_sqlite_busy(tmp_path: Path) -> None:
    db = V2Database(tmp_path, _Clock(), busy_timeout_ms=5000)
    settings = AppSettingRepository(db)
    await db.init()

    ext_threads = 3
    ext_writes_per_thread = 40
    async_workers = 4
    async_writes_per_worker = 35
    external_errors: list[Exception] = []
    start_barrier = threading.Barrier(ext_threads + 1)

    threads = [
        threading.Thread(
            target=_run_external_sqlite_writer,
            args=(db.db_path, idx, ext_writes_per_thread, start_barrier, external_errors),
            daemon=True,
        )
        for idx in range(ext_threads)
    ]
    for t in threads:
        t.start()

    async def _async_writer(worker_idx: int) -> None:
        for i in range(async_writes_per_worker):
            await settings.set(f"async:{worker_idx}:{i}", {"worker": worker_idx, "seq": i})

    async def _concurrent_reader(stop_event: asyncio.Event) -> int:
        reads = 0
        while not stop_event.is_set():
            async with db.read_session() as session:
                await session.execute(select(AppSettingRow).limit(10))
            reads += 1
            await asyncio.sleep(0)
        return reads

    stop_readers = asyncio.Event()
    try:
        start_barrier.wait(timeout=5.0)
        reader_task = asyncio.create_task(_concurrent_reader(stop_readers))
        await asyncio.gather(*(_async_writer(idx) for idx in range(async_workers)))
        for t in threads:
            t.join(timeout=15.0)
            assert not t.is_alive()
        stop_readers.set()
        read_iterations = await reader_task

        assert external_errors == [], f"External SQLite writers hit errors: {external_errors}"
        assert read_iterations > 0

        all_rows = await settings.list_all()
        expected_total = ext_threads * ext_writes_per_thread + async_workers * async_writes_per_worker
        assert len(all_rows) == expected_total
    finally:
        await db.close()


class _MonotonicClock:
    def __init__(self, initial: float = 1000.0) -> None:
        self.now = initial

    def advance(self, seconds: float) -> None:
        self.now += seconds

    def __call__(self) -> float:
        return self.now


async def test_v2_slow_tx_warning_and_strict_assertion_and_savepoint_rollback(tmp_path: Path) -> None:
    mono = _MonotonicClock()
    slow_durations: list[float] = []
    db_warn = V2Database(
        tmp_path,
        _Clock(),
        db_filename="warn.db",
        slow_tx_threshold_ms=100.0,
        strict_slow_tx=False,
        on_slow_tx=slow_durations.append,
        monotonic=mono,
    )
    try:
        await db_warn.init()
        async with db_warn.uow() as uow:
            mono.advance(0.005)
            uow.track("settings", "updated", "fast")
        assert db_warn.slow_tx_count == 0
        assert slow_durations == []

        async with db_warn.uow() as uow:
            mono.advance(0.150)
            uow.track("settings", "updated", "slow")
        assert db_warn.slow_tx_count == 1
        assert len(slow_durations) == 1 and slow_durations[0] == pytest.approx(150.0)

        # 嵌套 SAVEPOINT 回滚不应发布内部变更事件。
        bots = BotRepository(db_warn)
        with db_warn.event_bus.subscribe() as queue:
            async with db_warn.uow():
                await bots.create(handle="outer-bot", display_name="Outer")
                with pytest.raises(RuntimeError, match="inner boom"):
                    async with db_warn.uow():
                        await bots.create(handle="inner-bot", display_name="Inner")
                        raise RuntimeError("inner boom")
                assert queue.empty()
            published = queue.get_nowait()
            assert published.entity == "bot"
            assert queue.empty()
        assert await bots.get_by_handle("outer-bot") is not None
        assert await bots.get_by_handle("inner-bot") is None
    finally:
        await db_warn.close()

    # strict_slow_tx=True 抛出 SlowTransactionError。
    strict_mono = _MonotonicClock()
    db_strict = V2Database(
        tmp_path,
        _Clock(),
        db_filename="strict.db",
        slow_tx_threshold_ms=100.0,
        strict_slow_tx=True,
        monotonic=strict_mono,
    )
    try:
        await db_strict.init()
        with pytest.raises(SlowTransactionError) as exc_info:
            async with db_strict.uow():
                strict_mono.advance(0.125)
        assert exc_info.value.duration_ms == pytest.approx(125.0)
    finally:
        await db_strict.close()


async def test_upgraded_uow_database_uses_begin_immediate_and_handles_external_writes(tmp_path: Path) -> None:
    mono = _MonotonicClock()
    slow_hits: list[float] = []
    db = Database(tmp_path, _Clock(), slow_tx_threshold_ms=100.0, on_slow_tx=slow_hits.append, monotonic=mono)
    sessions = SessionRepository(db)
    begins: list[str] = []

    def _capture(_conn, _cursor, statement: str, _params, _ctx, _many) -> None:
        upper = statement.strip().upper()
        if upper.startswith("BEGIN"):
            begins.append(upper)

    event.listen(db.engine.sync_engine, "before_cursor_execute", _capture)
    try:
        await db.init()
        await sessions.create(sid="s-imm", agent="ello", harness="native", cwd=str(tmp_path))
        assert "BEGIN IMMEDIATE" in begins

        begins.clear()
        assert await sessions.get("s-imm") is not None
        assert begins == ["BEGIN"]

        # 外部线程并发写入 v1 表零 SQLITE_BUSY。
        ext_err: list[Exception] = []

        def _ext_write() -> None:
            conn = sqlite3.connect(str(db.db_path), timeout=5.0, isolation_level=None)
            try:
                conn.execute("PRAGMA busy_timeout = 5000")
                for i in range(25):
                    conn.execute("BEGIN IMMEDIATE")
                    conn.execute(
                        "INSERT INTO changes (entity, entity_id, at) VALUES ('session', ?, '2026-12-01T12:00:00.000Z')",
                        (f"ext-{i}",),
                    )
                    conn.execute("COMMIT")
                    time.sleep(0.001)
            except Exception as exc:  # noqa: BLE001
                ext_err.append(exc)
            finally:
                conn.close()

        thread = threading.Thread(target=_ext_write, daemon=True)
        thread.start()
        for i in range(25):
            await sessions.touch("s-imm")
            if i == 0:
                await asyncio.sleep(0.001)
        thread.join(timeout=10.0)
        assert ext_err == []

        # 清零历史计数后验证刻意超时事务稳定触发 1 次慢事务回调。
        slow_hits.clear()
        async with db.uow():
            mono.advance(0.150)
        assert len(slow_hits) == 1
        assert slow_hits[0] == pytest.approx(150.0)
    finally:
        event.remove(db.engine.sync_engine, "before_cursor_execute", _capture)
        await db.close()


async def test_multi_database_instances_isolate_nested_uow_and_read_session(tmp_path: Path) -> None:
    dir_a = tmp_path / "db_a"
    dir_b = tmp_path / "db_b"
    v1_dir_a = tmp_path / "v1_a"
    v1_dir_b = tmp_path / "v1_b"
    for d in (dir_a, dir_b, v1_dir_a, v1_dir_b):
        d.mkdir()

    v2_a = V2Database(dir_a, _Clock())
    v2_b = V2Database(dir_b, _Clock())
    bots_a = BotRepository(v2_a)
    bots_b = BotRepository(v2_b)

    v1_a = Database(v1_dir_a, _Clock())
    v1_b = Database(v1_dir_b, _Clock())
    sess_a = SessionRepository(v1_a)
    sess_b = SessionRepository(v1_b)
    try:
        await v2_a.init()
        await v2_b.init()
        await bots_b.create(handle="only-in-b", display_name="B")

        async with v2_a.uow():
            await bots_a.create(handle="only-in-a", display_name="A")
            # 在 db_a 写事务内访问 db_b 读/写会话不得串库。
            assert await bots_b.get_by_handle("only-in-b") is not None
            assert await bots_b.get_by_handle("only-in-a") is None
            await bots_b.create(handle="nested-in-b", display_name="Nested B")

        assert await bots_a.get_by_handle("only-in-a") is not None
        assert await bots_a.get_by_handle("nested-in-b") is None
        assert await bots_b.get_by_handle("nested-in-b") is not None

        # 验证 v1 Database 同样按实例隔离上下文与写事务标记。
        await v1_a.init()
        await v1_b.init()
        await sess_b.create(sid="sb-1", agent="ello", harness="native", cwd=str(v1_dir_b))

        async with v1_a.uow():
            await sess_a.create(sid="sa-1", agent="ello", harness="native", cwd=str(v1_dir_a))
            assert await sess_b.get("sb-1") is not None
            assert await sess_b.get("sa-1") is None
            await sess_b.create(sid="sb-2", agent="ello", harness="native", cwd=str(v1_dir_b))

        assert await sess_a.get("sb-2") is None
        assert await sess_b.get("sb-2") is not None
    finally:
        await v2_a.close()
        await v2_b.close()
        await v1_a.close()
        await v1_b.close()
