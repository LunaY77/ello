"""Session 与 JSONL：记录往返、追加顺序、sync 时机、写入失败，以及 resume 的截断、损坏和修补。"""

import asyncio
import json
from collections.abc import AsyncIterator
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

import pytest
from pydantic_ai.messages import (
    BinaryContent,
    ModelMessage,
    ModelRequest,
    ModelResponse,
    RetryPromptPart,
    TextPart,
    ThinkingPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)
from pydantic_ai.models.function import AgentInfo, DeltaToolCalls, FunctionModel
from pydantic_ai.usage import RequestUsage

from ello_server.agent import AgentDefinition, AgentRuntime, Checkpoint, create_agent
from ello_server.agent.events import RunFailed
from ello_server.errors import ErrorCode, RunBusyError, SessionInvalidError, SessionNotFoundError
from ello_server.models import ResolvedModel, StaticResolver
from ello_server.session import INTERRUPTED_TOOL_CALL, Session, SessionHeader
from ello_server.session.records import RECORD, MessageRecord
from tests.support import EchoTool, tool_call

type Chunk = str | DeltaToolCalls


def records(path: Path) -> list[dict[str, Any]]:
    """文件中的全部记录（原始 JSON）。"""
    return [json.loads(line) for line in path.read_text().splitlines()]


def kinds(path: Path) -> list[str]:
    """文件中各记录的 kind。"""
    return [record["kind"] for record in records(path)]


def echo_model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[Chunk]:
    """第一轮调用 echo，看到工具结果后回答结果内容。"""

    async def stream() -> AsyncIterator[Chunk]:
        last = messages[-1]
        results = [part for part in last.parts if isinstance(part, ToolReturnPart)]
        if results:
            yield f"echoed {results[0].content}"
        else:
            prompt = next(part for part in last.parts if isinstance(part, UserPromptPart))
            yield tool_call("echo", json.dumps({"value": prompt.content}), call_id=f"call-{len(messages)}")

    return stream()


@pytest.fixture
def runtime(tmp_path: Path) -> AgentRuntime:
    """以 tmp_path/home 为 ELLO_HOME、FunctionModel 为模型的运行时。"""
    return AgentRuntime(
        model_resolver=StaticResolver(FunctionModel(stream_function=echo_model)),
        tools=(EchoTool(),),
        home=tmp_path / "home",
    )


@pytest.fixture
def workdir(tmp_path: Path) -> Path:
    """会话的执行目录。"""
    path = tmp_path / "work"
    path.mkdir()
    return path


DEFINITION = AgentDefinition(name="test", prompt="test", tools=("echo",))


# 格式


def test_every_record_kind_round_trips_with_exclude_none() -> None:
    message = ModelResponse(
        parts=[
            ThinkingPart("hmm", signature="sig", provider_name="anthropic"),
            TextPart("hi"),
            ToolCallPart("echo", {"value": "x"}, "c1"),
        ],
        usage=RequestUsage(input_tokens=10, output_tokens=2, cache_read_tokens=8),
        model_name="m",
        provider_name="anthropic",
        provider_details={"finish_reason": "tool_use"},
        timestamp=datetime(2026, 9, 28, tzinfo=UTC),
    )
    request = ModelRequest(
        parts=[
            ToolReturnPart("echo", {"code": "B2101", "message": "x"}, "c1", outcome="failed"),
            RetryPromptPart("bad args", tool_name="echo", tool_call_id="c2"),
            UserPromptPart(["look", BinaryContent(b"\x89PNG\x00", media_type="image/png")]),
        ]
    )
    for data in (message, request):
        record = MessageRecord(seq=3, data=data)
        line = RECORD.dump_json(record, exclude_none=True)
        assert b":null" not in line
        assert RECORD.validate_json(line) == record


async def test_create_writes_header_and_path_layout(runtime: AgentRuntime, workdir: Path) -> None:
    async with await Session.create(cwd=workdir, definition=DEFINITION, runtime=runtime) as session:
        path = session.path
    header = session.header
    assert runtime.home is not None
    assert path.parent == runtime.home / "sessions" / header.created_at.strftime("%Y/%m/%d")
    assert path.name == f"session-{header.created_at:%Y-%m-%dT%H-%M-%S}-{header.id}.jsonl"
    [first] = records(path)
    assert first["seq"] == 0 and first["kind"] == "session.created"
    assert first["data"] | {"created_at": None} == {
        "v": 1,
        "id": session.id,
        "created_at": None,
        "cwd": str(workdir),
        "agent": "ello",
        "model": "primary",
    }


async def test_session_requires_home(workdir: Path) -> None:
    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=echo_model)))
    with pytest.raises(ValueError, match="home"):
        await Session.create(cwd=workdir, definition=DEFINITION, runtime=runtime)


