"""ProjectedSessionStore：投影只在内层 sync 之后提交；下游失败、并发 sync、create/open/delete 的收口与取消。"""

import asyncio
from collections.abc import AsyncIterator, Sequence
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentDefinition, AgentRuntime
from ello_server.environment import LocalEnvironment
from ello_server.errors import SessionLockedError, SessionNotFoundError
from ello_server.models import StaticResolver
from ello_server.session import (
    JsonlSessionStore,
    RunStartedData,
    Session,
    SessionDeps,
    SessionHeader,
    SessionRecord,
    SessionWriter,
    fixed_runtime,
)
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository
from tests.unit.storage.builders import header, later, response


class FlakyRepository(SqliteStateRepository):
    """apply 前可挂起或失败的真实仓储，记录每次 apply 收到的 seq。"""

    def __init__(self, database: Database) -> None:
        super().__init__(database)
        self.fail = False
        self.gate: asyncio.Event | None = None
        self.entered = asyncio.Event()
        self.applied: list[list[int]] = []

    async def apply(self, session_id: str, records: Sequence[SessionRecord], *, writer_open: bool) -> None:
        self.entered.set()
        if self.gate is not None:
            await self.gate.wait()
        if self.fail:
            raise RuntimeError("database is locked")
        self.applied.append([record.seq for record in records])
        await super().apply(session_id, records, writer_open=writer_open)


@pytest.fixture
def flaky(database: Database) -> FlakyRepository:
    return FlakyRepository(database)


@pytest.fixture
def flaky_store(inner: JsonlSessionStore, flaky: FlakyRepository) -> ProjectedSessionStore:
    return ProjectedSessionStore(inner, flaky)


async def run_status(repository: SqliteStateRepository, session_id: str) -> str | None:
    return (await repository.get_session(session_id)).run_status


async def test_projection_is_committed_only_after_sync(
    store: ProjectedSessionStore, repository: SqliteStateRepository
) -> None:
    h = header()
    writer = await store.create(h)
    writer.write(RunStartedData(run_id="r", at=later(1)))
    writer.append(response())
    assert await run_status(repository, h.id) is None
    assert [r.kind for r in await store.read(h.id)][-1] == "message"  # 已 flush，事实可读
    await writer.sync()
    summary = await repository.get_session(h.id)
    assert (summary.run_status, summary.usage.requests) == ("running", 1)
    assert await repository.open_writers() == [h.id]
    await writer.close()
    assert await repository.open_writers() == []


class SyncFailingStore:
    """内层存储：writer 的 sync 在 `failing` 为真时抛 OSError。"""

    def __init__(self, inner: JsonlSessionStore) -> None:
        self.inner = inner
        self.failing = False

    async def create(self, header: SessionHeader) -> SessionWriter:
        return _SyncFailingWriter(await self.inner.create(header), self)

    async def open(self, session_id: str) -> tuple[SessionWriter, list[SessionRecord]]:
        writer, records = await self.inner.open(session_id)
        return _SyncFailingWriter(writer, self), records

    async def read(self, session_id: str) -> list[SessionRecord]:
        return await self.inner.read(session_id)

    async def delete(self, session_id: str) -> None:
        await self.inner.delete(session_id)

    async def ids(self) -> list[str]:
        return await self.inner.ids()


class _SyncFailingWriter:
    def __init__(self, writer: SessionWriter, owner: SyncFailingStore) -> None:
        self._writer = writer
        self._owner = owner
        self.append = writer.append
        self.append_compaction = writer.append_compaction
        self.append_prune = writer.append_prune
        self.write = writer.write
        self.close = writer.close

    async def sync(self) -> None:
        if self._owner.failing:
            raise OSError("disk full")
        await self._writer.sync()


async def test_inner_sync_failure_skips_apply(inner: JsonlSessionStore, flaky: FlakyRepository) -> None:
    failing = SyncFailingStore(inner)
    store = ProjectedSessionStore(failing, flaky)
    h = header()
    writer = await store.create(h)
    writer.append(response())
    failing.failing = True
    applied = list(flaky.applied)
    with pytest.raises(OSError):
        await writer.sync()
    assert flaky.applied == applied
    failing.failing = False
    await writer.sync()  # 缓冲保留，下一次 sync 提交
    assert flaky.applied[-1] == [1]
    await writer.close()


