"""bash 工具：在执行目录运行一条 shell 命令，支持非交互默认环境、超时保输出与独立临时状态文件跨轮保持 cwd/env。"""

import asyncio
import contextlib
import os
import re
import shlex
import sys
import tempfile
from pathlib import Path

from pydantic import BaseModel, Field

from ello_agent.environment import CommandTimeoutError
from ello_agent.environment.local import LocalCommands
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
_VALID_ENV_KEY_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*$")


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
        """在前台运行命令；POSIX 下通过独立 0600 临时文件脱离 stdout 追踪 cwd/env 差量。"""
        envs = {**_ENVS, **ctx.shell_state.env_delta}
        baseline = _baseline_env(ctx, envs)
        cwd = ctx.shell_state.cwd
        if sys.platform == "win32":
            return await self._call_windows(args, cwd=cwd, envs=envs, ctx=ctx)
        state_path = await asyncio.to_thread(_create_state_file)
        wrapped = _wrap_with_state_file(
            args.command,
            state_path=state_path,
            unset_keys=ctx.shell_state.unset_keys,
        )
        try:
            try:
                result = await ctx.env.commands.run(
                    wrapped,
                    cwd=cwd,
                    envs=envs,
                    timeout=args.timeout,
                    max_output_bytes=MAX_OUTPUT_BYTES,
                )
            except CommandTimeoutError as exc:
                raise ToolTimeoutError(_format_timeout_message(args.timeout, exc.stdout, exc.stderr)) from None
            except TimeoutError:
                raise ToolTimeoutError(f"Command timed out after {args.timeout}s") from None
            except OSError as exc:
                raise ToolError(f"Cannot start bash: {exc.strerror or exc}") from None

            captured_cwd, captured_env = await asyncio.to_thread(_read_state_file, state_path)
        finally:
            await asyncio.to_thread(_unlink_quiet, state_path)

        if captured_cwd is not None:
            ctx.shell_state.cwd = captured_cwd
        if captured_env is not None:
            _apply_env_delta(ctx, baseline=baseline, captured_env=captured_env)
        return BashOutput(stdout=result.stdout, stderr=result.stderr, exit_code=result.exit_code)

    async def _call_windows(
        self,
        args: BashArgs,
        *,
        cwd: Path | None,
        envs: dict[str, str],
        ctx: ToolContext,
    ) -> BashOutput:
        try:
            result = await ctx.env.commands.run(
                args.command,
                cwd=cwd,
                envs=envs,
                timeout=args.timeout,
                max_output_bytes=MAX_OUTPUT_BYTES,
            )
        except CommandTimeoutError as exc:
            raise ToolTimeoutError(_format_timeout_message(args.timeout, exc.stdout, exc.stderr)) from None
        except TimeoutError:
            raise ToolTimeoutError(f"Command timed out after {args.timeout}s") from None
        except OSError as exc:
            raise ToolError(f"Cannot start shell: {exc.strerror or exc}") from None
        return BashOutput(stdout=result.stdout, stderr=result.stderr, exit_code=result.exit_code)

    def to_content(self, output: BashOutput) -> str:
        """stdout、`[stderr]` 段和非零退出码；全部为空时返回 `(no output)`。"""
        stderr = output.stderr.rstrip("\r\n")
        sections = [
            output.stdout.rstrip("\r\n"),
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


def _create_state_file() -> Path:
    fd, raw_path = tempfile.mkstemp(prefix="ello-sh-", suffix=".state")
    try:
        if sys.platform != "win32":
            os.fchmod(fd, 0o600)
    finally:
        os.close(fd)
    return Path(raw_path)


def _unlink_quiet(path: Path) -> None:
    with contextlib.suppress(OSError):
        path.unlink(missing_ok=True)


def _wrap_with_state_file(command: str, *, state_path: Path, unset_keys: set[str]) -> str:
    quoted_path = shlex.quote(str(state_path))
    safe_unsets = sorted(k for k in unset_keys if _VALID_ENV_KEY_RE.match(k))
    unset_prefix = f"unset {' '.join(safe_unsets)}\n" if safe_unsets else ""
    return (
        f"{unset_prefix}"
        f"{{\n{command}\n}}\n"
        f"__ello_ec=$?\n"
        f"printf '%s\\0' \"$PWD\" > {quoted_path} 2>/dev/null || true\n"
        f"env -0 >> {quoted_path} 2>/dev/null || true\n"
        f'exit "$__ello_ec"'
    )


def _read_state_file(path: Path) -> tuple[Path | None, dict[str, str] | None]:
    try:
        raw = path.read_bytes()
    except OSError:
        return None, None
    if not raw:
        return None, None
    parts = raw.split(b"\0")
    pwd_str = parts[0].decode("utf-8", errors="replace").strip()
    captured_cwd: Path | None = None
    if pwd_str:
        candidate = Path(pwd_str)
        if candidate.is_dir():
            captured_cwd = candidate
    captured_env: dict[str, str] = {}
    for entry in parts[1:]:
        if not entry or b"=" not in entry:
            continue
        key_bytes, val_bytes = entry.split(b"=", 1)
        key = key_bytes.decode("utf-8", errors="replace")
        if _VALID_ENV_KEY_RE.match(key):
            captured_env[key] = val_bytes.decode("utf-8", errors="replace")
    return captured_cwd, captured_env


def _baseline_env(ctx: ToolContext, envs: dict[str, str]) -> dict[str, str]:
    """构造子进程启动前的完整基线环境（宿主机/环境快照 + _ENVS + 既有 delta - unset_keys）。"""
    base: dict[str, str] = (
        dict(ctx.env.commands.base_env) if isinstance(ctx.env.commands, LocalCommands) else dict(os.environ)
    )
    base.update(envs)
    for key in ctx.shell_state.unset_keys:
        base.pop(key, None)
    return base


def _apply_env_delta(ctx: ToolContext, *, baseline: dict[str, str], captured_env: dict[str, str]) -> None:
    """仅记录相对完整基线真实新增、修改或被 unset 的环境变量，严禁复制未变更的宿主机 env。"""
    for key, value in captured_env.items():
        if key in _VOLATILE_ENV_KEYS:
            continue
        if baseline.get(key) != value:
            ctx.shell_state.env_delta[key] = value
            ctx.shell_state.unset_keys.discard(key)
    for key in list(baseline):
        if key in _VOLATILE_ENV_KEYS:
            continue
        if key not in captured_env:
            ctx.shell_state.env_delta.pop(key, None)
            ctx.shell_state.unset_keys.add(key)


def _format_timeout_message(timeout: int, stdout: str, stderr: str) -> str:
    parts = [f"Command timed out after {timeout}s"]
    out = stdout.strip()
    err = stderr.strip()
    if out:
        parts.append(f"[stdout before timeout]\n{out}")
    if err:
        parts.append(f"[stderr before timeout]\n{err}")
    return "\n".join(parts)
