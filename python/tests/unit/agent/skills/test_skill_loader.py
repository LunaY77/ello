"""list_skills 与 find_skill：两级目录与覆盖、项目根、frontmatter 校验、无效项与读取失败。"""

import os
import sys
from pathlib import Path

import pytest

from ello_agent import DirectoryLibrary
from ello_agent.environment import LocalEnvironment
from ello_agent.skills import LoadedSkill, SkillLevel, SkillList, SkillLoader, SkillProblem, find_skill, list_skills
from tests.support import symlinks_supported, write_skill


@pytest.fixture
def home(tmp_path: Path) -> Path:
    """用户级目录；skill 位于 home/skills。"""
    path = tmp_path / "home"
    path.mkdir()
    return path


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    """git 根目录；项目级 skill 位于 repo/.ello/skills。"""
    path = tmp_path / "repo"
    (path / ".git").mkdir(parents=True)
    (path / "pkg").mkdir()
    return path


def names(listed: SkillList) -> list[tuple[str, SkillLevel]]:
    """列表中每个 skill 的名称与级别。"""
    return [(skill.name, skill.level) for skill in listed.skills]


async def test_lists_both_levels_sorted_and_project_overrides_user(home: Path, repo: Path) -> None:
    write_skill(home / "skills", "review")
    write_skill(home / "skills", "commit-message", "user version")
    project = write_skill(repo / ".ello/skills", "commit-message", "project version")
    write_skill(repo / ".ello/skills", "deploy")

    listed = await list_skills(LocalEnvironment(repo), DirectoryLibrary(home))

    assert names(listed) == [
        ("commit-message", SkillLevel.PROJECT),
        ("deploy", SkillLevel.PROJECT),
        ("review", SkillLevel.USER),
    ]
    assert listed.skills[0].description == "project version"
    assert listed.skills[0].path == project
    assert listed.skills[0].model_invocable
    assert listed.problems == ()


async def test_subdirectory_reads_git_root_skills_only(repo: Path) -> None:
    write_skill(repo / ".ello/skills", "root-skill")
    write_skill(repo / "pkg/.ello/skills", "nested-skill")
    assert names(await list_skills(LocalEnvironment(repo / "pkg"), None)) == [("root-skill", SkillLevel.PROJECT)]


async def test_outside_git_reads_working_directory(tmp_path: Path) -> None:
    (tmp_path / "plain").mkdir()
    write_skill(tmp_path / "plain/.ello/skills", "here")
    assert names(await list_skills(LocalEnvironment(tmp_path / "plain"), None)) == [("here", SkillLevel.PROJECT)]


async def test_missing_directories_give_an_empty_list(home: Path, repo: Path) -> None:
    assert await list_skills(LocalEnvironment(repo), DirectoryLibrary(home)) == SkillList(skills=(), problems=())
    assert await list_skills(LocalEnvironment(repo), None) == SkillList(skills=(), problems=())


async def test_same_directory_for_both_levels_is_scanned_once_as_user(home: Path) -> None:
    # 执行目录就是 home 的父目录（例如在 ~ 下运行）：<项目根>/.ello/skills 与 <user_dir>/skills 相同。
    root = home.parent / "user-home"
    write_skill(root / ".ello/skills", "only")
    listed = await list_skills(LocalEnvironment(root), DirectoryLibrary(root / ".ello"))
    assert names(listed) == [("only", SkillLevel.USER)]


async def test_candidates_skip_dot_entries_files_and_directories_without_skill_md(repo: Path) -> None:
    skills = repo / ".ello/skills"
    write_skill(skills, "real")
    write_skill(skills, ".hidden")
    (skills / "notes").mkdir()
    (skills / "README.md").write_text("not a skill")
    write_skill(skills / "real/deeper", "nested")
    listed = await list_skills(LocalEnvironment(repo), None)
    assert names(listed) == [("real", SkillLevel.PROJECT)]
    assert listed.problems == ()


@pytest.mark.skipif(not symlinks_supported(), reason="requires symlink creation privilege")
async def test_skill_md_linked_to_a_directory_is_skipped_silently(repo: Path, tmp_path: Path) -> None:
    (tmp_path / "elsewhere").mkdir()
    (repo / ".ello/skills/x").mkdir(parents=True)
    os.symlink(tmp_path / "elsewhere", repo / ".ello/skills/x/SKILL.md")
    assert await list_skills(LocalEnvironment(repo), None) == SkillList(skills=(), problems=())
    assert await find_skill(LocalEnvironment(repo), None, "x") is None


