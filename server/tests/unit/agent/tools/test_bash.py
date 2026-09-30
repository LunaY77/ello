"""bash：输出格式、调用间无状态、空 stdin、截断、超时与取消终止进程组、参数越界。"""

import asyncio
import os
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello_server.agent.tools import ToolContext, ToolDisplay
from ello_server.agent.tools.builtin import BashArgs, BashTool
from ello_server.errors import ToolTimeoutError
from tests.support import invoke, invoke_output

bash = BashTool()


async def alive(pid: int) -> bool:
    """最多等待 5 秒，返回进程是否仍然存活。"""
    for _ in range(100):
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return False
        await asyncio.sleep(0.05)
    return True


async def test_output_sections(ctx: ToolContext) -> None:
    assert await invoke(bash, ctx, command="echo out; echo err >&2; exit 1") == ("out\n[stderr]\nerr\n[exit code: 1]")
    assert await invoke(bash, ctx, command="echo out") == "out"
    assert await invoke(bash, ctx, command="echo err >&2") == "[stderr]\nerr"
    assert await invoke(bash, ctx, command="exit 4") == "[exit code: 4]"
    assert await invoke(bash, ctx, command="true") == "(no output)"


async def test_each_call_is_a_fresh_shell_in_the_working_directory(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "sub").mkdir()
    assert await invoke(bash, ctx, command="cd sub && export X=1 && pwd") == str(tmp_path / "sub")
    assert await invoke(bash, ctx, command="pwd; echo ${X:-unset}") == f"{tmp_path}\nunset"


async def test_stdin_is_empty_and_pagers_disabled(ctx: ToolContext) -> None:
    assert await invoke(bash, ctx, command="cat; echo $PAGER $GIT_PAGER", timeout=5) == "cat cat"


async def test_output_is_truncated_per_stream(ctx: ToolContext) -> None:
    output = await invoke(bash, ctx, command="head -c 40000 /dev/zero | tr '\\0' a")
    assert output == "a" * 15_000 + "\n[... 10000 bytes omitted ...]\n" + "a" * 15_000


async def test_timeout_kills_process_group(ctx: ToolContext, tmp_path: Path) -> None:
    with pytest.raises(ToolTimeoutError, match="Command timed out after 1s"):
        await invoke(bash, ctx, command="sleep 30 & echo $! > child.pid; wait", timeout=1)
    assert not await alive(int((tmp_path / "child.pid").read_text()))


async def test_cancel_kills_process_group(ctx: ToolContext, tmp_path: Path) -> None:
    task = asyncio.create_task(invoke(bash, ctx, command="sleep 30 & echo $! > child.pid; wait"))
    pid_file = tmp_path / "child.pid"
    while not pid_file.exists() or not pid_file.read_text():
        await asyncio.sleep(0.02)
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert not await alive(int(pid_file.read_text()))


@pytest.mark.parametrize("timeout", [0, 601])
def test_timeout_bounds_are_validated(timeout: int) -> None:
    with pytest.raises(ValidationError):
        BashTool.args_type.model_validate({"command": "true", "timeout": timeout})


async def test_output_keeps_streams_separate(ctx: ToolContext) -> None:
    output = await invoke_output(bash, ctx, command="echo out; echo err >&2; exit 3")
    assert bash.metadata(output) == {"stdout": "out\n", "stderr": "err\n", "exit_code": 3}
    assert bash.result_summary(output) == "exit code 3"
    assert bash.display(BashArgs(command="pytest -q\n  -x"), None) == ToolDisplay(title="Bash", summary="pytest -q -x")
