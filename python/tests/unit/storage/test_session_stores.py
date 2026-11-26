"""SessionStore 的契约：两种实现（内存、JSONL）对同一组操作给出相同的记录、摘要、列表与通知。"""

import pytest

from ello_agent import Checkpoint
from ello_agent.errors import SessionLockedError, SessionNotFoundError
from ello_agent.messages import UsageTotals
from ello_agent.session import (
    RunEndedData,
    RunStartedData,
    SessionHeader,
    SessionStore,
    SessionUpdatedData,
)
from tests.unit.storage.builders import header, later, response, tool_response, tool_result


async def written(store: SessionStore, h: SessionHeader, *data: object, close: bool = True) -> None:
    """创建会话并依次写入数据（RunStartedData 等经 write，消息经 append）。"""
    writer = await store.create(h)
    for item in data:
        match item:
            case RunStartedData() | RunEndedData() | SessionUpdatedData():
                writer.write(item)
            case Checkpoint():
                writer.append_compaction(item)
            case int():
                writer.append_prune(item)
            case _:
                writer.append(item)  # type: ignore[arg-type]
    if close:
        await writer.close()
    else:
        await writer.sync()


def started(at: float, run_id: str = "r1") -> RunStartedData:
    return RunStartedData(run_id=run_id, at=later(at))


def ended(at: float, status: str = "completed", run_id: str = "r1") -> RunEndedData:
    return RunEndedData(run_id=run_id, at=later(at), status=status)  # type: ignore[arg-type]


# 记录


async def test_records_round_trip_with_continuous_seq(store: SessionStore) -> None:
    h = header()
    checkpoint = Checkpoint("s", 1, (), (), 100, UsageTotals(prompt_tokens=7, completion_tokens=2, requests=1))
    await written(store, h, started(1), tool_response(), tool_result(), checkpoint, 3, ended(2))
    records = await store.read(h.id)
    assert [r.seq for r in records] == list(range(7))
    assert [r.kind for r in records] == [
        "session.created",
        "run.started",
        "item",
        "item",
        "compaction",
        "prune",
        "run.ended",
    ]
    writer, opened = await store.open(h.id)
    assert opened == records
    writer.write(SessionUpdatedData(model="primary", title="T"))
    await writer.close()
    assert [r.seq for r in await store.read(h.id)] == list(range(8))


async def test_create_twice_and_unknown_sessions(store: SessionStore) -> None:
    h = header()
    with pytest.raises(ValueError, match="Invalid session id"):
        await store.create(h.model_copy(update={"id": "not-a-valid-id"}))
    await written(store, h)
    with pytest.raises(FileExistsError):
        await store.create(h)
    missing = header().id
    for call in (store.read, store.open, store.delete, store.get_session):
        with pytest.raises(SessionNotFoundError):
            await call(missing)


async def test_one_writer_at_a_time(store: SessionStore) -> None:
    h = header()
    writer = await store.create(h)
    with pytest.raises(SessionLockedError):
        await store.open(h.id)
    with pytest.raises(SessionLockedError):
        await store.delete(h.id)
    await writer.close()
    await writer.close()  # 幂等
    second, _ = await store.open(h.id)
    await second.close()


async def test_delete_removes_the_session(store: SessionStore) -> None:
    h, other = header(), header()
    await written(store, h)
    await written(store, other)
    await store.delete(h.id)
    assert await store.ids() == [other.id]
    assert [s.id for s in (await store.list_sessions()).items] == [other.id]


async def test_duplicate_listener_cancel_is_idempotent(store: SessionStore) -> None:
    seen: list[str] = []

    def listener(sid: str) -> None:
        seen.append(sid)

    c1 = store.subscribe(listener)
    c2 = store.subscribe(listener)
    c1()
    c1()  # second call must not remove c2's registration
    h = header()
    await written(store, h)
    assert seen == [h.id]
    c2()


# 摘要


