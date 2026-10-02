"""fork_session：边界、复制规则、标题、失败回滚，以及 rewind 的组合用法。"""

from collections.abc import AsyncIterator
from datetime import UTC, datetime
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage, ModelRequest, UserPromptPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentDefinition, AgentRuntime
from ello_server.errors import InvalidParameterError, RunBusyError, SessionNotFoundError
from ello_server.models import StaticResolver
from ello_server.session import (
    MessageRecord,
    RunStartedData,
    Session,
    SessionDeps,
    SessionHeader,
    SessionModelSettings,
    SessionRecord,
    SessionStore,
    SessionWriter,
    fork_session,
)
from ello_server.session.fork import fork_title
from tests.unit.session.test_session import make_deps

DEFINITION = AgentDefinition(name="test", prompt="test", tools=())


def prompts(messages: list[ModelMessage]) -> list[str]:
    return [
        str(part.content)
        for message in messages
        if isinstance(message, ModelRequest)
        for part in message.parts
        if isinstance(part, UserPromptPart)
    ]


class Recorder:
    """回答 `seen <全部用户输入>` 的模型，并记下每次请求看到的用户输入。"""

    def __init__(self) -> None:
        self.seen: list[list[str]] = []

    def model(self, messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        self.seen.append(prompts(messages))

        async def stream() -> AsyncIterator[str]:
            yield "seen " + ", ".join(self.seen[-1])

        return stream()


@pytest.fixture
def recorder() -> Recorder:
    return Recorder()


@pytest.fixture
def deps(tmp_path: Path, recorder: Recorder) -> SessionDeps:
    runtime = AgentRuntime(model_resolver=StaticResolver(FunctionModel(stream_function=recorder.model)))
    return make_deps(tmp_path, runtime, test=DEFINITION)


async def conversation(deps: SessionDeps, cwd: Path, *inputs: str) -> str:
    async with await Session.create(deps, cwd=cwd, agent="test") as session:
        for text in inputs:
            await session.run(text)
        return session.id


def user_inputs(records: list[SessionRecord]) -> list[int]:
    """只含用户输入的请求记录的 seq。"""
    return [
        r.seq
        for r in records
        if isinstance(r, MessageRecord)
        and isinstance(r.data, ModelRequest)
        and all(isinstance(p, UserPromptPart) for p in r.data.parts)
    ]


async def test_fork_before_an_input_copies_the_earlier_messages_only(deps: SessionDeps, tmp_path: Path) -> None:
    source = await conversation(deps, tmp_path, "one", "two", "three")
    original = await deps.store.read(source)
    third = user_inputs(original)[2]

    header = await fork_session(deps.store, source, before=third)

    copied = await deps.store.read(header.id)
    assert [r.kind for r in copied] == ["session.created", "message", "message", "message", "message"]
    assert [r.data for r in copied[1:]] == [r.data for r in original[:third] if isinstance(r, MessageRecord)]
    assert (header.cwd, header.agent) == (str(tmp_path.resolve()), "test")
    async with await Session.resume(deps, header.id) as branch:
        await branch.run("again")
    async with await Session.resume(deps, source) as session:
        await session.run("four")
    assert (await deps.store.read(source))[: len(original)] == original
    assert len(await deps.store.read(header.id)) == len(copied) + 4  # run.started、请求、响应、run.ended


async def test_rewind_hides_the_reverted_input_and_everything_after_it(
    deps: SessionDeps, tmp_path: Path, recorder: Recorder
) -> None:
    source = await conversation(deps, tmp_path, "code A", "code C")
    records = await deps.store.read(source)
    target = user_inputs(records)[1]
    reverted = records[target]
    assert isinstance(reverted, MessageRecord)

    header = await fork_session(deps.store, source, before=target)
    async with await Session.resume(deps, header.id) as branch:
        await branch.run("what was the second code?")

    assert recorder.seen[-1] == ["code A", "what was the second code?"]
    assert prompts([reverted.data]) == ["code C"]  # Client 回填的内容


async def test_fork_all_keeps_the_current_parameters_and_suffixes_the_title(deps: SessionDeps, tmp_path: Path) -> None:
    async with await Session.create(deps, cwd=tmp_path, agent="test") as session:
        await session.run("one")
        await session.update(model_settings=SessionModelSettings(thinking="low"), title="Fix login")
        source = session.id

    header = await fork_session(deps.store, source)

    copied = await deps.store.read(header.id)
    assert [r.kind for r in copied] == ["session.created", "message", "message", "session.updated"]
    updated = copied[-1].data
    assert (updated.model_settings.thinking, updated.title) == ("low", "Fix login (fork)")  # type: ignore[union-attr]
    again = await fork_session(deps.store, header.id)
    assert (await deps.store.read(again.id))[-1].data.title == "Fix login (fork 2)"  # type: ignore[union-attr]


async def test_fork_of_an_untitled_header_only_session_writes_no_update(deps: SessionDeps, tmp_path: Path) -> None:
    source = await conversation(deps, tmp_path)
    header = await fork_session(deps.store, source)
    assert [r.kind for r in await deps.store.read(header.id)] == ["session.created"]


@pytest.mark.parametrize("pick", ["header", "response", "past_end", "negative"])
async def test_illegal_boundaries_are_rejected_without_a_new_session(
    deps: SessionDeps, tmp_path: Path, pick: str
) -> None:
    source = await conversation(deps, tmp_path, "one")
    records = await deps.store.read(source)
    before = {"header": 0, "response": user_inputs(records)[0] + 1, "past_end": len(records), "negative": -1}[pick]
    with pytest.raises(InvalidParameterError):
        await fork_session(deps.store, source, before=before)
    assert await deps.store.ids() == [source]


async def test_fork_all_of_a_running_session_is_busy_but_an_input_boundary_works(
    deps: SessionDeps, tmp_path: Path
) -> None:
    source = await conversation(deps, tmp_path, "one")
    writer, _ = await deps.store.open(source)
    writer.write(RunStartedData(run_id="r", at=datetime.now(UTC)))
    await writer.close()
    with pytest.raises(RunBusyError):
        await fork_session(deps.store, source)
    records = await deps.store.read(source)
    await fork_session(deps.store, source, before=user_inputs(records)[0])
    with pytest.raises(SessionNotFoundError):
        await fork_session(deps.store, "0" * 32)


class FailingStore:
    """create 返回的 writer 在第 n 条 append 时抛错。"""

    def __init__(self, inner: SessionStore, n: int) -> None:
        self.inner, self.n = inner, n

    def __getattr__(self, name: str) -> object:
        return getattr(self.inner, name)

    async def create(self, header: SessionHeader) -> "FailingWriter":
        return FailingWriter(await self.inner.create(header), self.n)


class FailingWriter:
    def __init__(self, inner: SessionWriter, n: int) -> None:
        self.inner, self.n, self.count = inner, n, 0

    def __getattr__(self, name: str) -> object:
        return getattr(self.inner, name)

    def append(self, message: ModelMessage) -> None:
        self.count += 1
        if self.count == self.n:
            raise OSError("disk full")
        self.inner.append(message)


async def test_a_failed_copy_deletes_the_new_session(deps: SessionDeps, tmp_path: Path) -> None:
    source = await conversation(deps, tmp_path, "one", "two")
    before = await deps.store.read(source)
    with pytest.raises(OSError, match="disk full"):
        await fork_session(FailingStore(deps.store, 2), source)  # type: ignore[arg-type]
    assert await deps.store.ids() == [source]
    assert await deps.store.read(source) == before


@pytest.mark.parametrize(
    ("title", "expected"),
    [
        ("修复登录", "修复登录 (fork)"),
        ("修复登录 (fork)", "修复登录 (fork 2)"),
        ("修复登录 (fork 2)", "修复登录 (fork 3)"),
        ("a (fork) (fork)", "a (fork) (fork 2)"),
        ("(fork)", "(fork) (fork)"),
    ],
)
def test_fork_title(title: str, expected: str) -> None:
    assert fork_title(title) == expected


def test_fork_title_stays_within_80_characters() -> None:
    title = fork_title("x" * 79)
    assert len(title) <= 80 and title.endswith(" (fork)")
