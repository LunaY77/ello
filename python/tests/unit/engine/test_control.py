"""ActiveSession 的中断、shell 命令、手动压缩、参数切换、自动标题与用量。"""

import asyncio
from collections.abc import AsyncIterator

import pytest

from ello.runtime import ActiveSession
from ello_agent import Agent
from ello_agent.errors import (
    InvalidParameterError,
    ModelConfigError,
    RunBusyError,
    RunCancelledError,
    ToolTimeoutError,
)
from ello_agent.images import image_part
from ello_agent.messages import JsonObject, Message, ShellRun
from ello_agent.models import ScriptInfo
from ello_agent.session import MessageRecord, RunEndedRecord, SessionModelSettings, SessionUpdatedRecord
from tests.support import agent_of, png
from tests.unit.engine.helpers import Chunk, Harness, Reply, collect, gate, idle, run_ended


async def test_interrupt_withdraws_queued_inputs_and_leaves_the_session_idle(harness: Harness) -> None:
    entered, _, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "never"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("start")
    await entered.wait()
    steer = await active.submit("steer", kind="steer", input_id="s")
    follow = await active.submit("follow", kind="follow_up", input_id="f")
    run_id = active.status.run_id
    assert await active.interrupt("not-the-current-run") == []
    assert await active.interrupt(run_id) == [steer, follow]
    events = await collect(subscription, idle)
    assert await harness.stores.queue.pending(active.id) == []
    assert any(e.body.type == "queue.changed" and e.body.queue == [] for e in events)  # type: ignore[union-attr]
    ended = [r.data for r in await harness.engine.records(active.id) if isinstance(r, RunEndedRecord)]
    assert [e.status for e in ended] == ["cancelled"]
    await asyncio.sleep(0.05)
    assert active.status.state == "idle" and len(harness.models.calls) == 1
    # 撤回的 id 可以重新提交
    harness.models.replies["primary"] = _answer("ok")
    await active.submit("steer", input_id="s")
    await collect(subscription, run_ended)


async def test_interrupt_keeps_task_completions_for_the_next_input(harness: Harness) -> None:
    entered, _, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "never"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("start")
    await entered.wait()
    agent = _agent(active)
    agent.queue.task_completion("job", "job finished")
    await active.interrupt()
    await collect(subscription, idle)
    await asyncio.sleep(0.05)
    assert len(harness.models.calls) == 1  # 残留的任务完成通知不自动开始新一轮
    harness.models.replies["primary"] = _answer("ok")
    await active.submit("next")
    await collect(subscription, run_ended)
    assert harness.models.calls[-1][1][-2:] == ["job finished", "next"]


