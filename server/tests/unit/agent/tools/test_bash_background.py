"""后台 bash 与 bash_output：任务接受与完成通知、共享游标、stdin、截断、取消、下游失败与回放摘要。"""

import asyncio
import json
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any
from uuid import uuid4

import pytest
from pydantic_ai.messages import RetryPromptPart, ToolCallPart, ToolReturnPart

from ello_server.agent.queue import SteerQueue
from ello_server.agent.tasks import TaskRegistry, TaskStatus
from ello_server.agent.tools import (
    BUILTIN_TOOLS,
    AnyTool,
    FileReadState,
    ToolContext,
    ToolRegistry,
    ToolResultPart,
    ToolRound,
    ToolScheduler,
)
from ello_server.agent.tools.builtin import bash_output
from ello_server.environment import LocalEnvironment
from ello_server.errors import ErrorCode
from tests.support import EchoTool, marker_pids, wait_gone


class CountingRegistry(TaskRegistry):
    """记录 submit 次数的 TaskRegistry。"""

    def __init__(self) -> None:
        super().__init__()
        self.submitted = 0

    def submit(self, *args: Any, **kwargs: Any) -> Any:
        self.submitted += 1
        return super().submit(*args, **kwargs)


class BackgroundEcho(EchoTool):
    """不是 bash 的后台工具。"""

    name = "background_echo"
    execution_mode = "background"


class Harness:
    """经 ToolScheduler 执行模型给出的调用，与 Agent 中的路径相同。"""

    def __init__(self, ctx: ToolContext, *extra: AnyTool) -> None:
        self.ctx = ctx
        self.queue = SteerQueue()
        self.registry = ToolRegistry((*BUILTIN_TOOLS, *extra))
        self.scheduler = ToolScheduler(self.registry, ctx, self.queue)

    async def part(self, tool: str, **args: Any) -> ToolResultPart:
        tool_round = ToolRound([ToolCallPart(tool, json.dumps(args), "call")])
        await self.scheduler.run(tool_round, lambda event: None)
        (part,) = tool_round.results()
        return part

    async def content(self, tool: str, **args: Any) -> str:
        part = await self.part(tool, **args)
        assert isinstance(part, ToolReturnPart)
        return part.model_response_str()

    async def background(self, command: str) -> str:
        part = await self.part("bash", command=command, run_in_background=True)
        assert isinstance(part, ToolReturnPart) and part.metadata == part.content
        assert isinstance(part.content, dict) and part.content["status"] == "accepted"
        return part.content["task_id"]

    async def output_total(self, task_id: str, total: int) -> None:
        """等待进程已产生 total 个字符的输出（不推进游标）。"""
        process = self.ctx.shells.process(task_id)
        for _ in range(500):
            if (await process.read(0)).next_offset >= total:
                return
            await asyncio.sleep(0.01)
        raise AssertionError(f"task {task_id} did not produce {total} characters")

    def notices(self) -> list[str]:
        return [item.content for item in self.queue.drain_steer()]


@pytest.fixture
async def harness(ctx: ToolContext) -> AsyncIterator[Harness]:
    """测试结束时关闭 Environment，不留下后台进程。"""
    yield Harness(ctx)
    await ctx.env.aclose()


def failure(part: ToolResultPart) -> str:
    assert isinstance(part, ToolReturnPart) and part.outcome == "failed" and isinstance(part.content, dict)
    return part.content["message"]


async def test_background_exit_notifies_with_output_and_exit_code(harness: Harness) -> None:
    task_id = await harness.background("echo hi; exit 3")
    result = await harness.ctx.task_registry.wait(task_id)
    assert (result.status, result.content) == (TaskStatus.COMPLETED, "hi\n[exit code: 3]")
    assert harness.notices() == [f"Background task {task_id} completed: hi\n[exit code: 3]"]
    assert await harness.content("task_status", task_id=task_id) == json.dumps(
        {"task_id": task_id, "status": "completed"}, separators=(",", ":")
    )


async def test_bash_output_reads_increments_and_shares_the_cursor_with_the_notice(harness: Harness) -> None:
    task_id = await harness.background("echo a; read x; echo b; read y")
    assert await harness.content("bash_output", task_id=task_id, timeout=5) == "a\n[running]"
    assert await harness.content("bash_output", task_id=task_id, stdin="go\n", timeout=5) == "b\n[running]"
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[running]"
    await harness.content("bash_output", task_id=task_id, stdin="done\n")
    result = await harness.ctx.task_registry.wait(task_id)
    assert result.content == "[exit code: 0]"
    assert harness.notices() == [f"Background task {task_id} completed: [exit code: 0]"]
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[exit code: 0]"


