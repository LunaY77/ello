"""ReAct 循环对模型流的组装。"""

from collections.abc import AsyncGenerator, AsyncIterator

from ello_agent import AgentDefinition, AgentRuntime, create_agent
from ello_agent.events import ModelRetrying, ModelStream
from ello_agent.messages import JsonObject, Message
from ello_agent.models import ResolvedModel, RetryPolicy, ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.models.base import StreamEvent
from tests.support import EchoTool, make_agent, output, tool_call

ARGS = '{"value": "x"}'


async def test_reasoning_and_call_round_trip() -> None:
    reasoning: JsonObject = {
        "type": "reasoning",
        "id": "rs_1",
        "summary": [],
        "encrypted_content": "opaque",
        "status": "completed",
    }

    async def model(items: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        assert info.params["store"] is False and info.params["include"] == ["reasoning.encrypted_content"]
        assert "previous_response_id" not in info.params
        if items[-1]["type"] == "function_call_output":
            assert items[-3:] == [
                {k: v for k, v in reasoning.items() if k != "status"},
                tool_call("echo", ARGS, "c1"),
                {"type": "function_call_output", "output": "x", "call_id": "c1"},
            ]
            yield "done"
        else:
            yield reasoning
            yield {**tool_call("echo", ARGS, "c1"), "id": "fc_1", "status": "completed"}

    agent = create_agent(
        AgentDefinition(name="test", tools=("echo",)),
        AgentRuntime(
            model_resolver=StaticResolver(ScriptedCompletion(model).resolved(reasoning_effort="medium")),
            tools=(EchoTool(),),
        ),
    )
    result = await agent.run("go")
    history = agent.context.history
    assert result.output == "done" and result.usage.requests == 2
    assert history[1].item.model_dump(exclude_none=True) == reasoning and history[1].usage is None
    assert history[1].meta.response_id == history[2].meta.response_id and history[2].usage
    assert all(m.meta.run_id == result.run_id for m in history)


async def test_retry_resets_partial_text_before_new_deltas() -> None:
    attempts = 0

    async def script(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            yield "丢弃"
            raise TimeoutError()
        yield {"type": "reasoning", "summary": [{"type": "summary_text", "text": "摘要"}], "id": "rs"}
        yield "你"
        yield "好"

    agent = make_agent(script, retry=RetryPolicy(max_delay_ms=1))
    events = [e async for e in agent.stream("开始")]
    visible = [
        (e.kind, e.text, e.item_index) if isinstance(e, ModelStream) else "retry"
        for e in events
        if isinstance(e, (ModelRetrying, ModelStream))
    ]
    assert visible == [("text", "丢弃", 0), "retry", ("reasoning", "摘要", 0), ("text", "你", 1), ("text", "好", 1)]
    assert [m.item.type for m in agent.context.history] == ["message", "reasoning", "message"]
    assert agent.context.history[-1].text == "".join(
        e.text for e in events if isinstance(e, ModelStream) and e.item_index == 1
    )


async def test_none_keeps_prior_reasoning_but_not_a_trailing_reasoning_item() -> None:
    async def script(items: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        assert "include" not in info.params and info.params["reasoning"] == {"effort": "none"}
        assert [item.get("id") for item in items if item["type"] == "reasoning"] == ["keep"]
        yield "ok"

    model = ScriptedCompletion(script).resolved(reasoning_effort="none")
    keep = output({"type": "reasoning", "id": "keep", "encrypted_content": "opaque", "summary": []})
    text = Message(item=output("answer").item, meta=keep.meta)
    tail = output({"type": "reasoning", "id": "drop", "summary": []})
    agent = create_agent(
        AgentDefinition(name="test"), AgentRuntime(model_resolver=StaticResolver(model)), history=[keep, text, tail]
    )
    assert (await agent.run("next")).output == "ok" and agent.context.history[:3] == (keep, text, tail)


async def test_gateway_reasoning_text_events_are_visible() -> None:
    turn = 0

    async def stream(**kwargs: object) -> AsyncGenerator[StreamEvent | JsonObject]:
        nonlocal turn
        turn += 1
        if turn == 1:
            for delta in ("思", "考"):
                yield {"type": "response.reasoning_text.delta", "delta": delta, "output_index": 0}
            yield {
                "type": "response.completed",
                "response": {
                    "id": "r",
                    "model": "test",
                    "output": [
                        {"type": "reasoning", "summary": [{"type": "summary_text", "text": "思考"}]},
                        {"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "答"}]},
                    ],
                },
            }

    agent = create_agent(
        AgentDefinition(name="test"),
        AgentRuntime(model_resolver=StaticResolver(ResolvedModel({"model": "test"}, completion=stream))),
    )
    events = [e async for e in agent.stream("go")]
    assert [(e.kind, e.item_index, e.text) for e in events if isinstance(e, ModelStream)] == [
        ("reasoning", 0, "思"),
        ("reasoning", 0, "考"),
    ]
