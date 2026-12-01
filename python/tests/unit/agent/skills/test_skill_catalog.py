"""SkillCatalogSource：catalog 文本、过滤、预算截断、只读取一次、取消后重读与 problems 日志。"""

import asyncio
from pathlib import Path
from typing import Any

import pytest
from loguru import logger

from ello_agent import DirectoryLibrary
from ello_agent.context import ContextBuildRequest
from ello_agent.environment import LocalEnvironment
from ello_agent.skills import LoadedSkill, SkillCatalogSource, find_skill
from ello_agent.skills.source import CATALOG_BUDGET
from tests.support import write_skill

REQUEST = ContextBuildRequest(0)
HEADER = (
    "The following skills are available through the skill tool. "
    "When a task matches a skill's description, load the skill before starting the task."
)


class CountingFiles:
    """记录每次文件访问的 FileSystem 包装。"""

    def __init__(self, inner: Any) -> None:
        self.inner = inner
        self.calls = 0

    def __getattr__(self, name: str) -> Any:
        method = getattr(self.inner, name)

        async def counted(*args: Any, **kwargs: Any) -> Any:
            self.calls += 1
            return await method(*args, **kwargs)

        return counted


class CountingEnvironment:
    """文件访问可计数的 LocalEnvironment。"""

    def __init__(self, cwd: Path) -> None:
        self.inner = LocalEnvironment(cwd)
        self.cwd = self.inner.cwd
        self.platform = self.inner.platform
        self.counter = CountingFiles(self.inner.files)
        self.files: Any = self.counter
        self.commands = self.inner.commands

    async def aclose(self) -> None:
        await self.inner.aclose()


async def catalog(source: SkillCatalogSource) -> str | None:
    """source 贡献的 catalog 文本；没有贡献时为 None。"""
    parts = await source.contribute(REQUEST)
    if not parts:
        return None
    [part] = parts
    assert isinstance(part, str)
    return part


def lines(text: str | None) -> list[str]:
    """catalog 中的列表行。"""
    assert text is not None
    return text.removeprefix(f"<available-skills>\n{HEADER}\n").removesuffix("\n</available-skills>").splitlines()


async def test_catalog_text_lists_model_invocable_skills_sorted(tmp_path: Path) -> None:
    home, skills = tmp_path / "home", tmp_path / ".ello/skills"
    write_skill(skills, "commit-message", "Rules for writing commit messages in this repository. Use when committing.")
    write_skill(home / "skills", "code-review", "Review the changes since a fixed point.")
    write_skill(skills, "manual-only", **{"disable-model-invocation": "true"})

    text = await catalog(SkillCatalogSource(LocalEnvironment(tmp_path), DirectoryLibrary(home)))

    assert text == (
        "<available-skills>\n"
        "The following skills are available through the skill tool. When a task matches a skill's description, "
        "load the skill before starting the task.\n"
        "- code-review: Review the changes since a fixed point.\n"
        "- commit-message: Rules for writing commit messages in this repository. Use when committing.\n"
        "</available-skills>"
    )


async def test_no_listable_skills_contributes_nothing(tmp_path: Path) -> None:
    assert await catalog(SkillCatalogSource(LocalEnvironment(tmp_path), None)) is None
    write_skill(tmp_path / ".ello/skills", "hidden", **{"disable-model-invocation": "true"})
    assert await catalog(SkillCatalogSource(LocalEnvironment(tmp_path), None)) is None


def fill(skills: Path, count: int, width: int) -> None:
    """写入 count 个名称为 `s-<i>`（固定 5 个字符）、描述长 width 的 skill。"""
    for i in range(count):
        write_skill(skills, f"s-{i:03d}", f"{i:03d}" + "d" * (width - 3))


async def test_catalog_that_exactly_fits_the_budget_is_not_truncated(tmp_path: Path) -> None:
    # 每行 "- s-000: " + 描述 = 9 + width；10 行加 9 个换行恰好等于预算。
    count = 10
    width = (CATALOG_BUDGET - (count - 1)) // count - 9
    remainder = CATALOG_BUDGET - count * (9 + width) - (count - 1)
    fill(tmp_path / ".ello/skills", count - 1, width)
    write_skill(tmp_path / ".ello/skills", "s-999", "999" + "d" * (width - 3 + remainder))

    rendered = lines(await catalog(SkillCatalogSource(LocalEnvironment(tmp_path), None)))

    assert sum(map(len, rendered)) + len(rendered) - 1 == CATALOG_BUDGET
    assert not any(line.endswith("…") for line in rendered)


