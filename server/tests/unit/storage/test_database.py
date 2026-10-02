"""并发与重新打开：两个会话并发提交、跨进程写锁等待、读不等写；dispose 后重新打开恢复全部状态。"""

import asyncio
import subprocess
import sys
import time
from pathlib import Path

from sqlalchemy import text

from ello_server.engine import QueuedInput
from ello_server.session import JsonlSessionStore, RunEndedData, RunStartedData
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository
from tests.unit.storage.builders import header, later, response

HOLD_WRITE_LOCK = """
import sqlite3, sys, time
connection = sqlite3.connect(sys.argv[1], isolation_level=None)
connection.execute("BEGIN IMMEDIATE")
print("locked", flush=True)
time.sleep(float(sys.argv[2]))
connection.execute("COMMIT")
"""


def hold_write_lock(path: Path, seconds: float) -> subprocess.Popen[str]:
    process = subprocess.Popen(
        [sys.executable, "-c", HOLD_WRITE_LOCK, str(path), str(seconds)], stdout=subprocess.PIPE, text=True
    )
    assert process.stdout is not None and process.stdout.readline() == "locked\n"
    return process


async def test_two_sessions_sync_concurrently(store: ProjectedSessionStore, repository: SqliteStateRepository) -> None:
    writers = []
    for _ in range(2):
        h = header()
        writer = await store.create(h)
        writer.write(RunStartedData(run_id="r", at=later(1)))
        writer.append(response())
        writers.append((h.id, writer))
    await asyncio.gather(*(writer.sync() for _, writer in writers))
    for session_id, writer in writers:
        assert (await repository.get_session(session_id)).run_status == "running"
        await writer.close()


async def test_apply_waits_for_another_process_holding_the_write_lock(
    store: ProjectedSessionStore, repository: SqliteStateRepository, db_path: Path
) -> None:
    h = header()
    writer = await store.create(h)
    writer.write(RunStartedData(run_id="r", at=later(1)))
    holder = hold_write_lock(db_path, 0.3)
    started = time.monotonic()
    await writer.sync()
    assert time.monotonic() - started >= 0.2
    holder.wait(timeout=10)
    assert (await repository.get_session(h.id)).run_status == "running"
    await writer.close()


async def test_reads_do_not_wait_for_the_write_lock(database: Database, db_path: Path) -> None:
    holder = hold_write_lock(db_path, 2)
    try:
        started = time.monotonic()
        async with database.read() as connection:
            assert (await connection.execute(text("SELECT count(*) FROM sessions"))).scalar() == 0
        assert time.monotonic() - started < 1
    finally:
        holder.kill()
        holder.wait()


async def test_reopening_the_database_restores_everything(tmp_path: Path, db_path: Path) -> None:
    sessions = JsonlSessionStore(tmp_path / "sessions")
    database = Database.open(db_path)
    store = ProjectedSessionStore(sessions, SqliteStateRepository(database))
    for status in ("completed", "failed"):
        h = header()
        writer = await store.create(h)
        writer.write(RunStartedData(run_id="r", at=later(1)))
        writer.append(response())
        writer.write(RunEndedData(run_id="r", at=later(2), status=status))  # type: ignore[arg-type]
        await writer.close()
    first = SqliteStateRepository(database)
    await first.enqueue(h.id, QueuedInput(id="queued", kind="follow_up", content="next"))
    before = await first.list_sessions()
    await database.dispose()

    reopened = Database.open(db_path)
    repository = SqliteStateRepository(reopened)
    try:
        assert await repository.list_sessions() == before
        assert {item.run_status for item in before.items} == {"completed", "failed"}
        assert all(item.usage.requests == 1 for item in before.items)
        assert [item.id for item in await repository.pending(h.id)] == ["queued"]
        records = await sessions.read(h.id)
        assert [record.seq for record in records] == list(range(len(records)))
    finally:
        await reopened.dispose()
