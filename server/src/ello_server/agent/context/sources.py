"""MessageSource：参与模型请求组装的上下文来源，以及内置的定义提示词、项目指令和环境信息 source。"""

import asyncio
from abc import ABC, abstractmethod
from collections.abc import Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Protocol

from pydantic_ai.messages import ModelMessage, ModelRequestPart, SystemPromptPart

from ello_server.environment import Environment

Contribution = ModelMessage | ModelRequestPart

INSTRUCTIONS_FILE = "AGENTS.md"
_UNAME_TIMEOUT = 5


@dataclass(frozen=True)
class ContextBuildRequest:
    """一次上下文构建时的历史位置。"""

    history_length: int


class MessageSource(Protocol):
    """贡献系统指令、消息片段或完整消息；如何合并由 ContextManager 决定。"""

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回本次模型请求的贡献，不得修改历史。"""
        ...


@dataclass(frozen=True)
class SystemPromptSource:
    """每次请求都提供的固定系统指令。"""

    prompt: str

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """提示词为空时不贡献任何内容。"""
        return (SystemPromptPart(self.prompt),) if self.prompt else ()


class _LoadOnce(ABC):
    """第一次 build 时读取并缓存，之后每次返回相同内容，保持 prompt cache 前缀稳定。"""

    _parts: tuple[SystemPromptPart, ...] | None = None

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回缓存的系统指令；第一次调用时读取。"""
        if self._parts is None:
            self._parts = await self._load()
        return self._parts

    @abstractmethod
    async def _load(self) -> tuple[SystemPromptPart, ...]: ...


class ProjectInstructionsSource(_LoadOnce):
    """项目指令：用户级 `<user_dir>/AGENTS.md`，以及 git 根目录到执行目录沿途的 `AGENTS.md`，外层在前。

    执行目录不在 git 仓库内时只读取执行目录下的 `AGENTS.md`。
    """

    def __init__(self, environment: Environment, user_dir: Path | None) -> None:
        self._environment = environment
        self._user_dir = user_dir

    async def _load(self) -> tuple[SystemPromptPart, ...]:
        parts: list[SystemPromptPart] = []
        if self._user_dir is not None and (text := await _read_local(self._user_dir / INSTRUCTIONS_FILE)) is not None:
            parts.append(_instructions(self._user_dir / INSTRUCTIONS_FILE, text))
        env = self._environment
        for directory in _instruction_dirs(env.cwd, await git_root(env)):
            path = directory / INSTRUCTIONS_FILE
            try:
                parts.append(_instructions(path, await env.files.read(path)))
            except FileNotFoundError:
                continue
        return tuple(parts)


class EnvironmentInfoSource(_LoadOnce):
    """执行环境信息：执行目录、平台、当天日期（UTC）、是否位于 git 仓库内。"""

    def __init__(self, environment: Environment) -> None:
        self._environment = environment

    async def _load(self) -> tuple[SystemPromptPart, ...]:
        env = self._environment
        platform = (await env.commands.run("uname -sr", timeout=_UNAME_TIMEOUT)).stdout.strip()
        in_git = await git_root(env) is not None
        info = "\n".join(
            [
                "<environment>",
                f"Working directory: {env.cwd}",
                f"Platform: {platform or 'unknown'}",
                f"Today's date: {datetime.now(UTC).date().isoformat()}",
                f"Is a git repository: {'yes' if in_git else 'no'}",
                "</environment>",
            ]
        )
        return (SystemPromptPart(info),)


async def git_root(env: Environment) -> Path | None:
    """执行目录向上最近的含 `.git` 的目录；不在 git 仓库内时返回 None。"""
    for directory in (env.cwd, *env.cwd.parents):
        if await env.files.exists(directory / ".git"):
            return directory
    return None


def _instruction_dirs(cwd: Path, root: Path | None) -> list[Path]:
    if root is None:
        return [cwd]
    return [directory for directory in reversed((cwd, *cwd.parents)) if directory.is_relative_to(root)]


def _instructions(path: Path, text: str) -> SystemPromptPart:
    return SystemPromptPart(f'<project-instructions path="{path}">\n{text.strip()}\n</project-instructions>')


async def _read_local(path: Path) -> str | None:
    try:
        return await asyncio.to_thread(path.read_text, encoding="utf-8", errors="replace")
    except FileNotFoundError:
        return None
