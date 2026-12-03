"""解析并校验单个 SKILL.md，扫描 skills 目录，按覆盖规则与 `allowed_skills` 白名单合并项目级与用户级 skill。

项目级 skill 经执行环境读取（`<项目根>/.ello/skills`），用户级 skill 来自 UserLibrary；同名时项目级覆盖用户级。
"""

import asyncio
import os
import re
from collections.abc import Collection
from pathlib import Path
from typing import TYPE_CHECKING

from loguru import logger

from ello_agent.context import git_root
from ello_agent.environment import Environment, FileSystem, FileType
from ello_agent.frontmatter import split_frontmatter

from .model import LoadedSkill, Skill, SkillLevel, SkillList, SkillProblem

if TYPE_CHECKING:
    from ello_agent.library import UserLibrary

SKILL_FILE = "SKILL.md"
MAX_SKILL_BYTES = 64 * 1024
MAX_NAME_CHARS = 64
MAX_DESCRIPTION_CHARS = 1024

_NAME = re.compile(r"[a-z0-9]+(-[a-z0-9]+)*")
_NAME_RULE = f"name must be lowercase letters, digits and single hyphens, at most {MAX_NAME_CHARS} characters"
_WHITESPACE = re.compile(r"\s+")
_DIRECTORY_TYPES = (FileType.DIR, FileType.SYMLINK)


class SkillLoader:
    """受 `allowed_skills` 白名单约束的 skill 发现与加载器。

    `allowed_skills` 为 None 表示不限制；为空集合时拒绝所有 skill；非空集合时仅允许加载白名单内的 skill。
    """

    def __init__(
        self,
        environment: Environment | None,
        library: "UserLibrary | None",
        *,
        allowed_skills: Collection[str] | None = None,
    ) -> None:
        self._environment = environment
        self._library = library
        self._allowed = frozenset(allowed_skills) if allowed_skills is not None else None

    @property
    def allowed_skills(self) -> frozenset[str] | None:
        """当前生效的 skill 名称白名单；None 表示允许全部。"""
        return self._allowed

    def is_allowed(self, name: str) -> bool:
        """判断给定 skill 名称是否在白名单内。"""
        return self._allowed is None or name in self._allowed

    async def list(self) -> SkillList:
        """列出白名单内可用的 skill（项目级覆盖同名用户级）。"""
        return await list_skills(self._environment, self._library, allowed_skills=self._allowed)

    async def find(self, name: str) -> LoadedSkill | SkillProblem | None:
        """按覆盖顺序读取白名单内的指定 skill；不在白名单时直接返回 None。"""
        return await find_skill(self._environment, self._library, name, allowed_skills=self._allowed)


async def list_skills(
    environment: Environment | None,
    library: "UserLibrary | None",
    *,
    allowed_skills: Collection[str] | None = None,
) -> SkillList:
    """列出可用的 skill：用户级与项目级合并，项目级覆盖同名的用户级，并按 `allowed_skills` 白名单过滤。

    每次调用都重新读取；无效的 skill 进入 problems，不抛异常。两级是同一个目录（例如在 ~ 下运行）时按用户级计。
    """
    allowed = frozenset(allowed_skills) if allowed_skills is not None else None
    if allowed is not None and not allowed:
        return SkillList(skills=(), problems=())
    user, user_problems = await library.skills() if library is not None else ([], [])
    project, project_problems = ([], []) if environment is None else await _project_skills(environment)
    seen = {skill.path for skill in user} | {problem.path for problem in user_problems}
    found = {skill.name: skill for skill in user if allowed is None or skill.name in allowed}
    found.update(
        (skill.name, skill)
        for skill in project
        if skill.path not in seen and (allowed is None or skill.name in allowed)
    )
    problems = [
        problem
        for problem in (*user_problems, *(item for item in project_problems if item.path not in seen))
        if _problem_visible(problem, allowed)
    ]
    return SkillList(
        skills=tuple(sorted(found.values(), key=lambda skill: skill.name)),
        problems=tuple(sorted(problems, key=lambda problem: problem.path)),
    )


async def find_skill(
    environment: Environment | None,
    library: "UserLibrary | None",
    name: str,
    *,
    allowed_skills: Collection[str] | None = None,
) -> LoadedSkill | SkillProblem | None:
    """按覆盖顺序读取名为 name 的 skill：先项目级，再用户级，取第一个有效的。

    不在 `allowed_skills` 白名单内或不满足名称规则时直接返回 None，不读取磁盘。
    两级都没有 `<name>/SKILL.md` 时返回 None；有但都无效时返回优先级最高的那份的问题。
    """
    if not valid_skill_name(name):
        return None
    if allowed_skills is not None and name not in allowed_skills:
        logger.debug("Skill {} blocked by allowed_skills whitelist", name)
        return None
    user = await library.skill(name) if library is not None else None
    project = None
    if environment is not None:
        project = await load_skill(environment.files, SkillLevel.PROJECT, await _project_dir(environment) / name)
    if project is not None and user is not None and _origin(project) == _origin(user):
        project = None  # 同一个目录：按用户级计
    for result in (project, user):
        if isinstance(result, LoadedSkill):
            return result
    return project or user


