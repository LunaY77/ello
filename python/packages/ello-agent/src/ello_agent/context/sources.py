"""MessageSource：参与模型请求组装的上下文来源，以及内置的定义提示词、项目指令和环境信息 source。"""

import sys
from abc import ABC, abstractmethod
from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Protocol

from loguru import logger

from ello_agent.environment import Environment
from ello_agent.errors import ElloError
from ello_agent.messages import Message

if TYPE_CHECKING:
    from ello_agent.library import UserLibrary

type Contribution = str | Message
"""一项上下文贡献：文本是系统指令（合并进一条 system 消息），Message 接在历史视图之后。"""

INSTRUCTION_FILES = ("AGENTS.md", "ELLO.md")
"""同一目录中指令文件的读取顺序：跨工具共享的 `AGENTS.md` 在前，只给 Ello 的 `ELLO.md` 在后。"""
_UNAME_TIMEOUT = 5


def dedupe_instructions(entries: Iterable[tuple[str, str | None]]) -> list[tuple[str, str]]:
    """按顺序保留非空且不重复（忽略首尾空白）的指令文本。"""
    result: list[tuple[str, str]] = []
    seen: set[str] = set()
    for origin, text in entries:
        body = text.strip() if text is not None else ""
        if body and body not in seen:
            seen.add(body)
            result.append((origin, body))
    return result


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
        return (self.prompt,) if self.prompt else ()


class _LoadOnce(ABC):
    """第一次 build 时读取并缓存，之后每次返回相同内容，保持 prompt cache 前缀稳定。"""

    _parts: tuple[str, ...] | None = None

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回缓存的系统指令；第一次调用时读取。"""
        if self._parts is None:
            self._parts = await self._load()
        return self._parts

    @abstractmethod
    async def _load(self) -> tuple[str, ...]: ...


class ProjectInstructionsSource(_LoadOnce):
    """项目指令：用户级（UserLibrary），以及 git 根目录到执行目录沿途每一级的 `AGENTS.md` 与 `ELLO.md`，外层在前。

    同一目录内 `AGENTS.md` 在前；`ELLO.md` 去掉首尾空白后与 `AGENTS.md` 相同时只出现一次。
    不存在或只有空白的文件跳过。执行目录不在 git 仓库内时只读取执行目录。
    """

    def __init__(self, environment: Environment, library: "UserLibrary | None") -> None:
        self._environment = environment
        self._library = library

    async def _load(self) -> tuple[str, ...]:
        parts: list[str] = []
        if self._library is not None:
            parts += [_wrap(item.origin, item.text) for item in await self._library.instructions()]
        env = self._environment
        for directory in _instruction_dirs(env.cwd, await git_root(env)):
            parts += _directory_instructions(
                directory, [await _read_env(env, directory / name) for name in INSTRUCTION_FILES]
            )
        return tuple(parts)


class EnvironmentInfoSource(_LoadOnce):
    """执行环境信息：执行目录、平台、是否位于 git 仓库内（不含跨天变动的 UTC 日期，保护 Prompt Cache）。"""

    def __init__(self, environment: Environment) -> None:
        self._environment = environment

    async def _load(self) -> tuple[str, ...]:
        env = self._environment
        platform = await _read_platform(env)
        in_git = await git_root(env) is not None
        info = "\n".join(
            [
                "<environment>",
                f"Working directory: {env.cwd}",
                f"Platform: {platform or 'unknown'}",
                f"Is a git repository: {'yes' if in_git else 'no'}",
                "</environment>",
            ]
        )
        return (info,)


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


def _directory_instructions(directory: Path, texts: Sequence[str | None]) -> list[str]:
    """一个目录中按 INSTRUCTION_FILES 顺序读到的内容；跳过缺失、空白和与前一个文件相同的内容。"""
    entries = ((str(directory / name), text) for name, text in zip(INSTRUCTION_FILES, texts, strict=True))
    return [_wrap(origin, body) for origin, body in dedupe_instructions(entries)]


async def _read_platform(env: Environment) -> str:
    if sys.platform == "win32":
        env_platform = getattr(env, "platform", "")
        if isinstance(env_platform, str) and env_platform.strip():
            return env_platform.strip()
    try:
        result = await env.commands.run("uname -sr", timeout=_UNAME_TIMEOUT)
    except (OSError, TimeoutError, ElloError) as exc:
        logger.warning("Failed to detect platform via uname: {}", exc)
        return "unknown"
    return result.stdout.strip() or "unknown"


async def _read_env(env: Environment, path: Path) -> str | None:
    try:
        return await env.files.read(path)
    except FileNotFoundError:
        return None


def _wrap(origin: str, body: str) -> str:
    return f'<project-instructions path="{origin}">\n{body}\n</project-instructions>'
