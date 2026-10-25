"""MemoryService：关闭补抽、空闲触发、游标、互斥、删除、停止与恢复、失败隔离；Engine 真实运行，模型为脚本。"""

import asyncio
import json
from collections.abc import AsyncIterator
from dataclasses import dataclass, field
from pathlib import Path

import pytest

from ello.config import MemoryPolicy
from ello.memory import MemoryService
from ello.memory.state import read_state
from ello.runtime import Engine
from ello.store import Stores, file_stores
from ello_agent import AgentRuntime, DirectoryLibrary, TaskRegistry
from ello_agent.environment import LocalEnvironment
from ello_agent.messages import JsonObject, content_text
from ello_agent.models import ScriptInfo, tool_call
from ello_agent.session import SessionDeps, fixed_runtime
from tests.support import EchoTool
from tests.unit.engine.helpers import Catalog, Chunk, Models, Reply, collect, run_ended

WRITE = json.dumps(
    {"name": "commit-prefix", "description": "Commit messages start with [mem]", "type": "feedback", "body": "[mem]"}
)


async def extractor(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
    """第一次请求写一条记忆，看到工具结果后结束。"""
    if messages[-1]["role"] == "tool":
        yield "created commit-prefix"
    else:
        yield tool_call("memory_write", WRITE, "w1")


@dataclass
class Rig:
    root: Path
    models: Models
    stores: Stores
    service: MemoryService
    engine: Engine
    workdir: Path
    given: list[str] = field(default_factory=list)

    def inputs(self) -> list[str]:
        """每次抽取的输入（抽取 Agent 第一次请求的用户消息）。"""
        return self.given

    def use(self, reply: Reply) -> None:
        """替换抽取模型的脚本；第一次请求的输入记进 given。"""

        async def recorded(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
            if messages[-1]["role"] == "user":
                self.given.append(content_text(messages[-1]["content"]))
            async for chunk in reply(messages, info):
                yield chunk

        self.models.replies["extractor"] = recorded

    def restart(self, policy: MemoryPolicy | None = None) -> MemoryService:
        self.service = make_service(self.root, self.models, self.stores, policy or POLICY)
        self.engine = Engine(self.engine._deps, self.stores.queue, hooks=(self.service,))
        return self.service


POLICY = MemoryPolicy(extract_idle_minutes=60)


def make_service(root: Path, models: Models, stores: Stores, policy: MemoryPolicy) -> MemoryService:
    runtime = AgentRuntime(model_resolver=models, task_registry=TaskRegistry(), library=DirectoryLibrary(root / "home"))
    return MemoryService(
        DirectoryLibrary(root / "home").memory(),
        policy=policy,
        model="extractor",
        runtime=runtime,
        sessions=stores.sessions,
        environment=LocalEnvironment,
    )


@pytest.fixture
async def rig(tmp_path: Path) -> AsyncIterator[Rig]:
    stores = file_stores(tmp_path / "sessions", tmp_path / "queue")
    models = Models()
    runtime = AgentRuntime(model_resolver=models, tools=(EchoTool(),))
    deps = SessionDeps(
        store=stores.sessions, environment=LocalEnvironment, definitions=Catalog(), runtime=fixed_runtime(runtime)
    )
    workdir = tmp_path / "work"
    workdir.mkdir()
    service = make_service(tmp_path, models, stores, POLICY)
    rig = Rig(tmp_path, models, stores, service, Engine(deps, stores.queue, hooks=(service,)), workdir)
    rig.use(extractor)
    yield rig
    await rig.engine.stop()
    await rig.service.drain(0)


async def converse(rig: Rig, text: str) -> str:
    active = await rig.engine.create(cwd=rig.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit(text)
    await collect(subscription, run_ended)
    return active.id


async def test_close_extracts_and_advances_the_cursor(rig: Rig) -> None:
    session_id = await converse(rig, "From now on commit messages start with [mem].")
    await rig.engine.close(session_id)
    await rig.service.drain(10)

    topic = (await rig.service.store.read("commit-prefix")).topic
    assert topic.type == "feedback"
    [given] = rig.inputs()
    assert given.startswith("<memory-index>\n(no memories yet)\n</memory-index>\n\n<conversation>\nUser: From now on")
    records = await rig.stores.sessions.read(session_id)
    assert (await read_state(rig.service.store)).sessions[session_id].extracted_seq == records[-1].seq + 1


async def test_second_extraction_only_sees_new_messages(rig: Rig) -> None:
    session_id = await converse(rig, "first fact")
    await rig.engine.close(session_id)
    await rig.service.drain(10)
    rig.restart()
    active = await rig.engine.open(session_id)
    _, subscription = active.subscribe()
    await active.submit("second fact")
    await collect(subscription, run_ended)
    await rig.engine.close(session_id)
    await rig.service.drain(10)

    first, second = rig.inputs()
    assert "User: first fact" in first and "User: first fact" not in second and "User: second fact" in second
    assert "- commit-prefix (feedback)" in second


async def test_close_without_new_messages_makes_no_request(rig: Rig) -> None:
    session_id = await converse(rig, "fact")
    await rig.engine.close(session_id)
    await rig.service.drain(10)
    rig.restart()
    await rig.engine.open(session_id)
    await rig.engine.close(session_id)
    await rig.service.drain(10)
    assert len(rig.inputs()) == 1


async def test_idle_timer_triggers_extraction(rig: Rig) -> None:
    rig.restart(MemoryPolicy(extract_idle_minutes=0.002))
    await converse(rig, "idle fact")
    for _ in range(100):
        if rig.inputs():
            break
        await asyncio.sleep(0.05)
    assert "idle fact" in rig.inputs()[0]


async def test_extract_disabled_neither_times_nor_closes(rig: Rig) -> None:
    rig.restart(MemoryPolicy(extract=False, extract_idle_minutes=0.001))
    session_id = await converse(rig, "fact")
    await asyncio.sleep(0.3)
    await rig.engine.close(session_id)
    await rig.service.drain(10)
    assert rig.inputs() == []


async def test_deleted_session_is_not_extracted(rig: Rig) -> None:
    session_id = await converse(rig, "fact")
    await rig.engine.delete(session_id)
    await rig.service.drain(10)
    assert rig.inputs() == []
    assert session_id not in (await read_state(rig.service.store)).sessions


async def test_drain_timeout_keeps_the_session_pending_and_start_resumes(rig: Rig) -> None:
    release = asyncio.Event()

    async def slow(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        await release.wait()
        yield "No changes."

    rig.use(slow)
    session_id = await converse(rig, "fact")
    await rig.engine.close(session_id)
    await asyncio.sleep(0.1)
    await rig.service.drain(0)

    state = await read_state(rig.service.store)
    assert state.pending == [session_id] and session_id not in state.sessions

    rig.use(extractor)
    service = rig.restart()
    await service.start()
    await service.drain(10)
    state = await read_state(service.store)
    assert state.pending == [] and session_id in state.sessions
    assert (await service.store.read("commit-prefix")).topic.name == "commit-prefix"


async def test_failures_are_isolated_and_leave_the_cursor(rig: Rig) -> None:
    async def broken(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        raise RuntimeError("model exploded")
        yield ""

    rig.use(broken)
    session_id = await converse(rig, "fact")
    await rig.engine.close(session_id)
    await rig.service.drain(10)
    assert session_id not in (await read_state(rig.service.store)).sessions

    del rig.models.replies["extractor"]  # 模型未配置：ModelConfigError
    rig.restart()
    await rig.engine.open(session_id)
    await rig.engine.close(session_id)
    await rig.service.drain(10)
    assert session_id not in (await read_state(rig.service.store)).sessions