async def test_failed_agent_creation_leaves_no_file(runtime: AgentRuntime, workdir: Path) -> None:
    with pytest.raises(ValueError, match="Unknown tools"):
        await Session.create(
            cwd=workdir, definition=DEFINITION.model_copy(update={"tools": ("nope",)}), runtime=runtime
        )
    assert runtime.home is not None and not list((runtime.home / "sessions").rglob("*.jsonl"))


# 追加


async def test_messages_are_persisted_in_history_order(runtime: AgentRuntime, workdir: Path) -> None:
    async with await Session.create(cwd=workdir, definition=DEFINITION, runtime=runtime) as session:
        assert (await session.run("hello")).output == "echoed hello"
        history = session.agent.context.history
        path = session.path
    lines = records(path)
    assert [line["seq"] for line in lines] == list(range(len(lines)))
    assert kinds(path) == ["session.created", "run.started", "message", "message", "message", "message", "run.ended"]
    stored = [RECORD.validate_python(line).data for line in lines if line["kind"] == "message"]
    assert stored == list(history)
    ended = lines[-1]["data"]
    assert ended["status"] == "completed" and ended["run_id"] == lines[1]["data"]["run_id"]
    assert ended["usage"]["requests"] == 2 and "error_code" not in ended


class RecordingLog:
    """记录 append 与 sync 的顺序；用于观察 Agent 通过 MessageLog 端口的写入时机。"""

    def __init__(self, fail_on: int | None = None) -> None:
        self.calls: list[str] = []
        self.fail_on = fail_on

    def append(self, message: ModelMessage) -> None:
        if len(self.calls) == self.fail_on:
            raise OSError("disk full")
        self.calls.append(type(message).__name__)

    def append_compaction(self, checkpoint: Checkpoint) -> None:
        self.calls.append("compaction")

    async def sync(self) -> None:
        self.calls.append("sync")


async def test_sync_after_tool_rounds_and_at_run_end(runtime: AgentRuntime) -> None:
    log = RecordingLog()
    await create_agent(DEFINITION, runtime, log=log).run("x")
    assert log.calls == ["ModelRequest", "ModelResponse", "ModelRequest", "sync", "ModelResponse", "sync"]


async def test_log_write_failure_fails_the_run(runtime: AgentRuntime) -> None:
    agent = create_agent(DEFINITION, runtime, log=RecordingLog(fail_on=1))
    events = [event async for event in agent.stream("x")]
    assert isinstance(events[-1], RunFailed) and events[-1].error.code == ErrorCode.SYSTEM_ERROR


async def test_failed_and_cancelled_runs_are_recorded(tmp_path: Path, workdir: Path) -> None:
    gate = asyncio.Event()

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        if "boom" in str(messages[-1].parts[-1]):
            raise RuntimeError("bug")
        await gate.wait()
        yield "never"

    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=model)), home=tmp_path)
    async with await Session.create(
        cwd=workdir, definition=DEFINITION.model_copy(update={"tools": ()}), runtime=runtime
    ) as session:
        with pytest.raises(Exception, match="Internal server error"):
            await session.run("boom")
        task = asyncio.create_task(session.run("wait"))
        await asyncio.sleep(0.05)
        with pytest.raises(RunBusyError):
            await session.run("again")
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        path = session.path
    ended = [line["data"] for line in records(path) if line["kind"] == "run.ended"]
    assert [(item["status"], item.get("error_code")) for item in ended] == [("failed", "A0001"), ("cancelled", None)]


# Resume


