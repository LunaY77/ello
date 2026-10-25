"""Memory 端到端验收：真实模型下的关闭补抽、空闲触发、新会话遵守记忆、模型主动写入。

仅在 ELLO_LIVE_TESTS=1 时运行。临时 ELLO_HOME，配置复制自 `$ELLO_HOME/config.toml`，与 daemon 入口相同的装配
（`Engine(..., hooks=assembly.hooks)`）。
"""

import asyncio
import os
import subprocess
from collections.abc import AsyncIterator
from pathlib import Path

import pytest
from loguru import logger

from ello.assembly import LOCAL, Assembly, Paths, build
from ello.runtime import Engine
from tests.live.test_engine import until_idle
from tests.live.test_live_print import PROFILE

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


def make_assembly(home: Path, extra: str = "") -> Assembly:
    home.mkdir(exist_ok=True)
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + f"\n{extra}\n")
    (home / "config.toml").chmod(0o600)
    return build(LOCAL, Paths(home))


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


async def converse(engine: Engine, cwd: Path, text: str, agent: str = "ello") -> str:
    active = await engine.create(cwd=cwd, agent=agent)
    _, subscription = active.subscribe()
    await active.submit(text)
    await until_idle(subscription)
    return active.id


def bodies(home: Path) -> str:
    return "\n".join(path.read_text() for path in (home / "memory").glob("*.md") if path.name != "MEMORY.md")


async def test_preference_is_extracted_on_close_and_followed_by_a_new_session(home: Path, repo: Path) -> None:
    assembly = make_assembly(home)
    engine = Engine(assembly.deps, assembly.stores.queue, hooks=assembly.hooks)
    assert assembly.memory is not None
    try:
        session_id = await converse(
            engine,
            repo,
            "From now on, every commit message I ask for must start with [mem]. Reply with one short sentence.",
        )
        await engine.close(session_id)
        await assembly.memory.drain(300)
        assert "[mem]" in bodies(home)

        await converse(engine, repo, "Create a file notes.txt containing hello and commit it.")
        subject = subprocess.run(
            ["git", "log", "-1", "--format=%s"], cwd=repo, check=True, capture_output=True, text=True
        ).stdout
        assert subject.startswith("[mem]"), subject
    finally:
        await engine.stop()
        await assembly.memory.drain(0)
        await assembly.close()


async def test_idle_session_is_extracted_without_closing(home: Path, repo: Path) -> None:
    # 主会话的定义没有 memory 工具：只有后台抽取能写入。
    (home / "agents").mkdir(parents=True)
    (home / "agents" / "chat.md").write_text("---\nname: chat\nmodel: primary\ntools: [read]\n---\nYou chat.\n")
    assembly = make_assembly(home, "[memory]\nextract_idle_minutes = 0.05")
    engine = Engine(assembly.deps, assembly.stores.queue, hooks=assembly.hooks)
    assert assembly.memory is not None
    try:
        await converse(
            engine,
            repo,
            "For context: I am a backend engineer and I prefer answers in short bullet points. "
            "Reply with one short sentence.",
            agent="chat",
        )
        for _ in range(120):
            if (home / "memory").is_dir() and "bullet" in bodies(home).lower():
                break
            await asyncio.sleep(1)
        assert "bullet" in bodies(home).lower()
    finally:
        await engine.stop()
        await assembly.memory.drain(0)
        await assembly.close()


async def test_model_saves_memory_when_asked(home: Path, repo: Path) -> None:
    assembly = make_assembly(home, "[memory]\nextract = false")
    engine = Engine(assembly.deps, assembly.stores.queue, hooks=assembly.hooks)
    try:
        await converse(engine, repo, "Please remember that my staging dashboard is https://grafana.example.test/d/42.")
        assert "grafana.example.test/d/42" in bodies(home)
        assert "(reference)" in (home / "memory" / "MEMORY.md").read_text()
    finally:
        await engine.stop()
        await assembly.close()
