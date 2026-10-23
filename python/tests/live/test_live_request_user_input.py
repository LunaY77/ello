"""request_user_input 端到端验收：真实模型经 Engine 提问，回答后按回答完成任务；重新订阅后仍能回答。

仅在 ELLO_LIVE_TESTS=1 时运行。使用临时 ELLO_HOME，配置复制自 `~/.ello/config.toml`。
"""

import asyncio
import os
from pathlib import Path

import pytest

from ello.assembly import LOCAL
from ello.runtime import Engine, SessionEvent, Subscription
from ello_agent.session import MessageRecord, RunEndedRecord
from ello_agent.tools import UserInputResponse
from tests.live.test_engine import assembly, engine  # noqa: F401  # fixtures

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]

TASK = (
    "Create greeting.txt containing a one-line greeting. "
    "Before writing it, ask me which language the greeting should be in."
)


async def next_event(subscription: Subscription, kind: str, timeout: float = 300) -> SessionEvent:
    async def run() -> SessionEvent:
        async for event in subscription:
            if event.body.type == kind:
                return event
        raise AssertionError("subscription ended")

    return await asyncio.wait_for(run(), timeout)


async def until_ended(subscription: Subscription, timeout: float = 300) -> None:
    async def run() -> None:
        async for event in subscription:
            if event.body.type == "record" and event.body.record.kind == "run.ended":  # type: ignore[union-attr]
                return

    await asyncio.wait_for(run(), timeout)


@pytest.mark.parametrize("resubscribe", [False, True])
async def test_the_model_asks_and_uses_the_answer(engine: Engine, tmp_path: Path, resubscribe: bool) -> None:  # noqa: F811
    work = tmp_path / "work"
    work.mkdir()
    active = await engine.create(cwd=work, agent=LOCAL.default_agent)
    _, subscription = active.subscribe()
    await active.submit(TASK)
    opened = await next_event(subscription, "request.opened")
    request = opened.body.request  # type: ignore[union-attr]
    assert request.params.questions
    if resubscribe:
        subscription.close()
        snapshot, subscription = active.subscribe()
        [request] = snapshot.requests
    response = UserInputResponse(answers=[["French"] for _ in request.params.questions])
    active.respond(request.id, response)
    await until_ended(subscription)

    records = await engine.records(active.id)
    assert [r.data.status for r in records if isinstance(r, RunEndedRecord)] == ["completed"]
    asked = {
        call["id"]
        for r in records
        if isinstance(r, MessageRecord)
        for call in r.data.tool_calls
        if call["function"]["name"] == "request_user_input"
    }
    [result] = [r.data for r in records if isinstance(r, MessageRecord) and r.data.tool_call_id in asked]
    assert result.metadata == response.model_dump()
    greeting = (work / "greeting.txt").read_text().lower()
    assert "bonjour" in greeting or "salut" in greeting, greeting
