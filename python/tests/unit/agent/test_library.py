"""DirectoryLibrary：用户级指令、Skill 与定义；Ello 服务优先使用用户级定义。"""

from pathlib import Path

import pytest

from ello_agent import DirectoryLibrary, Instructions
from ello_agent.skills import LoadedSkill, SkillLevel
from tests.support import write_skill


async def test_instructions_in_order_without_duplicates_or_blanks(tmp_path: Path) -> None:
    (tmp_path / "AGENTS.md").write_text(" shared \n")
    (tmp_path / "ELLO.md").write_text("shared")
    assert await DirectoryLibrary(tmp_path).instructions() == [
        Instructions(origin=str(tmp_path / "AGENTS.md"), text="shared")
    ]
    (tmp_path / "ELLO.md").write_text("ello only")
    (tmp_path / "AGENTS.md").write_text("   ")
    assert [i.text for i in await DirectoryLibrary(tmp_path).instructions()] == ["ello only"]


async def test_a_missing_root_has_nothing(tmp_path: Path) -> None:
    library = DirectoryLibrary(tmp_path / "missing")
    assert await library.instructions() == []
    assert await library.skills() == ([], [])
    assert await library.skill("any") is None
    assert library.definition("any") is None


async def test_skills_are_user_level(tmp_path: Path) -> None:
    write_skill(tmp_path / "skills", "review")
    library = DirectoryLibrary(tmp_path)
    [skill], problems = await library.skills()
    assert (skill.name, skill.level, problems) == ("review", SkillLevel.USER, [])
    found = await library.skill("review")
    assert isinstance(found, LoadedSkill) and found.skill.level == SkillLevel.USER
    assert await library.skill("../review") is None


def test_user_definitions_override_builtins_by_name(tmp_path: Path) -> None:
    agents = tmp_path / "agents"
    agents.mkdir()
    from ello.agents import AgentCatalog

    (agents / "ello.md").write_text(
        "---\ndescription: 我的主助手\ndelegable: false\ntools: [delegate,timer,send_message]\n---\nMy own ello.\n"
    )
    (agents / "helper.md").write_text("---\ndescription: 帮手\n---\nHelp.\n")
    catalog = AgentCatalog(agents)
    assert catalog.load("ello").prompt == "My own ello."
    assert catalog.load("helper").prompt == "Help."
    with pytest.raises(FileNotFoundError):
        catalog.load("absent")
    assert DirectoryLibrary(tmp_path).definition("../agents/helper") is None
    (agents / "broken.md").write_text("no frontmatter")
    with pytest.raises(ValueError):
        AgentCatalog(agents)
