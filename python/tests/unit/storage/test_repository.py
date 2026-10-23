"""SqliteStateRepository：投影折叠、会话列表与游标、持久化队列、监听与非法输入。"""

import sqlite3
from pathlib import Path

import pytest

from ello.runtime import QueuedInput
from ello.store import SqliteStateRepository
from ello_agent import Checkpoint
from ello_agent.errors import SessionNotFoundError
from ello_agent.images import image_part
from ello_agent.messages import UsageTotals, text_part
from ello_agent.session import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    RunEndedData,
    RunEndedRecord,
    RunStartedData,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
    SessionUpdatedData,
    SessionUpdatedRecord,
)
from tests.unit.storage.builders import AT, delivery, header, later, response, tool_response, tool_result


def head(h: SessionHeader) -> list[SessionRecord]:
    """只有头记录的一段记录。"""
    return [HeaderRecord(seq=0, data=h)]


def run(seq: int, run_id: str, at: float, status: str | None = None) -> SessionRecord:
    """运行开始，或给出 status 时的运行结束。"""
    if status is None:
        return RunStartedRecord(seq=seq, data=RunStartedData(run_id=run_id, at=later(at)))
    return RunEndedRecord(seq=seq, data=RunEndedData(run_id=run_id, at=later(at), status=status))  # type: ignore[arg-type]


def queue_rows(db_path: Path, session_id: str) -> list[tuple[str, str | None, int | None]]:
    """队列表的原始行：(input_id, item, delivered_seq)。"""
    with sqlite3.connect(db_path) as connection:
        return connection.execute(
            "SELECT input_id, item, delivered_seq FROM session_queue WHERE session_id = ? ORDER BY id", (session_id,)
        ).fetchall()


def writer_open(db_path: Path, session_id: str) -> bool:
    """sessions.writer_open。"""
    with sqlite3.connect(db_path) as connection:
        return bool(connection.execute("SELECT writer_open FROM sessions WHERE id = ?", (session_id,)).fetchone()[0])


# 投影折叠


async def test_header_creates_a_row_without_runs_or_usage(repository: SqliteStateRepository) -> None:
    h = header(cwd="/repo", agent="/defs/a.md")
    await repository.apply(h.id, head(h), writer_open=True)
    summary = await repository.get_session(h.id)
    assert (summary.cwd, summary.agent, summary.title, summary.run_status) == ("/repo", "/defs/a.md", None, None)
    assert summary.usage == UsageTotals()
    assert summary.updated_at == AT


async def test_run_status_follows_the_last_run_record(repository: SqliteStateRepository) -> None:
    h = header()
    await repository.apply(h.id, [*head(h), run(1, "r1", 1)], writer_open=True)
    assert (await repository.get_session(h.id)).run_status == "running"
    await repository.apply(h.id, [run(2, "r1", 2, "failed")], writer_open=True)
    summary = await repository.get_session(h.id)
    assert summary.run_status == "failed"
    assert summary.updated_at == later(2)


async def test_usage_sums_responses_tool_results_and_compaction(repository: SqliteStateRepository) -> None:
    h = header()
    checkpoint = Checkpoint("s", 1, (), (), 100, UsageTotals(prompt_tokens=7, completion_tokens=2, requests=1))
    records: list[SessionRecord] = [
        *head(h),
        run(1, "r1", 1),
        MessageRecord(seq=2, data=tool_response()),
        MessageRecord(seq=3, data=tool_result()),
        run(4, "r1", 2, "failed"),  # failed 运行中已完成的请求同样计入
        run(5, "r2", 3),
        MessageRecord(seq=6, data=response(input_tokens=20, output_tokens=8)),
        CompactionRecord(seq=7, data=checkpoint),
        run(8, "r2", 4, "completed"),
    ]
    await repository.apply(h.id, records, writer_open=False)
    usage = (await repository.get_session(h.id)).usage
    assert (usage.prompt_tokens, usage.completion_tokens, usage.requests, usage.tool_calls) == (30, 10, 3, 1)


async def test_title_and_updated_at_come_from_session_updated(repository: SqliteStateRepository) -> None:
    h = header()
    updated = SessionUpdatedData(at=later(9), model="primary", title="Fix the parser")
    records = [*head(h), run(1, "r", 1), SessionUpdatedRecord(seq=2, data=updated)]
    await repository.apply(h.id, records, writer_open=True)
    summary = await repository.get_session(h.id)
    assert (summary.title, summary.updated_at) == ("Fix the parser", later(9))