async def test_resume_continues_the_conversation(runtime: AgentRuntime, workdir: Path) -> None:
    async with await Session.create(cwd=workdir, definition=DEFINITION, runtime=runtime) as session:
        await session.run("first")
        session_id, path, before = session.id, session.path, session.agent.context.history

    seen: list[list[ModelMessage]] = []

    async def model(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        seen.append(messages)
        yield "second answer"

    resumed_runtime = AgentRuntime(
        model_resolver=StaticResolver(FunctionModel(stream_function=model)), home=runtime.home, tools=runtime.tools
    )
    async with await Session.resume(session_id, runtime=resumed_runtime, definition=DEFINITION) as resumed:
        assert resumed.agent.context.history == before
        assert (await resumed.run("second")).output == "second answer"
    assert seen[0][1:-1] == list(before)
    assert kinds(path).count("session.created") == 1 and kinds(path).count("run.ended") == 2
    assert [line["seq"] for line in records(path)] == list(range(len(records(path))))


async def test_resume_reloads_builtin_definition_and_model_override(runtime: AgentRuntime, workdir: Path) -> None:
    refs: list[str] = []

    class Recording(StaticResolver):
        def resolve(self, ref: str) -> ResolvedModel:
            refs.append(ref)
            return super().resolve(ref)

    recording = AgentRuntime(
        model_resolver=Recording(FunctionModel(stream_function=echo_model)), home=runtime.home, tools=runtime.tools
    )
    session = await Session.create(
        cwd=workdir, definition=DEFINITION.model_copy(update={"model": "auxiliary"}), runtime=recording
    )
    await session.close()
    async with await Session.resume(session.id, runtime=recording) as resumed:
        assert resumed.agent.definition.name == "ello"
        assert resumed.agent.definition.tools == ("read", "write", "edit", "glob", "grep", "bash")
    await (await Session.resume(session.id, runtime=recording, model="primary")).close()
    assert refs == ["auxiliary", "auxiliary", "primary"]


async def test_resume_unknown_session(runtime: AgentRuntime) -> None:
    for session_id in ("0123abcd", "../x", "*"):
        with pytest.raises(SessionNotFoundError):
            await Session.resume(session_id, runtime=runtime)


async def new_session(runtime: AgentRuntime, workdir: Path) -> tuple[str, Path]:
    """创建一个跑完一轮的会话，返回 ID 与文件。"""
    async with await Session.create(cwd=workdir, definition=DEFINITION, runtime=runtime) as session:
        await session.run("first")
        return session.id, session.path


async def test_resume_truncates_a_partial_last_line(runtime: AgentRuntime, workdir: Path) -> None:
    session_id, path = await new_session(runtime, workdir)
    complete = path.read_bytes()
    path.write_bytes(complete + b'{"seq": 7, "kind": "mess')
    async with await Session.resume(session_id, runtime=runtime, definition=DEFINITION) as resumed:
        await resumed.run("again")
    assert path.read_bytes().startswith(complete)
    assert [line["seq"] for line in records(path)] == list(range(len(records(path))))


async def test_resume_truncates_an_undecodable_last_line(runtime: AgentRuntime, workdir: Path) -> None:
    session_id, path = await new_session(runtime, workdir)
    complete = path.read_bytes()
    path.write_bytes(complete + b'{"seq": 7, "kind": "mess\n')
    await (await Session.resume(session_id, runtime=runtime, definition=DEFINITION)).close()
    assert path.read_bytes() == complete


async def test_resume_rejects_a_complete_unknown_last_record_without_truncating(
    runtime: AgentRuntime, workdir: Path
) -> None:
    session_id, path = await new_session(runtime, workdir)
    seq = len(records(path))
    newer = {"seq": seq, "kind": "session.renamed", "data": {"title": "x"}}
    path.write_text(path.read_text() + json.dumps(newer) + "\n")
    before = path.read_bytes()
    with pytest.raises(SessionInvalidError):
        await Session.resume(session_id, runtime=runtime, definition=DEFINITION)
    assert path.read_bytes() == before


async def test_resume_rejects_corrupt_middle_line_missing_header_and_bad_version(
    runtime: AgentRuntime, workdir: Path
) -> None:
    session_id, path = await new_session(runtime, workdir)
    good = path.read_text().splitlines()
    for lines in (
        [good[0], "{not json", *good[2:]],
        good[1:],
        [good[0].replace('"v":1', '"v":2'), *good[1:]],
        [good[0], good[2], *good[3:]],
    ):
        path.write_text("\n".join(lines) + "\n")
        with pytest.raises(SessionInvalidError):
            await Session.resume(session_id, runtime=runtime, definition=DEFINITION)


async def test_resume_pairs_interrupted_tool_calls_once(runtime: AgentRuntime, workdir: Path) -> None:
    session_id, path = await new_session(runtime, workdir)
    header = SessionHeader.model_validate(records(path)[0]["data"])
    lines = records(path)
    seq = len(lines)
    call = ModelResponse(
        parts=[ToolCallPart("echo", {"value": "a"}, "lost-1"), ToolCallPart("echo", {"value": "b"}, "lost-2")]
    )
    extra = [
        {"seq": seq, "kind": "run.started", "data": {"run_id": "dead", "at": "2026-09-28T00:00:00Z"}},
        json.loads(RECORD.dump_json(MessageRecord(seq=seq + 1, data=call), exclude_none=True)),
    ]
    path.write_text("".join(json.dumps(line) + "\n" for line in [*lines, *extra]))

    async with await Session.resume(header.id, runtime=runtime, definition=DEFINITION) as resumed:
        repaired = resumed.agent.context.history[-1]
        assert isinstance(repaired, ModelRequest)
        assert all(isinstance(part, ToolReturnPart) for part in repaired.parts)
        assert [(p.tool_call_id, p.outcome, p.content) for p in repaired.parts if isinstance(p, ToolReturnPart)] == [
            (call_id, "failed", {"code": "B2003", "message": INTERRUPTED_TOOL_CALL}) for call_id in ("lost-1", "lost-2")
        ]
    tail = records(path)[seq + 2 :]
    assert [line["kind"] for line in tail] == ["message", "run.ended"]
    assert tail[1]["data"]["run_id"] == "dead" and tail[1]["data"]["status"] == "interrupted"

    size = path.stat().st_size
    await (await Session.resume(session_id, runtime=runtime, definition=DEFINITION)).close()
    assert path.stat().st_size == size
