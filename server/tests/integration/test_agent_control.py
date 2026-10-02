"""Agent 的会话级控制：切换模型、摘要沿用上一次请求的模型、被中断请求的用量、关闭与手动压缩的事件。"""

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from dataclasses import dataclass, field

from pydantic_ai.messages import ModelMessage, ModelRequest, UserPromptPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls, FunctionModel

from ello_server.agent import AgentDefinition, AgentEvent, AgentRuntime, TaskRegistry, create_agent
from ello_server.agent.context import CompactionPolicy
from ello_server.agent.events import CompactionStarted, ContextCompacted, RunCancelled
from ello_server.agent.tasks import TaskResult
from ello_server.errors import ModelConfigError
from ello_server.models import ResolvedModel


def user_texts(messages: list[ModelMessage]) -> list[str]:
    return [
        str(part.content)
        for message in messages
        if isinstance(message, ModelRequest)
        for part in message.parts
        if isinstance(part, UserPromptPart)
    ]


@dataclass
class Resolver:
    """按名称解析出各自的模型。"""

    models: dict[str, ResolvedModel]

    def resolve(self, ref: str) -> ResolvedModel:
        if ref not in self.models:
            raise ModelConfigError(f"Unknown model {ref}")
        return self.models[ref]


@dataclass
class Sink:
    events: list[AgentEvent] = field(default_factory=list)

    def emit(self, event: AgentEvent) -> None:
        self.events.append(event)


@dataclass
class Calls:
    """每次模型请求：模型名、请求设置、用户文本。"""

    seen: list[tuple[str, dict[str, object], list[str]]] = field(default_factory=list)

    def model(self, name: str, hook: Callable[[], Awaitable[None]] | None = None) -> FunctionModel:
        async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
            self.seen.append((name, dict(info.model_settings or {}), user_texts(messages)))
            if hook is not None:
                await hook()
            yield f"from {name}"

        return FunctionModel(stream_function=stream)

    @property
    def names(self) -> list[str]:
        return [name for name, _, _ in self.seen]


def make(models: dict[str, ResolvedModel], **kwargs: object):  # noqa: ANN201
    compaction = kwargs.pop("compaction", None)
    runtime = AgentRuntime(
        model_resolver=Resolver(models),
        task_registry=TaskRegistry(),
        compaction=compaction if isinstance(compaction, CompactionPolicy) else CompactionPolicy(),
    )
    return create_agent(AgentDefinition(name="test", model="a", tools=()), runtime, **kwargs)  # type: ignore[arg-type]


async def test_update_applies_from_the_next_request_and_the_current_request_keeps_its_model() -> None:
    calls = Calls()
    entered, release = asyncio.Event(), asyncio.Event()

    async def hold() -> None:
        entered.set()
        await release.wait()

    models = {"a": ResolvedModel(calls.model("a", hold)), "b": ResolvedModel(calls.model("b"))}
    agent = make(models)
    running = asyncio.create_task(agent.run("one"))
    await entered.wait()
    agent.update(models["b"])
    release.set()
    assert (await running).output == "from a"
    assert (await agent.run("two")).output == "from b"
    assert calls.names == ["a", "b"]


async def test_session_settings_override_the_profile_and_follow_updates() -> None:
    calls = Calls()
    base = ResolvedModel(calls.model("a"), settings={"max_tokens": 100}, context_window=200_000)
    small = ResolvedModel(calls.model("b"), settings={"max_tokens": 50}, context_window=50_000)
    agent = make(
        {"a": base}, compaction=CompactionPolicy(max_context_tokens=100_000), model_settings={"temperature": 0.9}
    )
    assert agent.context_window == 100_000
    await agent.run("x")
    agent.update(small, {"temperature": 0.1})
    assert agent.context_window == 50_000
    await agent.run("y")
    assert [settings for _, settings, _ in calls.seen] == [
        {"max_tokens": 100, "temperature": 0.9},
        {"max_tokens": 50, "temperature": 0.1},
    ]


async def test_summary_after_switching_to_a_smaller_window_uses_the_previous_model() -> None:
    calls = Calls()
    big = ResolvedModel(calls.model("big"), context_window=1_000_000)
    # 阈值 = 窗口 - 32k 输出预留：小窗口的阈值低于 FunctionModel 报告的用量。
    small = ResolvedModel(calls.model("small"), context_window=32_020)
    agent = make({"a": big}, compaction=CompactionPolicy(keep_recent_tokens=10, compact_buffer_tokens=0))
    for i in range(4):
        await agent.run(f"turn {i} " + "word " * 500)
    agent.update(small)
    await agent.run("after")
    # 第一次压缩的摘要请求发给切换前的模型；压缩后的第一次可见请求才发给新模型。
    names = calls.names[4:]
    assert names[0] == "big" and names[-1] == "small", names
    assert agent.context.last_checkpoint is not None


async def test_cancelled_stream_reports_the_usage_already_received() -> None:
    entered = asyncio.Event()

    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield "partial"
        entered.set()
        await asyncio.Event().wait()

    sink = Sink()
    agent = make({"a": ResolvedModel(FunctionModel(stream_function=stream))}, sinks=(sink,))
    running = asyncio.create_task(agent.run("go"))
    await entered.wait()
    await agent.cancel()
    await asyncio.gather(running, return_exceptions=True)
    [cancelled] = [event for event in sink.events if isinstance(event, RunCancelled)]
    assert cancelled.aborted_usage is not None and cancelled.aborted_usage.input_tokens > 0


async def test_manual_compaction_events_reach_the_session_sinks() -> None:
    calls = Calls()
    sink = Sink()
    agent = make(
        {"a": ResolvedModel(calls.model("a"))}, sinks=(sink,), compaction=CompactionPolicy(keep_recent_tokens=10)
    )
    for i in range(3):
        await agent.run(f"turn {i} " + "x" * 2_000)
    sink.events.clear()
    await agent.compact()
    assert [type(event) for event in sink.events] == [CompactionStarted, ContextCompacted]
    assert all(event.run_id == "" for event in sink.events)


async def test_aclose_cancels_owned_tasks_and_drops_their_completions() -> None:
    registry = TaskRegistry()
    runtime = AgentRuntime(model_resolver=Resolver({"a": ResolvedModel(Calls().model("a"))}), task_registry=registry)
    agent = create_agent(AgentDefinition(name="test", model="a", tools=()), runtime)
    other = create_agent(AgentDefinition(name="test", model="a", tools=()), runtime)
    started = asyncio.Event()

    async def forever() -> str:
        started.set()
        await asyncio.Event().wait()
        return "never"

    def notify(result: TaskResult) -> None:
        agent.queue.task_completion(result.ref.task_id, "x")

    mine = registry.submit(forever, owner_agent_id=agent.agent_id, on_complete=notify)
    theirs = registry.submit(forever, owner_agent_id=other.agent_id)
    await started.wait()
    await agent.aclose()
    assert registry.status(mine.task_id).value == "cancelled"
    assert registry.status(theirs.task_id).value == "running"
    assert not agent.queue.has_pending()
    await other.aclose()
