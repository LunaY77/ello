"""Skill 经 Agent 公共 API 的闭环：catalog 进入系统指令，模型调用 skill 后拿到正文与目录，系统指令保持不变。"""

from collections.abc import AsyncIterator
from pathlib import Path

from pydantic_ai.messages import ModelMessage, ModelRequest, SystemPromptPart, ToolReturnPart
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls, FunctionModel

from ello_server.agent import AgentDefinition, AgentRuntime, create_agent
from ello_server.agent.skills import SkillCatalogSource
from ello_server.environment import LocalEnvironment
from ello_server.models import StaticResolver
from tests.support import tool_call, write_skill


async def test_model_sees_catalog_loads_skill_and_system_prompt_stays_stable(tmp_path: Path) -> None:
    home, repo = tmp_path / "home", tmp_path / "repo"
    (repo / ".git").mkdir(parents=True)
    write_skill(repo / ".ello/skills", "commit-message", "Rules for commit messages.", body="Start with `[fixture]`.")
    write_skill(home / "skills", "review", "Review code.")
    systems: list[str] = []
    results: list[str] = []

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str | DeltaToolCalls]:
        systems.append("\n".join(p.content for m in messages for p in m.parts if isinstance(p, SystemPromptPart)))
        last = messages[-1]
        assert isinstance(last, ModelRequest)
        results.extend(str(part.content) for part in last.parts if isinstance(part, ToolReturnPart))
        if len(systems) == 1:
            yield tool_call("skill", '{"skill": "commit-message"}')
        else:
            yield "done"

    environment = LocalEnvironment(repo)
    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=model)), user_dir=home)
    agent = create_agent(
        AgentDefinition(name="test", prompt="base", tools=("skill",)),
        runtime,
        environment=environment,
        sources=(SkillCatalogSource(environment, home),),
    )

    assert (await agent.run("commit the fix")).output == "done"
    assert (await agent.run("thanks")).output == "done"

    first, second, third = systems
    assert "<available-skills>" in first
    assert "- commit-message: Rules for commit messages.\n- review: Review code." in first
    assert results == ["Base directory for this skill: .ello/skills/commit-message\n\nStart with `[fixture]`."]
    assert second == first and third == first
