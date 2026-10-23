"""请求级工具输出裁剪经 Agent 与 Session：触发先后、请求视图稳定性、持久化与恢复、下游失败与取消。"""

import asyncio
import json
from collections.abc import AsyncIterator, Sequence
from pathlib import Path

from litellm import Usage

from ello_agent import AgentDefinition, AgentRuntime, Checkpoint, CompactionPolicy, create_agent
from ello_agent.context import estimate_tokens
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ErrorCode
from ello_agent.events import CompactionStarted, ContextPruned, RunCancelled, RunCompleted, RunFailed
from ello_agent.messages import JsonObject, Message
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.session import JsonlSessionStore, PruneRecord, Session, SessionDeps, fixed_runtime
from ello_agent.tools import Tool, ToolContext
from tests.support import EchoArgs, agent_of, call_of, chats, tool_call, tool_results

type Chunk = str | JsonObject

BIG = "word " * 8_000  # 40,000 字符，约 10k 估算 token
# 窗口 82k、输出预留 32k、缓冲 0：阈值 50k。六个大结果约 60k，裁剪较早的四个后约 21k。
WINDOW = 82_000
POLICY = CompactionPolicy(
    compact_buffer_tokens=0, keep_recent_tokens=0, prune_keep_recent_tokens=15_000, prune_min_tokens=5_000
)
MARKER = "[Earlier tool output pruned"
DEFINITION = AgentDefinition(name="t", prompt="rules", tools=("big",))


def wire(messages: Sequence[Message | JsonObject]) -> list[str]:
    """每条消息发给 provider 的字节；跳过系统指令。"""
    return [json.dumps(chat) for chat in chats(messages)[1:]]


class BigTool(Tool[EchoArgs]):
    """返回大段输出的工具。"""

    name = "big"
    description = "Produce a large output."
    args_type = EchoArgs

    async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
        """返回 BIG。"""
        return BIG