async def test_bash_output_waits_until_exit(harness: Harness) -> None:
    task_id = await harness.background("echo a; sleep 0.3; echo b")
    assert (await harness.content("bash_output", task_id=task_id, timeout=5)).startswith("a\n")
    final = await harness.content("bash_output", task_id=task_id, timeout=5)
    while final.endswith("[running]"):
        final = await harness.content("bash_output", task_id=task_id, timeout=5)
    assert final.endswith("[exit code: 0]")
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[exit code: 0]"


async def test_stdin_line_and_close(harness: Harness) -> None:
    reader = await harness.background("read x; echo got:$x; read y")
    assert await harness.content("bash_output", task_id=reader, stdin="hi\n", timeout=5) == "got:hi\n[running]"

    cat = await harness.background("cat")
    await harness.content("bash_output", task_id=cat, close_stdin=True)
    assert (await harness.ctx.task_registry.wait(cat)).content == "[exit code: 0]"
    assert await harness.content("bash_output", task_id=cat, close_stdin=True) == "(no new output)\n[exit code: 0]"
    assert failure(await harness.part("bash_output", task_id=cat, stdin="x")) == f"stdin of task {cat} is closed"


async def test_new_output_keeps_the_tail_with_one_omission_marker(harness: Harness) -> None:
    task_id = await harness.background("head -c 100000 /dev/zero | tr '\\0' a; read x")
    await harness.output_total(task_id, 100_000)
    content = await harness.content("bash_output", task_id=task_id)
    assert content == "[... 70000 characters omitted ...]\n" + "a" * 30_000 + "\n[running]"

    dropped = await harness.background("head -c 1100000 /dev/zero | tr '\\0' b; read x")
    await harness.output_total(dropped, 1_100_000)
    content = await harness.content("bash_output", task_id=dropped)
    assert content.startswith("[... 1070000 characters omitted ...]\nbbb")


async def test_bash_output_timeout_returns_when_nothing_arrives(harness: Harness) -> None:
    task_id = await harness.background("sleep 100")
    loop = asyncio.get_running_loop()
    started = loop.time()
    assert await harness.content("bash_output", task_id=task_id, timeout=1) == "(no new output)\n[running]"
    assert 0.9 < loop.time() - started < 3


async def test_bash_output_rejects_foreign_unknown_and_non_shell_tasks(ctx: ToolContext) -> None:
    harness = Harness(ctx, BackgroundEcho())
    assert failure(await harness.part("bash_output", task_id="nope")) == "Task nope not found"

    async def theirs() -> str:
        return ""

    ctx.task_registry.submit(theirs, owner_agent_id="other", task_id="theirs")
    assert failure(await harness.part("bash_output", task_id="theirs")) == "Task theirs belongs to another agent"
    accepted = await harness.part("background_echo", value="x")
    assert isinstance(accepted, ToolReturnPart) and isinstance(accepted.content, dict)
    task_id = accepted.content["task_id"]
    assert failure(await harness.part("bash_output", task_id=task_id)) == (
        f"Task {task_id} is not a background bash command"
    )
    assert isinstance(await harness.part("bash_output", task_id=task_id, timeout=601), RetryPromptPart)
    assert isinstance(await harness.part("bash", command="true", timeout=0, run_in_background=True), RetryPromptPart)


