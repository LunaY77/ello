"""JsonlSessionStore：位置、往返、尾行规则、ID 校验、独占与删除。"""

import asyncio
import json
import os
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from ello_agent import Checkpoint
from ello_agent.errors import SessionInvalidError, SessionLockedError, SessionNotFoundError
from ello_agent.messages import Message, UsageTotals
from ello_agent.session import (
    JsonlSessionStore,
    RunEndedData,
    RunStartedData,
    SessionHeader,
    SessionUpdatedData,
)
from ello_agent.session.store import new_session_id
from tests.support import output
from tests.unit.storage.builders import usage

AT = datetime(2026, 9, 28, 13, 5, 7, 123000, tzinfo=UTC)


def header(at: datetime = AT) -> SessionHeader:
    """以 `at` 生成 ID 的头记录。"""
    return SessionHeader(id=new_session_id(at), created_at=at, cwd="/work", agent="ello", model="primary")


@pytest.fixture
def store(tmp_path: Path) -> JsonlSessionStore:
    """以 tmp_path/sessions 为根的存储。"""
    return JsonlSessionStore(tmp_path / "sessions")


def session_file(tmp_path: Path, session_id: str) -> Path:
    """会话的 JSONL 文件。"""
    [path] = (tmp_path / "sessions").rglob(f"*-{session_id}.jsonl")
    return path


async def created(store: JsonlSessionStore) -> SessionHeader:
    """创建只有头记录的会话并关闭 writer。"""
    first = header()
    await (await store.create(first)).close()
    return first


# ID 与位置


def test_session_ids_are_time_ordered_and_encode_the_date() -> None:
    earlier, later = new_session_id(AT), new_session_id(AT + timedelta(milliseconds=1))
    assert len(earlier) == 32 and earlier == earlier.lower() and int(earlier, 16) >= 0
    assert earlier < later
    assert datetime.fromtimestamp(int(earlier[:12], 16) / 1000, UTC) == AT


async def test_file_is_located_by_the_id_date(store: JsonlSessionStore, tmp_path: Path) -> None:
    first = await created(store)
    path = session_file(tmp_path, first.id)
    assert path == tmp_path / "sessions/2026/09/28" / f"session-2026-09-28T13-05-07-{first.id}.jsonl"


# 往返


async def test_every_written_kind_round_trips_with_continuous_seq(store: JsonlSessionStore) -> None:
    first = header()
    writer = await store.create(first)
    request = Message.user("hi")
    response = output("hello", usage=usage(5, 2))
    checkpoint = Checkpoint(summary="s", first_kept=1, read_files=(), modified_files=(), tokens_before=10)
    started = RunStartedData(run_id="r", at=AT)
    ended = RunEndedData(run_id="r", at=AT, status="completed", usage=UsageTotals(requests=1))
    updated = SessionUpdatedData(model="auxiliary")
    writer.write(started)
    writer.append(request)
    writer.append(response)
    writer.append_compaction(checkpoint)
    writer.write(updated)
    writer.write(ended)
    await writer.close()
    records = await store.read(first.id)
    assert [record.seq for record in records] == list(range(7))
    assert [record.data for record in records] == [first, started, request, response, checkpoint, updated, ended]
    assert [record.kind for record in records][-2:] == ["session.updated", "run.ended"]


async def test_open_returns_records_and_continues_the_seq(store: JsonlSessionStore) -> None:
    first = await created(store)
    writer, records = await store.open(first.id)
    assert [record.data for record in records] == [first]
    writer.write(RunStartedData(run_id="r", at=AT))
    await writer.close()
    assert [record.seq for record in await store.read(first.id)] == [0, 1]


async def test_create_rejects_an_existing_id(store: JsonlSessionStore) -> None:
    first = await created(store)
    with pytest.raises(FileExistsError):
        await store.create(first)


# 尾行


@pytest.mark.parametrize("tail", [b'{"seq": 1, "kind": "mess', b'{"seq": 1, "kind": "mess\n', b"\n"])
async def test_partial_tail_is_ignored_by_read_and_truncated_by_open(
    store: JsonlSessionStore, tmp_path: Path, tail: bytes
) -> None:
    first = await created(store)
    path = session_file(tmp_path, first.id)
    complete = path.read_bytes()
    path.write_bytes(complete + tail)
    assert len(await store.read(first.id)) == 1
    assert path.read_bytes() == complete + tail
    writer, records = await store.open(first.id)
    await writer.close()
    assert len(records) == 1 and path.read_bytes() == complete


