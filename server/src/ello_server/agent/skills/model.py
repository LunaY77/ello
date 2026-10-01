"""Skill 的领域类型：有效的 skill、被跳过的问题项、列表结果和按名称读取到的正文。"""

from enum import StrEnum
from pathlib import Path

from pydantic import BaseModel, ConfigDict


class SkillLevel(StrEnum):
    """skill 的来源级别；同名时项目级覆盖用户级。"""

    USER = "user"
    PROJECT = "project"


class Skill(BaseModel):
    """一个有效的 skill；只含 frontmatter 信息，正文由 skill 工具按需读取。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str
    description: str
    path: Path
    level: SkillLevel
    model_invocable: bool


class SkillProblem(BaseModel):
    """一个被跳过的无效 skill；`path` 是出问题的 SKILL.md 或 skills 目录。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: Path
    message: str


class SkillList(BaseModel):
    """覆盖后的有效 skill（按 name 排序）与被跳过的问题项（按 path 排序）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    skills: tuple[Skill, ...]
    problems: tuple[SkillProblem, ...]


class LoadedSkill(BaseModel):
    """按名称读取到的 skill：frontmatter 信息加正文。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    skill: Skill
    body: str
