"""Compaction 经 Agent 公共 API：自动与被动触发、摘要请求前缀、手动压缩、持久化与恢复。"""

import asyncio
import json
from collections.abc import AsyncIterator, Sequence
from pathlib import Path

import pytest
from pydantic_ai.exceptions import ModelHTTPError
from pydantic_ai.messages import ModelMessage, ModelMessagesTypeAdapter, ModelRequest, UserPromptPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls, FunctionModel

from ello_server.agent import AgentDefinition, AgentRuntime, CompactionPolicy
from ello_server.agent.context.compaction import SUMMARY_INSTRUCTION
from ello_server.agent.events import (
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ModelStream,
    RunCompleted,
    RunFailed,
)
from ello_server.agent.tools import Tool, ToolContext, ToolOutput
from ello_server.errors import ErrorCode, RunBusyError
from ello_server.models import StaticResolver
from ello_server.session import Session
from tests.support import EchoArgs, make_agent, tool_call

type Chunk = str | DeltaToolCalls

# 窗口 40k、输出预留 32k、缓冲 0：阈值 8k token。
WINDOW = 40_000
POLICY = CompactionPolicy(compact_buffer_tokens=0, keep_recent_tokens=0)
BIG = "word " * 8_000  # 约 10k 估算 token
OVERFLOW = ModelHTTPError(400, "m", {"error": {"message": "prompt is too long: 50000 tokens > 40000 maximum"}})


def wire(messages: Sequence[ModelMessage]) -> list[object]:
    """provider 看到的内容：去掉每次 build 时生成的时间戳。"""

    def strip(value: object) -> object:
        if isinstance(value, dict):
            return {key: strip(item) for key, item in value.items() if key != "timestamp"}
        if isinstance(value, list):
            return [strip(item) for item in value]
        return value

    return [strip(item) for item in ModelMessagesTypeAdapter.dump_python(list(messages), mode="json")]


def user_texts(message: ModelMessage) -> list[str]:
    """请求中的用户输入文本。"""
    return [str(part.content) for part in message.parts if isinstance(part, UserPromptPart)]


def is_summary(messages: list[ModelMessage]) -> bool:
    """这次请求是否为摘要请求。"""
    last = messages[-1]
    return isinstance(last, ModelRequest) and any(
        isinstance(part, UserPromptPart) and str(part.content).startswith(SUMMARY_INSTRUCTION) for part in last.parts
    )


class BigTool(Tool[EchoArgs]):
    """返回大段输出的工具。"""

    name = "big"
    description = "Produce a large output."
    args_type = EchoArgs

    async def call(self, args: EchoArgs, ctx: ToolContext) -> ToolOutput:
        """返回 BIG。"""
        return BIG