@pytest.mark.skipif(not symlinks_supported(), reason="requires symlink creation privilege")
async def test_symlinked_skill_directory_is_loaded(repo: Path, tmp_path: Path) -> None:
    write_skill(tmp_path / "shared", "linked")
    (repo / ".ello/skills").mkdir(parents=True)
    os.symlink(tmp_path / "shared/linked", repo / ".ello/skills/linked")
    found = await find_skill(LocalEnvironment(repo), None, "linked")
    assert isinstance(found, LoadedSkill) and found.body == "Follow these steps."
    assert names(await list_skills(LocalEnvironment(repo), None)) == [("linked", SkillLevel.PROJECT)]


async def test_description_whitespace_is_collapsed_and_unknown_fields_ignored(repo: Path) -> None:
    write_skill(
        repo / ".ello/skills",
        "tidy",
        "|\n  Line one\n  and   line two.",
        **{"argument-hint": "[file]", "allowed-tools": "Bash(git:*)"},
    )
    [skill] = (await list_skills(LocalEnvironment(repo), None)).skills
    assert skill.description == "Line one and line two."


async def test_disable_model_invocation_is_listed_but_not_model_invocable(repo: Path) -> None:
    write_skill(repo / ".ello/skills", "manual", **{"disable-model-invocation": "true"})
    [skill] = (await list_skills(LocalEnvironment(repo), None)).skills
    assert not skill.model_invocable


INVALID = [
    ("bare", "no frontmatter\n", "missing YAML frontmatter"),
    ("bad-yaml", "---\nname: [bad\n---\nbody\n", "invalid YAML frontmatter: "),
    ("listy", "---\n- a\n---\nbody\n", "frontmatter must be a mapping"),
    ("no-name", "---\ndescription: d\n---\nbody\n", "missing required field 'name'"),
    ("no-desc", "---\nname: no-desc\n---\nbody\n", "missing required field 'description'"),
    ("num-desc", "---\nname: num-desc\ndescription: 3\n---\nbody\n", "field 'description' must be a string"),
    ("blank-desc", "---\nname: blank-desc\ndescription: '  '\n---\nbody\n", "description is empty"),
    ("bar", "---\nname: foo\ndescription: d\n---\nbody\n", "name 'foo' does not match directory 'bar'"),
    ("Upper", "---\nname: Upper\ndescription: d\n---\nbody\n", "name must be lowercase letters"),
    ("snake_case", "---\nname: snake_case\ndescription: d\n---\nbody\n", "name must be lowercase letters"),
    ("long", f"---\nname: long\ndescription: {'d' * 1025}\n---\nbody\n", "description exceeds 1024 characters"),
    (
        "flag",
        "---\nname: flag\ndescription: d\ndisable-model-invocation: 1\n---\nbody\n",
        "disable-model-invocation must be true or false",
    ),
    ("empty-body", "---\nname: empty-body\ndescription: d\n---\n  \n", "body is empty"),
    ("huge", f"---\nname: huge\ndescription: d\n---\n{'x' * 64 * 1024}\n", "SKILL.md exceeds 64 KiB"),
]


@pytest.mark.parametrize(("directory", "text", "message"), INVALID, ids=[case[0] for case in INVALID])
async def test_invalid_skill_becomes_a_problem_without_affecting_others(
    repo: Path, directory: str, text: str, message: str
) -> None:
    skills = repo / ".ello/skills"
    write_skill(skills, "good")
    (skills / directory).mkdir()
    (skills / directory / "SKILL.md").write_text(text)

    listed = await list_skills(LocalEnvironment(repo), None)

    assert names(listed) == [("good", SkillLevel.PROJECT)]
    [problem] = listed.problems
    assert problem.path == skills / directory / "SKILL.md"
    assert problem.message.startswith(message)


async def test_name_longer_than_64_characters_is_invalid(repo: Path) -> None:
    write_skill(repo / ".ello/skills", "a" * 65)
    [problem] = (await list_skills(LocalEnvironment(repo), None)).problems
    assert problem.message.startswith("name must be lowercase letters")


