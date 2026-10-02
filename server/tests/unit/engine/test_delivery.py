"""Engine 的输入交付、订阅与快照、并发会话。"""

import asyncio
import dataclasses
from collections.abc import AsyncIterator

import pytest
from pydantic_ai.messages import BinaryContent, ModelMessage, ModelRequest, UserPromptPart
from pydantic_ai.models.function import AgentInfo

from ello_server.engine import QueuedInput
from ello_server.errors import ImageInputUnsupportedError, InvalidInputError, InvalidParameterError
from ello_server.models import ResolvedModel
from tests.support import png
from tests.unit.engine.helpers import Chunk, Harness, collect, gate, idle, run_ended, user_texts

PNG = BinaryContent(png(2, 2), media_type="image/png")


async def test_inputs_submitted_while_idle_arrive_as_one_request_in_order(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "ok"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    # 第一条输入立即开始一轮；在它阻塞时再提交两条，下一轮的首批同时交付这两条。
    await active.submit("first", input_id="a")
    await entered.wait()
    await active.submit(["look", PNG], kind="follow_up", input_id="b")
    await active.submit("third", kind="follow_up", input_id="c")
    _, subscription = active.subscribe()
    release.set()
    await collect(subscription, run_ended)
    await collect(subscription, run_ended)
    records = await harness.engine.records(active.id)
    requests = [r.data for r in records if r.kind == "message" and isinstance(r.data, ModelRequest)]
    assert [r.metadata for r in requests] == [{"input_ids": ["a"]}, {"input_ids": ["b", "c"]}]
    assert [part.content for part in requests[1].parts if isinstance(part, UserPromptPart)] == [["look", PNG], "third"]


async def test_steer_during_a_run_arrives_before_the_next_request_and_follow_up_after(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        if user_texts(messages) == ["start"]:
            await hold()
            yield "first answer"
        else:
            yield ",".join(user_texts(messages))

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("start")
    await entered.wait()
    await active.submit("steer", kind="steer")
    await active.submit("later", kind="follow_up")
    release.set()
    await collect(subscription, run_ended)
    await collect(subscription, run_ended)
    calls = [texts for _, texts in harness.models.calls]
    # steer 让本轮继续请求模型；follow_up 是下一轮的首批。
    assert calls == [["start"], ["start", "steer"], ["start", "steer", "later"]]


async def test_two_sessions_run_at_the_same_time(harness: Harness) -> None:
    started = asyncio.Event()
    running = 0

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        nonlocal running
        running += 1
        if running == 2:
            started.set()
        await asyncio.wait_for(started.wait(), 5)
        yield "done"

    harness.models.replies["primary"] = reply
    first = await harness.engine.create(cwd=harness.workdir, agent="test")
    second = await harness.engine.create(cwd=harness.workdir, agent="test")
    subs = [first.subscribe()[1], second.subscribe()[1]]
    await first.submit("one")
    await second.submit("two")
    await asyncio.gather(*(collect(s, run_ended) for s in subs))
    assert started.is_set()


async def test_subscribers_see_contiguous_revisions_after_their_snapshot(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    await active.submit("one")
    first_snapshot, first = active.subscribe()
    while active.status.state != "idle" or active.snapshot().queue:
        await asyncio.sleep(0.01)
    snapshot, second = active.subscribe()
    await active.submit("two")
    a = await collect(first, lambda e: idle(e) and e.revision > snapshot.revision)
    b = await collect(second, idle)
    assert [e.revision for e in b] == list(range(snapshot.revision + 1, snapshot.revision + 1 + len(b)))
    assert [e for e in a if e.revision > snapshot.revision] == b
    assert a[0].revision == first_snapshot.revision + 1
    # 快照的 seq 加上之后的记录事件，覆盖全部记录且不重复。
    records = await harness.engine.records(active.id)
    seen = [e.body.record.seq for e in b if e.body.type == "record"]  # type: ignore[union-attr]
    assert seen == [r.seq for r in records if r.seq > snapshot.seq]


async def test_snapshot_partial_plus_later_deltas_rebuilds_the_response(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield "Hello"
        yield ", "
        await hold()
        yield "world"
        yield "!"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    await active.submit("hi")
    await entered.wait()
    snapshot, subscription = active.subscribe()
    assert snapshot.status.state == "running" and snapshot.partial is not None
    text = snapshot.partial.text or ""
    release.set()
    events = await collect(subscription, run_ended)
    for event in events:
        body = event.body
        if body.type == "model.stream" and body.event.event_kind == "part_delta":  # type: ignore[union-attr]
            text += body.event.delta.content_delta  # type: ignore[union-attr]
    assert text == "Hello, world!"


async def test_slow_subscriber_gets_merged_deltas_and_overflow_closes_only_it(harness: Harness) -> None:
    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        for _ in range(2000):
            yield "x"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, slow = active.subscribe()
    await active.submit("go")
    _, fast = active.subscribe()
    await collect(fast, run_ended)
    events = await collect(slow, run_ended)
    deltas = [e for e in events if e.body.type == "model.stream" and e.body.event.event_kind == "part_delta"]  # type: ignore[union-attr]
    assert len(deltas) < 10
    assert "".join(e.body.event.delta.content_delta for e in deltas).count("x") == 1999  # type: ignore[union-attr]


async def test_overflow_closes_the_subscription(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, overflowing = active.subscribe()
    _, other = active.subscribe()
    for i in range(1100):  # 每次 update 发布一条不可合并的记录事件，超过缓冲上限
        await active.update(title=f"title {i}")
    assert overflowing.closed == "overflow"
    assert other.closed == "overflow"
    _, fresh = active.subscribe()
    await active.update(title="final")
    assert fresh.closed is None


async def test_duplicate_input_id_is_delivered_once_even_after_a_restart(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    first = await active.submit("same", input_id="dup")
    await collect(subscription, run_ended)
    assert await active.submit("same", input_id="dup") == first
    await harness.engine.stop()
    engine = harness.rebuild()
    reopened = await engine.open(active.id)
    assert await reopened.submit("same", input_id="dup") == first
    await asyncio.sleep(0.05)
    assert [texts for _, texts in harness.models.calls] == [["same"]]
    with pytest.raises(InvalidParameterError):
        await reopened.submit("different", input_id="dup")


async def test_invalid_inputs_are_rejected_before_they_are_queued(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    with pytest.raises(InvalidInputError):
        await active.submit(["bad", BinaryContent(b"%PDF", media_type="application/pdf")])
    with pytest.raises(InvalidInputError):
        await active.submit([])
    assert await harness.repository.pending(active.id) == []
    assert active.snapshot().queue == []


async def test_failed_enqueue_leaves_nothing_in_the_agent_queue(
    harness: Harness, monkeypatch: pytest.MonkeyPatch
) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")

    async def broken(session_id: str, item: object) -> bool:
        raise OSError("disk full")

    monkeypatch.setattr(harness.repository, "enqueue", broken)
    with pytest.raises(OSError):
        await active.submit("lost")
    await asyncio.sleep(0.05)
    assert active.snapshot().queue == [] and harness.models.calls == []


async def test_concurrent_open_resumes_once_and_open_during_close_waits(harness: Harness) -> None:
    created = await harness.engine.create(cwd=harness.workdir, agent="test")
    await harness.engine.close(created.id)
    first, second = await asyncio.gather(harness.engine.open(created.id), harness.engine.open(created.id))
    assert first is second
    closing = asyncio.create_task(harness.engine.close(created.id))
    await asyncio.sleep(0)
    reopened = await harness.engine.open(created.id)
    await closing
    assert reopened is not first and harness.engine.get(created.id) is reopened


async def test_start_opens_sessions_with_pending_input_and_skips_broken_ones(harness: Harness) -> None:
    good = await harness.engine.create(cwd=harness.workdir, agent="test")
    broken_dir = harness.root / "gone"
    broken_dir.mkdir()
    broken = await harness.engine.create(cwd=broken_dir, agent="test")
    await harness.engine.stop()
    await harness.repository.enqueue(good.id, _queued("after restart"))
    await harness.repository.enqueue(broken.id, _queued("never"))
    broken_dir.rmdir()
    engine = harness.rebuild()
    await engine.start()
    reopened = engine.get(good.id)
    assert reopened is not None and engine.get(broken.id) is None
    while not any(texts == ["after restart"] for _, texts in harness.models.calls):
        await asyncio.sleep(0.01)


def _queued(text: str) -> QueuedInput:
    return QueuedInput(id=text, kind="follow_up", content=text)


async def test_image_input_is_rejected_when_the_model_does_not_accept_images(harness: Harness) -> None:
    original = harness.models.resolve

    def without_images(ref: str) -> ResolvedModel:
        return dataclasses.replace(original(ref), image_input=False)

    harness.models.resolve = without_images  # type: ignore[method-assign]
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    with pytest.raises(ImageInputUnsupportedError):
        await active.submit(["look", PNG])
    assert await harness.repository.pending(active.id) == []
