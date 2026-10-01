"""SkillCatalogSource：把可用 skill 的名称和描述作为一条系统指令贡献给上下文。"""

from collections.abc import Sequence
from pathlib import Path

from loguru import logger
from pydantic_ai.messages import SystemPromptPart

from ello_server.agent.context import ContextBuildRequest, Contribution
from ello_server.environment import Environment

from .loader import list_skills
from .model import Skill

CATALOG_BUDGET = 8000
"""catalog 列表行的总字符上限（约 2k token）；超出时统一截断描述。"""

_MIN_DESCRIPTION = 20
_HEADER = (
    "The following skills are available through the skill tool. "
    "When a task matches a skill's description, load the skill before starting the task."
)


class SkillCatalogSource:
    """把可用 skill 列表作为一个 SystemPromptPart 贡献给上下文；第一次 build 时读取并缓存。

    只列出 `model_invocable` 的 skill；没有可列出的 skill 时不贡献内容。读取失败或被取消时
    不缓存，下一次 build 重新读取。
    """

    def __init__(self, environment: Environment, user_dir: Path | None) -> None:
        self._environment = environment
        self._user_dir = user_dir
        self._parts: tuple[SystemPromptPart, ...] | None = None

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        """返回缓存的 catalog；第一次调用时读取 skill 目录。"""
        if self._parts is None:
            self._parts = await self._load()
        return self._parts

    async def _load(self) -> tuple[SystemPromptPart, ...]:
        listed = await list_skills(self._environment, self._user_dir)
        for problem in listed.problems:
            logger.warning("Skipped invalid skill {}: {}", problem.path, problem.message)
        visible = [skill for skill in listed.skills if skill.model_invocable]
        if not visible:
            return ()
        return (SystemPromptPart(f"<available-skills>\n{_HEADER}\n{_lines(visible)}\n</available-skills>"),)


def _lines(skills: Sequence[Skill]) -> str:
    # 统一上限只由 skill 集合决定，同一集合总得到逐字节相同的文本，保持 prompt cache 前缀稳定。
    full = [f"- {skill.name}: {skill.description}" for skill in skills]
    if sum(map(len, full)) + len(full) - 1 <= CATALOG_BUDGET:
        return "\n".join(full)
    count = len(skills)
    limit = (CATALOG_BUDGET - sum(len(skill.name) + 4 for skill in skills) - (count - 1)) // count
    if limit < _MIN_DESCRIPTION:
        return "\n".join(f"- {skill.name}" for skill in skills)
    return "\n".join(f"- {skill.name}: {_clip(skill.description, limit)}" for skill in skills)


def _clip(text: str, limit: int) -> str:
    return text if len(text) <= limit else f"{text[: limit - 1]}…"
