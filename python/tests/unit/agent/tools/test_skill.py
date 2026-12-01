"""skill 工具：两级加载与路径显示、名称前缀、错误文案、参数校验、metadata 与展示、固定的工具定义。"""

from pathlib import Path

import pytest

from ello_agent import DirectoryLibrary
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import ToolError
from ello_agent.queue import SteerQueue
from ello_agent.tasks import TaskRegistry
from ello_agent.tools import FileReadState, ToolContext, ToolDisplay, ToolRegistry, ToolRound, ToolScheduler
from ello_agent.tools.builtin import SkillArgs, SkillTool
from tests.support import call_of, invoke, invoke_output, write_skill

skill = SkillTool()

DESCRIPTION = (
    "Load a skill: task-specific instructions stored in a SKILL.md file. The available skills are listed in the "
    "system prompt under <available-skills>. When the task matches a skill's description, load the skill before "
    "starting the task and follow its instructions. If the user names a skill, load it by that name even if it is "
    "not listed. Paths mentioned in a skill are relative to the skill directory shown in the result; read or run "
    "those files with the other tools only when the instructions call for them. Do not load a skill again while its "
    "instructions are still in the conversation."
)


@pytest.fixture
def home(tmp_path: Path) -> Path:
    """用户级目录。"""
    path = tmp_path / "home"
    path.mkdir()
    return path


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    """执行目录，也是 git 根。"""
    path = tmp_path / "repo"
    (path / ".git").mkdir(parents=True)
    return path


@pytest.fixture
def ctx(repo: Path, home: Path) -> ToolContext:
    """执行目录为 repo、用户级目录为 home 的工具上下文。"""
    return ToolContext("agent", TaskRegistry(), FileReadState(), LocalEnvironment(repo), library=DirectoryLibrary(home))


async def test_project_skill_shows_a_relative_directory(ctx: ToolContext, repo: Path) -> None:
    write_skill(
        repo / ".ello/skills", "commit-message", body="Start every subject with `[fixture]`.\n\nThen a summary."
    )
    assert await invoke(skill, ctx, skill="commit-message") == (
        "Base directory for this skill: .ello/skills/commit-message\n\nStart every subject with `[fixture]`.\n\n"
        "Then a summary."
    )


async def test_user_skill_shows_an_absolute_directory(ctx: ToolContext, home: Path) -> None:
    write_skill(home / "skills", "review", body="Review it.")
    output = await invoke_output(skill, ctx, skill="review")
    assert skill.to_content(output) == f"Base directory for this skill: {home / 'skills/review'}\n\nReview it."
    assert skill.metadata(output) == {"level": "user"}
    assert skill.result_summary(output) == "Loaded user skill"


async def test_project_wins_and_invalid_project_falls_back_to_user(ctx: ToolContext, repo: Path, home: Path) -> None:
    write_skill(home / "skills", "both", body="user body")
    write_skill(repo / ".ello/skills", "both", body="project body")
    write_skill(home / "skills", "shadowed", body="user fallback")
    (repo / ".ello/skills/shadowed").mkdir()
    (repo / ".ello/skills/shadowed/SKILL.md").write_text("no frontmatter")

    both = await invoke_output(skill, ctx, skill="both")
    assert (both.body, skill.metadata(both)) == ("project body", {"level": "project"})
    assert (await invoke_output(skill, ctx, skill="shadowed")).body == "user fallback"


@pytest.mark.parametrize("name", ["/deploy", "$deploy", "  deploy  ", " /deploy"])
async def test_slash_and_dollar_prefixes_are_accepted(ctx: ToolContext, repo: Path, name: str) -> None:
    write_skill(repo / ".ello/skills", "deploy", body="Ship it.")
    assert (await invoke_output(skill, ctx, skill=name)).body == "Ship it."
    assert skill.display(SkillArgs(skill=name), repo) == ToolDisplay(title="Skill", summary="deploy")


async def test_disabled_model_invocation_skill_can_still_be_loaded(ctx: ToolContext, repo: Path) -> None:
    write_skill(repo / ".ello/skills", "manual", body="By hand.", **{"disable-model-invocation": "true"})
    assert (await invoke_output(skill, ctx, skill="manual")).body == "By hand."