async def test_summary_folds_runs_usage_and_title(store: SessionStore) -> None:
    h = header(cwd="/repo", agent="/defs/a.md")
    await written(store, h)
    empty = await store.get_session(h.id)
    assert (empty.cwd, empty.agent, empty.title, empty.run_status, empty.usage) == (
        "/repo",
        "/defs/a.md",
        None,
        None,
        UsageTotals(),
    )
    writer, _ = await store.open(h.id)
    checkpoint = Checkpoint("s", 1, (), (), 100, UsageTotals(prompt_tokens=7, completion_tokens=2, requests=1))
    for item in (started(1), tool_response(), tool_result(), ended(2, "failed")):
        writer.write(item) if isinstance(item, RunStartedData | RunEndedData) else writer.append(item)  # type: ignore[arg-type]
    writer.write(started(3, "r2"))
    writer.append(response(input_tokens=20, output_tokens=8))
    writer.append_compaction(checkpoint)
    writer.write(ended(4, run_id="r2"))
    writer.write(SessionUpdatedData(model="primary", title="Fix the parser"))
    await writer.close()
    summary = await store.get_session(h.id)
    usage = summary.usage
    assert (usage.prompt_tokens, usage.completion_tokens, usage.requests, usage.tool_calls) == (30, 10, 3, 1)
    assert (summary.run_status, summary.title, summary.updated_at) == ("completed", "Fix the parser", later(4))


async def test_unfinished_run_is_running_while_open_and_interrupted_after(store: SessionStore) -> None:
    h = header()
    writer = await store.create(h)
    writer.write(started(1))
    await writer.sync()
    assert (await store.get_session(h.id)).run_status == "running"
    assert (await store.list_sessions()).items[0].run_status == "running"
    await writer.close()
    assert (await store.get_session(h.id)).run_status == "interrupted"
    assert (await store.list_sessions()).items[0].run_status == "interrupted"
    assert [r.kind for r in await store.read(h.id)][-1] == "run.started"  # 读取不写修补记录


# 列表


async def test_list_orders_by_updated_at_then_id(store: SessionStore) -> None:
    same = [header(), header()]
    newest = header(later(5))
    for h in (*same, newest):
        await written(store, h)
    ids = [item.id for item in (await store.list_sessions()).items]
    assert ids == [newest.id, *sorted((h.id for h in same), reverse=True)]


async def test_cursor_pages_without_gaps_or_duplicates(store: SessionStore) -> None:
    headers = [header(later(i // 2)) for i in range(7)]  # 相同 updated_at 的两两一组
    for h in headers:
        await written(store, h)
    seen: list[str] = []
    cursor: str | None = None
    while True:
        page = await store.list_sessions(cursor=cursor, limit=3)
        seen += [item.id for item in page.items]
        if page.next_cursor is None:
            break
        cursor = page.next_cursor
    assert seen == [item.id for item in (await store.list_sessions(limit=200)).items]
    assert sorted(seen) == sorted(h.id for h in headers)


async def test_list_filters_by_cwd_and_agent(store: SessionStore) -> None:
    a, b, c = header(cwd="/a"), header(cwd="/b"), header(cwd="/a", agent="claw")
    for h in (a, b, c):
        await written(store, h)
    assert {i.id for i in (await store.list_sessions(cwd="/a")).items} == {a.id, c.id}
    assert [i.id for i in (await store.list_sessions(cwd="/a", agent="ello")).items] == [a.id]
    assert len((await store.list_sessions()).items) == 3


@pytest.mark.parametrize("limit", [0, 201])
async def test_invalid_limit(store: SessionStore, limit: int) -> None:
    with pytest.raises(ValueError):
        await store.list_sessions(limit=limit)


@pytest.mark.parametrize("cursor", ["garbage", "Zm9v", "!!"])
async def test_forged_cursor(store: SessionStore, cursor: str) -> None:
    with pytest.raises(ValueError):
        await store.list_sessions(cursor=cursor)


# 通知


async def test_listeners_follow_sync_close_and_delete(store: SessionStore) -> None:
    seen: list[str] = []

    def broken(session_id: str) -> None:
        raise RuntimeError("listener bug")

    store.subscribe(broken)
    cancel = store.subscribe(seen.append)
    h = header()
    writer = await store.create(h)
    writer.write(started(1))
    assert seen == []  # 写入本身不通知
    await writer.sync()
    await writer.close()
    await store.delete(h.id)
    assert seen == [h.id, h.id, h.id]
    cancel()
    cancel()
    await written(store, header())
    assert len(seen) == 3
