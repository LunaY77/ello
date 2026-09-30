"""bash 工具：在执行目录运行一条 shell 命令。"""

from pathlib import Path

from pydantic import BaseModel, Field

from ello_server.errors import ToolError, ToolTimeoutError

from ..base import Tool, ToolContext, ToolDisplay

MAX_OUTPUT_BYTES = 30_000
_ENVS = {"PAGER": "cat", "GIT_PAGER": "cat"}


class BashArgs(BaseModel):
    """bash 参数。"""

    command: str = Field(description="Shell command, run with `bash -c` in the working directory")
    timeout: int = Field(default=120, ge=1, le=600, description="Timeout in seconds")


class BashOutput(BaseModel):
    """命令的两路输出（已按 MAX_OUTPUT_BYTES 截断，截断标记在文本中）与退出码。"""

    stdout: str
    stderr: str
    exit_code: int


class BashTool(Tool[BashArgs, BashOutput]):
    """运行 shell 命令并返回输出和退出码。"""

    name = "bash"
    description = (
        "Run a shell command with `bash -c` in the working directory and return stdout, stderr and the exit code. "
        "Each call starts a fresh shell: `cd`, `export` and shell variables do not persist between calls. "
        "stdin is empty, so interactive commands get EOF. Background processes are not supported. "
        "Output is truncated to the first and last 15 KB of each stream. "
        "Prefer read, edit, write, glob and grep for file operations."
    )
    args_type = BashArgs
    output_type = BashOutput

    async def call(self, args: BashArgs, ctx: ToolContext) -> BashOutput:
        """运行命令；非零退出码不是错误。"""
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
        """命令本身，多行合并为一行。"""
        return ToolDisplay(title="Bash", summary=" ".join(args.command.split()))

    def result_summary(self, output: BashOutput) -> str:
        """退出码。"""
        return f"exit code {output.exit_code}"
