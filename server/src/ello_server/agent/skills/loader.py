"""定位两级 skill 目录，解析并校验单个 SKILL.md，按覆盖规则列出或按名称读取 skill。"""

import asyncio
import os
import re
from pathlib import Path

from ello_server.agent.context import git_root
from ello_server.agent.frontmatter import split_frontmatter
from ello_server.environment import Environment, FileType

from .model import LoadedSkill, Skill, SkillLevel, SkillList, SkillProblem

SKILL_FILE = "SKILL.md"
MAX_SKILL_BYTES = 64 * 1024
MAX_NAME_CHARS = 64
MAX_DESCRIPTION_CHARS = 1024

_NAME = re.compile(r"[a-z0-9]+(-[a-z0-9]+)*")
_NAME_RULE = f"name must be lowercase letters, digits and single hyphens, at most {MAX_NAME_CHARS} characters"
_WHITESPACE = re.compile(r"\s+")
_DIRECTORY_TYPES = (FileType.DIR, FileType.SYMLINK)


async def list_skills(environment: Environment, user_dir: Path | None) -> SkillList:
    """列出执行环境下可用的 skill：用户级和项目级合并，项目级覆盖同名的用户级。

    每次调用都重新读取磁盘；无效的 skill 进入 problems，不抛异常。
    """
    found: dict[str, Skill] = {}
    problems: list[SkillProblem] = []
    for level, directory in await _skill_dirs(environment, user_dir):
        skills, skipped = await _scan(environment, level, directory)
        found.update((loaded.skill.name, loaded.skill) for loaded in skills)
        problems.extend(skipped)
    return SkillList(
        skills=tuple(sorted(found.values(), key=lambda skill: skill.name)),
        problems=tuple(sorted(problems, key=lambda problem: problem.path)),
    )


async def find_skill(environment: Environment, user_dir: Path | None, name: str) -> LoadedSkill | SkillProblem | None:
    """按覆盖顺序读取名为 name 的 skill：先项目级，再用户级，取第一个有效的。

    两级都没有 `<name>/SKILL.md` 时返回 None；有但都无效时返回优先级最高的那份的问题。
    不满足名称规则的 name 直接返回 None，不拼接路径。
    """
    if not _valid_name(name):
        return None
    problem: SkillProblem | None = None
    for level, directory in reversed(await _skill_dirs(environment, user_dir)):
        match await _load(environment, level, directory / name):
            case LoadedSkill() as loaded:
                return loaded
            case SkillProblem() as skipped:
                problem = problem or skipped
            case None:
                pass
    return problem


async def _skill_dirs(environment: Environment, user_dir: Path | None) -> list[tuple[SkillLevel, Path]]:
    """按覆盖顺序（用户级在前）给出两级 skills 目录；两者相同时只保留用户级。"""
    root = await git_root(environment) or environment.cwd
    project = _absolute(environment, root / ".ello" / "skills")
    if user_dir is None:
        return [(SkillLevel.PROJECT, project)]
    user = _absolute(environment, user_dir / "skills")
    return [(SkillLevel.USER, user)] if user == project else [(SkillLevel.USER, user), (SkillLevel.PROJECT, project)]


async def _scan(
    environment: Environment, level: SkillLevel, directory: Path
) -> tuple[list[LoadedSkill], list[SkillProblem]]:
    """读取一个 skills 目录下的全部候选；目录缺失时为空，其他读取错误记为该目录的问题。"""
    try:
        entries = await environment.files.list(directory, depth=1)
    except (FileNotFoundError, NotADirectoryError):
        return [], []
    except OSError as exc:
        return [], [SkillProblem(path=directory, message=str(exc))]
    candidates = [entry.path for entry in entries if entry.type in _DIRECTORY_TYPES and not entry.name.startswith(".")]
    results = await asyncio.gather(*(_load(environment, level, candidate) for candidate in candidates))
    return (
        [result for result in results if isinstance(result, LoadedSkill)],
        [result for result in results if isinstance(result, SkillProblem)],
    )


async def _load(environment: Environment, level: SkillLevel, directory: Path) -> LoadedSkill | SkillProblem | None:
    """读取并校验 `<directory>/SKILL.md`；没有该文件时返回 None。"""
    path = directory / SKILL_FILE
    try:
        if not await environment.files.exists(path):
            return None
        info = await environment.files.get_info(path)
        if info.type == FileType.DIR:
            return None
        if info.size > MAX_SKILL_BYTES:
            return SkillProblem(path=path, message="SKILL.md exceeds 64 KiB")
        text = await environment.files.read(path)
    except OSError as exc:
        return SkillProblem(path=path, message=str(exc))
    return _parse(text, path, level)


def _parse(text: str, path: Path, level: SkillLevel) -> LoadedSkill | SkillProblem:
    try:
        fields, body = split_frontmatter(text)
        description, invocable = _validate(fields, body, path.parent.name)
    except ValueError as exc:
        return SkillProblem(path=path, message=str(exc))
    skill = Skill(name=path.parent.name, description=description, path=path, level=level, model_invocable=invocable)
    return LoadedSkill(skill=skill, body=body)


def _validate(fields: dict[str, object], body: str, directory: str) -> tuple[str, bool]:
    """按格式规则校验 frontmatter 与正文，返回空白折叠后的描述和 model_invocable。

    Raises:
        ValueError: 第一条不满足的规则，文案即 SkillProblem.message。
    """
    name = _required_text(fields, "name")
    description = _WHITESPACE.sub(" ", _required_text(fields, "description")).strip()
    disabled = fields.get("disable-model-invocation", False)
    if name != directory:
        raise ValueError(f"name {name!r} does not match directory {directory!r}")
    if not _valid_name(name):
        raise ValueError(_NAME_RULE)
    if not description:
        raise ValueError("description is empty")
    if len(description) > MAX_DESCRIPTION_CHARS:
        raise ValueError(f"description exceeds {MAX_DESCRIPTION_CHARS} characters")
    if not isinstance(disabled, bool):
        raise ValueError("disable-model-invocation must be true or false")
    if not body:
        raise ValueError("body is empty")
    return description, not disabled


def _required_text(fields: dict[str, object], field: str) -> str:
    value = fields.get(field)
    if value is None:
        raise ValueError(f"missing required field {field!r}")
    if not isinstance(value, str):
        raise ValueError(f"field {field!r} must be a string")
    return value


def _valid_name(name: str) -> bool:
    return len(name) <= MAX_NAME_CHARS and _NAME.fullmatch(name) is not None


def _absolute(environment: Environment, path: Path) -> Path:
    return Path(os.path.normpath(environment.cwd / path))