async def test_complete_unknown_record_is_invalid_and_never_truncated(store: JsonlSessionStore, tmp_path: Path) -> None:
    first = await created(store)
    path = session_file(tmp_path, first.id)
    path.write_text(path.read_text() + json.dumps({"seq": 1, "kind": "session.renamed", "data": {}}) + "\n")
    before = path.read_bytes()
    with pytest.raises(SessionInvalidError):
        await store.read(first.id)
    with pytest.raises(SessionInvalidError):
        await store.open(first.id)
    assert path.read_bytes() == before
    # 打开失败时锁已释放。
    with pytest.raises(SessionInvalidError):
        await store.open(first.id)


async def test_invalid_files(store: JsonlSessionStore, tmp_path: Path) -> None:
    first = header()
    writer = await store.create(first)
    writer.write(RunStartedData(run_id="r", at=AT))
    writer.write(RunEndedData(run_id="r", at=AT, status="cancelled"))
    await writer.close()
    path = session_file(tmp_path, first.id)
    good = path.read_text().splitlines()
    for lines in (
        [good[0], "{not json", good[2]],
        good[1:],
        [good[0].replace('"v":3', '"v":1'), *good[1:]],  # 版本 1（Pydantic AI 格式）不再读取
        [good[0].replace('"v":3', '"v":2'), *good[1:]],
        [good[0], good[2]],
        [good[0], good[0].replace('"seq":0', '"seq":1')],
    ):
        path.write_text("\n".join(lines) + "\n")
        with pytest.raises(SessionInvalidError):
            await store.read(first.id)


# ID 校验


@pytest.mark.parametrize("session_id", ["../x", "0123abcd", "A" * 32, "0" * 33, "g" * 32])
async def test_malformed_ids(store: JsonlSessionStore, session_id: str) -> None:
    with pytest.raises(SessionNotFoundError):
        await store.open(session_id)
    with pytest.raises(SessionNotFoundError):
        await store.read(session_id)
    with pytest.raises(SessionNotFoundError):
        await store.delete(session_id)
    with pytest.raises(ValueError):
        await store.create(header().model_copy(update={"id": session_id}))


async def test_unknown_id(store: JsonlSessionStore) -> None:
    missing = new_session_id(AT)
    for call in (store.open, store.read, store.delete):
        with pytest.raises(SessionNotFoundError):
            await call(missing)


# 独占


async def test_one_writer_per_session(store: JsonlSessionStore) -> None:
    first = header()
    writer = await store.create(first)
    with pytest.raises(SessionLockedError):
        await store.open(first.id)
    assert len(await store.read(first.id)) == 1
    await writer.close()
    second, _ = await store.open(first.id)
    with pytest.raises(SessionLockedError):
        await store.open(first.id)
    await second.close()
    await second.close()


# 删除


async def test_delete_removes_the_file_and_empty_date_directories(store: JsonlSessionStore, tmp_path: Path) -> None:
    first, other = header(), header(AT + timedelta(days=40))
    await (await store.create(first)).close()
    await (await store.create(other)).close()
    await store.delete(first.id)
    with pytest.raises(SessionNotFoundError):
        await store.read(first.id)
    assert not (tmp_path / "sessions/2026/09").exists()
    assert len(await store.read(other.id)) == 1
    await store.delete(other.id)
    assert list((tmp_path / "sessions").iterdir()) == []


async def test_delete_of_an_open_session_is_locked(store: JsonlSessionStore) -> None:
    first = header()
    writer = await store.create(first)
    with pytest.raises(SessionLockedError):
        await store.delete(first.id)
    await writer.close()
    assert len(await store.read(first.id)) == 1


# ids


async def test_ids_lists_created_sessions_and_ignores_misplaced_files(store: JsonlSessionStore, tmp_path: Path) -> None:
    assert await store.ids() == []  # root 不存在
    first, second = header(), header(AT + timedelta(days=3))
    for h in (first, second):
        await (await store.create(h)).close()
    day = session_file(tmp_path, first.id).parent
    (day / "session-2026-09-28T13-05-07-0f1e2d3c-uuid4-style.jsonl").write_text("{}\n")
    (day / f"session-2026-09-28T13-05-07-{second.id}.jsonl").write_text("{}\n")  # id 与位置不符
    assert sorted(await store.ids()) == sorted([first.id, second.id])