async def test_apply_is_idempotent(repository: SqliteStateRepository) -> None:
    h = header()
    records = [*head(h), run(1, "r", 1), MessageRecord(seq=2, data=response())]
    await repository.apply(h.id, records, writer_open=True)
    first = await repository.get_session(h.id)
    await repository.apply(h.id, records, writer_open=True)
    await repository.apply(h.id, records[1:], writer_open=True)
    assert await repository.get_session(h.id) == first


async def test_empty_records_only_change_writer_open(repository: SqliteStateRepository, db_path: Path) -> None:
    h = header()
    await repository.apply(h.id, head(h), writer_open=True)
    before = await repository.get_session(h.id)
    await repository.apply(h.id, [], writer_open=False)
    assert not writer_open(db_path, h.id)
    assert await repository.get_session(h.id) == before
    assert await repository.open_writers() == []


async def test_full_fold_overwrites_the_row(repository: SqliteStateRepository) -> None:
    h = header()
    await repository.apply(h.id, [*head(h), run(1, "r", 1)], writer_open=True)
    await repository.apply(h.id, [*head(h), run(1, "r", 1), run(2, "r", 2, "interrupted")], writer_open=False)
    assert (await repository.get_session(h.id)).run_status == "interrupted"


async def test_projection_ahead_of_records_is_overwritten_and_deliveries_stay(
    repository: SqliteStateRepository, db_path: Path, logs: list[str]
) -> None:
    h = header()
    await repository.apply(h.id, head(h), writer_open=True)
    await repository.enqueue(h.id, QueuedInput(id="a", kind="steer", content="hi"))
    await repository.apply(h.id, [run(1, "r", 1), MessageRecord(seq=2, data=delivery("a"))], writer_open=True)
    await repository.apply(h.id, head(h), writer_open=True)  # 会话文件被替换为较早的备份
    assert (await repository.get_session(h.id)).run_status is None
    assert queue_rows(db_path, h.id) == [("a", None, 2)]
    assert any(line.startswith("WARNING") and "ahead of its records" in line for line in logs)


async def test_incremental_apply_without_a_row_is_not_found(repository: SqliteStateRepository) -> None:
    with pytest.raises(SessionNotFoundError):
        await repository.apply(header().id, [run(1, "r", 1)], writer_open=True)


# 列表与游标


async def seed(repository: SqliteStateRepository, *headers: SessionHeader) -> None:
    for h in headers:
        await repository.apply(h.id, head(h), writer_open=False)


async def test_list_orders_by_updated_at_then_id(repository: SqliteStateRepository) -> None:
    same = [header(), header()]
    newest = header(later(5))
    await seed(repository, *same, newest)
    ids = [item.id for item in (await repository.list_sessions()).items]
    assert ids == [newest.id, *sorted((h.id for h in same), reverse=True)]