async def scan_skills(files: FileSystem, level: SkillLevel, directory: Path) -> tuple[list[Skill], list[SkillProblem]]:
    """扫描一个 skills 目录：每个不以 `.` 开头、含 SKILL.md 的子目录是一个 skill。目录不存在时为空。"""
    loaded, problems = await _scan(files, level, directory)
    return [item.skill for item in loaded], problems


def _problem_visible(problem: SkillProblem, allowed: frozenset[str] | None) -> bool:
    if allowed is None:
        return True
    if problem.path.name != SKILL_FILE:
        return True
    return problem.path.parent.name in allowed


async def _project_skills(environment: Environment) -> tuple[list[Skill], list[SkillProblem]]:
    return await scan_skills(environment.files, SkillLevel.PROJECT, await _project_dir(environment))


def _normalize_project_skills_dir(cwd: Path, root: Path) -> Path:
    return Path(os.path.normpath(cwd / root / ".ello" / "skills"))


async def _project_dir(environment: Environment) -> Path:
    root = await git_root(environment) or environment.cwd
    return _normalize_project_skills_dir(environment.cwd, root)


def _origin(result: LoadedSkill | SkillProblem) -> Path:
    return result.skill.path if isinstance(result, LoadedSkill) else result.path


async def _scan(files: FileSystem, level: SkillLevel, directory: Path) -> tuple[list[LoadedSkill], list[SkillProblem]]:
    try:
        entries = await files.list(directory, depth=1)
    except (FileNotFoundError, NotADirectoryError):
        return [], []
    except OSError as exc:
        logger.warning("Failed to scan skills directory {}: {}", directory, exc)
        return [], [SkillProblem(path=directory, message=str(exc))]
    candidates = [entry.path for entry in entries if entry.type in _DIRECTORY_TYPES and not entry.name.startswith(".")]
    results = await asyncio.gather(*(load_skill(files, level, candidate) for candidate in candidates))
    return (
        [result for result in results if isinstance(result, LoadedSkill)],
        [result for result in results if isinstance(result, SkillProblem)],
    )


async def load_skill(files: FileSystem, level: SkillLevel, directory: Path) -> LoadedSkill | SkillProblem | None:
    """读取 `directory/SKILL.md`；没有该文件时返回 None，无效时返回问题。"""
    path = directory / SKILL_FILE
    try:
        info = await files.get_info(path)
        if info.type == FileType.DIR:
            return None
        if info.size > MAX_SKILL_BYTES:
            return SkillProblem(path=path, message="SKILL.md exceeds 64 KiB")
        text = await files.read(path)
    except (FileNotFoundError, IsADirectoryError):
        # 不存在或指向目录的符号链接：get_info 报告为 SYMLINK，读取时才知道不是文件；与普通目录一样跳过。
        return None
    except OSError as exc:
        logger.warning("Failed to read skill {}: {}", path, exc)
        return SkillProblem(path=path, message=str(exc))
    return _parse(text, path, level)


def _parse(text: str, path: Path, level: SkillLevel) -> LoadedSkill | SkillProblem:
    try:
        fields, body = split_frontmatter(text)
        description, invocable = _validate(fields, body, path.parent.name)
    except (ValueError, TypeError) as exc:
        logger.debug("Invalid skill {}: {}", path, exc)
        return SkillProblem(path=path, message=str(exc))
    skill = Skill(name=path.parent.name, description=description, path=path, level=level, model_invocable=invocable)
    return LoadedSkill(skill=skill, body=body)


def _validate(fields: dict[str, object], body: str, directory: str) -> tuple[str, bool]:
    # 抛出的 ValueError 文案直接作为 SkillProblem.message，模型和用户据此修复文件。
    name = _required_text(fields, "name")
    description = _WHITESPACE.sub(" ", _required_text(fields, "description")).strip()
    disabled = fields.get("disable-model-invocation", False)
    if name != directory:
        raise ValueError(f"name {name!r} does not match directory {directory!r}")
    if not valid_skill_name(name):
        raise ValueError(_NAME_RULE)
    if not description:
        raise ValueError("description is empty")
    if len(description) > MAX_DESCRIPTION_CHARS:
        raise ValueError(f"description exceeds {MAX_DESCRIPTION_CHARS} characters")
    if not isinstance(disabled, bool):
        raise TypeError("disable-model-invocation must be true or false")
    if not body:
        raise ValueError("body is empty")
    return description, not disabled


def _required_text(fields: dict[str, object], field: str) -> str:
    value = fields.get(field)
    if value is None:
        raise ValueError(f"missing required field {field!r}")
    if not isinstance(value, str):
        raise TypeError(f"field {field!r} must be a string")
    return value


def valid_skill_name(name: str) -> bool:
    """skill 名称规则：小写字母、数字与单个连字符，至多 64 个字符。"""
    return len(name) <= MAX_NAME_CHARS and _NAME.fullmatch(name) is not None