async def test_version_two_rejected_without_modifying_file(store: JsonlSessionStore, tmp_path: Path) -> None:
    """版本 2 早期写入的 `interactive`（头记录）与 `shell`（user 消息）读取时被忽略。"""
    first = header()
    writer = await store.create(first)
    writer.append(Message.user("$ ls", input_id="shell:1"))
    await writer.close()
    path = session_file(tmp_path, first.id)
    head, message = (json.loads(line) for line in path.read_text().splitlines())
    head["data"]["v"] = 2
    head["data"]["interactive"] = False
    message["data"]["shell"] = {"command": "ls", "exit_code": 0}
    path.write_text(json.dumps(head) + "\n" + json.dumps(message) + "\n")
    before = path.read_bytes()
    with pytest.raises(SessionInvalidError):
        await store.open(first.id)
    assert path.read_bytes() == before


@pytest.mark.parametrize("partial", [b"", b"{}", b'{"seq":0,\n'])
async def test_create_reclaims_unfinished_header(store: JsonlSessionStore, tmp_path: Path, partial: bytes) -> None:
    h = await created(store)
    path = session_file(tmp_path, h.id)
    path.write_bytes(partial)
    for op in (store.open, store.read):
        with pytest.raises(SessionInvalidError):
            await op(h.id)
        assert path.read_bytes() == partial
    await (await store.create(h)).close()
    [record] = await store.read(h.id)
    assert record.seq == 0 and record.data == h


@pytest.mark.parametrize("original", [b"{}\n", b"{broken\n{}\n"])
async def test_create_never_truncates_corruption(store: JsonlSessionStore, tmp_path: Path, original: bytes) -> None:
    h = await created(store)
    path = session_file(tmp_path, h.id)
    path.write_bytes(original)
    with pytest.raises(FileExistsError):
        await store.create(h)
    for op in (store.open, store.read):
        with pytest.raises(SessionInvalidError):
            await op(h.id)
    assert path.read_bytes() == original


async def test_writer_sync_and_close_race_and_write_after_close(store: JsonlSessionStore) -> None:
    h = header()
    writer = await store.create(h)
    writer.append(Message.user("hello"))
    await asyncio.gather(writer.sync(), writer.close(), writer.close())
    with pytest.raises(ValueError, match="closed"):
        writer.append(Message.user("after"))
    records = await store.read(h.id)
    assert len(records) == 2


async def test_cache_lru_ttl_and_scan_prune(tmp_path: Path) -> None:
    store = JsonlSessionStore(tmp_path / "sessions", cache_size=2, cache_ttl=60.0)
    h1, h2, h3 = header(AT), header(AT + timedelta(seconds=1)), header(AT + timedelta(seconds=2))
    for h in (h1, h2, h3):
        await (await store.create(h)).close()
    await store.get_session(h1.id)
    await store.get_session(h2.id)
    await store.get_session(h1.id)  # refresh h1
    await store.get_session(h3.id)  # evicts h2
    assert list(store._cache) == [h1.id, h3.id]  # pyright: ignore[reportPrivateUsage]
    session_file(tmp_path, h1.id).unlink()
    await store.list_sessions()
    assert h1.id not in store._cache  # pyright: ignore[reportPrivateUsage]


async def test_concurrent_thread_and_loop_access_to_writers_and_cache(store: JsonlSessionStore) -> None:
    ids = [header(AT + timedelta(seconds=i)) for i in range(6)]
    for h in ids:
        await (await store.create(h)).close()

    async def worker(h: SessionHeader) -> None:
        w, _ = await store.open(h.id)
        w.append(Message.user("hi"))
        await w.sync()
        await w.close()

    await asyncio.gather(
        *(worker(h) for h in ids),
        *(store.list_sessions() for _ in range(6)),
        *(store.get_session(h.id) for h in ids),
    )


async def test_lock_and_verify_detects_unlinked_or_replaced_file(
    store: JsonlSessionStore, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from ello_agent.session import jsonl_store as js

    h = await created(store)
    path = session_file(tmp_path, h.id)
    real_fstat = js.os.fstat

    class ZeroLinkStat:
        def __init__(self, wrapped: os.stat_result) -> None:
            self.st_nlink = 0
            self.st_dev = wrapped.st_dev
            self.st_ino = wrapped.st_ino

    def _zero_link_fstat(fd: int) -> ZeroLinkStat:
        return ZeroLinkStat(real_fstat(fd))

    monkeypatch.setattr(js.os, "fstat", _zero_link_fstat)
    with pytest.raises(SessionNotFoundError):
        await store.open(h.id)
    with pytest.raises(SessionNotFoundError):
        await store.delete(h.id)
    assert path.exists()