async def test_cursor_pages_without_gaps_or_duplicates(repository: SqliteStateRepository) -> None:
    headers = [header(later(i // 2)) for i in range(7)]  # 相同 updated_at 的两两一组
    await seed(repository, *headers)
    seen: list[str] = []
    cursor: str | None = None
    while True:
        page = await repository.list_sessions(cursor=cursor, limit=3)
        seen += [item.id for item in page.items]
        if page.next_cursor is None:
            break
        cursor = page.next_cursor
    assert seen == [item.id for item in (await repository.list_sessions(limit=200)).items]
    assert sorted(seen) == sorted(h.id for h in headers)


async def test_list_filters_by_cwd_and_agent(repository: SqliteStateRepository) -> None:
    a, b, c = header(cwd="/a"), header(cwd="/b"), header(cwd="/a", agent="claw")
    await seed(repository, a, b, c)
    assert {i.id for i in (await repository.list_sessions(cwd="/a")).items} == {a.id, c.id}
    assert [i.id for i in (await repository.list_sessions(cwd="/a", agent="ello")).items] == [a.id]
    assert len((await repository.list_sessions()).items) == 3


@pytest.mark.parametrize("limit", [0, 201])
async def test_invalid_limit(repository: SqliteStateRepository, limit: int) -> None:
    with pytest.raises(ValueError):
        await repository.list_sessions(limit=limit)


@pytest.mark.parametrize("cursor", ["garbage", "Zm9v", "!!"])
async def test_forged_cursor(repository: SqliteStateRepository, cursor: str) -> None:
    with pytest.raises(ValueError):
        await repository.list_sessions(cursor=cursor)


async def test_get_unknown_session(repository: SqliteStateRepository) -> None:
    with pytest.raises(SessionNotFoundError):
        await repository.get_session(header().id)


# 队列


def steer(input_id: str, content: object = "hi") -> QueuedInput:
    return QueuedInput(id=input_id, kind="steer", content=content)  # type: ignore[arg-type]


async def opened(repository: SqliteStateRepository) -> SessionHeader:
    h = header()
    await repository.apply(h.id, head(h), writer_open=True)
    return h


async def test_enqueue_is_idempotent_and_pending_keeps_order(repository: SqliteStateRepository, db_path: Path) -> None:
    h = await opened(repository)
    assert await repository.enqueue(h.id, steer("b"))
    assert await repository.enqueue(h.id, QueuedInput(id="a", kind="follow_up", content="later"))
    assert not await repository.enqueue(h.id, steer("b"))
    assert [item.id for item in await repository.pending(h.id)] == ["b", "a"]
    assert len(queue_rows(db_path, h.id)) == 2


async def test_queued_image_round_trips(repository: SqliteStateRepository) -> None:
    h = await opened(repository)
    item = steer("img", [text_part("look"), image_part(b"\x89PNG\x00\xff", "image/png")])
    await repository.enqueue(h.id, item)
    assert await repository.pending(h.id) == [item]


async def test_delivery_marks_rows_and_clears_the_body(repository: SqliteStateRepository, db_path: Path) -> None:
    h = await opened(repository)
    await repository.enqueue(h.id, steer("a"))
    await repository.enqueue(h.id, steer("b"))
    await repository.apply(
        h.id,
        [MessageRecord(seq=1, data=delivery("a")), MessageRecord(seq=2, data=delivery("unknown"))],
        writer_open=True,
    )
    assert [item.id for item in await repository.pending(h.id)] == ["b"]
    assert queue_rows(db_path, h.id)[0] == ("a", None, 1)
    assert not await repository.enqueue(h.id, steer("a"))  # 已交付的重发仍按摘要去重
    with pytest.raises(ValueError):
        await repository.enqueue(h.id, steer("a", "other"))


async def test_conflicting_input_and_unknown_session(repository: SqliteStateRepository) -> None:
    h = await opened(repository)
    await repository.enqueue(h.id, steer("a"))
    with pytest.raises(ValueError):
        await repository.enqueue(h.id, QueuedInput(id="a", kind="follow_up", content="hi"))
    with pytest.raises(SessionNotFoundError):
        await repository.enqueue(header().id, steer("a"))


async def test_sessions_with_pending_orders_by_oldest_pending(repository: SqliteStateRepository) -> None:
    first, second, idle = await opened(repository), await opened(repository), await opened(repository)
    await repository.enqueue(second.id, steer("x"))
    await repository.enqueue(first.id, steer("y"))
    await repository.enqueue(second.id, steer("z"))
    await repository.enqueue(idle.id, steer("w"))
    await repository.apply(idle.id, [MessageRecord(seq=1, data=delivery("w"))], writer_open=True)
    assert await repository.sessions_with_pending() == [second.id, first.id]


async def test_withdraw_returns_pending_in_order_and_keeps_delivered(
    repository: SqliteStateRepository, db_path: Path
) -> None:
    h = await opened(repository)
    for input_id in ("a", "b", "c"):
        await repository.enqueue(h.id, steer(input_id))
    await repository.apply(h.id, [MessageRecord(seq=1, data=delivery("a"))], writer_open=True)
    assert [item.id for item in await repository.withdraw(h.id)] == ["b", "c"]
    assert await repository.pending(h.id) == []
    assert queue_rows(db_path, h.id) == [("a", None, 1)]
    assert await repository.enqueue(h.id, steer("b"))  # 撤回的 id 按新输入处理


async def test_delete_cascades_to_the_queue(repository: SqliteStateRepository, db_path: Path) -> None:
    h = await opened(repository)
    await repository.enqueue(h.id, steer("a"))
    await repository.delete(h.id)
    await repository.delete(h.id)  # 没有该会话时什么也不做
    assert queue_rows(db_path, h.id) == []
    assert await repository.session_ids() == set()


# 监听


async def test_listeners_run_after_commits(repository: SqliteStateRepository) -> None:
    seen: list[str] = []

    def broken(session_id: str) -> None:
        raise RuntimeError("listener bug")

    repository.subscribe(broken)
    cancel = repository.subscribe(seen.append)
    h = header()
    await repository.apply(h.id, head(h), writer_open=True)
    await repository.apply(h.id, [], writer_open=False)  # writer_open 单独变化不通知
    with pytest.raises(SessionNotFoundError):
        await repository.apply(header().id, [run(1, "r", 1)], writer_open=True)  # 事务失败不通知
    await repository.delete(h.id)
    assert seen == [h.id, h.id]
    cancel()
    other = header()
    await repository.apply(other.id, head(other), writer_open=True)
    assert seen == [h.id, h.id]