class Script:
    """记录每次模型请求；第一轮调用 big 产生大结果，之后回答。"""

    def __init__(self) -> None:
        self.calls: list[tuple[list[ModelMessage], AgentInfo]] = []

    async def stream(self, messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        self.calls.append((messages, info))
        if is_summary(messages):
            yield "## Goal\nsummarized"
        elif len(self.calls) == 1:
            yield tool_call("big", '{"value": ""}')
        else:
            yield "final answer"


async def test_auto_compaction_before_the_next_request_keeps_the_cache_prefix() -> None:
    script = Script()
    agent = make_agent(script.stream, BigTool(), prompt="rules", context_window=WINDOW, compaction=POLICY)
    events = [event async for event in agent.stream("start")]

    previous, summary, after = script.calls
    assert is_summary(summary[0]) and not is_summary(after[0])
    history = agent.context.history
    # 摘要请求 = 上一次主请求的消息 + 之后追加的响应与工具结果 + 摘要指令；设置和工具定义相同。
    assert wire(summary[0][: len(previous[0])]) == wire(previous[0])
    assert summary[0][len(previous[0]) : -1] == list(history[1:3])
    assert summary[1].model_settings == previous[1].model_settings
    assert summary[1].function_tools == previous[1].function_tools

    kinds = [type(event) for event in events]
    started, compacted = kinds.index(CompactionStarted), kinds.index(ContextCompacted)
    assert started < compacted < len(kinds) - 1
    assert not any(isinstance(event, ModelStream) for event in events[started:compacted])  # 摘要不进入模型流
    event = events[compacted]
    assert isinstance(event, ContextCompacted) and event.trigger == "auto"
    assert event.tokens_before > 8_000 > event.tokens_after

    terminal = events[-1]
    assert isinstance(terminal, RunCompleted) and terminal.result.output == "final answer"
    assert terminal.result.turns == 2 and terminal.result.usage.requests == 3
    checkpoint = agent.context.last_checkpoint
    assert checkpoint is not None and checkpoint.first_kept == 3
    # 全部压缩后视图为摘要加本轮用户原话，工具结果不再出现。
    assert [text[:20] for text in user_texts(after[0][1])] == ["This session continu", "start"]
    assert len(after[0]) == 2


async def test_reactive_compaction_retries_the_request_once() -> None:
    requests: list[str] = []

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        if is_summary(messages):
            requests.append("summary")
            yield "## Goal\nshort"
            return
        requests.append("main")
        if requests.count("main") == 1:
            raise OVERFLOW
        yield "ok"

    agent = make_agent(model, compaction=POLICY)
    await agent.run("first")
    requests.clear()
    events = [event async for event in agent.stream("second")]
    assert requests == ["main", "summary", "main"]
    assert any(isinstance(event, ContextCompacted) and event.trigger == "reactive" for event in events)
    assert isinstance(events[-1], RunCompleted)


async def test_overflow_after_reactive_compaction_fails_the_run() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        if is_summary(messages):
            yield "## Goal\nshort"
            return
        if len(messages) > 1:
            raise OVERFLOW
        yield "ok"

    agent = make_agent(model)
    await agent.run("first")
    events = [event async for event in agent.stream("second")]
    assert sum(isinstance(event, ContextCompacted) for event in events) == 1
    terminal = events[-1]
    assert isinstance(terminal, RunFailed) and terminal.error.code == ErrorCode.CONTEXT_OVERFLOW


async def test_failed_reactive_compaction_fails_the_run_with_overflow() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        raise OVERFLOW
        yield ""

    events = [event async for event in make_agent(model).stream("x")]
    failed = [event for event in events if isinstance(event, CompactionFailed)]
    assert failed and failed[0].trigger == "reactive" and not failed[0].disabled
    terminal = events[-1]
    assert isinstance(terminal, RunFailed) and terminal.error.code == ErrorCode.CONTEXT_OVERFLOW


async def test_manual_compaction_when_idle() -> None:
    script = Script()
    agent = make_agent(script.stream, BigTool(), compaction=CompactionPolicy(keep_recent_tokens=0))
    await agent.run("start")
    event = await agent.compact("keep the numbers")
    assert isinstance(event, ContextCompacted) and event.trigger == "manual"
    assert "Additional focus from the user: keep the numbers" in user_texts(script.calls[-1][0][-1])[0]
    assert agent.context.last_checkpoint is not None


async def test_manual_compaction_is_rejected_while_running() -> None:
    gate = asyncio.Event()

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        await gate.wait()
        yield "ok"

    agent = make_agent(model)
    stream = agent.stream("x")
    await anext(stream)
    with pytest.raises(RunBusyError):
        await agent.compact()
    gate.set()
    async for _ in stream:
        pass


async def test_checkpoint_is_persisted_and_restored(tmp_path: Path) -> None:
    script = Script()
    work = tmp_path / "work"
    work.mkdir()
    runtime = AgentRuntime(
        model_resolver=StaticResolver(FunctionModel(stream_function=script.stream), context_window=WINDOW),
        tools=(BigTool(),),
        compaction=POLICY,
        home=tmp_path,
    )
    definition = AgentDefinition(name="t", prompt="rules", tools=("big",))
    async with await Session.create(cwd=work, definition=definition, runtime=runtime) as session:
        await session.run("start")
        view = await session.agent.context.build()
        checkpoint = session.agent.context.last_checkpoint
    assert checkpoint is not None
    records = [json.loads(line) for line in session.path.read_text().splitlines()]
    [compaction] = [record for record in records if record["kind"] == "compaction"]
    assert compaction["data"] | {"summary": ""} == {
        "summary": "",
        "first_kept": checkpoint.first_kept,
        "read_files": [],
        "modified_files": [],
        "tokens_before": checkpoint.tokens_before,
    }

    async with await Session.resume(session.id, runtime=runtime, definition=definition) as resumed:
        assert resumed.agent.context.last_checkpoint == checkpoint
        restored = await resumed.agent.context.build()
    assert wire(restored) == wire(view)
