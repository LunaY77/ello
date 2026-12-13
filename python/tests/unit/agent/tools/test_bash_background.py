"""后台 bash 与 bash_output：任务接受与完成通知、共享游标、stdin、截断、取消、下游失败与回放摘要。"""

import asyncio
import json
import sys
from collections.abc import AsyncIterator
from pathlib import Path
from typing import Any
from uuid import uuid4

import pytest

from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ErrorCode
from ello_agent.messages import Message
from ello_agent.queue import SteerQueue
from ello_agent.tasks import TaskRegistry, TaskStatus
from ello_agent.tools import (
    BUILTIN_TOOLS,
    AnyTool,
    FileReadState,
    ToolContext,
    ToolRegistry,
    ToolRound,
    ToolScheduler,
)
from ello_agent.tools.builtin import bash_output
from tests.support import EchoTool, call_of, delay_pipe_connection, kill_markers, wait_gone, wait_marker, wait_pid_file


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

    async def part(self, tool: str, **args: Any) -> Message:
        tool_round = ToolRound([call_of(tool, args)])
        await self.scheduler.run(tool_round, lambda event: None)
        (part,) = tool_round.results()
        return part

    async def content(self, tool: str, **args: Any) -> str:
        part = await self.part(tool, **args)
        assert part.outcome != "retry"
        return part.text

    async def background(self, command: str) -> str:
        part = await self.part("bash", command=command, run_in_background=True)
        assert isinstance(part.metadata, dict) and part.metadata == json.loads(part.text)
        assert part.metadata["status"] == "accepted"
        return str(part.metadata["task_id"])

    async def output_total(self, task_id: str, total: int) -> None:
        """等待进程已产生 total 个字符的输出（不推进游标）。"""
        process = self.ctx.shells.process(task_id)
        for _ in range(500):
            if (await process.read(0)).next_offset >= total:
                return
            await asyncio.sleep(0.01)
        raise AssertionError(f"task {task_id} did not produce {total} characters")

    def notices(self) -> list[str]:
        return [str(item.content) for item in self.queue.drain_steer()]  # 任务完成通知总是文本


@pytest.fixture
async def harness(ctx: ToolContext) -> AsyncIterator[Harness]:
    """测试结束时关闭 Environment，不留下后台进程。"""
    yield Harness(ctx)
    await ctx.env.aclose()


def failure(part: Message) -> str:
    assert part.outcome == "failed" and isinstance(part.metadata, dict)
    return str(part.metadata["message"])


def _win_py(code: str) -> str:
    """在 Windows PowerShell 中以当前测试 Python 执行内联片段并输出精确 LF 字节。"""
    py = sys.executable.replace("'", "''")
    escaped = code.replace("'", "''")
    return f"& '{py}' -u -c '{escaped}'; exit $LASTEXITCODE"


async def test_background_exit_notifies_with_output_and_exit_code(harness: Harness) -> None:
    cmd = '[Console]::Out.Write("hi`n"); exit 3' if sys.platform == "win32" else "echo hi; exit 3"
    task_id = await harness.background(cmd)
    result = await harness.ctx.task_registry.wait(task_id)
    assert (result.status, result.content) == (TaskStatus.COMPLETED, "hi\n[exit code: 3]")
    assert harness.notices() == [f"Background task {task_id} completed: hi\n[exit code: 3]"]
    assert await harness.content("task_status", task_id=task_id) == json.dumps(
        {"task_id": task_id, "status": "completed"}, separators=(",", ":")
    )


async def test_bash_output_reads_increments_and_shares_the_cursor_with_the_notice(harness: Harness) -> None:
    cmd = (
        _win_py(
            "import os, sys; os.write(1, b'a\\n'); sys.stdin.readline(); os.write(1, b'b\\n'); sys.stdin.readline()"
        )
        if sys.platform == "win32"
        else "echo a; read x; echo b; read y"
    )
    task_id = await harness.background(cmd)
    assert await harness.content("bash_output", task_id=task_id, timeout=5) == "a\n[running]"
    assert await harness.content("bash_output", task_id=task_id, stdin="go\n", timeout=5) == "b\n[running]"
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[running]"
    await harness.content("bash_output", task_id=task_id, stdin="done\n")
    result = await harness.ctx.task_registry.wait(task_id)
    assert result.content == "[exit code: 0]"
    assert harness.notices() == [f"Background task {task_id} completed: [exit code: 0]"]
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[exit code: 0]"


