"""MemoryService：关闭补抽、空闲触发、游标、互斥、删除、停止与恢复、失败隔离；真实会话挂上钩子运行，模型为脚本。"""

import asyncio
import json
from collections.abc import AsyncIterator
from dataclasses import dataclass, field
from pathlib import Path

import pytest

from ello.config import MemoryPolicy
from ello.services.memory import MemoryService
from ello.services.memory.state import read_state
from ello_agent import AgentDefinition, AgentRuntime, DirectoryLibrary, TaskRegistry
from ello_agent.environment import LocalEnvironment
from ello_agent.messages import JsonObject, content_text
from ello_agent.models import ScriptInfo, tool_call
from ello_agent.session import JsonlSessionStore, SessionDeps, fixed_runtime
from tests.support import EchoTool, HookedSessions, Models, Reply

type Chunk = str | JsonObject


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return AgentDefinition(name=ref, prompt="test", model="primary", tools=("echo",))


WRITE = json.dumps(
    {"name": "commit-prefix", "description": "Commit messages start with [mem]", "type": "feedback", "body": "[mem]"}
)


async def extractor(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
    """第一次请求写一条记忆，看到工具结果后结束。"""
    if messages[-1].get("type") == "function_call_output":
        yield "created commit-prefix"
    else:
        yield tool_call("memory_write", WRITE, "w1")


@dataclass
class Rig:
    root: Path
    models: Models
    store: JsonlSessionStore
    service: MemoryService
    sessions: HookedSessions
    workdir: Path
    given: list[str] = field(default_factory=list)

    def inputs(self) -> list[str]:
        """每次抽取的输入（抽取 Agent 第一次请求的用户消息）。"""
        return self.given

    def use(self, reply: Reply) -> None:
        """替换抽取模型的脚本；第一次请求的输入记进 given。"""

        async def recorded(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
            if messages[-1].get("role") == "user":
                self.given.append(content_text(messages[-1]["content"]))
            async for chunk in reply(messages, info):
                yield chunk

        self.models.replies["extractor"] = recorded

    def restart(self, policy: MemoryPolicy | None = None) -> MemoryService:
        self.service = make_service(self.root, self.models, self.store, policy or POLICY)
        return self.service

    async def close_session(self, session_id: str) -> None:
        await self.sessions.close(session_id)
        self.service.schedule(session_id)


POLICY = MemoryPolicy(extract_idle_minutes=60)


def make_service(root: Path, models: Models, store: JsonlSessionStore, policy: MemoryPolicy) -> MemoryService:
    runtime = AgentRuntime(model_resolver=models, task_registry=TaskRegistry(), library=DirectoryLibrary(root / "home"))
    return MemoryService(
        DirectoryLibrary(root / "home").memory(),
        policy=policy,
        model="extractor",
        runtime=runtime,
        sessions=store,
        environment=LocalEnvironment,
    )


@pytest.fixture
async def rig(tmp_path: Path) -> AsyncIterator[Rig]:
    store = JsonlSessionStore(tmp_path / "sessions")
    models = Models()
    runtime = AgentRuntime(model_resolver=models, tools=(EchoTool(),))
    deps = SessionDeps(store=store, environment=LocalEnvironment, definitions=Catalog(), runtime=fixed_runtime(runtime))
    workdir = tmp_path / "work"
    workdir.mkdir()
    service = make_service(tmp_path, models, store, POLICY)
    rig = Rig(tmp_path, models, store, service, HookedSessions(deps, ()), workdir)
    rig.use(extractor)
    yield rig
    await rig.sessions.close_all()
    await rig.service.drain(0)


async def converse(rig: Rig, text: str) -> str:
    session = await rig.sessions.create(cwd=rig.workdir, agent="test")
    rig.service.busy(session.id)
    await session.run(text)
    rig.service.idle(session.id)
    return session.id


async def test_close_extracts_and_advances_the_cursor(rig: Rig) -> None:
    session_id = await converse(rig, "From now on commit messages start with [mem].")
    await rig.close_session(session_id)
    await rig.service.drain(10)

    topic = (await rig.service.store.read("commit-prefix")).topic
    assert topic.type == "feedback"
    [given] = rig.inputs()
    assert given.startswith("<memory-index>\n(no memories yet)\n</memory-index>\n\n<conversation>\nUser: From now on")
    records = await rig.store.read(session_id)
    assert (await read_state(rig.service.store)).sessions[session_id].extracted_seq == records[-1].seq + 1


async def test_second_extraction_only_sees_new_messages(rig: Rig) -> None:
    session_id = await converse(rig, "first fact")
    await rig.close_session(session_id)
    await rig.service.drain(10)
    rig.restart()
    session = await rig.sessions.open(session_id)
    await session.run("second fact")
    await rig.close_session(session_id)
    await rig.service.drain(10)

    first, second = rig.inputs()
    assert "User: first fact" in first and "User: first fact" not in second and "User: second fact" in second
    assert "- commit-prefix (feedback)" in second


async def test_close_without_new_messages_makes_no_request(rig: Rig) -> None:
    session_id = await converse(rig, "fact")
    await rig.close_session(session_id)
    await rig.service.drain(10)
    rig.restart()
    await rig.sessions.open(session_id)
    await rig.close_session(session_id)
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
    await rig.close_session(session_id)
    await rig.service.drain(10)
    assert rig.inputs() == []


async def test_deleted_session_is_not_extracted(rig: Rig) -> None:
    session_id = await converse(rig, "fact")
    await rig.sessions.delete(session_id)
    rig.service.schedule(session_id)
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
    await rig.close_session(session_id)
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
    await rig.close_session(session_id)
    await rig.service.drain(10)
    assert session_id not in (await read_state(rig.service.store)).sessions

    del rig.models.replies["extractor"]  # 模型未配置：ModelConfigError
    rig.restart()
    await rig.sessions.open(session_id)
    await rig.close_session(session_id)
    await rig.service.drain(10)
    assert session_id not in (await read_state(rig.service.store)).sessions


async def test_pending_extraction_waits_for_enabled_restart(rig: Rig) -> None:
    session_id = await converse(rig, "keep this fact")
    await rig.close_session(session_id)
    await rig.service.drain(0)
    assert (await read_state(rig.service.store)).pending == [session_id]
    rig.restart(MemoryPolicy(extract=False))
    await rig.service.start()
    await rig.service.drain(5)
    assert rig.inputs() == []
    assert (await read_state(rig.service.store)).pending == [session_id]
    rig.restart()
    await rig.service.start()
    await rig.service.drain(5)
    assert len(rig.inputs()) == 1 and (await read_state(rig.service.store)).pending == []