async def test_shell_while_idle_goes_to_history_without_a_run(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    result = await active.run_shell("echo hi", timeout=10)
    assert (result.delivery, result.exit_code) == ("history", 0)
    assert result.text.endswith("$ echo hi\nhi\n[exit code: 0]")
    records = await harness.engine.records(active.id)
    assert [r.kind for r in records] == ["session.created", "message"]
    request = records[1].data
    assert isinstance(request, Message) and request.input_id == result.id
    assert request.shell == ShellRun(command="echo hi", exit_code=0)
    assert active.snapshot().params.title is None  # shell 输出不用来生成标题


async def test_shell_while_running_is_queued_and_survives_interrupt(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "done"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("start")
    await entered.wait()
    result = await active.run_shell("echo queued", timeout=10)
    assert result.delivery == "queued"
    await active.interrupt(active.status.run_id)
    await collect(subscription, run_ended)
    records = await harness.engine.records(active.id)
    shell = [r for r in records if isinstance(r, MessageRecord) and r.data.shell is not None]
    ended = next(i for i, r in enumerate(records) if r.kind == "run.ended")
    assert shell and records.index(shell[-1]) < ended  # 运行收尾时进入历史，先于 run.ended
    release.set()


async def test_shell_timeout_and_interrupt(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    with pytest.raises(ToolTimeoutError):
        await active.run_shell("sleep 30", timeout=0.2)
    running = asyncio.create_task(active.run_shell("sleep 30", timeout=30))
    await asyncio.sleep(0.2)
    await active.interrupt(run_id="some-run")  # 给出 run_id 时不影响 shell
    assert not running.done()
    await active.interrupt()
    with pytest.raises(RunCancelledError):
        await running
    assert [r.kind for r in await harness.engine.records(active.id)] == ["session.created"]


async def test_manual_compaction_is_exclusive_and_reports_status(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    for i in range(3):
        await active.submit(f"turn {i} " + "word " * 400)
        await collect(subscription, run_ended)
    harness.models.replies["primary"] = _answer("## Goal\nsummary")
    await active.compact()
    records = await harness.engine.records(active.id)
    assert records[-1].kind == "compaction"
    events = await collect(subscription, lambda e: e.body.type == "context.compacted")
    types = [e.body.type for e in events]
    compacting = max(i for i, e in enumerate(events) if e.body.type == "status.changed")
    assert types[compacting:] == [
        "status.changed",
        "compaction.started",
        "record",
        "usage.changed",
        "context.compacted",
    ]
    assert active.snapshot().usage.total.requests == 4  # 摘要请求计入会话用量


async def test_compact_while_running_is_busy(harness: Harness) -> None:
    entered, release, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "done"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    await active.submit("start")
    await entered.wait()
    with pytest.raises(RunBusyError):
        await active.compact()
    release.set()


async def test_update_switches_model_and_settings_and_survives_reopen(harness: Harness) -> None:
    harness.models.replies["other"] = _answer("from other")
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    params = await active.update(model="other", model_settings=SessionModelSettings(reasoning_effort="low"))
    assert (params.model, params.model_settings.reasoning_effort) == ("other", "low")
    await active.submit("hi")
    await collect(subscription, run_ended)
    assert harness.models.calls[-1][0] == "other"
    with pytest.raises(ModelConfigError):
        await active.update(model="nope")
    with pytest.raises(InvalidParameterError):
        await active.update(title="")
    updates = [r for r in await harness.engine.records(active.id) if isinstance(r, SessionUpdatedRecord)]
    assert len(updates) == 2  # 模型切换一次，标题回退写入一次
    await harness.engine.close(active.id)
    reopened = await harness.engine.open(active.id)
    assert reopened.snapshot().params.model_settings.reasoning_effort == "low"


async def test_title_from_the_auxiliary_model(harness: Harness) -> None:
    harness.models.replies["auxiliary"] = _answer('  "Fix   login"  ')
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("The login form rejects valid passwords")
    events = await collect(
        subscription,
        lambda e: e.body.type == "record" and e.body.record.kind == "session.updated",  # type: ignore[union-attr]
    )
    assert events[-1].body.record.data.title == "Fix login"  # type: ignore[union-attr]
    assert active.snapshot().params.title == "Fix login"
    await harness.engine.close(active.id)
    assert [summary.title for summary in (await harness.stores.sessions.list_sessions()).items] == ["Fix login"]


async def test_title_falls_back_to_the_input_and_never_overrides_a_rename(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("   fix   the\nflaky test  ")  # 没有配置 auxiliary：回退为规范化的输入
    await collect(subscription, run_ended)
    while active.snapshot().params.title is None:
        await asyncio.sleep(0.01)
    assert active.snapshot().params.title == "fix the flaky test"

    entered, release, hold = await gate()

    async def slow_title(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await hold()
        yield "Generated"

    harness.models.replies["auxiliary"] = slow_title
    renamed = await harness.engine.create(cwd=harness.workdir, agent="test")
    await renamed.submit("something")
    await entered.wait()
    await renamed.update(title="Mine")
    release.set()
    await asyncio.sleep(0.05)
    assert renamed.snapshot().params.title == "Mine"


async def test_image_only_first_input_does_not_produce_a_title(harness: Harness) -> None:
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit([image_part(png(2, 2), "image/png")])
    await collect(subscription, run_ended)
    await asyncio.sleep(0.05)
    assert active.snapshot().params.title is None


async def test_usage_folds_responses_and_matches_the_projection_after_reopen(harness: Harness) -> None:
    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        yield "ok"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    for text in ("one", "two"):
        await active.submit(text)
        await collect(subscription, run_ended)
    responses = [
        r.data
        for r in await harness.engine.records(active.id)
        if isinstance(r, MessageRecord) and r.data.role == "assistant" and r.data.usage is not None
    ]
    usage = active.snapshot().usage
    assert usage.total.requests == 2
    assert usage.total.prompt_tokens == sum(r.usage.prompt_tokens for r in responses)  # type: ignore[union-attr]
    last = responses[-1].usage
    assert last is not None and usage.context.tokens == last.prompt_tokens + last.completion_tokens
    await harness.engine.close(active.id)
    reopened = await harness.engine.open(active.id)
    assert reopened.snapshot().usage.total == usage.total
    summary = await harness.stores.sessions.get_session(active.id)
    assert summary.usage == usage.total


async def test_cancelled_run_counts_the_usage_already_reported(harness: Harness) -> None:
    entered, _, hold = await gate()

    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        yield "partial"
        await hold()

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("go")
    await entered.wait()
    await active.interrupt()
    await collect(subscription, run_ended)
    [ended] = [r.data for r in await harness.engine.records(active.id) if isinstance(r, RunEndedRecord)]
    assert ended.aborted_usage is not None
    total = active.snapshot().usage.total
    assert total.prompt_tokens == ended.aborted_usage.prompt_tokens
    await harness.engine.close(active.id)  # 投影在 run.ended 之后的 sync 中提交
    assert (await harness.stores.sessions.get_session(active.id)).usage == total


def _answer(text: str) -> Reply:
    async def reply(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        yield text

    return reply


def _agent(active: ActiveSession) -> Agent:
    session = active._session  # pyright: ignore[reportPrivateUsage]
    assert session is not None
    return agent_of(session)