async def test_edited_skill_is_reloaded(ctx: ToolContext, repo: Path) -> None:
    path = write_skill(repo / ".ello/skills", "live", body="old")
    assert (await invoke_output(skill, ctx, skill="live")).body == "old"
    path.write_text(path.read_text().replace("old", "new"))
    assert (await invoke_output(skill, ctx, skill="live")).body == "new"


async def test_unknown_name_lists_every_available_skill(ctx: ToolContext, repo: Path, home: Path) -> None:
    write_skill(repo / ".ello/skills", "beta")
    write_skill(home / "skills", "alpha", **{"disable-model-invocation": "true"})
    with pytest.raises(ToolError, match=r"^Unknown skill: gamma\. Available skills: alpha, beta$"):
        await invoke(skill, ctx, skill="gamma")


async def test_unknown_name_without_any_skill(ctx: ToolContext) -> None:
    with pytest.raises(ToolError, match=r"^Unknown skill: gamma\. No skills are available\.$"):
        await invoke(skill, ctx, skill="gamma")


async def test_invalid_skill_reports_path_and_rule(ctx: ToolContext, repo: Path) -> None:
    (repo / ".ello/skills/broken").mkdir(parents=True)
    (repo / ".ello/skills/broken/SKILL.md").write_text("---\nname: broken\n---\nbody\n")
    with pytest.raises(ToolError) as raised:
        await invoke(skill, ctx, skill="broken")
    assert raised.value.message == (
        "Skill broken is invalid: .ello/skills/broken/SKILL.md: missing required field 'description'"
    )


async def test_path_like_names_do_not_read_outside_files(ctx: ToolContext, tmp_path: Path) -> None:
    write_skill(tmp_path / "outside", "secret", body="leaked")
    for name in ("../../outside/secret", "../secret", "a/b"):
        with pytest.raises(ToolError, match=rf"^Unknown skill: {name}\. No skills are available\.$"):
            await invoke(skill, ctx, skill=name)


async def test_empty_argument_asks_the_model_to_retry(ctx: ToolContext) -> None:
    tool_round = ToolRound([call_of("skill", '{"skill": ""}', "c1"), call_of("skill", "{}", "c2")])
    await ToolScheduler(ToolRegistry((skill,)), ctx, SteerQueue()).run(tool_round, lambda event: None)
    assert all(result.outcome == "retry" for result in tool_round.results())


async def test_without_environment() -> None:
    bare = ToolContext("agent", TaskRegistry(), FileReadState())
    with pytest.raises(ToolError, match="This agent has no execution environment"):
        await invoke(skill, bare, skill="any")


async def test_failed_lookup_is_a_failed_tool_result(ctx: ToolContext) -> None:
    tool_round = ToolRound([call_of("skill", '{"skill": "missing"}', "c1")])
    await ToolScheduler(ToolRegistry((skill,)), ctx, SteerQueue()).run(tool_round, lambda event: None)
    [result] = tool_round.results()
    assert result.outcome == "failed"


async def test_tool_definition_is_fixed_regardless_of_skills(ctx: ToolContext, repo: Path) -> None:
    before = skill.definition()
    write_skill(repo / ".ello/skills", "added")
    assert skill.definition() == before
    assert before["description"] == DESCRIPTION
    assert before["parameters"] == {
        "description": "skill 参数。",
        "properties": {
            "skill": {
                "description": 'Name of the skill, for example "commit-message"',
                "minLength": 1,
                "title": "Skill",
                "type": "string",
            }
        },
        "required": ["skill"],
        "title": "SkillArgs",
        "type": "object",
    }
    assert (skill.read_only, skill.concurrent_safe, skill.execution_mode, skill.timeout) == (
        True,
        True,
        "blocking",
        None,
    )


async def test_skill_tool_enforces_allowed_skills_whitelist(repo: Path, home: Path) -> None:
    write_skill(repo / ".ello/skills", "allowed-one", body="Allowed steps.")
    write_skill(repo / ".ello/skills", "blocked-one", body="Secret steps.")
    scoped_ctx = ToolContext(
        "agent",
        TaskRegistry(),
        FileReadState(),
        LocalEnvironment(repo),
        library=DirectoryLibrary(home),
        allowed_skills=("allowed-one",),
    )

    assert (await invoke_output(skill, scoped_ctx, skill="allowed-one")).body == "Allowed steps."
    with pytest.raises(ToolError, match=r"^Unknown skill: blocked-one\. Available skills: allowed-one$"):
        await invoke(skill, scoped_ctx, skill="blocked-one")