async def test_invalid_project_skill_falls_back_to_user_skill(home: Path, repo: Path) -> None:
    write_skill(home / "skills", "shared", "user copy")
    broken = repo / ".ello/skills/shared/SKILL.md"
    broken.parent.mkdir(parents=True)
    broken.write_text("---\nname: shared\n---\nbody\n")

    listed = await list_skills(LocalEnvironment(repo), DirectoryLibrary(home))
    assert names(listed) == [("shared", SkillLevel.USER)]
    assert listed.problems == (SkillProblem(path=broken, message="missing required field 'description'"),)

    found = await find_skill(LocalEnvironment(repo), DirectoryLibrary(home), "shared")
    assert isinstance(found, LoadedSkill) and found.skill.level == SkillLevel.USER


@pytest.mark.skipif(
    sys.platform == "win32" or (hasattr(os, "geteuid") and os.geteuid() == 0),
    reason="requires POSIX non-root directory chmod(0) enforcement",
)
async def test_unreadable_skills_directory_is_one_problem_and_other_level_still_loads(home: Path, repo: Path) -> None:
    write_skill(home / "skills", "user-skill")
    locked = repo / ".ello/skills"
    write_skill(locked, "hidden")
    locked.chmod(0)
    try:
        listed = await list_skills(LocalEnvironment(repo), DirectoryLibrary(home))
    finally:
        locked.chmod(0o755)
    assert names(listed) == [("user-skill", SkillLevel.USER)]
    [problem] = listed.problems
    assert problem.path == locked and "Permission denied" in problem.message


async def test_find_skill_prefers_project_and_reads_the_current_file(home: Path, repo: Path) -> None:
    write_skill(home / "skills", "both", body="user body")
    path = write_skill(repo / ".ello/skills", "both", body="project body")
    env = LocalEnvironment(repo)

    found = await find_skill(env, DirectoryLibrary(home), "both")
    assert isinstance(found, LoadedSkill)
    assert (found.skill.level, found.skill.path, found.body) == (SkillLevel.PROJECT, path, "project body")

    path.write_text(path.read_text().replace("project body", "edited body"))
    found = await find_skill(env, DirectoryLibrary(home), "both")
    assert isinstance(found, LoadedSkill) and found.body == "edited body"


async def test_find_skill_missing_invalid_and_unsafe_names(home: Path, repo: Path, tmp_path: Path) -> None:
    env = LocalEnvironment(repo)
    broken = repo / ".ello/skills/broken/SKILL.md"
    broken.parent.mkdir(parents=True)
    broken.write_text("no frontmatter")
    write_skill(tmp_path / "outside", "secret")

    assert await find_skill(env, DirectoryLibrary(home), "absent") is None
    assert await find_skill(env, DirectoryLibrary(home), "broken") == SkillProblem(
        path=broken, message="missing YAML frontmatter"
    )
    for name in ("../../outside/secret", "a/b", "..", "", "Broken"):
        assert await find_skill(env, DirectoryLibrary(home), name) is None


async def test_find_skill_returns_the_project_problem_when_both_levels_are_invalid(home: Path, repo: Path) -> None:
    for skills in (home / "skills", repo / ".ello/skills"):
        (skills / "dup").mkdir(parents=True)
        (skills / "dup/SKILL.md").write_text("---\nname: dup\ndescription: d\n---\n")
    found = await find_skill(LocalEnvironment(repo), DirectoryLibrary(home), "dup")
    assert found == SkillProblem(path=repo / ".ello/skills/dup/SKILL.md", message="body is empty")


async def test_skill_loader_enforces_allowed_skills_whitelist(home: Path, repo: Path) -> None:
    write_skill(home / "skills", "review")
    write_skill(repo / ".ello/skills", "commit-message")
    write_skill(repo / ".ello/skills", "deploy")
    (repo / ".ello/skills/broken-blocked").mkdir(parents=True)
    (repo / ".ello/skills/broken-blocked/SKILL.md").write_text("no frontmatter")

    env = LocalEnvironment(repo)
    lib = DirectoryLibrary(home)
    scoped = SkillLoader(env, lib, allowed_skills=("commit-message", "review"))
    assert scoped.is_allowed("commit-message") and not scoped.is_allowed("deploy")

    listed = await scoped.list()
    assert names(listed) == [("commit-message", SkillLevel.PROJECT), ("review", SkillLevel.USER)]
    assert listed.problems == ()
    assert isinstance(await scoped.find("commit-message"), LoadedSkill)
    assert await scoped.find("deploy") is None

    empty = SkillLoader(env, lib, allowed_skills=())
    assert await empty.list() == SkillList(skills=(), problems=())
    assert await empty.find("commit-message") is None