async def test_bash_output_waits_until_exit(harness: Harness) -> None:
    cmd = (
        '[Console]::Out.Write("a`n"); Start-Sleep -Milliseconds 300; [Console]::Out.Write("b`n")'
        if sys.platform == "win32"
        else "echo a; sleep 0.3; echo b"
    )
    task_id = await harness.background(cmd)
    assert (await harness.content("bash_output", task_id=task_id, timeout=5)).startswith("a\n")
    final = await harness.content("bash_output", task_id=task_id, timeout=5)
    while final.endswith("[running]"):
        final = await harness.content("bash_output", task_id=task_id, timeout=5)
    assert final.endswith("[exit code: 0]")
    assert await harness.content("bash_output", task_id=task_id) == "(no new output)\n[exit code: 0]"


async def test_stdin_line_and_close(harness: Harness) -> None:
    reader_cmd = (
        _win_py(
            "import os, sys; line = sys.stdin.readline().rstrip('\\r\\n'); "
            "os.write(1, f'got:{line}\\n'.encode()); sys.stdin.readline()"
        )
        if sys.platform == "win32"
        else "read x; echo got:$x; read y"
    )
    reader = await harness.background(reader_cmd)
    assert await harness.content("bash_output", task_id=reader, stdin="hi\n", timeout=5) == "got:hi\n[running]"

    cat_cmd = _win_py("import sys; sys.stdin.read()") if sys.platform == "win32" else "cat"
    cat = await harness.background(cat_cmd)
    await harness.content("bash_output", task_id=cat, close_stdin=True)
    assert (await harness.ctx.task_registry.wait(cat)).content == "[exit code: 0]"
    assert await harness.content("bash_output", task_id=cat, close_stdin=True) == "(no new output)\n[exit code: 0]"
    assert failure(await harness.part("bash_output", task_id=cat, stdin="x")) == f"stdin of task {cat} is closed"


async def test_new_output_keeps_the_tail_with_one_omission_marker(harness: Harness) -> None:
    cmd_a = (
        _win_py("import os, sys; os.write(1, b'a' * 100000); sys.stdin.readline()")
        if sys.platform == "win32"
        else "head -c 100000 /dev/zero | tr '\\0' a; read x"
    )
    task_id = await harness.background(cmd_a)
    await harness.output_total(task_id, 100_000)
    content = await harness.content("bash_output", task_id=task_id)
    assert content == "[... 70000 characters omitted ...]\n" + "a" * 30_000 + "\n[running]"

    cmd_b = (
        _win_py("import os, sys; os.write(1, b'b' * 1100000); sys.stdin.readline()")
        if sys.platform == "win32"
        else "head -c 1100000 /dev/zero | tr '\\0' b; read x"
    )
    dropped = await harness.background(cmd_b)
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
    assert isinstance(accepted.metadata, dict)
    task_id = accepted.metadata["task_id"]
    assert failure(await harness.part("bash_output", task_id=task_id)) == (
        f"Task {task_id} is not a background bash command"
    )
    assert (await harness.part("bash_output", task_id=task_id, timeout=601)).outcome == "retry"
    assert (await harness.part("bash", command="true", timeout=0, run_in_background=True)).outcome == "retry"


