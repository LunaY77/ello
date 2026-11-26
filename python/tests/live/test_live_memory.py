"""Memory 端到端验收：真实模型下的关闭补抽、空闲触发、新会话遵守记忆、模型主动写入。

仅在 ELLO_LIVE_TESTS=1 时运行。临时 ELLO_HOME，配置复制自 `$ELLO_HOME/config.toml`，`build` 装配，
会话挂上 `assembly.hooks`。
"""

import asyncio
import os
import subprocess
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import Assembly, Paths, build
from tests.live.support import WriteConfig, facade_deps
from tests.support import HookedSessions

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


def make_assembly(write_config: WriteConfig, home: Path, extra: str = "") -> Assembly:
    write_config(home, extra)
    assembly = build(Paths(home))
    assembly.deps = facade_deps(assembly.deps)
    return assembly


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    path = tmp_path / "repo"
    path.mkdir()
    for args in (["init", "-q"], ["config", "user.email", "t@example.test"], ["config", "user.name", "T"]):
        subprocess.run(["git", *args], cwd=path, check=True)
    return path


@pytest.fixture
async def home(tmp_path: Path) -> AsyncIterator[Path]:
    yield tmp_path / "home"
    logger.remove()


async def converse(sessions: HookedSessions, cwd: Path, text: str, agent: str = "ello") -> str:
    session = await sessions.create(cwd=cwd, agent=agent)
    await session.run(text)
    return session.id


def bodies(home: Path) -> str:
    return "\n".join(path.read_text() for path in (home / "memory").glob("*.md") if path.name != "MEMORY.md")


async def test_preference_is_extracted_on_close_and_followed_by_a_new_session(
    home: Path, repo: Path, write_config: WriteConfig
) -> None:
    assembly = make_assembly(write_config, home)
    sessions = HookedSessions(assembly.deps, ())
    assert assembly.memory is not None
    try:
        session_id = await converse(
            sessions,
            repo,
            "From now on, every commit message I ask for must start with [mem]. Reply with one short sentence.",
        )
        await sessions.close(session_id)
        assembly.memory.schedule(session_id)
        await assembly.memory.drain(300)
        assert "[mem]" in bodies(home)

        await converse(sessions, repo, "Create a file notes.txt containing hello and commit it.")
        subject = subprocess.run(
            ["git", "log", "-1", "--format=%s"], cwd=repo, check=True, capture_output=True, text=True
        ).stdout
        assert subject.startswith("[mem]"), subject
    finally:
        await sessions.close_all()
        await assembly.memory.drain(0)
        await assembly.close()


async def test_idle_session_is_extracted_without_closing(home: Path, repo: Path, write_config: WriteConfig) -> None:
    # 主会话的定义没有 memory 工具：只有后台抽取能写入。
    (home / "agents").mkdir(parents=True)
    (home / "agents" / "chat.md").write_text(
        "---\nname: chat\ndescription: Chat agent\nmodel: primary\ntools: [read]\n---\nYou chat.\n"
    )
    assembly = make_assembly(write_config, home, "[memory]\nextract_idle_minutes = 0.05")
    sessions = HookedSessions(assembly.deps, ())
    assert assembly.memory is not None
    try:
        sid = await converse(
            sessions,
            repo,
            "For context: I am a backend engineer and I prefer answers in short bullet points. "
            "Reply with one short sentence.",
            agent="chat",
        )
        assembly.memory.idle(sid)
        for _ in range(120):
            if (home / "memory").is_dir() and "bullet" in bodies(home).lower():
                break
            await asyncio.sleep(1)
        assert "bullet" in bodies(home).lower()
    finally:
        await sessions.close_all()
        await assembly.memory.drain(0)
        await assembly.close()


async def test_model_saves_memory_when_asked(home: Path, repo: Path, write_config: WriteConfig) -> None:
    assembly = make_assembly(write_config, home, "[memory]\nextract = false")
    sessions = HookedSessions(assembly.deps, ())
    try:
        await converse(
            sessions, repo, "Please remember that my staging dashboard is https://grafana.example.test/d/42."
        )
        assert "grafana.example.test/d/42" in bodies(home)
        assert "(reference)" in (home / "memory" / "MEMORY.md").read_text()
    finally:
        await sessions.close_all()
        await assembly.close()
