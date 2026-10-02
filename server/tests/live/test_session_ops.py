"""会话操作端到端验收：真实模型下 fork 与 rewind 只让模型看到分支点之前的对话。

仅在 ELLO_LIVE_TESTS=1 时运行。使用临时 ELLO_HOME，配置复制自 `~/.ello/config.toml`。
"""

import os
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from loguru import logger
from pydantic_ai.messages import ModelRequest, UserPromptPart

from ello_server.assembly import LOCAL, Assembly, Paths, build
from ello_server.session import MessageRecord, Session, fork_session
from tests.live.test_live_print import PROFILE

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


@pytest.fixture
async def assembly(tmp_path: Path) -> AsyncIterator[Assembly]:
    home = tmp_path / "home"
    home.mkdir()
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + "\n")
    (home / "config.toml").chmod(0o600)
    built = build(LOCAL, Paths(home))
    yield built
    await built.close()
    logger.remove()


async def second_input(assembly: Assembly, session_id: str) -> int:
    records = await assembly.deps.store.read(session_id)
    inputs = [
        r.seq
        for r in records
        if isinstance(r, MessageRecord)
        and isinstance(r.data, ModelRequest)
        and all(isinstance(p, UserPromptPart) for p in r.data.parts)
    ]
    return inputs[1]


async def test_a_fork_before_the_second_turn_only_knows_the_first_code(assembly: Assembly, tmp_path: Path) -> None:
    deps = assembly.deps
    async with await Session.create(deps, cwd=tmp_path, agent=LOCAL.default_agent) as session:
        await session.run("Remember the code word ALPHA-731. Reply only with OK.")
        await session.run("Also remember the code word BRAVO-284. Reply only with OK.")
        source = session.id
    header = await fork_session(deps.store, source, before=await second_input(assembly, source))
    question = "Which code words have I told you? List them, nothing else; do not use tools."
    async with await Session.resume(deps, header.id) as branch:
        branched = (await branch.run(question)).output
    async with await Session.resume(deps, source) as original:
        full = (await original.run(question)).output
    assert "ALPHA-731" in branched and "BRAVO-284" not in branched, branched
    assert "ALPHA-731" in full and "BRAVO-284" in full, full


async def test_rewind_replaces_the_second_turn(assembly: Assembly, tmp_path: Path) -> None:
    deps = assembly.deps
    async with await Session.create(deps, cwd=tmp_path, agent=LOCAL.default_agent) as session:
        await session.run("Remember the code word ALPHA-731. Reply only with OK.")
        await session.run("Also remember the code word CHARLIE-552. Reply only with OK.")
        source = session.id
    header = await fork_session(deps.store, source, before=await second_input(assembly, source))
    async with await Session.resume(deps, header.id) as branch:
        answer = (await branch.run("Repeat every code word I have told you; do not use tools.")).output
    assert "ALPHA-731" in answer and "CHARLIE-552" not in answer, answer
