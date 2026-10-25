"""UserLibrary 端口：用户级的指令、skill、Agent 定义与记忆；以及它的本机目录实现。

项目级的同类数据随执行目录变化，经 Environment 读取；用户级的属于用户而不是项目，由宿主提供——执行环境是
远端沙箱时，它们仍然留在服务端。
"""

import asyncio
import re
from collections.abc import Sequence
from pathlib import Path
from typing import Protocol

from pydantic import BaseModel, ConfigDict

from .definition import AgentDefinition, load_agent_definition
from .environment.local import LocalFileSystem
from .memory import MemoryStore
from .skills.loader import load_skill, scan_skills, valid_skill_name
from .skills.model import LoadedSkill, Skill, SkillLevel, SkillProblem

INSTRUCTION_FILES = ("AGENTS.md", "ELLO.md")
"""同一目录中指令文件的读取顺序：跨工具共享的 `AGENTS.md` 在前，只给 Ello 的 `ELLO.md` 在后。"""

_DEFINITION_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]*")


class Instructions(BaseModel):
    """一份用户级指令：来源（显示在包裹标签中，本机目录实现为文件路径）与正文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    origin: str
    text: str


class UserLibrary(Protocol):
    """用户级数据。全部读取每次调用都重新进行，调用方决定是否缓存。"""

    async def instructions(self) -> Sequence[Instructions]:
        """用户级指令，按顺序；没有时为空。"""
        ...

    async def skills(self) -> tuple[list[Skill], list[SkillProblem]]:
        """用户级 skill 与被跳过的无效项（`level` 为 USER）。"""
        ...

    async def skill(self, name: str) -> LoadedSkill | SkillProblem | None:
        """按名称读取一个用户级 skill；没有时为 None。name 已满足 skill 名称规则。"""
        ...

    def definition(self, name: str) -> AgentDefinition | None:
        """按名称读取一个用户级 Agent 定义；没有时为 None。

        Raises:
            ValueError: 定义文件不合法。
        """
        ...

    def memory(self) -> MemoryStore | None:
        """用户的记忆目录；没有时为 None，memory 工具因此不可用。"""
        ...


class DirectoryLibrary:
    """本机目录中的用户级数据（通常是 ELLO_HOME）：`AGENTS.md`、`ELLO.md`、`skills/<name>/SKILL.md`、
    `agents/<name>.md` 与 `memory/`。目录不存在时什么都没有。"""

    def __init__(self, root: Path) -> None:
        self.root = root
        self._files = LocalFileSystem(root)
        self._memory = MemoryStore(root / "memory")

    async def instructions(self) -> list[Instructions]:
        """`AGENTS.md`、`ELLO.md` 中非空的那些；`ELLO.md` 去掉首尾空白后与 `AGENTS.md` 相同时只取一次。"""
        found: list[Instructions] = []
        for name in INSTRUCTION_FILES:
            path = self.root / name
            try:
                text = (await asyncio.to_thread(path.read_text, encoding="utf-8", errors="replace")).strip()
            except (FileNotFoundError, NotADirectoryError):
                continue
            if text and all(text != item.text for item in found):
                found.append(Instructions(origin=str(path), text=text))
        return found

    async def skills(self) -> tuple[list[Skill], list[SkillProblem]]:
        """`skills/` 下的 skill。"""
        return await scan_skills(self._files, SkillLevel.USER, self.root / "skills")

    async def skill(self, name: str) -> LoadedSkill | SkillProblem | None:
        """`skills/<name>/SKILL.md`。"""
        if not valid_skill_name(name):
            return None
        return await load_skill(self._files, SkillLevel.USER, self.root / "skills" / name)

    def definition(self, name: str) -> AgentDefinition | None:
        """`agents/<name>.md`；name 只能是文件名（不含路径分隔符）。

        Raises:
            ValueError: 定义文件不合法。
        """
        if not _DEFINITION_NAME.fullmatch(name):
            return None
        path = self.root / "agents" / f"{name}.md"
        return load_agent_definition(path) if path.is_file() else None

    def memory(self) -> MemoryStore:
        """`memory/`：第一次写入时创建。"""
        return self._memory
