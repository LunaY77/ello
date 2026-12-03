"""ToolRegistry 与 ToolScheduler：校验、调度、失败映射和取消配对。"""

import asyncio
from pathlib import Path

import pytest
from pydantic import BaseModel, Field

from ello_agent.errors import ErrorCode, InternalError, ToolError
from ello_agent.events import AgentEvent, ToolCalled, ToolFinished
from ello_agent.messages import JsonObject, Message
from ello_agent.queue import SteerQueue
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import (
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
)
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


def call(name: str, value: str | None = "x", call_id: str | None = None, *, args: str | None = None) -> JsonObject:
    """构造一个工具调用。"""
    if args is None:
        args = "{}" if value is None else f'{{"value": "{value}"}}'
    return {"call_id": call_id or f"{name}-{value}", "type": "function_call", "name": name, "arguments": args}


def test_registry_rejects_conflicts_and_unknown_selection() -> None:
    with pytest.raises(ValueError, match="conflict"):
        ToolRegistry((EchoTool(), EchoTool()))
    registry = ToolRegistry((EchoTool(), *BUILTIN_TOOLS))
    assert registry.select(["task_wait", "echo"]).names() == ("task_wait", "echo")
    with pytest.raises(ValueError, match="missing"):
        registry.select(["missing"])
    assert registry.definitions[0]["parameters"]["required"] == ["value"]


async def test_results_are_paired_in_call_order_and_events_emitted() -> None:
    events: list[AgentEvent] = []
    tool_round = ToolRound([call("echo", "a"), call("echo", "b")])
    await scheduler(EchoTool()).run(tool_round, events.append)
    assert [(r.tool_call_id, r.text) for r in tool_round.results()] == [("echo-a", "a"), ("echo-b", "b")]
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


async def test_each_call_sees_its_own_call_id_even_when_parallel() -> None:
    seen: dict[str, str | None] = {}
    both_entered = asyncio.Event()

    class Probe(Tool[EchoArgs]):
        name = "probe"
        description = "Probe."
        args_type = EchoArgs
        read_only = True
        concurrent_safe = True

        async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
            seen[args.value] = None
            if len(seen) == 2:
                both_entered.set()
            await both_entered.wait()
            seen[args.value] = ctx.call_id
            return args.value

    tool_round = ToolRound([call("probe", "a", "call_a"), call("probe", "b", "call_b")])
    async with asyncio.timeout(5):
        await scheduler(Probe()).run(tool_round, lambda event: None)
    assert seen == {"a": "call_a", "b": "call_b"}
    assert [r.tool_call_id for r in tool_round.results()] == ["call_a", "call_b"]


async def test_invalid_arguments_and_unknown_tools_ask_model_to_retry() -> None:
    tool_round = ToolRound([call("echo", None), call("missing")])
    await scheduler(EchoTool()).run(tool_round, lambda event: None)
    invalid, unknown = tool_round.results()
    assert invalid.outcome == "retry" and invalid.tool_call_id == "echo-None" and "validation error" in invalid.text
    assert unknown.outcome == "retry" and "Available tools: echo" in unknown.text


async def test_business_failure_and_timeout_become_failed_results() -> None:
    tool_round = ToolRound([call("fail", "business"), call("fail", "slow")])
    await scheduler(FailingTool()).run(tool_round, lambda event: None)
    business, timeout = tool_round.results()
    assert business.outcome == "failed" and "disk full" in business.text
    assert business.metadata == {"code": ErrorCode.TOOL_EXECUTION_FAILED.value, "message": "disk full"}
    assert returned(timeout)["code"] == ErrorCode.TOOL_TIMEOUT.value


async def test_unknown_exception_keeps_results_and_raises_safe_error() -> None:
    tool_round = ToolRound([call("echo", "a"), call("fail", "boom")])
    with pytest.raises(InternalError) as raised:
        await scheduler(EchoTool(), FailingTool()).run(tool_round, lambda event: None)
    assert isinstance(raised.value.__cause__, RuntimeError)
    echo, failed = tool_round.results()
    assert echo.text == "a"
    assert failed.outcome == "failed" and "private" not in failed.text and "private" not in str(failed.metadata)


async def test_cancellation_pairs_every_call() -> None:
    gate = Gate()
    tool_round = ToolRound([call("write", "w1"), call("write", "w2")])
    running = asyncio.create_task(scheduler(gated("write", gate, parallel=False)).run(tool_round, lambda event: None))
    await asyncio.sleep(0.01)
    running.cancel()
    with pytest.raises(asyncio.CancelledError):
        await running
    results = tool_round.results()
    assert [result.tool_call_id for result in results] == ["write-w1", "write-w2"]
    assert all(returned(part)["code"] == ErrorCode.RUN_CANCELLED.value for part in results)


class Echoed(BaseModel):
    """类型化输出的测试模型。"""

    echo: str
    hidden: str = Field(default="", exclude=True)


class TypedEcho(Tool[EchoArgs, Echoed]):
    """返回类型化输出、并自定义展示的测试工具。"""

    name = "typed"
    description = "Echo as a model."
    args_type = EchoArgs
    output_type = Echoed

    async def call(self, args: EchoArgs, ctx: ToolContext) -> Echoed:
        return Echoed(echo=args.value, hidden="model only")

    def to_content(self, output: Echoed) -> str:
        return f"echo {output.echo} ({output.hidden})"

    def display(self, args: EchoArgs, cwd: Path | None) -> ToolDisplay:
        return ToolDisplay(title="Typed", summary=args.value)

    def result_summary(self, output: Echoed) -> str:
        return f"echoed {output.echo}"


