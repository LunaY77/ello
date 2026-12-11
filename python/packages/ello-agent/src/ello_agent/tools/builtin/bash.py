"""bash 工具：在执行目录运行一条 shell 命令，支持非交互默认环境、超时保输出与跨轮 cwd/env 保持。"""

import asyncio
import re
from pathlib import Path
from uuid import uuid4

from pydantic import BaseModel, Field

from ello_agent.environment import CommandTimeoutError
from ello_agent.errors import ToolError, ToolTimeoutError
from ello_agent.tasks import TaskExecutor

from ..base import Tool, ToolContext, ToolDisplay
from ._shell import completion_content

MAX_OUTPUT_BYTES = 30_000
_ENVS: dict[str, str] = {
    "PAGER": "cat",
    "GIT_PAGER": "cat",
    "CI": "true",
    "GIT_TERMINAL_PROMPT": "0",
    "GIT_EDITOR": "true",
    "EDITOR": "true",
    "DEBIAN_FRONTEND": "noninteractive",
    "NO_COLOR": "1",
    "TERM": "dumb",
    "PIP_NO_INPUT": "1",
}
_VOLATILE_ENV_KEYS = frozenset({"_", "SHLVL", "PWD", "OLDPWD", "BASH_EXECUTION_STRING", "RANDOM", "SECONDS", "LINENO"})
_ENV_LINE_RE = re.compile(r"^([A-Za-z_][A-Za-z0-9_]*)=(.*)$")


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
        "Working directory (`cd`) and exported environment variables (`export`, virtualenvs) persist across "
        "foreground calls within the session. Non-interactive defaults (CI=true, GIT_TERMINAL_PROMPT=0, NO_COLOR=1) "
        "are set automatically and stdin is empty. "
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
        envs = {**_ENVS, **ctx.shell_state.env_delta}
        cwd = ctx.shell_state.cwd
        try:
            process = await ctx.env.commands.spawn(args.command, cwd=cwd, envs=envs)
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
        """在前台运行命令；非零退出码不是错误，超时附带已截获输出，成功回写会话级 cwd/env。"""
        envs = {**_ENVS, **ctx.shell_state.env_delta}
        cwd = ctx.shell_state.cwd
        nonce = uuid4().hex[:12]
        start_marker = f"__ELLO_SH_STATE_{nonce}__"
        end_marker = f"__ELLO_SH_END_{nonce}__"
        wrapped = _wrap_with_state_capture(args.command, start_marker=start_marker, end_marker=end_marker)
        try:
            result = await ctx.env.commands.run(
                wrapped,
                cwd=cwd,
                envs=envs,
                timeout=args.timeout,
                max_output_bytes=MAX_OUTPUT_BYTES + 16_384,
            )
        except CommandTimeoutError as exc:
            clean_out = _strip_partial_marker(exc.stdout, start_marker)
            raise ToolTimeoutError(_format_timeout_message(args.timeout, clean_out, exc.stderr)) from None
        except TimeoutError:
            raise ToolTimeoutError(f"Command timed out after {args.timeout}s") from None
        except OSError as exc:
            raise ToolError(f"Cannot start bash: {exc.strerror or exc}") from None

        clean_stdout, captured_cwd, captured_env = _extract_state(
            result.stdout,
            start_marker=start_marker,
            end_marker=end_marker,
        )
        clean_stdout = _clip_output_bytes(clean_stdout, MAX_OUTPUT_BYTES)
        if captured_cwd is not None:
            ctx.shell_state.cwd = captured_cwd
        if captured_env:
            for key, value in captured_env.items():
                if key not in _VOLATILE_ENV_KEYS and envs.get(key) != value:
                    ctx.shell_state.env_delta[key] = value
        return BashOutput(stdout=clean_stdout, stderr=result.stderr, exit_code=result.exit_code)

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


def _wrap_with_state_capture(command: str, *, start_marker: str, end_marker: str) -> str:
    return (
        f"{{\n{command}\n}}\n"
        f"__ello_ec=$?\n"
        f"printf '{start_marker}\\n%s\\n' \"$PWD\"\n"
        f"env\n"
        f"printf '{end_marker}\\n'\n"
        f'exit "$__ello_ec"'
    )


def _extract_state(stdout: str, *, start_marker: str, end_marker: str) -> tuple[str, Path | None, dict[str, str]]:
    marker_idx = stdout.rfind(start_marker)
    if marker_idx == -1:
        return stdout, None, {}
    end_idx = stdout.find(end_marker, marker_idx)
    if end_idx == -1:
        return stdout[:marker_idx], None, {}
    user_stdout = stdout[:marker_idx]
    block = stdout[marker_idx + len(start_marker) : end_idx].lstrip("\n")
    lines = block.splitlines()
    captured_cwd: Path | None = None
    captured_env: dict[str, str] = {}
    if lines:
        pwd_line = lines[0].strip()
        if pwd_line:
            candidate = Path(pwd_line)
            if candidate.is_dir():
                captured_cwd = candidate
        for line in lines[1:]:
            if (match := _ENV_LINE_RE.match(line)) is not None:
                captured_env[match.group(1)] = match.group(2)
    return user_stdout, captured_cwd, captured_env


def _strip_partial_marker(stdout: str, start_marker: str) -> str:
    idx = stdout.rfind(start_marker)
    return stdout[:idx] if idx != -1 else stdout


def _format_timeout_message(timeout: int, stdout: str, stderr: str) -> str:
    parts = [f"Command timed out after {timeout}s"]
    out = stdout.strip()
    err = stderr.strip()
    if out:
        parts.append(f"[stdout before timeout]\n{out}")
    if err:
        parts.append(f"[stderr before timeout]\n{err}")
    return "\n".join(parts)


def _clip_output_bytes(text: str, limit: int) -> str:
    raw = text.encode("utf-8")
    if len(raw) <= limit:
        return text
    half = limit // 2
    head = raw[:half].decode("utf-8", errors="ignore")
    tail = raw[-(limit - half) :].decode("utf-8", errors="ignore")
    omitted = len(raw) - limit
    return f"{head}\n[... {omitted} bytes omitted ...]\n{tail}"
