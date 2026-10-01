"""bash 工具：在执行目录运行一条 shell 命令，或在后台运行并立即返回任务 ID。"""

import asyncio
from pathlib import Path

from pydantic import BaseModel, Field

from ello_server.agent.tasks import TaskExecutor
from ello_server.errors import ToolError, ToolTimeoutError

from ..base import Tool, ToolContext, ToolDisplay
from ._shell import completion_content

MAX_OUTPUT_BYTES = 30_000
_ENVS = {"PAGER": "cat", "GIT_PAGER": "cat"}


class BashArgs(BaseModel):
    """bash 参数。"""

    command: str = Field(description="Shell command, run with `bash -c` in the working directory")
    timeout: int = Field(default=120, ge=1, le=600, description="Timeout in seconds")
    run_in_background: bool = Field(
        default=False,
        description="Run the command in the background and return a task_id; use bash_output to read its output",
    )


class BashOutput(BaseModel):
    """命令的两路输出（已按 MAX_OUTPUT_BYTES 截断，截断标记在文本中）与退出码。"""

    stdout: str
    stderr: str
    exit_code: int


class BashTool(Tool[BashArgs, BashOutput]):
    """运行 shell 命令并返回输出和退出码；`run_in_background` 时作为后台任务运行。"""

    name = "bash"
    description = (
        "Run a shell command with `bash -c` in the working directory and return stdout, stderr and the exit code. "
        "Each call starts a fresh shell: `cd`, `export` and shell variables do not persist between calls. "
        "stdin is empty, so interactive commands get EOF. "
        "Output is truncated to the first and last 15 KB of each stream. "
        "Set run_in_background to start long-running commands such as dev servers or watchers: the call returns "
        "a task_id immediately, you are notified when the command exits, bash_output reads new output and writes "
        "stdin, and task_cancel stops it. Do not append `&` to background commands. "
        "Prefer read, edit, write, glob and grep for file operations."
    )
    args_type = BashArgs
    output_type = BashOutput

    async def start(self, args: BashArgs, ctx: ToolContext, task_id: str) -> TaskExecutor | None:
        """`run_in_background` 时启动进程并登记到 `ctx.shells`，返回等待它退出的任务体；否则阻塞执行。

        任务体被取消时终止整个进程组；完成内容是模型尚未读过的输出加退出码。

        Raises:
            ToolError: 无法启动 bash 或 Environment 已关闭；此时不创建任务。
        """
        if not args.run_in_background:
            return None
        try:
            process = await ctx.env.commands.spawn(args.command, envs=_ENVS)
        except OSError as exc:
            raise ToolError(f"Cannot start bash: {exc.strerror or exc}") from None
        except RuntimeError as exc:
            raise ToolError(f"Cannot start bash: {exc}") from None
        ctx.shells.add(task_id, process)

        async def wait() -> str:
            try:
                await process.wait()
            except asyncio.CancelledError:
                await process.kill()
                raise
            return completion_content(await ctx.shells.read_new(task_id))

        return wait

    async def call(self, args: BashArgs, ctx: ToolContext) -> BashOutput:
        """在前台运行命令；非零退出码不是错误。"""
        try:
            result = await ctx.env.commands.run(
                args.command, envs=_ENVS, timeout=args.timeout, max_output_bytes=MAX_OUTPUT_BYTES
            )
        except TimeoutError:
            raise ToolTimeoutError(f"Command timed out after {args.timeout}s") from None
        except OSError as exc:
            raise ToolError(f"Cannot start bash: {exc.strerror or exc}") from None
        return BashOutput(stdout=result.stdout, stderr=result.stderr, exit_code=result.exit_code)

    def to_content(self, output: BashOutput) -> str:
        """stdout、`[stderr]` 段和非零退出码；全部为空时返回 `(no output)`。"""
        stderr = output.stderr.rstrip("\n")
        sections = [
            output.stdout.rstrip("\n"),
            f"[stderr]\n{stderr}" if stderr else "",
            f"[exit code: {output.exit_code}]" if output.exit_code else "",
        ]
        return "\n".join(section for section in sections if section) or "(no output)"

    def display(self, args: BashArgs, cwd: Path | None) -> ToolDisplay:
        """命令本身，多行合并为一行；后台执行时末尾加 ` · background`。"""
        summary = " ".join(args.command.split())
        return ToolDisplay(title="Bash", summary=f"{summary} · background" if args.run_in_background else summary)

    def result_summary(self, output: BashOutput) -> str:
        """退出码。"""
        return f"exit code {output.exit_code}"