async def test_typed_output_splits_model_text_metadata_and_display() -> None:
    events: list[AgentEvent] = []
    tool_round = ToolRound([call("typed", "a"), call("echo", "b"), call("typed", None)])
    await scheduler(TypedEcho(), EchoTool()).run(tool_round, events.append)
    typed, text, invalid = tool_round.results()
    assert (typed.text, typed.metadata) == ("echo a (model only)", {"echo": "a"})
    assert (text.text, text.metadata) == ("b", None)
    called = [event.display for event in events if isinstance(event, ToolCalled)]
    assert called == [ToolDisplay(title="Typed", summary="a"), ToolDisplay(title="echo"), ToolDisplay(title="typed")]
    finished = [event.summary for event in events if isinstance(event, ToolFinished)]
    assert finished == ["echoed a", None, None]
    assert invalid.outcome == "retry"


def test_registry_describes_stored_messages() -> None:
    registry = ToolRegistry((TypedEcho(),))
    assert registry.describe_call(call("typed", "v")) == ToolDisplay(title="Typed", summary="v")
    assert registry.describe_call(call("typed", args='{"wrong": 1}')) == ToolDisplay(title="typed")
    assert registry.describe_call(call("typed", args="")) == ToolDisplay(title="typed")
    assert registry.describe_call(call("gone")) == ToolDisplay(title="gone")
    stored = Message.tool("c", "echo v ()", metadata={"echo": "v"})
    assert registry.describe_result("typed", stored) == "echoed v"
    # metadata 与当前输出类型不一致时不报错，只是没有摘要。
    assert registry.describe_result("typed", Message.tool("c", "x", metadata={"old": 1})) is None
    assert registry.describe_result("typed", Message.tool("c", "x", outcome="failed")) is None
    assert registry.describe_result("typed", Message.tool("c", "bad", outcome="retry")) is None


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
    assert part.outcome == "success" and accepted == TaskAccepted(task_id=accepted["task_id"]).model_dump()
    assert events[-1] == ToolFinished(result=part, summary=f"Running in background (task {accepted['task_id']})")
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
    tool_round = ToolRound([call("task_status", args='{"task_id": "theirs"}', call_id="s")])
    await ToolScheduler(ToolRegistry(BUILTIN_TOOLS), ToolContext("agent", tasks, FileReadState()), SteerQueue()).run(
        tool_round, lambda e: None
    )
    (part,) = tool_round.results()
    assert part.outcome == "failed"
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
    assert definition["type"] == "function" and definition["name"] == "read"
    assert set(definition["parameters"]["properties"]) == {"path", "limit"}


def test_tool_registry_select_accepts_single_use_iterator() -> None:
    registry = ToolRegistry((EchoTool(), TypedEcho()))
    selected = registry.select(name for name in ("echo",))
    assert selected.names() == ("echo",)


def test_skill_describe_result_with_defaults() -> None:
    from ello_agent.tools.builtin import SkillTool

    registry = ToolRegistry((SkillTool(),))
    msg = Message.tool("1", "Base directory...", metadata={"level": "project"})
    assert registry.describe_result("skill", msg) == "Loaded project skill"


async def test_gate_receives_normalized_arguments_and_skips_invalid_calls() -> None:
    import json

    class CoerceArgs(BaseModel):
        command: str
        timeout: int = 120

    class CoerceTool(Tool[CoerceArgs]):
        name = "coerce"
        description = "Coerce."
        args_type = CoerceArgs

        async def call(self, args: CoerceArgs, ctx: ToolContext) -> str:
            return f"{args.command}:{args.timeout}"

    seen: list[JsonObject] = []

    async def gate(incoming: JsonObject, ctx: ToolContext) -> Message | None:
        seen.append(incoming)
        return Message.tool(incoming["call_id"], "gated")

    raw_valid = call("coerce", call_id="ok", args='{ "command": "git push", "timeout": "30" }')
    raw_invalid = call("coerce", call_id="bad", args='{"timeout": "not-int"}')
    tool_round = ToolRound([raw_valid, raw_invalid])
    ctx = ToolContext("agent", TaskRegistry(), FileReadState())
    await ToolScheduler(ToolRegistry((CoerceTool(),)), ctx, SteerQueue(), gate=gate).run(tool_round, lambda event: None)
    ok_result, bad_result = tool_round.results()
    assert ok_result.text == "gated" and bad_result.outcome == "retry"
    assert len(seen) == 1
    assert json.loads(seen[0]["arguments"]) == {"command": "git push", "timeout": 30}
    # 未显式传入的默认字段不注入，且原始 call 不被原地修改。
    assert raw_valid["arguments"] == '{ "command": "git push", "timeout": "30" }'
    seen.clear()
    minimal = call("coerce", call_id="min", args='{"command": "echo hi"}')
    minimal_round = ToolRound([minimal])
    await ToolScheduler(ToolRegistry((CoerceTool(),)), ctx, SteerQueue(), gate=gate).run(
        minimal_round, lambda event: None
    )
    assert json.loads(seen[0]["arguments"]) == {"command": "echo hi"}
    # 带字段别名的工具（如 grep 的 -i/-A）经规范化后保留别名，可无损反序列化。
    seen.clear()
    grep_tool = next(t for t in BUILTIN_TOOLS if t.name == "grep")
    grep_call = call(
        "grep",
        call_id="g1",
        args='{"pattern": "needle", "output_mode": "content", "-i": true, "-A": "3"}',
    )
    grep_round = ToolRound([grep_call])
    await ToolScheduler(ToolRegistry((grep_tool,)), ctx, SteerQueue(), gate=gate).run(grep_round, lambda event: None)
    dumped = seen[0]["arguments"]
    assert json.loads(dumped) == {"pattern": "needle", "output_mode": "content", "-i": True, "-A": 3}
    reparsed = grep_tool.args_type.model_validate_json(dumped)
    assert reparsed.ignore_case is True and reparsed.after == 3
