"""Skill 经 Agent 公共 API 的闭环：catalog 进入系统指令，模型调用 skill 后拿到正文与目录，系统指令保持不变。"""

from collections.abc import AsyncIterator
from pathlib import Path

from ello_agent import AgentDefinition, AgentRuntime, DirectoryLibrary, create_agent
from ello_agent.environment import LocalEnvironment
from ello_agent.messages import JsonObject
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.skills import SkillCatalogSource
from tests.support import tool_call, write_skill


async def test_model_sees_catalog_loads_skill_and_system_prompt_stays_stable(tmp_path: Path) -> None:
    home, repo = tmp_path / "home", tmp_path / "repo"
    (repo / ".git").mkdir(parents=True)
    write_skill(repo / ".ello/skills", "commit-message", "Rules for commit messages.", body="Start with `[fixture]`.")
    write_skill(home / "skills", "review", "Review code.")
    systems: list[str] = []
    results: list[str] = []

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
        systems.append("\n".join(m["content"] for m in messages if m["role"] == "system"))
        last = messages[-1]
        if last["role"] == "tool":
            results.append(last["content"])
        if len(systems) == 1:
            yield tool_call("skill", '{"skill": "commit-message"}')
        else:
            yield "done"

    environment = LocalEnvironment(repo)
    library = DirectoryLibrary(home)
    runtime = AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(model).resolved()), library=library)
    agent = create_agent(
        AgentDefinition(name="test", prompt="base", tools=("skill",)),
        runtime,
        environment=environment,
        sources=(SkillCatalogSource(environment, library),),
    )

    assert (await agent.run("commit the fix")).output == "done"
    assert (await agent.run("thanks")).output == "done"

    first, second, third = systems
    assert "<available-skills>" in first
    assert "- commit-message: Rules for commit messages.\n- review: Review code." in first
    assert results == ["Base directory for this skill: .ello/skills/commit-message\n\nStart with `[fixture]`."]
    assert second == first and third == first
