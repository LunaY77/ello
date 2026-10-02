"""Agent 公共 API 的端到端行为：ReAct 闭环、交付边界、重试、预算、取消与错误。"""

import asyncio
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from pydantic_ai.exceptions import ModelHTTPError
from pydantic_ai.messages import (
    ModelMessage,
    ModelRequest,
    ModelResponse,
    RetryPromptPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls

from ello_server.agent.events import (
    AgentEvent,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    ToolCalled,
    ToolFinished,
)
from ello_server.agent.tools import Tool, ToolContext
from ello_server.environment import LocalEnvironment
from ello_server.errors import ElloError, ErrorCode, RunBusyError
from ello_server.models import RetryPolicy
from tests.support import EchoArgs, EchoTool, make_agent, tool_call

type Chunk = str | DeltaToolCalls


def parts(messages: list[ModelMessage] | tuple[ModelMessage, ...]) -> list[object]:
    """展开消息中的全部 parts。"""
    return [part for message in messages for part in message.parts]


def user_texts(messages: list[ModelMessage] | tuple[ModelMessage, ...]) -> list[str]:
    """历史中的用户文本。"""
    return [str(part.content) for part in parts(messages) if isinstance(part, UserPromptPart)]


def assert_paired(history: tuple[ModelMessage, ...]) -> None:
    """每个 ToolCallPart 都有配对结果。"""
    calls = {part.tool_call_id for part in parts(history) if isinstance(part, ToolCallPart)}
    results = {part.tool_call_id for part in parts(history) if isinstance(part, (ToolReturnPart, RetryPromptPart))}
    assert calls == results


async def test_tool_loop_streams_events_and_run_matches_stream() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        if not any(isinstance(part, ToolReturnPart) for part in parts(messages)):
            yield tool_call("echo", '{"value": "hi"}')
        else:
            yield "echo said "
            yield "hi"

    agent = make_agent(model, EchoTool(), prompt="be brief")
    events = [event async for event in agent.stream("start")]

    assert isinstance(events[0], RunStarted)
    assert [event.sequence for event in events] == list(range(1, len(events) + 1))
    assert len({event.run_id for event in events}) == 1
    kinds = [type(event) for event in events]
    assert kinds.index(ToolCalled) < kinds.index(ToolFinished) < len(kinds) - 1
    assert any(isinstance(event, ModelStream) for event in events)
    terminal = events[-1]
    assert isinstance(terminal, RunCompleted)
    assert (terminal.result.output, terminal.result.turns, terminal.result.usage.requests) == ("echo said hi", 2, 2)
    assert terminal.result.usage.tool_calls == 1

    result = await agent.run("again")
    assert (result.output, result.turns) == ("echo said hi", 1)
    assert_paired(agent.context.history)


async def test_max_turns_minus_one_is_unlimited() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        count = sum(isinstance(part, ToolReturnPart) for part in parts(messages))
        yield tool_call("echo", '{"value": "x"}', f"c{count}") if count < 30 else "done"

    result = await make_agent(model, EchoTool()).run("loop")
    assert result.turns == 31


async def test_max_turns_limit_ends_run_with_paired_history() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield tool_call("echo", '{"value": "x"}', f"c{len(messages)}")

    agent = make_agent(model, EchoTool(), max_turns=2)
    events = [event async for event in agent.stream("loop")]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.RUN_LIMIT
    assert_paired(agent.context.history)


async def test_repeated_invalid_tool_calls_exhaust_retries() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield tool_call("echo", "{}", f"c{len(messages)}")

    agent = make_agent(model, EchoTool())
    events = [event async for event in agent.stream("go")]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.TOOL_RETRY_EXHAUSTED
    assert sum(isinstance(event, ToolFinished) for event in events) == 4


async def test_steer_waits_for_blocking_tool_and_follow_up_waits_for_run_end() -> None:
    entered, release = asyncio.Event(), asyncio.Event()

    class Slow(Tool[EchoArgs]):
        name = "slow"
        description = "Slow tool."
        args_type = EchoArgs

        async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
            entered.set()
            await release.wait()
            return "slow done"

    seen: list[list[str]] = []

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        seen.append(user_texts(messages))
        if len(seen) == 1:
            yield tool_call("slow", '{"value": "x"}')
        else:
            history = parts(messages)
            result_at = next(i for i, p in enumerate(history) if isinstance(p, ToolReturnPart))
            steer_at = next(i for i, p in enumerate(history) if isinstance(p, UserPromptPart) and p.content == "steer")
            assert result_at < steer_at
            yield "done"

    agent = make_agent(model, Slow())
    running = asyncio.create_task(agent.run("start"))
    await entered.wait()
    await agent.steer("steer")
    await agent.follow_up("follow")
    release.set()
    await running

    assert seen == [["start"], ["start", "steer"]]
    assert "follow" not in user_texts(agent.context.history)
    assert [item.content for item in (await agent.queue_state()).pending] == ["follow"]
    await agent.run(None)  # follow_up 是下一轮运行的首批
    assert seen[-1] == ["start", "steer", "follow"]


async def test_steer_after_final_answer_triggers_another_request() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        if user_texts(messages) == ["start"]:
            await agent.steer("more")
            yield "first"
        else:
            yield "second"

    agent = make_agent(model)
    result = await agent.run("start")
    assert (result.output, result.turns) == ("second", 2)


async def test_background_task_result_returns_to_next_request() -> None:
    class Background(Tool[EchoArgs]):
        name = "background"
        description = "Start background work."
        args_type = EchoArgs
        execution_mode = "background"

        async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
            return f"background {args.value}"

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        returns = [part for part in parts(messages) if isinstance(part, ToolReturnPart)]
        if not returns:
            yield tool_call("background", '{"value": "done"}', "start")
        elif len(returns) == 1:
            task_id = returns[0].content["task_id"]  # type: ignore[index]
            yield tool_call("task_wait", f'{{"task_id": "{task_id}"}}', "wait")
        else:
            assert returns[1].metadata["content"] == "background done"  # type: ignore[index]
            assert any("background done" in text for text in user_texts(messages))
            yield "completed"

    result = await make_agent(model, Background(), tools=("background", "task_wait")).run("go")
    assert (result.output, result.turns) == ("completed", 3)


async def test_transient_model_failure_is_retried_with_event() -> None:
    attempts = 0

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        nonlocal attempts
        attempts += 1
        yield "partial"
        if attempts == 1:
            raise ModelHTTPError(503, "test")
        yield " ok"

    agent = make_agent(model, retry=RetryPolicy(max_delay_ms=1))
    events = [event async for event in agent.stream("go")]
    retrying = [event for event in events if isinstance(event, ModelRetrying)]
    assert len(retrying) == 1 and retrying[0].attempt == 1
    assert isinstance(events[-1], RunCompleted) and events[-1].result.output == "partial ok"
    responses = [message for message in agent.context.history if isinstance(message, ModelResponse)]
    assert len(responses) == 1


@pytest.mark.parametrize(
    ("error", "code"),
    [
        (ModelHTTPError(401, "test", "private"), ErrorCode.MODEL_AUTH_ERROR),
        (RuntimeError("private"), ErrorCode.SYSTEM_ERROR),
    ],
)
async def test_failures_are_safe_and_leave_no_partial_response(error: Exception, code: ErrorCode) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield "partial"
        raise error

    agent = make_agent(model)
    events = [event async for event in agent.stream("go")]
    terminal = events[-1]
    assert isinstance(terminal, RunFailed) and terminal.error.code == code
    assert "private" not in terminal.error.message
    assert len(agent.context.history) == 1
    with pytest.raises(type(terminal.error)):
        await agent.run("again")


@pytest.mark.parametrize("timeout", [False, True])
async def test_cancel_and_timeout_are_distinct(timeout: bool) -> None:
    entered = asyncio.Event()

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        entered.set()
        await asyncio.Event().wait()
        yield "never"

    agent = make_agent(model, max_runtime=0.05 if timeout else -1)
    running = asyncio.create_task(agent.run("go"))
    await entered.wait()
    if not timeout:
        await agent.cancel()
    with pytest.raises(ElloError) as raised:
        await running
    assert raised.value.code == (ErrorCode.RUN_TIMEOUT if timeout else ErrorCode.RUN_CANCELLED)


async def test_cancel_during_tool_pairs_the_call() -> None:
    entered = asyncio.Event()

    class Hang(Tool[EchoArgs]):
        name = "hang"
        description = "Never finishes."
        args_type = EchoArgs

        async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
            entered.set()
            await asyncio.Event().wait()
            return "never"

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield tool_call("hang", '{"value": "x"}')

    agent = make_agent(model, Hang())
    events: list[AgentEvent] = []

    async def consume() -> None:
        async for event in agent.stream("go"):
            events.append(event)

    running = asyncio.create_task(consume())
    await entered.wait()
    await agent.cancel()
    await running
    assert isinstance(events[-1], RunCancelled)
    assert_paired(agent.context.history)


async def test_closing_stream_early_cancels_run_and_frees_agent() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield "a"
        await asyncio.Event().wait()
        yield "never"

    agent = make_agent(model)
    stream = agent.stream("go")
    async for event in stream:
        if isinstance(event, ModelStream):
            break
    await stream.aclose()  # type: ignore[attr-defined]
    assert len(agent.context.history) == 1
    assert agent._active is None


async def test_concurrent_run_is_busy() -> None:
    entered, release = asyncio.Event(), asyncio.Event()

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        entered.set()
        await release.wait()
        yield "done"

    agent = make_agent(model)
    running = asyncio.create_task(agent.run("first"))
    await entered.wait()
    with pytest.raises(RunBusyError):
        await agent.run("second")
    release.set()
    assert (await running).output == "done"


async def test_queued_inputs_are_delivered_with_the_run_input_in_one_request() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield ",".join(user_texts(messages))

    agent = make_agent(model)
    await agent.follow_up("earlier", "f1")
    await agent.steer("also", "s1")
    assert (await agent.run("now")).output == "now,earlier,also"
    [request] = [m for m in agent.context.history if isinstance(m, ModelRequest)]
    assert [part.content for part in request.parts] == ["now", "earlier", "also"]
    assert request.metadata == {"input_ids": ["f1", "s1"]}


async def test_run_without_input_starts_from_the_queue() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield ",".join(user_texts(messages))

    agent = make_agent(model)
    with pytest.raises(ValueError, match="queue is empty"):
        await agent.run(None)
    assert agent.context.history == ()
    await agent.follow_up("queued", "f1")
    assert (await agent.run(None)).output == "queued"


async def test_steer_during_a_run_is_one_request_with_its_ids() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        if user_texts(messages) == ["start"]:
            await agent.steer("a", "s1")
            await agent.steer("b", "s2")
            yield tool_call("echo", '{"value": "x"}')
        else:
            yield "done"

    agent = make_agent(model, EchoTool())
    await agent.run("start")
    steer = agent.context.history[-2]
    assert isinstance(steer, ModelRequest) and steer.metadata == {"input_ids": ["s1", "s2"]}
    assert [part.content for part in steer.parts if isinstance(part, UserPromptPart)] == ["a", "b"]


async def test_shell_output_waits_for_the_tool_round_and_leftovers_land_at_run_end() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        texts = user_texts(messages)
        if texts == ["start"]:
            agent.shell_output("$ ls\n[exit code: 0]", item_id="shell:1", command="ls", exit_code=0)
            yield tool_call("echo", '{"value": "x"}')
        elif len(texts) == 2:
            agent.shell_output("$ pwd\n[exit code: 0]", item_id="shell:2", command="pwd", exit_code=0)
            yield "done"
        else:
            raise AssertionError(texts)

    agent = make_agent(model, EchoTool())
    result = await agent.run("start")
    assert result.turns == 2  # 收尾时的 shell 输出不引起新的模型请求
    *_, results, delivered, response, leftover = agent.context.history
    assert isinstance(response, ModelResponse)
    # 先追加工具的配对结果，再在请求边界交付 shell 输出
    assert isinstance(results, ModelRequest) and isinstance(results.parts[0], ToolReturnPart)
    assert isinstance(delivered, ModelRequest)
    assert delivered.metadata == {"input_ids": ["shell:1"], "shell": {"shell:1": {"command": "ls", "exit_code": 0}}}
    assert isinstance(leftover, ModelRequest) and leftover.metadata is not None
    assert leftover.metadata["input_ids"] == ["shell:2"]


async def test_withdraw_inputs_keeps_task_completions_and_append_requires_idle() -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        yield "ok"

    agent = make_agent(model)
    await agent.steer("s", "a")
    agent.queue.task_completion("job", "job done")
    assert [item.content for item in agent.withdraw_inputs()] == ["s"]
    agent.append(ModelRequest(parts=[UserPromptPart("$ ls")]))
    assert user_texts(agent.context.history) == ["$ ls"]
    with pytest.raises(ValueError, match="user prompt"):
        agent.append(ModelRequest(parts=[ToolReturnPart("x", "y", "c")]))
    await agent.run(None)
    assert user_texts(agent.context.history)[-1] == "job done"


class CwdTool(Tool[EchoArgs]):
    """返回 ToolContext 中执行环境的目录。"""

    name = "cwd"
    description = "Return the working directory."
    args_type = EchoArgs

    async def call(self, args: EchoArgs, ctx: ToolContext) -> str:
        """执行环境的目录；没有执行环境时为 none。"""
        return str(ctx.environment.cwd) if ctx.environment else "none"


async def test_session_environment_reaches_tools(tmp_path: Path) -> None:
    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
        results = [part for part in parts(messages) if isinstance(part, ToolReturnPart)]
        yield str(results[-1].content) if results else tool_call("cwd", '{"value": ""}')

    with_env = make_agent(model, CwdTool(), environment=LocalEnvironment(tmp_path))
    assert (await with_env.run("where")).output == str(tmp_path)
    assert (await make_agent(model, CwdTool()).run("where")).output == "none"