async def test_failed_apply_is_logged_and_retried_with_the_next_batch(
    flaky_store: ProjectedSessionStore, flaky: FlakyRepository, logs: list[str]
) -> None:
    h = header()
    writer = await flaky_store.create(h)
    writer.write(RunStartedData(run_id="r", at=later(1)))
    flaky.fail = True
    await writer.sync()  # 不抛出
    assert any(line.startswith("ERROR") and h.id in line for line in logs)
    flaky.fail = False
    writer.append(response())
    await writer.sync()
    assert flaky.applied[-1] == [1, 2]
    summary = await flaky.get_session(h.id)
    assert (summary.run_status, summary.usage.requests) == ("running", 1)
    await writer.close()


async def test_concurrent_syncs_commit_everything_received_before_each_returns(
    store: ProjectedSessionStore, repository: SqliteStateRepository
) -> None:
    h = header()
    writer = await store.create(h)
    writer.write(RunStartedData(run_id="r", at=later(1)))
    first = asyncio.create_task(writer.sync())
    writer.append(response())
    await asyncio.gather(first, writer.sync())
    assert (await repository.get_session(h.id)).usage.requests == 1
    await writer.close()


async def test_create_apply_failure_deletes_the_session(
    flaky_store: ProjectedSessionStore, flaky: FlakyRepository
) -> None:
    flaky.fail = True
    h = header()
    with pytest.raises(RuntimeError):
        await flaky_store.create(h)
    with pytest.raises(SessionNotFoundError):
        await flaky_store.read(h.id)
    assert await flaky.session_ids() == set()


async def test_open_apply_failure_releases_the_lock(flaky_store: ProjectedSessionStore, flaky: FlakyRepository) -> None:
    h = header()
    await (await flaky_store.create(h)).close()
    flaky.fail = True
    with pytest.raises(RuntimeError):
        await flaky_store.open(h.id)
    flaky.fail = False
    writer, records = await flaky_store.open(h.id)
    assert len(records) == 1
    await writer.close()


async def test_create_cancelled_while_apply_is_pending_leaves_no_session(
    flaky_store: ProjectedSessionStore, flaky: FlakyRepository
) -> None:
    flaky.gate = asyncio.Event()
    h = header()
    task = asyncio.create_task(flaky_store.create(h))
    await flaky.entered.wait()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    with pytest.raises(SessionNotFoundError):
        await flaky_store.read(h.id)
    assert flaky.applied == []


async def test_delete_removes_records_then_projection(
    store: ProjectedSessionStore, repository: SqliteStateRepository
) -> None:
    h = header()
    await (await store.create(h)).close()
    await store.delete(h.id)
    assert await store.ids() == []
    assert await repository.session_ids() == set()


async def test_delete_of_a_locked_session_keeps_the_projection(
    store: ProjectedSessionStore, repository: SqliteStateRepository
) -> None:
    h = header()
    writer = await store.create(h)
    with pytest.raises(SessionLockedError):
        await store.delete(h.id)
    assert await repository.session_ids() == {h.id}
    await writer.close()


async def test_delete_after_the_file_is_gone_clears_the_projection(
    store: ProjectedSessionStore, repository: SqliteStateRepository, tmp_path: Path
) -> None:
    h = header()
    await (await store.create(h)).close()
    next((tmp_path / "sessions").rglob("*.jsonl")).unlink()
    with pytest.raises(SessionNotFoundError):
        await store.delete(h.id)
    assert await repository.session_ids() == set()


# 经 Session 的端到端


def echo(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
    async def stream() -> AsyncIterator[str]:
        yield "done"

    return stream()


def session_deps(store: ProjectedSessionStore, *, definition: AgentDefinition | None = None) -> SessionDeps:
    class Catalog:
        def load(self, ref: str) -> AgentDefinition:
            return definition or AgentDefinition(name="test", prompt="test", tools=())

    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=echo)))
    return SessionDeps(store=store, environment=LocalEnvironment, definitions=Catalog(), runtime=fixed_runtime(runtime))


async def test_session_run_is_projected(
    store: ProjectedSessionStore, repository: SqliteStateRepository, tmp_path: Path
) -> None:
    async with await Session.create(session_deps(store), cwd=tmp_path, agent="test") as session:
        await session.run("hello")
    summary = await repository.get_session(session.id)
    assert (summary.cwd, summary.agent, summary.run_status) == (str(tmp_path), "test", "completed")
    assert summary.usage.requests == 1
    assert await repository.open_writers() == []


async def test_failed_session_create_leaves_no_projection(
    store: ProjectedSessionStore, repository: SqliteStateRepository, tmp_path: Path
) -> None:
    bad = AgentDefinition(name="bad", prompt="x", tools=("no_such_tool",))
    with pytest.raises(ValueError):
        await Session.create(session_deps(store, definition=bad), cwd=tmp_path, agent="bad")
    assert await repository.session_ids() == set()
    assert await store.ids() == []
