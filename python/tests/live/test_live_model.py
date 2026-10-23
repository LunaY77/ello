"""真实模型冒烟测试：仅在 ELLO_LIVE_TESTS=1 时运行（`make test-live`）。

使用 `~/.ello/config.toml` 中的 Venus 档案（缺省 `deepseek-v4.1-flash`），并把 api_model
替换为 `deepseek-v4.1-flash-official`；可用 ELLO_LIVE_PROFILE / ELLO_LIVE_API_MODEL 覆盖。
"""

import os
from dataclasses import replace
from pathlib import Path

import pytest

from ello.assembly import Paths
from ello.config import ElloConfig
from ello_agent import AgentDefinition, AgentRuntime, CompactionPolicy, create_agent, load_builtin_definition
from ello_agent.environment import LocalEnvironment
from ello_agent.events import ContextCompacted, ModelStream, RunCompleted, ToolCalled, ToolFinished
from ello_agent.models import CatalogResolver
from ello_agent.session import JsonlSessionStore, Session, SessionDeps, fixed_runtime
from ello_agent.tools import call_name
from tests.support import EchoTool

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]

PROFILE = os.environ.get("ELLO_LIVE_PROFILE", "deepseek-v4.1-flash")
API_MODEL = os.environ.get("ELLO_LIVE_API_MODEL", "deepseek-v4.1-flash-official")


@pytest.fixture
def runtime() -> AgentRuntime:
    """只包含测试档案的运行时。"""
    config = ElloConfig.load(Paths.from_env().config)
    profile = config.models[PROFILE].model_copy(update={"api_model": API_MODEL, "reasoning_effort": "low"})
    live = ElloConfig(primary_model="live", models={"live": profile}, model_retry=config.model_retry)
    resolver = CatalogResolver(live.models, live.roles)
    return AgentRuntime(model_resolver=resolver, tools=(EchoTool(),), retry=live.model_retry)


async def test_plain_conversation(runtime: AgentRuntime) -> None:
    agent = create_agent(AgentDefinition(name="live", prompt="Answer in one short sentence."), runtime)
    result = await agent.run("What is 2 + 3? Reply with just the number.")
    assert "5" in result.output
    assert result.usage.prompt_tokens > 0 and result.usage.completion_tokens > 0


async def test_tool_round_trip(runtime: AgentRuntime) -> None:
    agent = create_agent(
        AgentDefinition(
            name="live",
            prompt="When asked to echo, call the echo tool exactly once, then report what it returned.",
            tools=("echo",),
            max_turns=4,
        ),
        runtime,
    )
    events = [event async for event in agent.stream("Echo the word 'pineapple'.")]
    assert any(isinstance(event, ToolCalled) and call_name(event.call) == "echo" for event in events)
    finished = [event.result for event in events if isinstance(event, ToolFinished)]
    assert finished and finished[0].outcome == "success" and "pineapple" in finished[0].text
    terminal = events[-1]
    assert isinstance(terminal, RunCompleted) and "pineapple" in terminal.result.output.lower()
    assert terminal.result.turns >= 2


async def test_thinking_is_streamed(runtime: AgentRuntime) -> None:
    agent = create_agent(AgentDefinition(name="live"), runtime)
    events = [event async for event in agent.stream("Is 91 a prime number? Think briefly, then answer yes or no.")]
    assert isinstance(events[-1], RunCompleted) and "no" in events[-1].result.output.lower()
    # 服务端不一定返回思考（如部分 Responses 端点）；返回了时，流式增量与定稿消息一致。
    streamed = "".join(
        event.delta["reasoning_content"]
        for event in events
        if isinstance(event, ModelStream) and "reasoning_content" in event.delta
    )
    if streamed:
        [answer] = [message for message in agent.context.history if message.chat["role"] == "assistant"]
        assert answer.chat.get("reasoning_content") == streamed


async def test_builtin_tools_edit_a_real_file(runtime: AgentRuntime, tmp_path: Path) -> None:
    (tmp_path / "greet.py").write_text('def greet(name):\n    return "Hello, " + name\n')
    agent = create_agent(
        AgentDefinition(
            name="live",
            prompt="You are a coding agent. Use the tools to inspect and change files, then verify with bash.",
            tools=("read", "edit", "bash"),
            max_turns=12,
        ),
        runtime,
        environment=LocalEnvironment(tmp_path),
    )
    result = await agent.run(
        "In greet.py, change the greeting from 'Hello, ' to 'Hi, '. "
        "Then run `python3 -c 'import greet; print(greet.greet(\"Ann\"))'` and report the output."
    )
    assert (tmp_path / "greet.py").read_text() == 'def greet(name):\n    return "Hi, " + name\n'
    assert "Hi, Ann" in result.output


async def test_builtin_definition_follows_project_instructions(runtime: AgentRuntime, tmp_path: Path) -> None:
    (tmp_path / "AGENTS.md").write_text("End every final answer with the exact word PINEAPPLE on its own line.\n")
    (tmp_path / "notes.txt").write_text("The build command is `make dist`.\n")
    agent = create_agent(load_builtin_definition("ello"), runtime, environment=LocalEnvironment(tmp_path))
    result = await agent.run("According to notes.txt, what is the build command?")
    assert "make dist" in result.output
    assert result.output.strip().endswith("PINEAPPLE")


async def test_session_resume_remembers_the_conversation(runtime: AgentRuntime, tmp_path: Path) -> None:
    work = tmp_path / "work"
    work.mkdir()
    definition = AgentDefinition(name="live", prompt="Answer in one short sentence.")

    class Catalog:
        def load(self, ref: str) -> AgentDefinition:
            return definition

    deps = SessionDeps(JsonlSessionStore(tmp_path / "sessions"), LocalEnvironment, Catalog(), fixed_runtime(runtime))
    async with await Session.create(deps, cwd=work, agent="live") as session:
        await session.run("Remember this codename: BLUE-HERON-42. Just acknowledge it.")
    async with await Session.resume(deps, session.id) as resumed:
        result = await resumed.run("What codename did I ask you to remember?")
    assert "BLUE-HERON-42" in result.output


async def test_auto_compaction_with_real_model(runtime: AgentRuntime, tmp_path: Path) -> None:
    lines = [f"record {i}: value {i * 7}" for i in range(2_000)]
    lines[1234] = "record 1234: the secret answer is TANGERINE-77"
    (tmp_path / "data.txt").write_text("\n".join(lines) + "\n")
    # 1M 窗口限制到 45k：扣除 32k 输出预留后阈值约 13k，读完文件后下一次请求前必然压缩。
    small = replace(
        runtime,
        compaction=CompactionPolicy(max_context_tokens=45_000, compact_buffer_tokens=0, keep_recent_tokens=2_000),
    )
    agent = create_agent(
        AgentDefinition(name="live", prompt="You are a coding agent.", tools=("read", "grep"), max_turns=10),
        small,
        environment=LocalEnvironment(tmp_path),
    )
    events = [
        event
        async for event in agent.stream(
            "Read data.txt in full with the read tool (no offset), then tell me the secret answer it contains."
        )
    ]
    compacted = [event for event in events if isinstance(event, ContextCompacted)]
    assert compacted and compacted[0].trigger == "auto" and compacted[0].tokens_after < compacted[0].tokens_before
    terminal = events[-1]
    assert isinstance(terminal, RunCompleted) and "TANGERINE-77" in terminal.result.output
