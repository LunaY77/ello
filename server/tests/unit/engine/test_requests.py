"""待应答请求：request.opened/resolved、快照 requests、respond、取消与非交互会话。"""

import json
from collections.abc import AsyncIterator

import pytest
from pydantic_ai.messages import ModelMessage, ModelRequest, ToolReturnPart
from pydantic_ai.models.function import AgentInfo

from ello_server.agent.tools import UserInputResponse
from ello_server.engine import ActiveSession, SessionEvent
from ello_server.errors import InvalidParameterError, RequestNotPendingError
from ello_server.session import MessageRecord, RunEndedRecord
from tests.support import tool_call
from tests.unit.engine.helpers import Chunk, Harness, collect, run_ended

QUESTION = {
    "questions": [
        {
            "header": "Database",
            "question": "Which database?",
            "options": [{"label": "PostgreSQL"}, {"label": "SQLite"}],
        },
        {"header": "Scope", "question": "Which tables?"},
    ]
}
ANSWER = UserInputResponse(answers=[["PostgreSQL"], ["users only"]])


async def asks(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
    """第一次请求提问，看到回答后结束。"""
    last = messages[-1]
    if isinstance(last, ModelRequest) and any(isinstance(p, ToolReturnPart) for p in last.parts):
        yield "done"
    else:
        yield tool_call("request_user_input", json.dumps(QUESTION), call_id="q1")


def kind(event: SessionEvent) -> str:
    return event.body.type


async def asking(harness: Harness) -> tuple[ActiveSession, list[SessionEvent], object]:
    harness.models.replies["primary"] = asks
    active = await harness.engine.create(cwd=harness.workdir, agent="asker")
    _, subscription = active.subscribe()
    await active.submit("migrate")
    events = await collect(subscription, lambda e: kind(e) == "request.opened")
    return active, events, subscription


async def test_an_answer_resolves_the_request_and_the_run_continues(harness: Harness) -> None:
    active, events, subscription = await asking(harness)
    [pending] = active.snapshot().requests
    assert (pending.id, pending.run_id) == ("q1", active.status.run_id)
    assert pending.params.questions[0].header == "Database"
    assert events[-1].body.request == pending  # type: ignore[union-attr]

    active.respond("q1", ANSWER)

    rest = await collect(subscription, run_ended)  # type: ignore[arg-type]
    kinds = [kind(e) for e in rest]
    assert kinds.index("request.resolved") < kinds.index("tool.finished")
    assert rest[kinds.index("request.resolved")].body.outcome == "answered"  # type: ignore[union-attr]
    assert active.snapshot().requests == []
    records = await harness.engine.records(active.id)
    [result] = [
        p for r in records if isinstance(r, MessageRecord) for p in r.data.parts if isinstance(p, ToolReturnPart)
    ]
    assert result.metadata == {"answers": [["PostgreSQL"], ["users only"]]}
    assert result.content == (
        "The user answered your questions:\n"
        "1. [Database] Which database?\n   Answer: PostgreSQL\n"
        "2. [Scope] Which tables?\n   Answer: users only\n"
        "Continue the task with these answers."
    )
    assert [r.data.status for r in records if isinstance(r, RunEndedRecord)] == ["completed"]
    with pytest.raises(RequestNotPendingError):
        active.respond("q1", ANSWER)


async def test_an_invalid_answer_keeps_the_request_pending(harness: Harness) -> None:
    active, _, subscription = await asking(harness)
    for answers, message in [
        ([["PostgreSQL"]], "Expected 2 answers, got 1"),
        ([["PostgreSQL", "SQLite"], ["x"]], "Question 1 takes exactly one answer"),
        ([["PostgreSQL"], [" "]], "Question 2: answers must be non-empty and distinct"),
    ]:
        with pytest.raises(InvalidParameterError, match=message):
            active.respond("q1", UserInputResponse(answers=answers))
    assert len(active.snapshot().requests) == 1
    active.respond("q1", UserInputResponse(answers=[["typed instead"], ["all"]]))
    await collect(subscription, run_ended)  # type: ignore[arg-type]


async def test_interrupting_cancels_the_request(harness: Harness) -> None:
    active, _, subscription = await asking(harness)
    await active.interrupt(active.status.run_id)
    rest = await collect(subscription, run_ended)  # type: ignore[arg-type]
    assert [e.body.outcome for e in rest if kind(e) == "request.resolved"] == ["cancelled"]  # type: ignore[union-attr]
    assert "tool.finished" not in [kind(e) for e in rest]
    records = await harness.engine.records(active.id)
    [result] = [
        p for r in records if isinstance(r, MessageRecord) for p in r.data.parts if isinstance(p, ToolReturnPart)
    ]
    assert (result.outcome, result.content["code"]) == ("failed", "B2003")  # type: ignore[index]
    assert [r.data.status for r in records if isinstance(r, RunEndedRecord)] == ["cancelled"]
    assert active.snapshot().requests == []
    with pytest.raises(RequestNotPendingError):
        active.respond("q1", ANSWER)


async def test_an_answer_racing_an_interrupt_leaves_one_paired_result(harness: Harness) -> None:
    active, _, subscription = await asking(harness)
    active.respond("q1", ANSWER)
    await active.interrupt(active.status.run_id)
    rest = await collect(subscription, run_ended)  # type: ignore[arg-type]
    # 回答先到：answered 已发布，之后的取消不再发 cancelled；工具结果是回答或取消之一。
    assert [e.body.outcome for e in rest if kind(e) == "request.resolved"] == ["answered"]  # type: ignore[union-attr]
    records = await harness.engine.records(active.id)
    results = [
        p for r in records if isinstance(r, MessageRecord) for p in r.data.parts if isinstance(p, ToolReturnPart)
    ]
    assert [p.tool_call_id for p in results] == ["q1"]
    assert [r.data.status for r in records if isinstance(r, RunEndedRecord)] == ["cancelled"]


async def test_a_resubscriber_sees_the_pending_request(harness: Harness) -> None:
    active, _, _ = await asking(harness)
    first = active.snapshot().requests
    snapshot, subscription = active.subscribe()
    assert snapshot.requests == first
    active.respond("q1", ANSWER)
    await collect(subscription, run_ended)


async def test_non_interactive_sessions_do_not_offer_the_tool(harness: Harness) -> None:
    seen: list[list[str]] = []

    async def reply(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        seen.append([tool.name for tool in info.function_tools])
        yield "ok"

    harness.models.replies["primary"] = reply
    active = await harness.engine.create(cwd=harness.workdir, agent="asker", interactive=False)
    assert active.snapshot().interactive is False
    _, subscription = active.subscribe()
    await active.submit("hi")
    await collect(subscription, run_ended)
    await harness.engine.close(active.id)
    reopened = await harness.engine.open(active.id)
    assert reopened.snapshot().interactive is False
    _, subscription = reopened.subscribe()
    await reopened.submit("again")
    await collect(subscription, run_ended)
    assert seen == [["echo"], ["echo"]]
    interactive = await harness.engine.create(cwd=harness.workdir, agent="asker")
    assert interactive.snapshot().interactive is True
