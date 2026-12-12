"""Compaction 经 Agent 公共 API：自动与被动触发、摘要请求前缀、手动压缩、持久化与恢复。"""

import asyncio
from collections.abc import AsyncIterator, Sequence
from pathlib import Path

import pytest

from ello_agent import AgentDefinition, AgentRuntime, CompactionPolicy
from ello_agent.context.compaction import SUMMARY_INSTRUCTION
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ErrorCode, RunBusyError
from ello_agent.events import (
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ModelStream,
    RunCompleted,
    RunFailed,
)
from ello_agent.messages import JsonObject, Message, content_text
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.session import CompactionRecord, JsonlSessionStore, Session, SessionDeps, fixed_runtime
from ello_agent.tools import Tool, ToolContext
from tests.support import EchoArgs, agent_of, chats, make_agent, status_error, tool_call, user_texts

type Chunk = str | JsonObject

# 窗口 40k、输出预留 32k、缓冲 0：阈值 8k token。
WINDOW = 40_000
POLICY = CompactionPolicy(compact_buffer_tokens=0, keep_recent_tokens=0)
BIG = "word " * 8_000  # 约 10k 估算 token
OVERFLOW = status_error(400, "context_length_exceeded")


def wire(messages: Sequence[Message | JsonObject]) -> list[JsonObject]:
    """provider 看到的内容：Chat 消息。"""
    return chats(messages)


def is_summary(messages: list[JsonObject]) -> bool:
    """这次请求是否为摘要请求。"""
    last = messages[-1]
    return last.get("role") == "user" and content_text(last["content"]).startswith(SUMMARY_INSTRUCTION)


class BigTool(Tool[EchoArgs]):
    """返回大段输出的工具。"""

    name = "big"
    description = "Produce a large output."
    args_type = EchoArgs

    async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
        """返回 BIG。"""
        return BIG


class Script:
    """记录每次模型请求；第一轮调用 big 产生大结果，之后回答。"""

    def __init__(self) -> None:
        self.calls: list[tuple[list[JsonObject], ScriptInfo]] = []

    async def stream(self, messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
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
    # 摘要请求仅涵盖 history[:cut]，彻底消除与保留原文 history[cut:] 的重叠，同时带 tool_choice="none"。
    assert summary[0][:-1] == previous[0]
    assert summary[1].params.get("tool_choice") == "none"
    assert summary[1].tools == previous[1].tools

    kinds = [type(event) for event in events]
    started, compacted = kinds.index(CompactionStarted), kinds.index(ContextCompacted)
    assert started < compacted < len(kinds) - 1
    assert not any(isinstance(event, ModelStream) for event in events[started:compacted])  # 摘要不进入模型流
    event = events[compacted]
    assert isinstance(event, ContextCompacted) and event.trigger == "auto"
    assert event.tokens_before > 8_000
    assert after[0][1:] == wire(history[1:3])

    terminal = events[-1]
    assert isinstance(terminal, RunCompleted) and terminal.result.output == "final answer"
    assert terminal.result.turns == 2 and terminal.result.usage.requests == 3
    checkpoint = agent.context.last_checkpoint
    assert checkpoint is not None and checkpoint.first_kept == 1
    # 全部压缩后视图为 system、摘要加本轮用户原话，工具结果不再出现。
    assert [text[:20] for text in user_texts(after[0])] == ["This session continu"]
    assert len(after[0]) == 3


async def test_reactive_compaction_retries_the_request_once() -> None:
    requests: list[str] = []

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        if is_summary(messages):
            requests.append("summary")
            yield "## Goal\nshort"
            return
        requests.append("main")
        if len(user_texts(messages)) > 1 and requests.count("main") == 1:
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
    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        if is_summary(messages):
            yield "## Goal\nshort"
            return
        if len(messages) > 1:
            raise OVERFLOW
        yield "ok"

    agent = make_agent(model)
    await agent.run("first")
    events = [event async for event in agent.stream("second")]
    # RFC-1B P0-5: 被动压缩最多尝试 2 轮，但仅 1 个可压缩切点时第 2 轮无内容可压会失败并上报 CONTEXT_OVERFLOW
    assert 1 <= sum(isinstance(event, ContextCompacted) for event in events) <= 2
    terminal = events[-1]
    assert isinstance(terminal, RunFailed) and terminal.error.code == ErrorCode.CONTEXT_OVERFLOW


async def test_failed_reactive_compaction_fails_the_run_with_overflow() -> None:
    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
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
    assert "Additional focus from the user: keep the numbers" in user_texts(script.calls[-1][0])[-1]
    assert agent.context.last_checkpoint is not None


async def test_manual_compaction_is_rejected_while_running() -> None:
    gate = asyncio.Event()

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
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
        model_resolver=StaticResolver(ScriptedCompletion(script.stream).resolved(context_window=WINDOW)),
        tools=(BigTool(),),
        compaction=POLICY,
    )
    definition = AgentDefinition(name="t", prompt="rules", tools=("big",))

    class Catalog:
        def load(self, ref: str) -> AgentDefinition:
            return definition

    deps = SessionDeps(JsonlSessionStore(tmp_path / "sessions"), LocalEnvironment, Catalog(), fixed_runtime(runtime))
    async with await Session.create(deps, cwd=work, agent="t") as session:
        await session.run("start")
        view = await agent_of(session).context.build()
        checkpoint = agent_of(session).context.last_checkpoint
    assert checkpoint is not None
    [compaction] = [r for r in await deps.store.read(session.id) if isinstance(r, CompactionRecord)]
    assert compaction.data == checkpoint

    async with await Session.resume(deps, session.id) as resumed:
        assert agent_of(resumed).context.last_checkpoint == checkpoint
        restored = await agent_of(resumed).context.build()
    assert wire(restored) == wire(view)