class Script:
    """前 `calls` 次请求各调用一次 big，之后回答；记录每次请求的消息。"""

    def __init__(self, calls: int) -> None:
        self.calls = calls
        self.requests: list[list[JsonObject]] = []

    async def stream(self, messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        self.requests.append(messages)
        if len(self.requests) <= self.calls:
            yield tool_call("big", '{"value": ""}', call_id=f"c{len(self.requests)}")
        else:
            yield "done"


def runtime(script: Script, *, window: int | None = WINDOW, policy: CompactionPolicy = POLICY) -> AgentRuntime:
    """以脚本模型和 big 工具装配的运行时；没有窗口时不自动裁剪或压缩。"""
    resolver = StaticResolver(ScriptedCompletion(script.stream).resolved(context_window=window))
    return AgentRuntime(model_resolver=resolver, tools=(BigTool(),), compaction=policy)


def long_history() -> list[Message]:
    """一次读取六个大结果的历史；每个响应报告的输入用量等于它之前视图的估算值。

    直接构造一个已发给模型、接近窗口上限的会话历史，不必让脚本模型真的读六次。
    """
    history: list[Message] = [Message.user("read six times")]
    for index in range(6):
        tokens = estimate_tokens(history)
        usage = Usage(prompt_tokens=tokens, completion_tokens=0, total_tokens=tokens)
        call = call_of("big", '{"value": ""}', f"c{index}")
        history.append(Message(chat={"role": "assistant", "content": None, "tool_calls": [call]}, usage=usage))
        history.append(Message.tool(f"c{index}", BIG))
    return history


def pruned_results(messages: Sequence[JsonObject]) -> int:
    """视图中被裁剪的工具结果个数。"""
    return sum(MARKER in result["content"] for result in tool_results(messages))


async def test_pruning_is_enough_so_no_summary_is_requested() -> None:
    history = long_history()
    script = Script(calls=0)
    agent = create_agent(DEFINITION, runtime(script), history=history)
    events = [event async for event in agent.stream("continue")]
    [pruned] = [event for event in events if isinstance(event, ContextPruned)]
    assert not any(isinstance(event, CompactionStarted) for event in events)
    assert pruned.pruned == 4 and pruned.tokens_after < 50_000 < pruned.tokens_before
    assert isinstance(events[-1], RunCompleted) and len(script.requests) == 1
    # 历史保持完整；请求视图中较早的四个结果被裁剪，最近两个完整。
    results = tool_results(agent.context.history)
    assert len(results) == 6 and all(result["content"] == BIG for result in results)
    assert pruned_results(script.requests[0]) == 4


async def test_pruned_prefix_is_byte_stable_across_requests() -> None:
    script = Script(calls=0)
    agent = create_agent(DEFINITION, runtime(script), history=long_history())
    await agent.run("continue")
    mark = agent.context.pruned_before
    await agent.run("and again")
    first, second = script.requests
    assert mark > 0 and agent.context.pruned_before == mark
    assert wire(second)[:mark] == wire(first)[:mark]
    assert wire(await agent.context.build()) == wire(await agent.context.build())


async def test_disabled_pruning_compacts_as_before() -> None:
    disabled = POLICY.model_copy(update={"prune_tool_output": False})
    agent = create_agent(DEFINITION, runtime(Script(calls=0), policy=disabled), history=long_history())
    events = [event async for event in agent.stream("continue")]
    assert not any(isinstance(event, ContextPruned) for event in events)
    assert any(isinstance(event, CompactionStarted) for event in events)
    assert agent.context.pruned_before == 0


async def test_prune_log_failure_fails_the_run_and_keeps_the_mark() -> None:
    class FailingLog:
        def append(self, message: Message) -> None:
            pass

        def append_compaction(self, checkpoint: Checkpoint) -> None:
            pass

        def append_prune(self, before: int) -> None:
            raise OSError("disk full")

        async def sync(self) -> None:
            pass

    agent = create_agent(DEFINITION, runtime(Script(calls=0)), log=FailingLog(), history=long_history())
    events = [event async for event in agent.stream("continue")]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.SYSTEM_ERROR
    assert agent.context.pruned_before == 0 and not any(isinstance(event, ContextPruned) for event in events)


def deps(tmp_path: Path, agent_runtime: AgentRuntime) -> SessionDeps:
    """临时目录上的会话依赖；同一个 tmp_path 共享会话存储。"""
    work = tmp_path / "work"
    work.mkdir(exist_ok=True)

    class Catalog:
        def load(self, ref: str) -> AgentDefinition:
            return DEFINITION

    store = JsonlSessionStore(tmp_path / "sessions")
    return SessionDeps(store, LocalEnvironment, Catalog(), fixed_runtime(agent_runtime))


async def long_session(tmp_path: Path) -> str:
    """把 `long_history` 写入一个新会话，返回会话 ID。"""
    session_deps = deps(tmp_path, runtime(Script(calls=0), window=None))
    async with await Session.create(session_deps, cwd=tmp_path / "work", agent="t") as session:
        for message in long_history():
            agent_of(session).context.append(message)
    return session.id


async def test_prune_record_is_persisted_and_resume_rebuilds_the_same_view(tmp_path: Path) -> None:
    session_id = await long_session(tmp_path)
    windowed = deps(tmp_path, runtime(Script(calls=0)))
    async with await Session.resume(windowed, session_id) as session:
        await session.run("continue")
        mark = agent_of(session).context.pruned_before
        view = await agent_of(session).context.build()
    records = [r for r in await windowed.store.read(session_id) if isinstance(r, PruneRecord)]
    assert [record.data.before for record in records] == [mark] and mark > 0
    async with await Session.resume(windowed, session_id) as resumed:
        assert agent_of(resumed).context.pruned_before == mark
        assert wire(await agent_of(resumed).context.build()) == wire(view)


async def test_session_without_prune_records_resumes_at_zero(tmp_path: Path) -> None:
    session_id = await long_session(tmp_path)
    async with await Session.resume(deps(tmp_path, runtime(Script(calls=0), window=None)), session_id) as resumed:
        assert agent_of(resumed).context.pruned_before == 0


async def test_cancel_after_pruning_keeps_the_record_and_resume_matches(tmp_path: Path) -> None:
    session_id = await long_session(tmp_path)
    requested = asyncio.Event()

    async def blocking(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        requested.set()
        await asyncio.Event().wait()
        yield "never"

    resolver = StaticResolver(ScriptedCompletion(blocking).resolved(context_window=WINDOW))
    windowed = deps(tmp_path, AgentRuntime(model_resolver=resolver, tools=(BigTool(),), compaction=POLICY))
    events: list[object] = []
    async with await Session.resume(windowed, session_id) as session:

        async def consume() -> None:
            async for event in session.stream("continue"):
                events.append(event)

        task = asyncio.create_task(consume())
        await requested.wait()
        await session.cancel()
        await task
        mark = agent_of(session).context.pruned_before
        view = await agent_of(session).context.build()
    assert isinstance(events[-1], RunCancelled) and any(isinstance(e, ContextPruned) for e in events) and mark > 0
    records = [r for r in await windowed.store.read(session_id) if isinstance(r, PruneRecord)]
    assert [record.data.before for record in records] == [mark]
    async with await Session.resume(windowed, session_id) as resumed:
        assert wire(await agent_of(resumed).context.build())[:mark] == wire(view)[:mark]
