"""Session：经 SessionDeps 装配的 create/resume、追加顺序、sync 时机、写入失败、修补与依赖注入。"""

import asyncio
import gc
import json
import os
import signal
import subprocess
import sys
import threading
import time
from collections.abc import AsyncIterator, Callable, Sequence
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import psutil
import pytest

from ello_agent import (
    AgentDefinition,
    AgentRuntime,
    Checkpoint,
    ContextBuildRequest,
    Contribution,
    MessageSource,
    create_agent,
)
from ello_agent.environment import Environment, LocalEnvironment
from ello_agent.errors import (
    ErrorCode,
    InvalidParameterError,
    RunBusyError,
    SessionInvalidError,
    SessionLockedError,
    SessionNotFoundError,
)
from ello_agent.events import RunFailed
from ello_agent.images import image_part
from ello_agent.messages import JsonObject, Message, content_text, text_part
from ello_agent.models import ResolvedModel, ScriptedCompletion, ScriptInfo, StaticResolver
from ello_agent.session import (
    JsonlSessionStore,
    Session,
    SessionDeps,
    SessionHeader,
    SessionRecord,
    fixed_runtime,
)
from ello_agent.session.records import RECORD, MessageRecord
from tests.support import EchoTool, agent_of, call_of, chats, output, tool_call, tool_results, wait_gone, wait_pid_file
from tests.unit.storage.builders import usage

type Chunk = str | JsonObject

DEFINITION = AgentDefinition(name="test", prompt="test", tools=("echo",))


class Catalog:
    """测试用定义目录：`test` 是 DEFINITION，其余 ref 使用显式传入的定义。"""

    def __init__(self, **definitions: AgentDefinition) -> None:
        self.definitions = {"test": DEFINITION, **definitions}

    def load(self, ref: str) -> AgentDefinition:
        if ref not in self.definitions:
            raise FileNotFoundError(ref)
        return self.definitions[ref]


def make_deps(root: Path, runtime: AgentRuntime, **definitions: AgentDefinition) -> SessionDeps:
    """以 root/sessions 为存储、LocalEnvironment 为执行环境的依赖。"""
    return SessionDeps(
        store=JsonlSessionStore(root / "sessions"),
        environment=LocalEnvironment,
        definitions=Catalog(**definitions),
        runtime=fixed_runtime(runtime),
    )


def kinds(records: list[SessionRecord]) -> list[str]:
    """各记录的 kind。"""
    return [record.kind for record in records]


def echo_model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
    """第一轮调用 echo，看到工具结果后回答结果内容。"""

    async def stream() -> AsyncIterator[Chunk]:
        last = messages[-1]
        if last.get("type") == "function_call_output":
            yield f"echoed {last['output']}"
        else:
            yield tool_call(
                "echo", json.dumps({"value": content_text(last["content"])}), call_id=f"call-{len(messages)}"
            )

    return stream()


def echo_runtime(model: Callable[..., Any] = echo_model) -> AgentRuntime:
    """脚本模型、带 echo 工具的运行时。"""
    return AgentRuntime(model_resolver=StaticResolver(ScriptedCompletion(model).resolved()), tools=(EchoTool(),))


@pytest.fixture
def deps(tmp_path: Path) -> SessionDeps:
    """echo 模型的会话依赖。"""
    return make_deps(tmp_path, echo_runtime())


@pytest.fixture
def workdir(tmp_path: Path) -> Path:
    """会话的执行目录。"""
    path = tmp_path / "work"
    path.mkdir()
    return path


# 格式


def test_every_message_shape_round_trips_with_exclude_none() -> None:
    at = datetime(2026, 9, 28, tzinfo=UTC)
    messages = [
        output({"type": "reasoning", "id": "rs_1", "summary": [], "encrypted_content": "opaque"}, at=at),
        output("hi"),
        output(call_of("echo", {"value": "x"}, "c1"), usage(10, 2)),
        Message.tool("c1", "Error", outcome="failed", metadata={"code": "B2101", "message": "x"}),
        Message.tool("c2", "bad args", outcome="retry"),
        Message.user([text_part("look"), image_part(b"\x89PNG\x00", "image/png")], input_id="in-1"),
    ]
    for data in messages:
        record = MessageRecord(seq=3, data=data)
        line = RECORD.dump_json(record, exclude_none=True)
        assert RECORD.validate_json(line) == record
    # 消息之外的元数据为空时不写出；Chat 消息本身原样保存（assistant 的 content 可以是 null）。
    assert b":null" not in RECORD.dump_json(MessageRecord(seq=1, data=Message.user("x")), exclude_none=True)


