"""bash_output 工具：读取后台 bash 命令的新输出，可先写入 stdin。"""

import asyncio
from pathlib import Path

from pydantic import BaseModel, Field

from ello_server.environment import Process
from ello_server.errors import ToolError

from ..base import Tool, ToolContext, ToolDisplay
from ._shell import new_output, shell_content
from ._tasks import owned_task

STDIN_TIMEOUT_SECONDS = 5


class BashOutputArgs(BaseModel):
    """bash_output 参数。"""

    task_id: str = Field(description="ID returned by bash with run_in_background")
    stdin: str | None = Field(
        default=None, description='Text written to the command\'s stdin before reading; include "\\n" to send a line'
    )
    close_stdin: bool = Field(default=False, description="Close stdin after writing, sending EOF")
    timeout: int = Field(default=0, ge=0, le=600, description="Seconds to wait for new output when there is none yet")


class ShellOutput(BaseModel):
    """一次读取的新输出（已截断，截断标记在文本中）与退出码；进程仍在运行时 exit_code 为 None。"""

    task_id: str
    output: str
    exit_code: int | None


class BashOutputTool(Tool[BashOutputArgs, ShellOutput]):
    """读取后台 bash 命令自上次读取以来的新输出。"""

    name = "bash_output"
    description = (
        "Read the new output of a background bash command (started with run_in_background) since the last read, "
        "optionally writing to its stdin first. The result ends with [running] or [exit code: N]; "
        "only the last 30000 characters of new output are shown. Use task_cancel to stop the command."
    )
    args_type = BashOutputArgs
    output_type = ShellOutput

    async def call(self, args: BashOutputArgs, ctx: ToolContext) -> ShellOutput:
        """按需写入并关闭 stdin，然后读取新输出并推进游标。"""
        task_id = owned_task(args.task_id, ctx)
        try:
            process = ctx.shells.process(task_id)
        except KeyError:
            raise ToolError(f"Task {task_id} is not a background bash command") from None
        if args.stdin is not None:
            await _write_stdin(process, args.stdin, task_id)
        if args.close_stdin:
            await process.close_stdin()
        output = await ctx.shells.read_new(task_id, timeout=args.timeout)
        return ShellOutput(task_id=task_id, output=new_output(output), exit_code=output.exit_code)

    def to_content(self, output: ShellOutput) -> str:
        """新输出（为空时为 `(no new output)`）加状态行。"""
        return shell_content(output.output, output.exit_code)

    def display(self, args: BashOutputArgs, cwd: Path | None) -> ToolDisplay:
        """任务 ID；写入 stdin 时加 ` · stdin`。"""
        return ToolDisplay(
            title="Bash output", summary=f"{args.task_id} · stdin" if args.stdin is not None else args.task_id
        )

    def result_summary(self, output: ShellOutput) -> str:
        """`running` 或退出码。"""
        return "running" if output.exit_code is None else f"exit code {output.exit_code}"


async def _write_stdin(process: Process, data: str, task_id: str) -> None:
    try:
        async with asyncio.timeout(STDIN_TIMEOUT_SECONDS):
            await process.write_stdin(data)
    except BrokenPipeError:
        raise ToolError(f"stdin of task {task_id} is closed") from None
    except TimeoutError:
        raise ToolError(
            f"Command did not accept stdin within {STDIN_TIMEOUT_SECONDS}s; part of the input may have been written"
        ) from None
