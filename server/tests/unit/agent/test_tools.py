"""ToolRegistry 与 ToolScheduler：校验、调度、失败映射和取消配对。"""

import asyncio
from pathlib import Path

import pytest
from pydantic import BaseModel, Field
from pydantic_ai.messages import RetryPromptPart, ToolCallPart, ToolReturnPart

from ello_server.agent.events import AgentEvent, ToolCalled, ToolFinished
from ello_server.agent.queue import SteerQueue
from ello_server.agent.tasks import TaskRegistry
from ello_server.agent.tools import (
    BUILTIN_TOOLS,
    AnyTool,
    FileReadState,
    TaskAccepted,
    Tool,
    ToolContext,
    ToolDisplay,
    ToolRegistry,
    ToolRound,
    ToolScheduler,
    failed_result,
)
from ello_server.errors import ErrorCode, InternalError, ToolError
from tests.support import EchoArgs, EchoTool, returned


class Gate:
    """让测试控制工具何时进入与完成。"""

    def __init__(self) -> None:
        self.entered: list[str] = []
        self.release = asyncio.Event()


def gated(name: str, gate: Gate, *, parallel: bool) -> Tool[EchoArgs]:
    """构造一个记录进入顺序并等待放行的工具。"""

    class Gated(Tool[EchoArgs]):
        args_type = EchoArgs
        read_only = parallel
        concurrent_safe = parallel

        async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
            gate.entered.append(args.value)
            await gate.release.wait()
            return args.value

    Gated.name, Gated.description = name, name
    return Gated()


class FailingTool(Tool[EchoArgs]):
    """根据参数抛出业务错误或未知异常。"""

    name = "fail"
    description = "Fail."
    args_type = EchoArgs
    timeout = 0.01

    async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
        if args.value == "business":
            raise ToolError("disk full")
        if args.value == "slow":
            await asyncio.sleep(1)
        raise RuntimeError("private detail")


def scheduler(*tools: AnyTool, queue: SteerQueue | None = None) -> ToolScheduler:
    """为给定工具创建调度器。"""
    context = ToolContext("agent", TaskRegistry(), FileReadState())
    return ToolScheduler(ToolRegistry(tools), context, queue or SteerQueue())


def call(name: str, value: str | None = "x", call_id: str | None = None) -> ToolCallPart:
    """构造一个工具调用。"""
    args = "{}" if value is None else f'{{"value": "{value}"}}'
    return ToolCallPart(name, args, call_id or f"{name}-{value}")


def test_registry_rejects_conflicts_and_unknown_selection() -> None:
    with pytest.raises(ValueError, match="conflict"):
        ToolRegistry((EchoTool(), EchoTool()))
    registry = ToolRegistry((EchoTool(), *BUILTIN_TOOLS))
    assert registry.select(["task_wait", "echo"]).names() == ("task_wait", "echo")
    with pytest.raises(ValueError, match="missing"):
        registry.select(["missing"])
    assert registry.definitions[0].parameters_json_schema["required"] == ["value"]


async def test_results_are_paired_in_call_order_and_events_emitted() -> None:
    events: list[AgentEvent] = []
    tool_round = ToolRound([call("echo", "a"), call("echo", "b")])
    await scheduler(EchoTool()).run(tool_round, events.append)
    assert [(part.tool_call_id, part.content) for part in tool_round.results()] == [("echo-a", "a"), ("echo-b", "b")]
    assert [type(event) for event in events] == [ToolCalled, ToolFinished, ToolCalled, ToolFinished]


async def test_adjacent_parallel_tools_run_together_and_others_serially() -> None:
    gate = Gate()
    tools = (gated("read", gate, parallel=True), gated("write", gate, parallel=False))
    tool_round = ToolRound([call("read", "r1"), call("read", "r2"), call("write", "w")])
    running = asyncio.create_task(scheduler(*tools).run(tool_round, lambda event: None))
    await asyncio.sleep(0.01)
    assert gate.entered == ["r1", "r2"]
    gate.release.set()
    await running
    assert gate.entered == ["r1", "r2", "w"]


async def test_invalid_arguments_and_unknown_tools_ask_model_to_retry() -> None:
    tool_round = ToolRound([call("echo", None), call("missing")])
    await scheduler(EchoTool()).run(tool_round, lambda event: None)
    invalid, unknown = tool_round.results()
    assert isinstance(invalid, RetryPromptPart) and invalid.tool_call_id == "echo-None"
    assert isinstance(unknown, RetryPromptPart) and "Available tools: echo" in str(unknown.content)


async def test_business_failure_and_timeout_become_failed_results() -> None:
    tool_round = ToolRound([call("fail", "business"), call("fail", "slow")])
    await scheduler(FailingTool()).run(tool_round, lambda event: None)
    business, timeout = tool_round.results()
    assert isinstance(business, ToolReturnPart) and business.outcome == "failed"
    assert business.content == {"code": ErrorCode.TOOL_EXECUTION_FAILED.value, "message": "disk full"}
    assert returned(timeout)["code"] == ErrorCode.TOOL_TIMEOUT.value


async def test_unknown_exception_keeps_results_and_raises_safe_error() -> None:
    tool_round = ToolRound([call("echo", "a"), call("fail", "boom")])
    with pytest.raises(InternalError) as raised:
        await scheduler(EchoTool(), FailingTool()).run(tool_round, lambda event: None)
    assert isinstance(raised.value.__cause__, RuntimeError)
    echo, failed = tool_round.results()
    assert echo.content == "a"
    assert isinstance(failed, ToolReturnPart) and "private" not in str(failed.content)