# Create


async def test_create_writes_the_header(deps: SessionDeps, workdir: Path) -> None:
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        pass
    [first] = await deps.store.read(session.id)
    assert first.seq == 0 and first.kind == "session.created"
    assert first.data == SessionHeader(
        id=session.id, created_at=session.header.created_at, cwd=str(workdir), agent="test", model="primary"
    )


async def test_create_model_overrides_the_definition(deps: SessionDeps, workdir: Path) -> None:
    async with await Session.create(deps, cwd=workdir, agent="test", model="auxiliary") as session:
        assert session.definition.model == "auxiliary"
    assert session.header.model == "auxiliary"


async def test_failed_agent_creation_deletes_the_header(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path, echo_runtime(), bad=DEFINITION.model_copy(update={"tools": ("nope",)}))
    with pytest.raises(ValueError, match="Unknown tools"):
        await Session.create(deps, cwd=workdir, agent="bad")
    assert not list((tmp_path / "sessions").rglob("*"))


async def test_missing_definition_or_cwd_writes_nothing(deps: SessionDeps, tmp_path: Path, workdir: Path) -> None:
    with pytest.raises(FileNotFoundError):
        await Session.create(deps, cwd=workdir, agent="no-such-builtin")
    with pytest.raises(FileNotFoundError):
        await Session.create(deps, cwd=tmp_path / "missing", agent="test")
    assert not (tmp_path / "sessions").exists()


async def test_create_cancelled_while_the_runtime_is_pending_writes_nothing(tmp_path: Path, workdir: Path) -> None:
    pending = asyncio.Event()

    async def runtime(environment: Environment) -> AgentRuntime:
        pending.set()
        await asyncio.Event().wait()
        raise AssertionError

    deps = SessionDeps(JsonlSessionStore(tmp_path / "sessions"), LocalEnvironment, Catalog(), runtime)
    task = asyncio.create_task(Session.create(deps, cwd=workdir, agent="test"))
    await pending.wait()
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    assert not (tmp_path / "sessions").exists()


class BlockedThread:
    """把 JsonlSessionStore 的一个线程内方法卡住，直到测试放行。

    线程在测试自己的默认 executor 里执行：`settle` 关闭它并等待全部线程工作（含丢弃）结束。
    """

    def __init__(self, monkeypatch: pytest.MonkeyPatch, name: str, *, linger: float = 0) -> None:
        """`linger` 是线程拿到结果之后、交出结果之前多停留的秒数。"""
        self.entered, self.release, self.done = threading.Event(), threading.Event(), threading.Event()
        self.returned = threading.Event()  # 原方法已返回：文件已打开、锁已持有
        self.pool = ThreadPoolExecutor()
        asyncio.get_running_loop().set_default_executor(self.pool)
        original = getattr(JsonlSessionStore, name)

        def blocked(store: JsonlSessionStore, *args: Any) -> Any:
            self.entered.set()
            self.release.wait()
            try:
                result = original(store, *args)
                self.returned.set()
                time.sleep(linger)
                return result
            finally:
                self.done.set()

        monkeypatch.setattr(JsonlSessionStore, name, blocked)

    async def cancel_inside(self, task: asyncio.Task[Session], *, cancels: int = 1, finished: bool = False) -> None:
        """线程进入方法后取消 task `cancels` 次，再放行线程；`finished` 时先让线程跑完再取消。

        返回时 task 已以取消结束，线程工作（含丢弃）都已结束。
        """
        await asyncio.to_thread(self.entered.wait)
        if finished:
            # 阻塞事件循环等线程交出结果：完成回调还没被处理，取消仍落在等待线程的 await 上。
            self.release.set()
            self.done.wait()
            time.sleep(0.05)  # noqa: ASYNC251  # 刻意阻塞事件循环以命中完成回调尚未调度的竞态窗口
        for _ in range(cancels):
            task.cancel()
            await asyncio.sleep(0)
        self.release.set()
        with pytest.raises(asyncio.CancelledError):
            await task
        self.settle()

    def settle(self) -> None:
        """等待全部线程工作结束，换上新的默认 executor。"""
        self.pool.shutdown(wait=True)
        asyncio.get_running_loop().set_default_executor(ThreadPoolExecutor())