async def test_stdin_that_is_never_read_times_out(harness: Harness, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(bash_output, "STDIN_TIMEOUT_SECONDS", 0.3)
    task_id = await harness.background("sleep 100")
    message = failure(await harness.part("bash_output", task_id=task_id, stdin="x" * 4_000_000))
    assert message == "Command did not accept stdin within 0.3s; part of the input may have been written"


async def test_cancelled_bash_output_keeps_the_cursor(harness: Harness) -> None:
    task_id = await harness.background("sleep 0.3; echo late; sleep 100")
    waiting = asyncio.create_task(harness.part("bash_output", task_id=task_id, timeout=60))
    await asyncio.sleep(0.05)
    waiting.cancel()
    with pytest.raises(asyncio.CancelledError):
        await waiting
    await harness.output_total(task_id, 5)
    assert await harness.content("bash_output", task_id=task_id) == "late\n[running]"


async def test_task_cancel_kills_the_whole_group(harness: Harness, tmp_path: Path) -> None:
    task_id = await harness.background("trap '' TERM; sleep 100 & echo $! > child.pid; wait")
    pid_file = tmp_path / "child.pid"
    async with asyncio.timeout(5):
        while not pid_file.exists() or not pid_file.read_text():
            await asyncio.sleep(0.02)
    assert "cancel_requested" in await harness.content("task_cancel", task_id=task_id)
    result = await harness.ctx.task_registry.wait(task_id)
    assert (result.status, result.content) == (TaskStatus.CANCELLED, None)
    assert harness.notices() == [f"Background task {task_id} cancelled"]
    await wait_gone(int(pid_file.read_text()))
    assert (await harness.ctx.shells.process(task_id).read()).exit_code == -9
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[exit code: -9]"


async def test_spawn_failure_is_a_tool_error_without_a_task(tmp_path: Path) -> None:
    environment = LocalEnvironment(tmp_path, env={"PATH": str(tmp_path / "empty")})
    registry = CountingRegistry()
    harness = Harness(ToolContext("agent", registry, FileReadState(), environment))
    message = failure(await harness.part("bash", command="true", run_in_background=True))
    assert message.startswith("Cannot start bash: ")
    assert registry.submitted == 0


async def test_background_bash_after_environment_close_is_a_tool_error(tmp_path: Path) -> None:
    environment = LocalEnvironment(tmp_path)
    await environment.aclose()
    registry = CountingRegistry()
    harness = Harness(ToolContext("agent", registry, FileReadState(), environment))
    message = failure(await harness.part("bash", command="true", run_in_background=True))
    assert message == "Cannot start bash: Environment is closed"
    assert registry.submitted == 0


async def test_cancelled_start_pairs_a_cancelled_result_and_leaves_no_process(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    loop = asyncio.get_running_loop()
    real_subprocess_exec = loop.subprocess_exec
    entered = asyncio.Event()

    async def subprocess_exec(*args: Any, **kwargs: Any) -> Any:
        # fork 在 subprocess_exec 的第一步同步发生，随后等待管道连接；测试在这时取消。
        entered.set()
        return await real_subprocess_exec(*args, **kwargs)

    monkeypatch.setattr(loop, "subprocess_exec", subprocess_exec)
    registry = CountingRegistry()
    harness = Harness(ToolContext("agent", registry, FileReadState(), LocalEnvironment(tmp_path)))
    marker = f"ello-start-{uuid4().hex}"
    command = json.dumps({"command": f"exec -a {marker} sleep 100", "run_in_background": True})
    tool_round = ToolRound([ToolCallPart("bash", command, "c")])
    running = asyncio.create_task(harness.scheduler.run(tool_round, lambda event: None))
    await entered.wait()
    running.cancel()
    with pytest.raises(asyncio.CancelledError):
        await running
    (part,) = tool_round.results()
    assert isinstance(part, ToolReturnPart) and part.outcome == "failed"
    assert isinstance(part.content, dict) and part.content["code"] == ErrorCode.RUN_CANCELLED.value
    assert registry.submitted == 0
    await asyncio.sleep(0.3)  # 漏掉的 bash 到这时已经 exec 成 marker
    assert marker_pids(marker) == []


async def test_display_and_replayed_summaries(harness: Harness) -> None:
    registry = harness.registry
    call = ToolCallPart("bash", json.dumps({"command": "npm run\n dev", "run_in_background": True}), "c")
    assert registry.describe_call(call).summary == "npm run dev · background"
    background = await harness.part("bash", command="sleep 100", run_in_background=True)
    assert isinstance(background, ToolReturnPart) and isinstance(background.content, dict)
    task_id = background.content["task_id"]
    assert registry.describe_result(background) == f"Running in background (task {task_id})"
    assert registry.describe_result(await harness.part("bash", command="exit 2")) == "exit code 2"
    assert registry.describe_result(await harness.part("bash_output", task_id=task_id)) == "running"
    output_call = ToolCallPart("bash_output", json.dumps({"task_id": task_id, "stdin": "y\n"}), "c")
    assert registry.describe_call(output_call).summary == f"{task_id} · stdin"
