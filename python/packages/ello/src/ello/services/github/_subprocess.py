# pyright: strict
"""GitHub 能力层独立异步子进程执行原语（零依赖 `services.workspace`，杜绝包间循环导入）。"""

from __future__ import annotations

import asyncio
import contextlib
import os
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Protocol

from ello_agent.environment import resolve_argv_executable

_SENSITIVE_ENV_PREFIXES: tuple[str, ...] = (
    "ELLO_API_TOKEN",
    "ELLO_SERVER_TOKEN",
    "ELLO_SECRET_",
    "OPENAI_API_KEY",
    "ANTHROPIC_API_KEY",
)

_SENSITIVE_ENV_SUFFIXES: tuple[str, ...] = (
    "_APP_SECRET",
    "_ENCRYPT_KEY",
    "_VERIFICATION_TOKEN",
    "_TENANT_ACCESS_TOKEN",
)


@dataclass(frozen=True, slots=True)
class CommandResult:
    """异步子进程执行结果快照。"""

    returncode: int
    stdout: bytes
    stderr: bytes

    @property
    def stdout_text(self) -> str:
        """按 UTF-8（容错替换）解码的标准输出文本。"""
        return self.stdout.decode("utf-8", errors="replace")

    @property
    def stderr_text(self) -> str:
        """按 UTF-8（容错替换）解码的标准错误文本。"""
        return self.stderr.decode("utf-8", errors="replace")


class SubprocessRunner(Protocol):
    """可注入的异步子进程执行协议（严禁使用 `shell=True`）。"""

    async def __call__(
        self,
        argv: Sequence[str],
        *,
        cwd: str | Path | None = None,
        env_extra: Mapping[str, str] | None = None,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
    ) -> CommandResult: ...


def build_safe_subprocess_env(env_extra: Mapping[str, str] | None = None) -> dict[str, str]:
    """构造过滤敏感服务端凭据且禁止交互式提示的子进程环境变量。"""
    env: dict[str, str] = {}
    for key, value in os.environ.items():
        upper_key = key.upper()
        if any(upper_key.startswith(prefix) for prefix in _SENSITIVE_ENV_PREFIXES):
            continue
        if upper_key.endswith(_SENSITIVE_ENV_SUFFIXES):
            continue
        env[key] = value
    env["GIT_TERMINAL_PROMPT"] = "0"
    env["GIT_ASKPASS"] = ""
    env["GCM_INTERACTIVE"] = "never"
    env["GH_PROMPT_DISABLED"] = "1"
    env["LC_MESSAGES"] = "C"
    if env_extra:
        env.update(env_extra)
    return env


async def run_subprocess(
    argv: Sequence[str],
    *,
    cwd: str | Path | None = None,
    env_extra: Mapping[str, str] | None = None,
    stdin_data: bytes | None = None,
    timeout: float = 30.0,
) -> CommandResult:
    """严格基于 `asyncio.create_subprocess_exec` 执行参数数组命令，带超时与进程清理。"""
    if not argv:
        raise ValueError("argv must not be empty")
    env = build_safe_subprocess_env(env_extra)
    cwd_str = str(cwd) if cwd is not None else None
    launch_argv = resolve_argv_executable(argv, env=env)
    proc = await asyncio.create_subprocess_exec(
        *launch_argv,
        cwd=cwd_str,
        env=env,
        stdin=asyncio.subprocess.PIPE if stdin_data is not None else asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    try:
        stdout, stderr = await asyncio.wait_for(proc.communicate(stdin_data), timeout=timeout)
    except TimeoutError:
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(Exception):
            await proc.wait()
        raise
    return CommandResult(returncode=int(proc.returncode or 0), stdout=stdout, stderr=stderr)


__all__ = ["CommandResult", "SubprocessRunner", "build_safe_subprocess_env", "run_subprocess"]
