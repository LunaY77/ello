"""ReAct 循环对模型流的组装。"""

from collections.abc import AsyncIterator

import pytest

from ello_agent import AgentDefinition, AgentRuntime, create_agent
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from tests.support import EchoTool, chats, tool_call, tool_results

ARGS = '{"value": "x"}'


def repeated_arguments(arguments: str):
    """第一轮以完整参数开始一个调用，随后再逐段发送 `arguments`；第二轮结束运行。"""

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        if messages[-1]["role"] == "tool":
            yield "done"
            return
        yield tool_call("echo", ARGS, call_id="c1")
        for start in range(0, len(arguments), 4):
            yield {"tool_calls": [{"index": 0, "function": {"arguments": arguments[start : start + 4]}}]}

    return model


@pytest.mark.parametrize(
    ("streamed", "expected"),
    [
        (ARGS, ARGS),  # 同一份参数发送了两遍
        (' "y"}', ARGS + ' "y"}'),  # 拼接后不是重复的合法 JSON，保持原文，由参数校验报告
    ],
)
async def test_arguments_sent_twice_are_kept_once(streamed: str, expected: str) -> None:
    resolver = StaticResolver(ScriptedCompletion(repeated_arguments(streamed)).resolved())
    agent = create_agent(
        AgentDefinition(name="test", tools=("echo",)), AgentRuntime(model_resolver=resolver, tools=(EchoTool(),))
    )
    await agent.run("go")
    call = next(chat for chat in chats(agent.context.history) if chat.get("tool_calls"))["tool_calls"][0]
    assert call["function"]["arguments"] == expected
    results = [message for message in agent.context.history if message.chat["role"] == "tool"]
    assert len(tool_results(agent.context.history)) == 1
    assert results[0].outcome == ("success" if streamed == ARGS else "retry")