async def test_over_budget_descriptions_are_clipped_to_one_limit(tmp_path: Path) -> None:
    fill(tmp_path / ".ello/skills", 10, 1000)
    source = LocalEnvironment(tmp_path)

    first = await catalog(SkillCatalogSource(source, None))
    rendered = lines(first)

    limit = (CATALOG_BUDGET - 10 * (5 + 4) - 9) // 10
    assert all(line.endswith("…") and len(line) == 9 + limit for line in rendered)
    assert sum(map(len, rendered)) + len(rendered) - 1 <= CATALOG_BUDGET
    assert await catalog(SkillCatalogSource(source, None)) == first


async def test_too_many_skills_list_only_names(tmp_path: Path) -> None:
    fill(tmp_path / ".ello/skills", 300, 30)
    rendered = lines(await catalog(SkillCatalogSource(LocalEnvironment(tmp_path), None)))
    assert len(rendered) == 300
    assert rendered[:2] == ["- s-000", "- s-001"]


async def test_catalog_is_read_once_but_new_skills_can_still_be_found(tmp_path: Path) -> None:
    skills = tmp_path / ".ello/skills"
    write_skill(skills, "first")
    env = CountingEnvironment(tmp_path)
    source = SkillCatalogSource(env, None)

    parts = await source.contribute(REQUEST)
    reads = env.counter.calls
    write_skill(skills, "second")

    assert await source.contribute(REQUEST) is parts
    assert env.counter.calls == reads
    assert lines(await catalog(source)) == ["- first: Use for first."]
    assert isinstance(await find_skill(env, None, "second"), LoadedSkill)


async def test_failed_first_read_is_not_cached(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    write_skill(tmp_path / ".ello/skills", "only")
    env = LocalEnvironment(tmp_path)
    source = SkillCatalogSource(env, None)

    async def broken(*args: Any, **kwargs: Any) -> Any:
        raise RuntimeError("disk vanished")

    with monkeypatch.context() as patch:
        patch.setattr(env.files, "list", broken)
        with pytest.raises(RuntimeError, match="disk vanished"):
            await source.contribute(REQUEST)

    assert lines(await catalog(source)) == ["- only: Use for only."]


async def test_cancelled_first_read_is_not_cached(tmp_path: Path) -> None:
    write_skill(tmp_path / ".ello/skills", "only")
    source = SkillCatalogSource(LocalEnvironment(tmp_path), None)

    task = asyncio.create_task(source.contribute(REQUEST))
    await asyncio.sleep(0)
    assert not task.done()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task

    assert lines(await catalog(source)) == ["- only: Use for only."]


async def test_problems_are_logged_as_warnings_and_kept_out_of_the_catalog(tmp_path: Path) -> None:
    broken = tmp_path / ".ello/skills/broken/SKILL.md"
    broken.parent.mkdir(parents=True)
    broken.write_text("no frontmatter")
    write_skill(tmp_path / ".ello/skills", "fine")
    records: list[str] = []
    handler = logger.add(records.append, level="WARNING", format="{message}")
    try:
        text = await catalog(SkillCatalogSource(LocalEnvironment(tmp_path), None))
    finally:
        logger.remove(handler)
    assert lines(text) == ["- fine: Use for fine."]
    assert records == [f"Skipped invalid skill {broken}: missing YAML frontmatter\n"]


async def test_catalog_respects_allowed_skills_whitelist(tmp_path: Path) -> None:
    skills = tmp_path / ".ello/skills"
    write_skill(skills, "alpha", "Alpha desc")
    write_skill(skills, "beta", "Beta desc")
    env = LocalEnvironment(tmp_path)

    only_beta = await catalog(SkillCatalogSource(env, None, allowed_skills=("beta",)))
    assert lines(only_beta) == ["- beta: Beta desc"]
    assert await catalog(SkillCatalogSource(env, None, allowed_skills=())) is None
