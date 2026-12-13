"""bash：输出格式、调用间无状态、空 stdin、截断、超时与取消终止进程组、参数越界。"""

import asyncio
import os
import sys
from pathlib import Path

import psutil
import pytest
from pydantic import ValidationError

from ello_agent.errors import ToolTimeoutError
from ello_agent.tools import ToolContext, ToolDisplay
from ello_agent.tools.builtin import BashArgs, BashTool
from tests.support import invoke, invoke_output, wait_pid_file

bash = BashTool()


def _win_spawn_grandchild_cmd() -> str:
    return (
        "$p = Start-Process -FilePath 'powershell.exe' -ArgumentList '-NoProfile','-Command','Start-Sleep','30' "
        "-PassThru -WindowStyle Hidden; "
        "[IO.File]::WriteAllText('child.pid', [string]$p.Id); $p.WaitForExit()"
    )


async def alive(pid: int) -> bool:
    """最多等待 5 秒，返回进程是否仍然存活。"""
    for _ in range(100):
        if sys.platform == "win32":
            if not psutil.pid_exists(pid):
                return False
        else:
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                return False
        await asyncio.sleep(0.05)
    return True


async def test_output_sections(ctx: ToolContext) -> None:
    if sys.platform == "win32":
        assert await invoke(
            bash, ctx, command='[Console]::Out.Write("out`n"); [Console]::Error.Write("err`n"); exit 1'
        ) == ("out\n[stderr]\nerr\n[exit code: 1]")
        assert await invoke(bash, ctx, command='[Console]::Out.Write("out`n")') == "out"
        assert await invoke(bash, ctx, command='[Console]::Error.Write("err`n")') == "[stderr]\nerr"
        assert await invoke(bash, ctx, command="exit 4") == "[exit code: 4]"
        assert await invoke(bash, ctx, command="exit 0") == "(no output)"
        return
    assert await invoke(bash, ctx, command="echo out; echo err >&2; exit 1") == ("out\n[stderr]\nerr\n[exit code: 1]")
    assert await invoke(bash, ctx, command="echo out") == "out"
    assert await invoke(bash, ctx, command="echo err >&2") == "[stderr]\nerr"
    assert await invoke(bash, ctx, command="exit 4") == "[exit code: 4]"
    assert await invoke(bash, ctx, command="true") == "(no output)"


@pytest.mark.skipif(sys.platform == "win32", reason="POSIX bash SessionShellState wrapper is POSIX-only")
async def test_each_call_is_a_fresh_shell_in_the_working_directory(ctx: ToolContext, tmp_path: Path) -> None:
    (tmp_path / "sub").mkdir()
    assert await invoke(bash, ctx, command="cd sub && export X=1 && pwd") == str(tmp_path / "sub")
    # RFC-1B P1-4: 会话级 SessionShellState 跨轮保持 cwd 与导出环境变量
    assert await invoke(bash, ctx, command="pwd; echo ${X:-unset}") == f"{tmp_path / 'sub'}\n1"


async def test_stdin_is_empty_and_pagers_disabled(ctx: ToolContext) -> None:
    if sys.platform == "win32":
        assert await invoke(bash, ctx, command='[Console]::Out.Write("$env:PAGER $env:GIT_PAGER")', timeout=5) == (
            "cat cat"
        )
        return
    assert await invoke(bash, ctx, command="cat; echo $PAGER $GIT_PAGER", timeout=5) == "cat cat"


async def test_output_is_truncated_per_stream(ctx: ToolContext) -> None:
    cmd = '[Console]::Out.Write("a" * 40000)' if sys.platform == "win32" else "head -c 40000 /dev/zero | tr '\\0' a"
    output = await invoke(bash, ctx, command=cmd)
    assert output == "a" * 15_000 + "\n[... 10000 bytes omitted ...]\n" + "a" * 15_000


async def test_timeout_kills_process_group(ctx: ToolContext, tmp_path: Path) -> None:
    cmd = _win_spawn_grandchild_cmd() if sys.platform == "win32" else "sleep 30 & echo $! > child.pid; wait"
    with pytest.raises(ToolTimeoutError, match="Command timed out after 1s"):
        await invoke(bash, ctx, command=cmd, timeout=1)
    assert not await alive(int((tmp_path / "child.pid").read_text()))


async def test_cancel_kills_process_group(ctx: ToolContext, tmp_path: Path) -> None:
    cmd = _win_spawn_grandchild_cmd() if sys.platform == "win32" else "sleep 30 & echo $! > child.pid; wait"
    task = asyncio.create_task(invoke(bash, ctx, command=cmd))
    pid = await wait_pid_file(tmp_path / "child.pid")
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert not await alive(pid)


@pytest.mark.parametrize("timeout", [0, 601])
def test_timeout_bounds_are_validated(timeout: int) -> None:
    with pytest.raises(ValidationError):
        BashTool.args_type.model_validate({"command": "true", "timeout": timeout})


async def test_output_keeps_streams_separate(ctx: ToolContext) -> None:
    cmd = (
        '[Console]::Out.Write("out`n"); [Console]::Error.Write("err`n"); exit 3'
        if sys.platform == "win32"
        else "echo out; echo err >&2; exit 3"
    )
    output = await invoke_output(bash, ctx, command=cmd)
    assert bash.metadata(output) == {"stdout": "out\n", "stderr": "err\n", "exit_code": 3}
    assert bash.result_summary(output) == "exit code 3"
    assert bash.display(BashArgs(command="pytest -q\n  -x"), None) == ToolDisplay(title="Bash", summary="pytest -q -x")