async def test_stdin_that_is_never_read_times_out(harness: Harness, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(bash_output, "STDIN_TIMEOUT_SECONDS", 0.3)
    task_id = await harness.background("sleep 100")
    message = failure(await harness.part("bash_output", task_id=task_id, stdin="x" * 4_000_000))
    assert message == "Command did not accept stdin within 0.3s; part of the input may have been written"


async def test_cancelled_bash_output_keeps_the_cursor(harness: Harness) -> None:
    cmd = (
        'Start-Sleep -Milliseconds 300; [Console]::Out.Write("late`n"); Start-Sleep 100'
        if sys.platform == "win32"
        else "sleep 0.3; echo late; sleep 100"
    )
    task_id = await harness.background(cmd)
    waiting = asyncio.create_task(harness.part("bash_output", task_id=task_id, timeout=60))
    await asyncio.sleep(0.05)
    waiting.cancel()
    with pytest.raises(asyncio.CancelledError):
        await waiting
    await harness.output_total(task_id, 5)
    assert await harness.content("bash_output", task_id=task_id) == "late\n[running]"


async def test_task_cancel_kills_the_whole_group(harness: Harness, tmp_path: Path) -> None:
    if sys.platform == "win32":
        cmd = (
            "$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-Command','Start-Sleep','100' "
            "-PassThru -WindowStyle Hidden; "
            "[IO.File]::WriteAllText('child.pid', [string]$p.Id); $p.WaitForExit()"
        )
    else:
        cmd = "trap '' TERM; sleep 100 & echo $! > child.pid; wait"
    task_id = await harness.background(cmd)
    pid = await wait_pid_file(tmp_path / "child.pid")
    assert "cancel_requested" in await harness.content("task_cancel", task_id=task_id)
    result = await harness.ctx.task_registry.wait(task_id)
    assert (result.status, result.content) == (TaskStatus.CANCELLED, None)
    assert harness.notices() == [f"Background task {task_id} cancelled"]
    await wait_gone(pid)
    exit_code = (await harness.ctx.shells.process(task_id).read()).exit_code
    if sys.platform == "win32":
        assert exit_code is not None and exit_code != 0
        assert await harness.content("bash_output", task_id=task_id) == f"(no new output)\n[exit code: {exit_code}]"
    else:
        assert exit_code == -9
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


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX exec -a process marker has no native Windows equivalent")
async def test_cancelled_start_pairs_a_cancelled_result_and_leaves_no_process(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    main, child = f"ello-start-{uuid4().hex}", f"ello-child-{uuid4().hex}"
    delay_pipe_connection(monkeypatch, 1.0)
    registry = CountingRegistry()
    harness = Harness(ToolContext("agent", registry, FileReadState(), LocalEnvironment(tmp_path)))
    command = f"(exec -a {child} sleep 100) & exec -a {main} sleep 100"
    tool_round = ToolRound([call_of("bash", {"command": command, "run_in_background": True}, "c")])
    running = asyncio.create_task(harness.scheduler.run(tool_round, lambda event: None))
    try:
        pids = [await wait_marker(main), await wait_marker(child)]
        running.cancel()
        with pytest.raises(asyncio.CancelledError):
            await running
        (part,) = tool_round.results()
        assert part.outcome == "failed"
        assert isinstance(part.metadata, dict) and part.metadata["code"] == ErrorCode.RUN_CANCELLED.value
        assert registry.submitted == 0
        for pid in pids:
            await wait_gone(pid)
    finally:
        kill_markers(main, child)


async def test_display_and_replayed_summaries(harness: Harness) -> None:
    registry = harness.registry
    call = call_of("bash", {"command": "npm run\n dev", "run_in_background": True}, "c")
    assert registry.describe_call(call).summary == "npm run dev · background"
    background = await harness.part("bash", command="sleep 100", run_in_background=True)
    assert isinstance(background.metadata, dict)
    task_id = background.metadata["task_id"]
    assert registry.describe_result("bash", background) == f"Running in background (task {task_id})"
    assert registry.describe_result("bash", await harness.part("bash", command="exit 2")) == "exit code 2"
    assert registry.describe_result("bash_output", await harness.part("bash_output", task_id=task_id)) == "running"
    output_call = call_of("bash_output", {"task_id": task_id, "stdin": "y\n"}, "c")
    assert registry.describe_call(output_call).summary == f"{task_id} · stdin"


async def test_background_bash_cancelled_before_start_kills_process(harness: Harness, tmp_path: Path) -> None:
    task_id = await harness.background("sleep 100")
    harness.ctx.task_registry.cancel(task_id)
    result = await harness.ctx.task_registry.wait(task_id)
    assert result.status == TaskStatus.CANCELLED
    await asyncio.wait_for(harness.ctx.shells.process(task_id).wait(), timeout=5)
    exit_code = (await harness.ctx.shells.process(task_id).read()).exit_code
    if sys.platform == "win32":
        assert exit_code is not None and exit_code != 0
    else:
        assert exit_code == -15