@pytest.mark.filterwarnings("error::ResourceWarning", "error::pytest.PytestUnraisableExceptionWarning")
@pytest.mark.parametrize(("cancels", "finished"), [(1, False), (2, False), (1, True)])
async def test_create_cancelled_inside_the_store_thread_leaves_no_session(
    deps: SessionDeps, tmp_path: Path, workdir: Path, monkeypatch: pytest.MonkeyPatch, cancels: int, finished: bool
) -> None:
    blocked = BlockedThread(monkeypatch, "_create")
    task = asyncio.create_task(Session.create(deps, cwd=workdir, agent="test"))
    await blocked.cancel_inside(task, cancels=cancels, finished=finished)
    gc.collect()
    assert not list((tmp_path / "sessions").rglob("*.jsonl"))


@pytest.mark.filterwarnings("error::ResourceWarning", "error::pytest.PytestUnraisableExceptionWarning")
async def test_create_cancelled_again_after_the_thread_delivered_leaves_no_session(
    deps: SessionDeps, tmp_path: Path, workdir: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    blocked = BlockedThread(monkeypatch, "_create")
    task = asyncio.create_task(Session.create(deps, cwd=workdir, agent="test"))
    await asyncio.to_thread(blocked.entered.wait)
    task.cancel()
    await asyncio.sleep(0)  # 进入 settle，等待线程
    blocked.release.set()
    blocked.done.wait()
    time.sleep(0.05)  # noqa: ASYNC251  # 刻意阻塞事件循环：线程已交出结果，完成回调还没被处理
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await task
    blocked.settle()
    gc.collect()
    assert not list((tmp_path / "sessions").rglob("*.jsonl"))


async def test_create_cancelled_once_deletes_the_header_before_the_cancel_propagates(
    deps: SessionDeps, tmp_path: Path, workdir: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    discarded = threading.Event()
    original = JsonlSessionStore._discard_created  # pyright: ignore[reportPrivateUsage]

    def slow(store: JsonlSessionStore, writer: Any) -> None:
        time.sleep(0.1)
        original(store, writer)
        discarded.set()

    monkeypatch.setattr(JsonlSessionStore, "_discard_created", slow)
    blocked = BlockedThread(monkeypatch, "_create")
    task = asyncio.create_task(Session.create(deps, cwd=workdir, agent="test"))
    await asyncio.to_thread(blocked.entered.wait)
    task.cancel()
    await asyncio.sleep(0)
    blocked.release.set()
    with pytest.raises(asyncio.CancelledError):
        await task
    # 在 settle 之前检查：取消传播时头记录已经删除。
    assert discarded.is_set() and not list((tmp_path / "sessions").rglob("*.jsonl"))
    blocked.settle()


@pytest.mark.filterwarnings("error::ResourceWarning", "error::pytest.PytestUnraisableExceptionWarning")
async def test_resume_cancelled_once_releases_the_session_before_the_cancel_propagates(
    deps: SessionDeps, workdir: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        pass
    blocked = BlockedThread(monkeypatch, "_open", linger=0.1)
    task = asyncio.create_task(Session.resume(deps, session.id))
    await asyncio.to_thread(blocked.entered.wait)
    task.cancel()
    await asyncio.sleep(0)
    blocked.release.set()
    with pytest.raises(asyncio.CancelledError):
        await task
    monkeypatch.undo()
    await asyncio.to_thread(blocked.returned.wait)  # 线程已持有锁；修复后它在取消传播前就已释放
    writer, _ = await deps.store.open(session.id)  # 取消之后立刻重试
    await writer.close()
    blocked.settle()


@pytest.mark.filterwarnings("error::ResourceWarning", "error::pytest.PytestUnraisableExceptionWarning")
@pytest.mark.parametrize("cancels", [1, 2])
async def test_resume_cancelled_inside_the_store_thread_releases_the_session(
    deps: SessionDeps, workdir: Path, monkeypatch: pytest.MonkeyPatch, cancels: int
) -> None:
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        pass
    before = await deps.store.read(session.id)
    blocked = BlockedThread(monkeypatch, "_open")
    await blocked.cancel_inside(asyncio.create_task(Session.resume(deps, session.id)), cancels=cancels)
    monkeypatch.undo()
    writer, records = await deps.store.open(session.id)
    await writer.close()
    gc.collect()
    assert records == before


SLOW_CREATE = """
import asyncio, sys, time
from datetime import UTC, datetime
from pathlib import Path
from ello_agent.session import JsonlSessionStore, SessionHeader
from ello_agent.session.store import new_session_id

original = JsonlSessionStore._create

def slow(store, header):
    print("entered", flush=True)
    time.sleep(1)
    return original(store, header)

JsonlSessionStore._create = slow
at = datetime.now(UTC)
header = SessionHeader(id=new_session_id(at), created_at=at, cwd="/", agent="ello", model="primary")
asyncio.run(JsonlSessionStore(Path(sys.argv[1])).create(header))
"""


@pytest.mark.skipif(
    sys.platform == "win32", reason="Windows subprocess.Popen.send_signal does not support POSIX SIGINT"
)
def test_double_ctrl_c_during_create_leaves_no_session(tmp_path: Path) -> None:
    """asyncio.run 中两次 SIGINT：第二次会让 Runner 取消全部任务，store 仍不留下会话。"""
    process = subprocess.Popen(  # noqa: S603  # 测试子进程执行受控 Python 脚本验证双 SIGINT
        [sys.executable, "-c", SLOW_CREATE, str(tmp_path / "sessions")],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    assert process.stdout is not None and process.stdout.readline() == "entered\n"
    process.send_signal(signal.SIGINT)
    time.sleep(0.1)
    process.send_signal(signal.SIGINT)
    _, stderr = process.communicate(timeout=10)
    assert process.returncode != 0 and "KeyboardInterrupt" in stderr
    assert not list((tmp_path / "sessions").rglob("*.jsonl"))


async def test_environment_factory_receives_create_and_resume_cwd(tmp_path: Path, workdir: Path) -> None:
    seen: list[Path] = []

    def environment(cwd: Path) -> Environment:
        seen.append(cwd)
        return LocalEnvironment(cwd)

    deps = SessionDeps(JsonlSessionStore(tmp_path / "s"), environment, Catalog(), fixed_runtime(echo_runtime()))
    session = await Session.create(deps, cwd=workdir / ".", agent="test")
    await session.close()
    await (await Session.resume(deps, session.id)).close()
    assert seen == [workdir / ".", workdir]


# 追加


async def test_messages_are_persisted_in_history_order(deps: SessionDeps, workdir: Path) -> None:
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        assert (await session.run("hello")).output == "echoed hello"
        history = agent_of(session).context.history
    stored = await deps.store.read(session.id)
    assert [record.seq for record in stored] == list(range(len(stored)))
    assert kinds(stored) == ["session.created", "run.started", "item", "item", "item", "item", "run.ended"]
    assert [record.data for record in stored if isinstance(record, MessageRecord)] == list(history)
    started, ended = stored[1].data, stored[-1].data
    assert ended.model_dump(include={"status", "run_id"}) == {"status": "completed", "run_id": started.run_id}  # type: ignore[union-attr]
    assert ended.usage is not None and ended.usage.requests == 2 and ended.error_code is None  # type: ignore[union-attr]


class RecordingLog:
    """记录 append 与 sync 的顺序；用于观察 Agent 通过 MessageLog 端口的写入时机。"""

    def __init__(self, fail_on: int | None = None) -> None:
        self.calls: list[str] = []
        self.fail_on = fail_on

    def append(self, message: Message) -> None:
        if len(self.calls) == self.fail_on:
            raise OSError("disk full")
        self.calls.append(message.role)

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        self.calls.append("compaction")

    def append_prune(self, before: int) -> None:
        self.calls.append(f"prune:{before}")

    async def sync(self) -> None:
        self.calls.append("sync")


async def test_sync_after_tool_rounds_and_at_run_end() -> None:
    log = RecordingLog()
    await create_agent(DEFINITION, echo_runtime(), log=log).run("x")
    assert log.calls == ["user", "assistant", "tool", "sync", "assistant", "sync"]


async def test_log_write_failure_fails_the_run() -> None:
    agent = create_agent(DEFINITION, echo_runtime(), log=RecordingLog(fail_on=1))
    events = [event async for event in agent.stream("x")]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.SYSTEM_ERROR


async def test_failed_and_cancelled_runs_are_recorded(tmp_path: Path, workdir: Path) -> None:
    gate = asyncio.Event()

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        if "boom" in str(messages[-1]["content"]):
            raise RuntimeError("bug")
        await gate.wait()
        yield "never"

    deps = make_deps(tmp_path, echo_runtime(model), plain=DEFINITION.model_copy(update={"tools": ()}))
    async with await Session.create(deps, cwd=workdir, agent="plain") as session:
        with pytest.raises(Exception, match="Internal server error"):
            await session.run("boom")
        task = asyncio.create_task(session.run("wait"))
        await asyncio.sleep(0.05)
        with pytest.raises(RunBusyError):
            await session.run("again")
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
    ended = [record.data for record in await deps.store.read(session.id) if record.kind == "run.ended"]
    assert [(item.status, item.error_code) for item in ended] == [("failed", "A0001"), ("cancelled", None)]  # type: ignore[union-attr]


# Resume


async def new_session(deps: SessionDeps, workdir: Path, agent: str = "test") -> str:
    """创建一个跑完一轮的会话，返回 ID。"""
    async with await Session.create(deps, cwd=workdir, agent=agent) as session:
        await session.run("first")
        return session.id


def session_file(root: Path, session_id: str) -> Path:
    """本机存储中会话的 JSONL 文件。"""
    [path] = (root / "sessions").rglob(f"*-{session_id}.jsonl")
    return path


async def test_resume_continues_the_conversation(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path, echo_runtime())
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        await session.run("first")
        before = agent_of(session).context.history

    seen: list[list[JsonObject]] = []

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        seen.append(messages)
        yield "second answer"

    resumed_deps = make_deps(tmp_path, echo_runtime(model))
    async with await Session.resume(resumed_deps, session.id) as resumed:
        assert agent_of(resumed).context.history == before
        assert (await resumed.run("second")).output == "second answer"
    assert seen[0][:-1] == chats(before)
    stored = await deps.store.read(session.id)
    assert kinds(stored).count("session.created") == 1 and kinds(stored).count("run.ended") == 2
    assert [record.seq for record in stored] == list(range(len(stored)))


async def test_resume_model_is_recorded_and_agent_override_is_not(tmp_path: Path, workdir: Path) -> None:
    refs: list[str] = []

    class Recording(StaticResolver):
        async def resolve(self, ref: str) -> ResolvedModel:
            refs.append(ref)
            return await super().resolve(ref)

    runtime = AgentRuntime(model_resolver=Recording(ScriptedCompletion(echo_model).resolved()), tools=(EchoTool(),))
    deps = make_deps(
        tmp_path,
        runtime,
        ello=AgentDefinition(name="ello", tools=("read",)),
        aux=DEFINITION.model_copy(update={"model": "auxiliary"}),
    )
    session = await Session.create(deps, cwd=workdir, agent="aux")
    await session.run("hi")
    await session.close()
    async with await Session.resume(deps, session.id, agent="ello") as resumed:
        assert resumed.definition.name == "ello"
        assert resumed.definition.tools == ("read",)
        await resumed.run("hi")
    async with await Session.resume(deps, session.id, model="primary") as s1:
        await s1.run("hi")
    async with await Session.resume(deps, session.id, model="primary") as s2:
        await s2.run("hi")
    async with await Session.resume(deps, session.id) as resumed:
        assert resumed.definition.name == "test"
        await resumed.run("hi")
    assert refs == ["auxiliary", "auxiliary", "primary", "primary", "primary"]
    updates = [record.data for record in await deps.store.read(session.id) if record.kind == "session.updated"]
    assert [update.model for update in updates] == ["primary"]  # type: ignore[union-attr]


async def test_resume_unknown_session(deps: SessionDeps) -> None:
    for session_id in ("0123abcd", "../x", "*", "0" * 32):
        with pytest.raises(SessionNotFoundError):
            await Session.resume(deps, session_id)


async def test_resume_of_an_open_session_is_locked(deps: SessionDeps, workdir: Path) -> None:
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        with pytest.raises(SessionLockedError):
            await Session.resume(deps, session.id)
    await (await Session.resume(deps, session.id)).close()


async def test_resume_truncates_a_partial_last_line(deps: SessionDeps, tmp_path: Path, workdir: Path) -> None:
    session_id = await new_session(deps, workdir)
    path = session_file(tmp_path, session_id)
    complete = path.read_bytes()
    path.write_bytes(complete + b'{"seq": 7, "kind": "mess')
    async with await Session.resume(deps, session_id) as resumed:
        await resumed.run("again")
    assert path.read_bytes().startswith(complete)
    stored = await deps.store.read(session_id)
    assert [record.seq for record in stored] == list(range(len(stored)))


async def test_resume_truncates_an_undecodable_last_line(deps: SessionDeps, tmp_path: Path, workdir: Path) -> None:
    session_id = await new_session(deps, workdir)
    path = session_file(tmp_path, session_id)
    complete = path.read_bytes()
    path.write_bytes(complete + b'{"seq": 7, "kind": "mess\n')
    await (await Session.resume(deps, session_id)).close()
    assert path.read_bytes() == complete


async def test_resume_rejects_a_complete_unknown_last_record_without_truncating(
    deps: SessionDeps, tmp_path: Path, workdir: Path
) -> None:
    session_id = await new_session(deps, workdir)
    path = session_file(tmp_path, session_id)
    seq = len(path.read_text().splitlines())
    newer = {"seq": seq, "kind": "session.renamed", "data": {"title": "x"}}
    path.write_text(path.read_text() + json.dumps(newer) + "\n")
    before = path.read_bytes()
    with pytest.raises(SessionInvalidError):
        await Session.resume(deps, session_id)
    assert path.read_bytes() == before


async def test_resume_rejects_corrupt_middle_line_missing_header_and_bad_version(
    deps: SessionDeps, tmp_path: Path, workdir: Path
) -> None:
    session_id = await new_session(deps, workdir)
    path = session_file(tmp_path, session_id)
    good = path.read_text().splitlines()
    for lines in (
        [good[0], "{not json", *good[2:]],
        good[1:],
        [good[0].replace('"v":3', '"v":1'), *good[1:]],
        [good[0], good[2], *good[3:]],
    ):
        path.write_text("\n".join(lines) + "\n")
        with pytest.raises(SessionInvalidError):
            await Session.resume(deps, session_id)


async def test_resume_pairs_interrupted_tool_calls_once(deps: SessionDeps, tmp_path: Path, workdir: Path) -> None:
    session_id = await new_session(deps, workdir)
    path = session_file(tmp_path, session_id)
    lines = path.read_text().splitlines()
    seq = len(lines)
    calls = [call_of("echo", {"value": "a"}, "lost-1"), call_of("echo", {"value": "b"}, "lost-2")]
    extra = [
        json.dumps({"seq": seq, "kind": "run.started", "data": {"run_id": "dead", "at": "2026-09-28T00:00:00Z"}}),
        *(
            RECORD.dump_json(MessageRecord(seq=seq + i, data=output(c)), exclude_none=True).decode()
            for i, c in enumerate(calls, 1)
        ),
    ]
    path.write_text("\n".join([*lines, *extra]) + "\n")

    async with await Session.resume(deps, session_id) as resumed:
        repaired = agent_of(resumed).context.history[-2:]
        assert [(m.tool_call_id, m.outcome, m.metadata) for m in repaired] == [
            (call_id, "failed", None) for call_id in ("lost-1", "lost-2")
        ]
    tail = (await deps.store.read(session_id))[seq + 3 :]
    assert kinds(tail) == ["item", "item", "run.ended"]
    assert tail[2].data.model_dump(include={"run_id", "status"}) == {"run_id": "dead", "status": "interrupted"}  # type: ignore[union-attr]

    size = path.stat().st_size
    await (await Session.resume(deps, session_id)).close()
    assert path.stat().st_size == size


async def test_failed_resume_leaves_records_unchanged_and_releases_the_lock(
    deps: SessionDeps, tmp_path: Path, workdir: Path
) -> None:
    """cwd 被删除或定义失效时 resume 失败：修补记录不写入，会话仍可只读，锁已释放。"""
    session_id = await new_session(deps, workdir)
    path = session_file(tmp_path, session_id)
    lines = path.read_text().splitlines()
    started = {"run_id": "x", "at": "2026-09-28T00:00:00Z"}
    dangling = json.dumps({"seq": len(lines), "kind": "run.started", "data": started})
    path.write_text("\n".join([*lines, dangling]) + "\n")
    before = path.read_bytes()
    with pytest.raises(FileNotFoundError):
        await Session.resume(deps, session_id, agent="no-such-builtin")
    await asyncio.to_thread(workdir.rmdir)
    with pytest.raises(FileNotFoundError):
        await Session.resume(deps, session_id)
    assert path.read_bytes() == before
    assert kinds(await deps.store.read(session_id))[-1] == "run.started"
    writer, _ = await deps.store.open(session_id)
    await writer.close()


# 注入


class SessionIdTool(EchoTool):
    """返回 ctx.session_id 的测试工具。"""

    name = "whoami"
    description = "Return the session id."

    async def call(self, args: Any, ctx: Any) -> str:
        """返回会话 ID。"""
        return str(ctx.session_id)


class NoteSource:
    """贡献一条固定系统指令的会话级 source。"""

    async def contribute(self, request: ContextBuildRequest) -> Sequence[Contribution]:
        return ("session note",)


async def test_session_level_sources_ids_and_tool_context(tmp_path: Path, workdir: Path) -> None:
    instructions: list[str] = []
    requests: list[list[JsonObject]] = []

    async def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        requests.append(messages)
        instructions.append(info.params["instructions"])
        if messages[-1].get("role") == "user":
            yield tool_call("whoami", '{"value": ""}')
        else:
            yield "done"

    received: list[tuple[Path, AgentDefinition]] = []

    def sources(environment: Environment, definition: AgentDefinition) -> Sequence[MessageSource]:
        received.append((environment.cwd, definition))
        return (NoteSource(),)

    resolver = StaticResolver(ScriptedCompletion(model).resolved())
    runtime = AgentRuntime(model_resolver=resolver, tools=(SessionIdTool(),))
    base = make_deps(tmp_path, runtime, t=AgentDefinition(name="t", prompt="base", tools=("whoami",)))
    deps = SessionDeps(base.store, base.environment, base.definitions, base.runtime, sources)
    async with await Session.create(deps, cwd=workdir, agent="t") as session:
        await session.run("go")
        agent_id = session.id
    async with await Session.resume(deps, session.id) as resumed:
        assert resumed.id == agent_id == session.id
    [result] = tool_results(requests[1])
    assert result["output"] == session.id
    system = instructions[0]
    assert system.startswith("base") and system.index("<environment>") < system.index("session note")
    assert [(cwd, d.model) for cwd, d in received] == [(workdir, "primary"), (workdir, "primary")]


# 关闭


async def test_close_ends_processes_started_by_background_bash(tmp_path: Path, workdir: Path) -> None:
    def model(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
        async def stream() -> AsyncIterator[Chunk]:
            if messages[-1].get("type") == "function_call_output":
                yield "started"
            else:
                if sys.platform == "win32":
                    py = sys.executable.replace("'", "''")
                    command = (
                        f"$p = Start-Process -FilePath '{py}' "
                        "-ArgumentList '-c','import time; time.sleep(100)' -PassThru -WindowStyle Hidden; "
                        "Set-Content -Path 'child.pid' -Value $p.Id; Start-Sleep -Seconds 100"
                    )
                else:
                    command = "sleep 100 & echo $! > child.pid; wait"
                yield tool_call("bash", json.dumps({"command": command, "run_in_background": True}))

        return stream()

    deps = make_deps(tmp_path, echo_runtime(model), sh=AgentDefinition(name="sh", prompt="test", tools=("bash",)))
    async with await Session.create(deps, cwd=workdir, agent="sh") as session:
        assert (await session.run("go")).output == "started"
        pid = await wait_pid_file(workdir / "child.pid")
    await wait_gone(pid)
    assert kinds(await deps.store.read(session.id))[-1] == "run.ended"


def open_paths() -> set[str]:
    """本进程当前打开的文件的真实路径：Windows 用 psutil，Linux 读 /proc/self/fd，macOS 用 F_GETPATH。"""
    paths: set[str] = set()
    if sys.platform == "win32":
        for opened in psutil.Process().open_files():
            paths.add(os.path.realpath(opened.path))
        return paths
    if sys.platform == "darwin":
        import fcntl

        for name in os.listdir("/dev/fd"):
            try:
                raw = fcntl.fcntl(int(name), fcntl.F_GETPATH, bytes(1024))
            except OSError:
                continue
            paths.add(os.path.realpath(raw.rstrip(b"\0").decode()))
        return paths
    for fd in Path("/proc/self/fd").iterdir():
        try:
            paths.add(os.path.realpath(os.readlink(fd)))
        except OSError:
            continue
    return paths


@pytest.mark.parametrize("failure", [RuntimeError("boom"), asyncio.CancelledError()])
async def test_close_still_closes_the_log_when_environment_close_fails(
    tmp_path: Path, workdir: Path, failure: BaseException
) -> None:
    async def failing_aclose() -> None:
        raise failure

    def environment(cwd: Path) -> Environment:
        instance = LocalEnvironment(cwd)
        instance.aclose = failing_aclose  # type: ignore[method-assign]
        return instance

    base = make_deps(tmp_path, echo_runtime())
    deps = SessionDeps(base.store, environment, base.definitions, base.runtime)
    session = await Session.create(deps, cwd=workdir, agent="test")
    await session.run("hello")
    if isinstance(failure, asyncio.CancelledError):
        with pytest.raises(asyncio.CancelledError):
            await session.close()
    else:
        await session.close()
    path = session_file(tmp_path, session.id)
    assert str(path.resolve()) not in open_paths()
    assert kinds(await deps.store.read(session.id)) == [
        "session.created",
        "run.started",
        "item",
        "item",
        "item",
        "item",
        "run.ended",
    ]
    writer, _ = await deps.store.open(session.id)
    await writer.close()


async def test_shell_supplied_ids(tmp_path: Path, workdir: Path) -> None:
    from ello_agent import new_session_id
    from ello_agent.session import RunEndedRecord, RunStartedRecord

    sid = new_session_id(datetime.now(UTC))
    rid = "f" * 32
    deps = make_deps(tmp_path, echo_runtime())
    async with await Session.create(deps, cwd=workdir, agent="test", session_id=sid) as session:
        assert session.id == sid
        before = await deps.store.read(sid)
        for bad in ("", "A" * 32, "0" * 31, "0" * 32 + "\n"):
            with pytest.raises(ValueError):
                await Session.create(deps, cwd=workdir, agent="test", session_id=bad)
            with pytest.raises(ValueError):
                await anext(session.stream("no", run_id=bad))
        assert await deps.store.read(sid) == before and await deps.store.ids() == [sid]
        events = [e async for e in session.stream("ok", run_id=rid)]
        assert events and all(e.run_id == rid for e in events)
    records = await deps.store.read(sid)
    assert [r.data.run_id for r in records if isinstance(r, (RunStartedRecord, RunEndedRecord))] == [rid, rid]
    assert all(r.data.meta.run_id == rid for r in records if isinstance(r, MessageRecord))


async def test_create_and_resume_failure_closes_environment_and_suppresses_rollback_broadcast(
    tmp_path: Path, workdir: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    closed_envs: list[Path] = []
    notified: list[str] = []

    def tracking_env(cwd: Path) -> LocalEnvironment:
        env = LocalEnvironment(cwd)
        orig_aclose = env.aclose

        async def aclose() -> None:
            closed_envs.append(cwd)
            await orig_aclose()

        env.aclose = aclose  # type: ignore[method-assign]
        return env

    base = make_deps(tmp_path, echo_runtime())
    deps = SessionDeps(base.store, tracking_env, base.definitions, base.runtime)
    deps.store.subscribe(notified.append)

    def boom(*args: object, **kwargs: object) -> object:
        raise RuntimeError("create_agent failed")

    monkeypatch.setattr("ello_agent.session.session.create_agent", boom)
    with pytest.raises(RuntimeError, match="create_agent failed"):
        await Session.create(deps, cwd=workdir, agent="test")
    assert len(closed_envs) == 1
    assert await deps.store.ids() == []
    # Only delete notifies (not a premature writer.close() before delete)
    assert len(notified) <= 1


async def test_stream_records_failed_on_exception_and_no_orphan_when_start_write_fails(
    tmp_path: Path, workdir: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    from ello_agent.session import RunEndedRecord

    deps = make_deps(tmp_path, echo_runtime())
    async with await Session.create(deps, cwd=workdir, agent="test") as session:

        async def broken_stream(*args: object, **kwargs: object) -> AsyncIterator[object]:
            raise RuntimeError("boom")
            yield  # pragma: no cover

        monkeypatch.setattr(session._agent, "stream", broken_stream)  # pyright: ignore[reportPrivateUsage]
        with pytest.raises(RuntimeError, match="boom"):
            await session.run("hi")
    records = await deps.store.read(session.id)
    ended = [r.data for r in records if isinstance(r, RunEndedRecord)]
    assert len(ended) == 1 and ended[0].status == "failed"

    async with await Session.create(deps, cwd=workdir, agent="test") as session2:

        def fail_write(data: object) -> None:
            raise OSError("disk full")

        monkeypatch.setattr(session2._writer, "write", fail_write)  # pyright: ignore[reportPrivateUsage]
        with pytest.raises(OSError, match="disk full"):
            await session2.run("hi")
    records2 = await deps.store.read(session2.id)
    assert [r.data for r in records2 if isinstance(r, RunEndedRecord)] == []


async def test_concurrent_update_serializes_and_preserves_cause(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path, echo_runtime())
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        with pytest.raises(InvalidParameterError) as exc_info:
            await session.update(title="")
        assert exc_info.value.__cause__ is not None
        r1, r2 = await asyncio.gather(
            session.update(title="First"),
            session.update(title="Second"),
        )
        assert session.params.title in ("First", "Second")
        assert {r1.title, r2.title} == {"First", "Second"}
