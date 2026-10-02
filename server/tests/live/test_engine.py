"""Engine 端到端验收：真实模型下的并行会话、运行中 steer、切换模型与自动标题。

仅在 ELLO_LIVE_TESTS=1 时运行。使用临时 ELLO_HOME，配置复制自 `~/.ello/config.toml`。
"""

import asyncio
import os
from collections.abc import AsyncIterator, Iterator
from pathlib import Path

import pytest
from loguru import logger

from ello_server.assembly import LOCAL, Assembly, Paths, build
from ello_server.engine import ActiveSession, Engine, SessionEvent, Subscription
from ello_server.session import SessionModelSettings
from tests.live.test_live_print import PROFILE

pytestmark = [
    pytest.mark.live,
    pytest.mark.skipif(os.environ.get("ELLO_LIVE_TESTS") != "1", reason="set ELLO_LIVE_TESTS=1 to call a real model"),
]


@pytest.fixture
def assembly(tmp_path: Path) -> Iterator[Assembly]:
    """临时 ELLO_HOME 上的装配根：复制本机配置，primary 指向测试档案，auxiliary 保持本机配置。"""
    home = tmp_path / "home"
    home.mkdir()
    source = Paths.from_env().config.read_text()
    lines = [line for line in source.splitlines() if not line.startswith("primary_model")]
    (home / "config.toml").write_text(f'primary_model = "{PROFILE}"\n' + "\n".join(lines) + "\n")
    (home / "config.toml").chmod(0o600)
    yield build(LOCAL, Paths(home))
    logger.remove()


@pytest.fixture
async def engine(assembly: Assembly) -> AsyncIterator[Engine]:
    engine = Engine(assembly.deps, assembly.state)
    yield engine
    await engine.stop()
    await assembly.close()


async def until_idle(subscription: Subscription, timeout: float = 300) -> list[SessionEvent]:
    """取事件直到一轮运行结束、会话回到空闲。"""
    events: list[SessionEvent] = []

    async def run() -> None:
        ended = False
        async for event in subscription:
            events.append(event)
            body = event.body
            ended = ended or (body.type == "record" and body.record.kind == "run.ended")
            if ended and body.type == "status.changed" and body.status.state == "idle":
                return

    await asyncio.wait_for(run(), timeout)
    return events


def answer(events: list[SessionEvent]) -> str:
    """最后一条模型响应的文本。"""
    texts = [
        e.body.record.data.text or ""
        for e in events
        if e.body.type == "record" and e.body.record.kind == "message" and e.body.record.data.kind == "response"  # type: ignore[union-attr]
    ]
    return texts[-1] if texts else ""


async def test_two_sessions_write_files_in_parallel(engine: Engine, tmp_path: Path) -> None:
    sessions: list[tuple[ActiveSession, Subscription, Path]] = []
    for name in ("a", "b"):
        work = tmp_path / name
        work.mkdir()
        active = await engine.create(cwd=work, agent="ello")
        sessions.append((active, active.subscribe()[1], work))
    for active, _, _ in sessions:
        await active.submit("Create a file named DONE.txt containing exactly the word done.")
    await asyncio.gather(*(until_idle(subscription) for _, subscription, _ in sessions))
    for _, _, work in sessions:
        assert (work / "DONE.txt").read_text().strip().lower() == "done"


async def test_steer_during_a_run_changes_what_the_model_does(engine: Engine, tmp_path: Path) -> None:
    work = tmp_path / "work"
    work.mkdir()
    active = await engine.create(cwd=work, agent="ello")
    _, subscription = active.subscribe()
    await active.submit(
        "Run `sleep 3` with bash first. After it finishes, write the word apple to A.txt. Do nothing else."
    )

    async def steer_when_the_tool_starts() -> None:
        async for event in subscription:
            if event.body.type == "tool.called":
                await active.submit("Also write the same word to B.txt.")
                return

    await asyncio.wait_for(steer_when_the_tool_starts(), 120)
    await until_idle(subscription)
    assert (work / "A.txt").read_text().strip() == "apple"
    assert (work / "B.txt").read_text().strip() == "apple"


async def test_switching_parameters_keeps_the_conversation(engine: Engine, tmp_path: Path) -> None:
    # 缺省在同一档案上切换 effort；ELLO_LIVE_OTHER_PROFILE 给出另一个可用档案时切换模型。
    other = os.environ.get("ELLO_LIVE_OTHER_PROFILE")
    work = tmp_path / "work"
    work.mkdir()
    active = await engine.create(cwd=work, agent="ello")
    _, subscription = active.subscribe()
    await active.submit("Remember this codename: amber-heron-42. Reply with OK only.")
    await until_idle(subscription)
    if other:
        await active.update(model=other)
    else:
        await active.update(model_settings=SessionModelSettings(thinking="low"))
    await active.submit("What codename did I ask you to remember? Reply with the codename only.")
    events = await until_idle(subscription)
    ended = [e.body.record.data for e in events if e.body.type == "record" and e.body.record.kind == "run.ended"]  # type: ignore[union-attr]
    assert ended[-1].status == "completed", ended[-1]
    assert "amber-heron-42" in answer(events)


async def test_first_input_produces_a_title(engine: Engine, assembly: Assembly, tmp_path: Path) -> None:
    work = tmp_path / "work"
    work.mkdir()
    active = await engine.create(cwd=work, agent="ello")
    _, subscription = active.subscribe()
    text = "Explain in one sentence what a Python list comprehension is."
    await active.submit(text)
    await until_idle(subscription)
    for _ in range(300):
        if active.snapshot().params.title is not None:
            break
        await asyncio.sleep(0.1)
    title = active.snapshot().params.title
    assert title is not None and 0 < len(title) <= 80
    if assembly.config.auxiliary_model is None:
        assert title == text[:80]  # 未配置 auxiliary 时使用回退标题