async def test_cancellation_pairs_every_call() -> None:
    gate = Gate()
    tool_round = ToolRound([call("write", "w1"), call("write", "w2")])
    running = asyncio.create_task(scheduler(gated("write", gate, parallel=False)).run(tool_round, lambda event: None))
    await asyncio.sleep(0.01)
    running.cancel()
    with pytest.raises(asyncio.CancelledError):
        await running
    results = tool_round.results()
    assert [part.tool_call_id for part in results] == ["write-w1", "write-w2"]
    assert all(returned(part)["code"] == ErrorCode.RUN_CANCELLED.value for part in results)


class Echoed(BaseModel):
    """类型化输出的测试模型。"""

    echo: str
    secret: str = Field(default="", exclude=True)


class TypedEcho(Tool[EchoArgs, Echoed]):
    """返回类型化输出、并自定义展示的测试工具。"""

    name = "typed"
    description = "Echo as a model."
    args_type = EchoArgs
    output_type = Echoed

    async def call(self, args: EchoArgs, ctx: ToolContext) -> Echoed:
        return Echoed(echo=args.value, secret="model only")

    def to_content(self, output: Echoed) -> str:
        return f"echo {output.echo} ({output.secret})"

    def display(self, args: EchoArgs, cwd: Path | None) -> ToolDisplay:
        return ToolDisplay(title="Typed", summary=args.value)

    def result_summary(self, output: Echoed) -> str:
        return f"echoed {output.echo}"


async def test_typed_output_splits_model_text_metadata_and_display() -> None:
    events: list[AgentEvent] = []
    tool_round = ToolRound([call("typed", "a"), call("echo", "b"), call("typed", None)])
    await scheduler(TypedEcho(), EchoTool()).run(tool_round, events.append)
    typed, text, invalid = tool_round.results()
    assert isinstance(typed, ToolReturnPart)
    assert (typed.content, typed.metadata) == ("echo a (model only)", {"echo": "a"})
    assert isinstance(text, ToolReturnPart) and (text.content, text.metadata) == ("b", None)
    called = [event.display for event in events if isinstance(event, ToolCalled)]
    assert called == [ToolDisplay(title="Typed", summary="a"), ToolDisplay(title="echo"), ToolDisplay(title="typed")]
    finished = [event.summary for event in events if isinstance(event, ToolFinished)]
    assert finished == ["echoed a", None, None]
    assert isinstance(invalid, RetryPromptPart)


def test_registry_describes_stored_parts() -> None:
    registry = ToolRegistry((TypedEcho(),))
    assert registry.describe_call(ToolCallPart("typed", {"value": "v"}, "c")) == ToolDisplay(title="Typed", summary="v")
    assert registry.describe_call(ToolCallPart("typed", {"wrong": 1}, "c")) == ToolDisplay(title="typed")
    assert registry.describe_call(ToolCallPart("gone", {}, "c")) == ToolDisplay(title="gone")
    stored = ToolReturnPart("typed", "echo v ()", "c", metadata={"echo": "v"})
    assert registry.describe_result(stored) == "echoed v"
    # 旧会话中的 metadata 与当前输出类型不一致时不报错，只是没有摘要。
    assert registry.describe_result(ToolReturnPart("typed", "x", "c", metadata={"old": 1})) is None
    assert registry.describe_result(failed_result(ToolCallPart("typed", {}, "c"), ToolError("no"))) is None
    assert registry.describe_result(RetryPromptPart("bad", tool_name="typed", tool_call_id="c")) is None


async def test_background_tool_is_accepted_and_notifies_queue() -> None:
    class Background(TypedEcho):
        name = "background"
        execution_mode = "background"

    queue = SteerQueue()
    tasks = TaskRegistry()
    events: list[AgentEvent] = []
    tool_round = ToolRound([call("background", "a")])
    await ToolScheduler(ToolRegistry((Background(),)), ToolContext("agent", tasks, FileReadState()), queue).run(
        tool_round, events.append
    )
    (part,) = tool_round.results()
    accepted = returned(part)
    assert (
        isinstance(part, ToolReturnPart)
        and part.metadata == accepted == TaskAccepted(task_id=accepted["task_id"]).model_dump()
    )
    assert events[-1] == ToolFinished(part=part, summary=f"Running in background (task {accepted['task_id']})")
    result = await tasks.wait(accepted["task_id"])
    assert result.content == "echo a (model only)"
    assert [item.content for item in queue.drain_steer()] == [
        f"Background task {result.ref.task_id} completed: {result.content}"
    ]


async def test_task_tools_only_touch_own_tasks() -> None:
    tasks = TaskRegistry()

    async def work() -> str:
        return "done"

    tasks.submit(work, owner_agent_id="other", task_id="theirs")
    tool_round = ToolRound([ToolCallPart("task_status", '{"task_id": "theirs"}', "s")])
    await ToolScheduler(ToolRegistry(BUILTIN_TOOLS), ToolContext("agent", tasks, FileReadState()), SteerQueue()).run(
        tool_round, lambda e: None
    )
    (part,) = tool_round.results()
    assert isinstance(part, ToolReturnPart) and part.outcome == "failed"
    assert "another agent" in returned(part)["message"]


def test_tool_definitions_are_derived_from_args_model() -> None:
    class Args(BaseModel):
        path: str
        limit: int = 10

    class Read(Tool[Args]):
        name = "read"
        description = "Read a file."
        args_type = Args

        async def call(self, args: Args, ctx: ToolContext) -> str:
            return args.path

    definition = Read().definition()
    assert definition.name == "read"
    assert set(definition.parameters_json_schema["properties"]) == {"path", "limit"}
