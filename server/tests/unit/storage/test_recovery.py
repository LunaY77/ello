"""恢复扫描：崩溃在 sync 与投影提交之间、运行没有终态、未配对调用、未交付输入、不一致、损坏与占用。"""

import json
import sqlite3
import subprocess
import sys
from pathlib import Path

from pydantic_ai.messages import ModelRequest, ToolReturnPart

from ello_server.engine import QueuedInput
from ello_server.session import (
    INTERRUPTED_TOOL_CALL,
    HeaderRecord,
    JsonlSessionStore,
    RunStartedData,
    RunStartedRecord,
)
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository
from tests.unit.storage.builders import header, later, response, tool_response

SERVER = Path(__file__).parents[3]


def session_file(tmp_path: Path) -> Path:
    return next((tmp_path / "sessions").rglob("*.jsonl"))


async def crashed_open(
    inner: JsonlSessionStore, repository: SqliteStateRepository, *messages: object, run: bool = True
) -> str:
    """进程在 writer 打开时死掉之后的状态：投影只有头记录且 writer_open，会话记录已经持久。"""
    h = header()
    writer = await inner.create(h)
    await repository.apply(h.id, [HeaderRecord(seq=0, data=h)], writer_open=True)
    if run:
        started = RunStartedData(run_id="r", at=later(1))
        writer.write(started)
        await repository.apply(h.id, [RunStartedRecord(seq=1, data=started)], writer_open=True)
    for message in messages:
        writer.append(message)  # type: ignore[arg-type]
    await writer.close()  # 进程退出释放文件锁
    return h.id


async def test_crash_after_sync_before_projection_commit(tmp_path: Path) -> None:
    out = tmp_path / "id"
    paths = (tmp_path / "state", tmp_path / "sessions", out)
    child = subprocess.run(
        [sys.executable, "-m", "tests.unit.storage.crash_child", *map(str, paths)],
        cwd=SERVER,
        capture_output=True,
        text=True,
        timeout=60,
    )
    assert child.returncode == 17, child.stderr
    session_id = out.read_text()

    database = Database.open(tmp_path / "state" / "ello.sqlite")
    repository = SqliteStateRepository(database)
    try:
        before = await repository.get_session(session_id)
        assert before.run_status is None  # 投影没有提交
        assert await repository.open_writers() == [session_id]
        store = ProjectedSessionStore(JsonlSessionStore(tmp_path / "sessions"), repository)
        await store.recover()
        summary = await repository.get_session(session_id)
        assert summary.run_status == "interrupted"
        assert summary.usage.requests == 1
        assert [item.id for item in await repository.pending(session_id)] == ["in-2"]  # in-1 已交付，不再重复
        assert await repository.open_writers() == []
        kinds = [r.kind for r in await store.read(session_id)]
        assert kinds == ["session.created", "run.started", "message", "message", "run.ended"]
    finally:
        await database.dispose()


async def test_unfinished_run_is_interrupted_once(
    store: ProjectedSessionStore, inner: JsonlSessionStore, repository: SqliteStateRepository, tmp_path: Path
) -> None:
    session_id = await crashed_open(inner, repository)
    assert (await repository.get_session(session_id)).run_status == "running"
    await store.recover()
    assert (await repository.get_session(session_id)).run_status == "interrupted"
    size = session_file(tmp_path).stat().st_size
    await store.recover()
    assert session_file(tmp_path).stat().st_size == size


async def test_unpaired_tool_call_gets_a_failed_result_without_rerunning(
    store: ProjectedSessionStore, inner: JsonlSessionStore, repository: SqliteStateRepository
) -> None:
    session_id = await crashed_open(inner, repository, tool_response("lost"))
    await store.recover()
    records = await store.read(session_id)
    repair = records[-2].data
    assert isinstance(repair, ModelRequest)
    part = repair.parts[0]
    assert isinstance(part, ToolReturnPart) and part.tool_call_id == "lost"
    assert INTERRUPTED_TOOL_CALL in json.dumps(part.content)
    assert (await repository.get_session(session_id)).run_status == "interrupted"
    # resume 不再修补：再打开一次，记录数不变
    writer, again = await store.open(session_id)
    await writer.close()
    assert len(again) == len(records)


async def test_undelivered_inputs_survive_recovery(
    store: ProjectedSessionStore, inner: JsonlSessionStore, repository: SqliteStateRepository
) -> None:
    session_id = await crashed_open(inner, repository, response())
    for input_id in ("a", "b"):
        await repository.enqueue(session_id, QueuedInput(id=input_id, kind="follow_up", content=input_id))
    await store.recover()
    assert [item.id for item in await repository.pending(session_id)] == ["a", "b"]
    assert await repository.sessions_with_pending() == [session_id]


async def test_missing_rows_are_built_and_orphan_rows_deleted(
    store: ProjectedSessionStore, inner: JsonlSessionStore, repository: SqliteStateRepository
) -> None:
    unprojected = header()
    await (await inner.create(unprojected)).close()  # 有文件、无行
    orphan = header()
    await (await store.create(orphan)).close()
    await inner.delete(orphan.id)  # delete 只完成第一步
    await store.recover()
    assert await repository.session_ids() == {unprojected.id}
    assert (await repository.get_session(unprojected.id)).run_status is None


async def test_projection_ahead_of_records_is_overwritten(
    store: ProjectedSessionStore, inner: JsonlSessionStore, repository: SqliteStateRepository, db_path: Path
) -> None:
    session_id = await crashed_open(inner, repository, response())
    with sqlite3.connect(db_path) as connection:
        statement = "UPDATE sessions SET projected_seq = 99, run_status = 'completed' WHERE id = ?"
        connection.execute(statement, (session_id,))
    await store.recover()
    assert (await repository.get_session(session_id)).run_status == "interrupted"


async def test_corrupt_session_is_left_alone(
    store: ProjectedSessionStore,
    inner: JsonlSessionStore,
    repository: SqliteStateRepository,
    tmp_path: Path,
    logs: list[str],
) -> None:
    session_id = await crashed_open(inner, repository, response())
    path = session_file(tmp_path)
    lines = path.read_bytes().splitlines(keepends=True)
    lines[1] = b"{not json}\n"
    path.write_bytes(b"".join(lines))
    before_bytes, before_row = path.read_bytes(), await repository.get_session(session_id)
    await store.recover()
    assert path.read_bytes() == before_bytes
    assert await repository.get_session(session_id) == before_row
    assert any(line.startswith("WARNING") and session_id in line for line in logs)


async def test_session_held_by_another_process_is_skipped(
    store: ProjectedSessionStore, inner: JsonlSessionStore, repository: SqliteStateRepository, tmp_path: Path
) -> None:
    session_id = await crashed_open(inner, repository)
    holder = subprocess.Popen(
        [sys.executable, "-c", HOLD_LOCK, str(session_file(tmp_path))], stdout=subprocess.PIPE, text=True
    )
    try:
        assert holder.stdout is not None and holder.stdout.readline() == "locked\n"
        await store.recover()
        assert (await repository.get_session(session_id)).run_status == "running"
        assert await repository.open_writers() == [session_id]
    finally:
        holder.kill()
        holder.wait()


HOLD_LOCK = """
import fcntl, sys, time
f = open(sys.argv[1], "rb")
fcntl.flock(f.fileno(), fcntl.LOCK_EX)
print("locked", flush=True)
time.sleep(60)
"""
