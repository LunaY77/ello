"""bash 工具：在执行目录运行一条 shell 命令。"""

from pydantic import BaseModel, Field

from ello_server.environment import CommandResult
from ello_server.errors import ToolError, ToolTimeoutError

from ..base import Tool, ToolContext, ToolOutput
from .files import environment

MAX_OUTPUT_BYTES = 30_000
_ENVS = {"PAGER": "cat", "GIT_PAGER": "cat"}


class BashArgs(BaseModel):
    """bash 参数。"""

    command: str = Field(description="Shell command, run with `bash -c` in the working directory")
    timeout: int = Field(default=120, ge=1, le=600, description="Timeout in seconds")


class BashTool(Tool[BashArgs]):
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

    async def call(self, args: BashArgs, ctx: ToolContext) -> ToolOutput:
        """运行命令；非零退出码不是错误。"""
        env = environment(ctx)
        try:
            result = await env.commands.run(
                args.command, envs=_ENVS, timeout=args.timeout, max_output_bytes=MAX_OUTPUT_BYTES
            )
        except TimeoutError:
            raise ToolTimeoutError(f"Command timed out after {args.timeout}s") from None
        except OSError as exc:
            raise ToolError(f"Cannot start bash: {exc.strerror or exc}") from None
        return format_result(result)


def format_result(result: CommandResult) -> str:
    """stdout、`[stderr]` 段和非零退出码；全部为空时返回 `(no output)`。"""
    stderr = result.stderr.rstrip("\n")
    sections = [
        result.stdout.rstrip("\n"),
        f"[stderr]\n{stderr}" if stderr else "",
        f"[exit code: {result.exit_code}]" if result.exit_code else "",
    ]
    return "\n".join(section for section in sections if section) or "(no output)"
