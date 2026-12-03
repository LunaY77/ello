"""Agent 的会话级控制：切换模型、摘要沿用上一次请求的模型、被中断请求的用量、关闭与手动压缩的事件。"""

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from dataclasses import dataclass, field

from ello_agent import Agent, AgentDefinition, AgentEvent, AgentRuntime, TaskRegistry, create_agent
from ello_agent.context import CompactionPolicy
from ello_agent.errors import ModelConfigError
from ello_agent.events import CompactionStarted, ContextCompacted, RunCancelled
from ello_agent.messages import JsonObject
from ello_agent.models import ResolvedModel, ScriptedCompletion, ScriptInfo
from ello_agent.tasks import TaskResult
from tests.support import user_texts


@dataclass
class Resolver:
    """按名称解析出各自的模型。"""

    models: dict[str, ResolvedModel]

    async def resolve(self, ref: str) -> ResolvedModel:
        if ref not in self.models:
            raise ModelConfigError(f"Unknown model {ref}")
        return self.models[ref]

    async def aclose(self) -> None:
        return None


@dataclass
class Sink:
    events: list[AgentEvent] = field(default_factory=list[AgentEvent])

    def emit(self, event: AgentEvent) -> None:
        self.events.append(event)


@dataclass
class Calls:
    """每次模型请求：模型名、请求参数（除 model 外）、用户文本。"""

    seen: list[tuple[str, dict[str, object], list[str]]] = field(
        default_factory=list[tuple[str, dict[str, object], list[str]]]
    )

    def model(
        self,
        name: str,
        hook: Callable[[], Awaitable[None]] | None = None,
        *,
        context_window: int | None = None,
        **params: object,
    ) -> ResolvedModel:
        async def stream(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
            settings = {key: value for key, value in info.params.items() if key != "model"}
            self.seen.append((name, settings, user_texts(messages)))
            if hook is not None:
                await hook()
            yield f"from {name}"

        return ScriptedCompletion(stream).resolved(context_window=context_window, **params)  # type: ignore[arg-type]

    @property
    def names(self) -> list[str]:
        return [name for name, _, _ in self.seen]


def make(models: dict[str, ResolvedModel], **kwargs: object) -> Agent:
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

    models = {"a": calls.model("a", hold), "b": calls.model("b")}
    agent = make(models)
    running = asyncio.create_task(agent.run("one"))
    await entered.wait()
    agent.select_model("b")
    release.set()
    assert (await running).output == "from a"
    assert (await agent.run("two")).output == "from b"
    assert calls.names == ["a", "b"]


async def test_session_settings_override_the_profile_and_follow_updates() -> None:
    calls = Calls()
    base = calls.model("a", max_output_tokens=100, context_window=200_000)
    small = calls.model("b", max_output_tokens=50, context_window=50_000)
    agent = make(
        {"a": base, "b": small},
        compaction=CompactionPolicy(max_context_tokens=100_000),
        model_settings={"temperature": 0.9},
    )
    await agent.run("x")
    assert agent.context_window == 100_000
    agent.select_model("b", {"temperature": 0.1})
    await agent.run("y")
    assert agent.context_window == 50_000
    assert [settings for _, settings, _ in calls.seen] == [
        {"store": False, "include": ["reasoning.encrypted_content"], "max_output_tokens": 100, "temperature": 0.9},
        {"store": False, "include": ["reasoning.encrypted_content"], "max_output_tokens": 50, "temperature": 0.1},
    ]


async def test_summary_after_switching_to_a_smaller_window_uses_the_new_snapshot() -> None:
    calls = Calls()
    big = calls.model("big", context_window=1_000_000)
    # 阈值 = 窗口 - 32k 输出预留：小窗口的阈值低于脚本模型报告的用量。
    small = calls.model("small", context_window=32_020)

    source = Resolver({"a": big})
    runtime = AgentRuntime(
        model_resolver=source, compaction=CompactionPolicy(keep_recent_tokens=10, compact_buffer_tokens=0)
    )
    agent = create_agent(AgentDefinition(name="test", model="a"), runtime)
    await agent.run("one " * 500)
    source.models["a"] = small
    await agent.run("after")
    assert calls.names == ["big", "small", "small"]
    assert agent.context.last_checkpoint is not None


async def test_cancelled_stream_reports_the_usage_already_received() -> None:
    entered = asyncio.Event()

    async def stream(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        yield "partial"
        entered.set()
        await asyncio.Event().wait()

    sink = Sink()
    agent = make({"a": ScriptedCompletion(stream).resolved()}, sinks=(sink,))
    running = asyncio.create_task(agent.run("go"))
    await entered.wait()
    await agent.cancel()
    await asyncio.gather(running, return_exceptions=True)
    [cancelled] = [event for event in sink.events if isinstance(event, RunCancelled)]
    assert cancelled.aborted_usage is not None and cancelled.aborted_usage.input_tokens > 0


async def test_manual_compaction_events_reach_the_session_sinks() -> None:
    calls = Calls()
    sink = Sink()
    agent = make({"a": calls.model("a")}, sinks=(sink,), compaction=CompactionPolicy(keep_recent_tokens=10))
    for i in range(3):
        await agent.run(f"turn {i} " + "x" * 2_000)
    sink.events.clear()
    await agent.compact()
    assert [type(event) for event in sink.events] == [CompactionStarted, ContextCompacted]
    assert all(event.run_id == "" for event in sink.events)


async def test_aclose_cancels_owned_tasks_and_drops_their_completions() -> None:
    registry = TaskRegistry()
    runtime = AgentRuntime(model_resolver=Resolver({"a": Calls().model("a")}), task_registry=registry)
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
