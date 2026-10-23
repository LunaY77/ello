"""Engine 的 drain、stop、close、delete 与故障恢复。"""

import asyncio
import dataclasses
import os
from collections.abc import AsyncIterator
from pathlib import Path

import pytest

from ello.runtime import QueuedInput
from ello_agent import AgentDefinition
from ello_agent.errors import RunBusyError, ServerDrainingError, SessionLockedError, SessionNotFoundError
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptInfo
from ello_agent.session import JsonlSessionStore, RunEndedRecord
from tests.support import tool_call
from tests.unit.engine.helpers import Chunk, Harness, collect, gate, run_ended


async def test_drain_waits_for_the_run_to_finish_and_rejects_new_sessions(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "done"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    await active.submit("work")
    await entered.wait()
    draining = asyncio.create_task(harness.engine.drain(timeout=None))
    await asyncio.sleep(0)
    with pytest.raises(ServerDrainingError):
        await harness.engine.create(cwd=harness.workdir, agent="test")
    late = await active.submit("later", kind="follow_up", input_id="late")  # 接受并持久化，下次启动交付
    release.set()
    assert await draining is True
    statuses = [r.data.status for r in await harness.engine.records(active.id) if isinstance(r, RunEndedRecord)]
    assert statuses == ["completed"]
    assert await harness.stores.queue.pending(active.id) == [late]
    assert harness.engine.list() == []


async def test_drain_timeout_cancels_the_run_and_keeps_queued_inputs(harness: Harness) -> None:
    entered, _, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "never"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    await active.submit("work")
    await entered.wait()
    queued = await active.submit("queued", kind="follow_up", input_id="q")
    assert await harness.engine.drain(timeout=0.1) is False
    statuses = [r.data.status for r in await harness.engine.records(active.id) if isinstance(r, RunEndedRecord)]
    assert statuses == ["cancelled"]
    assert await harness.stores.queue.pending(active.id) == [queued]
    with pytest.raises(ServerDrainingError):
        await harness.engine.open(active.id)


async def test_stop_kills_running_commands_and_releases_the_session(harness: Harness, tmp_path: Path) -> None:
    pid_file = tmp_path / "pid"

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        yield tool_call("bash", f'{{"command": "echo $$ > {pid_file}; exec sleep 60"}}')

    harness.models.replies["primary"] = reply
    harness.deps = dataclasses.replace(harness.deps, definitions=BashCatalog())
    engine = harness.rebuild()
    active = await engine.create(cwd=harness.workdir, agent="test")
    await active.submit("run it")
    while not pid_file.exists() or not pid_file.read_text().strip():
        await asyncio.sleep(0.02)
    pid = int(pid_file.read_text())
    await engine.stop()
    with pytest.raises(ProcessLookupError):
        os.kill(pid, 0)
    statuses = [r.data.status for r in await engine.records(active.id) if isinstance(r, RunEndedRecord)]
    assert statuses == ["cancelled"]
    writer, _ = await JsonlSessionStore(harness.root / "sessions").open(active.id)
    await writer.close()


async def test_close_cancels_background_tasks_and_their_completions_are_dropped(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    started = asyncio.Event()

    async def forever() -> str:
        started.set()
        await asyncio.Event().wait()
        return "never"

    def notify(result: object) -> None:
        raise AssertionError("completion after close")

    ref = harness.registry.submit(forever, owner_agent_id=active.id, on_complete=notify)
    await started.wait()
    await harness.engine.close(active.id)
    assert harness.registry.status(ref.task_id).value == "cancelled"
    assert subscription.closed == "session_closed"
    assert [r.kind for r in await harness.engine.records(active.id)] == ["session.created"]
    with pytest.raises(SessionNotFoundError):
        await active.submit("after close")


async def test_delete_closes_subscriptions_and_removes_records_and_queue(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await harness.stores.queue.enqueue(active.id, QueuedInput(id="x", kind="follow_up", content="never"))
    await harness.engine.delete(active.id)
    assert await harness.stores.queue.sessions_with_pending() == []
    assert subscription.closed == "session_closed"
    with pytest.raises(SessionNotFoundError):
        await harness.engine.records(active.id)
    with pytest.raises(SessionNotFoundError):
        await harness.stores.sessions.get_session(active.id)
    with pytest.raises(SessionNotFoundError):
        await harness.engine.open(active.id)


async def test_delete_while_running_is_busy(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "done"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("work")
    await entered.wait()
    with pytest.raises(RunBusyError):
        await harness.engine.delete(active.id)
    release.set()
    await collect(subscription, run_ended)
    assert harness.engine.get(active.id) is active


async def test_delete_of_a_session_locked_by_another_writer(harness: Harness) -> None:
    created = await harness.engine.create(cwd=harness.workdir, agent="test")
    await harness.engine.close(created.id)
    writer, _ = await JsonlSessionStore(harness.root / "sessions").open(created.id)
    try:
        with pytest.raises(SessionLockedError):
            await harness.engine.delete(created.id)
        with pytest.raises(SessionLockedError):
            await harness.engine.open(created.id)
    finally:
        await writer.close()
    assert (await harness.engine.open(created.id)).id == created.id


async def test_open_during_delete_waits_and_finds_nothing(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    deleting = asyncio.create_task(harness.engine.delete(active.id))
    await asyncio.sleep(0)
    with pytest.raises(SessionNotFoundError):
        await harness.engine.open(active.id)
    await deleting


async def test_cancelling_the_delete_caller_still_deletes(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    deleting = asyncio.create_task(harness.engine.delete(active.id))
    await asyncio.sleep(0)
    deleting.cancel()
    with pytest.raises(asyncio.CancelledError):
        await deleting
    while harness.engine._closing:  # pyright: ignore[reportPrivateUsage]
        await asyncio.sleep(0.01)
    with pytest.raises(SessionNotFoundError):
        await harness.engine.records(active.id)


async def test_input_written_to_the_records_before_a_crash_is_not_delivered_again(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("delivered", input_id="a")
    await collect(subscription, run_ended)
    await harness.engine.stop()
    # 模拟：第一条已写入记录但还没从队列移除；第二条已接收，进程在交付前退出。
    queue = harness.stores.queue
    await queue.enqueue(active.id, QueuedInput(id="a", kind="steer", content="delivered"))
    await queue.enqueue(active.id, QueuedInput(id="b", kind="follow_up", content="pending"))
    engine = harness.rebuild()
    await engine.start()
    while len(harness.models.calls) < 2:
        await asyncio.sleep(0.01)
    assert harness.models.calls[1][1] == ["delivered", "pending"]
    await asyncio.sleep(0.05)
    assert len(harness.models.calls) == 2
    assert await queue.pending(active.id) == []


async def test_start_drops_the_queue_of_a_deleted_session(harness: Harness) -> None:
    orphan = "0" * 32
    await harness.stores.queue.enqueue(orphan, QueuedInput(id="x", kind="steer", content="lost"))
    await harness.engine.start()
    assert await harness.stores.queue.sessions_with_pending() == []


class BashCatalog:
    """只选 bash 工具的定义目录。"""

    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name=ref, prompt="test", model="primary", tools=("bash",))
