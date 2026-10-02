"""Session 的会话级控制：observer 的记录与事件、stream(None)、append、参数切换、run.ended 的失败与中断用量。"""

import asyncio
from collections.abc import AsyncIterator
from dataclasses import dataclass, field
from pathlib import Path

import pytest
from pydantic_ai.messages import ModelMessage, ModelRequest, UserPromptPart
from pydantic_ai.models.function import AgentInfo, FunctionModel

from ello_server.agent import AgentDefinition, AgentEvent, AgentRuntime
from ello_server.agent.events import ModelStream
from ello_server.environment import LocalEnvironment
from ello_server.errors import InvalidParameterError, ModelConfigError, RunBusyError
from ello_server.models import ResolvedModel
from ello_server.session import (
    JsonlSessionStore,
    MessageRecord,
    RunEndedRecord,
    Session,
    SessionDeps,
    SessionModelSettings,
    SessionRecord,
    SessionUpdatedRecord,
    fixed_runtime,
)

DEFINITION = AgentDefinition(name="test", prompt="test", model="a", tools=())


@dataclass
class Observer:
    """按到达顺序记下记录与事件。"""

    seen: list[SessionRecord | AgentEvent] = field(default_factory=list)
    records: list[SessionRecord] = field(default_factory=list)

    def record(self, record: SessionRecord) -> None:
        self.seen.append(record)
        self.records.append(record)

    def emit(self, event: AgentEvent) -> None:
        self.seen.append(event)

    def labels(self) -> list[str]:
        """记录取 kind（message 加上请求或响应），事件取类名。"""
        labels: list[str] = []
        for item in self.seen:
            match item:
                case MessageRecord(data=data):
                    labels.append(f"message:{type(data).__name__}")
                case _ if any(item is record for record in self.records):
                    labels.append(item.kind)  # type: ignore[union-attr]
                case _:
                    labels.append(type(item).__name__)
        return labels


@dataclass
class Resolver:
    models: dict[str, ResolvedModel]

    def resolve(self, ref: str) -> ResolvedModel:
        if ref not in self.models:
            raise ModelConfigError(f"Unknown model {ref}")
        return self.models[ref]


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return DEFINITION


def answering(text: str) -> FunctionModel:
    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield text

    return FunctionModel(stream_function=stream)


def make_deps(root: Path, **models: FunctionModel) -> SessionDeps:
    resolver = Resolver({name: ResolvedModel(model) for name, model in (models or {"a": answering("ok")}).items()})
    return SessionDeps(
        store=JsonlSessionStore(root / "sessions"),
        environment=LocalEnvironment,
        definitions=Catalog(),
        runtime=fixed_runtime(AgentRuntime(model_resolver=resolver)),
    )


@pytest.fixture
def workdir(tmp_path: Path) -> Path:
    path = tmp_path / "work"
    path.mkdir()
    return path


async def test_observer_receives_records_with_store_seq_in_order_with_events(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path)
    observer = Observer()
    async with await Session.create(deps, cwd=workdir, agent="test", observer=observer) as session:
        await session.run("hi")
        stored = await deps.store.read(session.id)
    assert observer.records == stored[1:]  # 头记录在 observer 挂上之前写入，不通知
    labels = [label for label in observer.labels() if label != "ModelStream"]
    assert labels == [
        "run.started",
        "RunStarted",
        "message:ModelRequest",
        "message:ModelResponse",
        "RunCompleted",
        "run.ended",
    ]
    stream_at = [i for i, item in enumerate(observer.seen) if isinstance(item, ModelStream)]
    response_at = observer.labels().index("message:ModelResponse")
    assert stream_at and max(stream_at) < response_at  # 流式增量先于该响应的记录


async def test_resume_numbers_observed_records_after_the_existing_ones(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        await session.run("one")
    observer = Observer()
    async with await Session.resume(deps, session.id, observer=observer) as resumed:
        await resumed.run("two")
        stored = await deps.store.read(session.id)
    assert observer.records == stored[-len(observer.records) :]
    assert observer.records[0].seq == len(stored) - len(observer.records)


async def test_stream_none_runs_queued_inputs_and_requires_a_queue(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        with pytest.raises(ValueError, match="queue is empty"):
            await session.run(None)
        assert [r.kind for r in await deps.store.read(session.id)] == ["session.created"]
        await session.follow_up("queued", "f1")
        assert (await session.run(None)).output == "ok"
        request = next(r.data for r in await deps.store.read(session.id) if r.kind == "message")
        assert isinstance(request, ModelRequest) and request.metadata == {"input_ids": ["f1"]}


async def test_append_writes_a_user_request_without_a_run(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        session.append(ModelRequest(parts=[UserPromptPart("$ ls")], metadata={"input_ids": ["shell:1"]}))
        await session.run("next")
        kinds = [r.kind for r in await deps.store.read(session.id)]
    assert kinds[:3] == ["session.created", "message", "run.started"]


async def test_update_writes_a_full_snapshot_and_applies_from_the_next_request(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path, a=answering("from a"), b=answering("from b"))
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        assert (await session.run("x")).output == "from a"
        params = await session.update(model="b", model_settings=SessionModelSettings(thinking="low"))
        assert (params.model, params.model_settings.thinking, params.title) == ("b", "low", None)
        assert await session.update(model="b") == params  # 没有变化时不写记录
        await session.update(title="Renamed")
        assert (await session.run("y")).output == "from b"
    records = await deps.store.read(session.id)
    updates = [r.data for r in records if isinstance(r, SessionUpdatedRecord)]
    assert [(u.model, u.model_settings.thinking, u.title) for u in updates] == [
        ("b", "low", None),
        ("b", "low", "Renamed"),
    ]
    async with await Session.resume(deps, session.id) as resumed:
        assert resumed.params == params.model_copy(update={"title": "Renamed"})


async def test_update_rejects_unknown_models_and_bad_titles_without_writing(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        with pytest.raises(ModelConfigError):
            await session.update(model="nope")
        with pytest.raises(InvalidParameterError):
            await session.update(title="")
        with pytest.raises(InvalidParameterError):
            await session.update(title="x" * 81)
        assert session.params.model == "a"
    assert [r.kind for r in await deps.store.read(session.id)] == ["session.created"]


async def test_cancelled_run_records_the_usage_of_the_interrupted_request(tmp_path: Path, workdir: Path) -> None:
    entered = asyncio.Event()

    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        yield "partial"
        entered.set()
        await asyncio.Event().wait()

    deps = make_deps(tmp_path, a=FunctionModel(stream_function=stream))
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        running = asyncio.create_task(session.run("go"))
        await entered.wait()
        with pytest.raises(RunBusyError):
            await session.compact()
        await session.cancel()
        await asyncio.gather(running, return_exceptions=True)
    [ended] = [r.data for r in await deps.store.read(session.id) if isinstance(r, RunEndedRecord)]
    assert ended.status == "cancelled" and ended.aborted_usage is not None and ended.aborted_usage.input_tokens > 0


async def test_failed_run_records_the_error_message(tmp_path: Path, workdir: Path) -> None:
    async def stream(messages: list[ModelMessage], info: AgentInfo) -> AsyncIterator[str]:
        raise ModelConfigError("Model is misconfigured")
        yield ""

    deps = make_deps(tmp_path, a=FunctionModel(stream_function=stream))
    async with await Session.create(deps, cwd=workdir, agent="test") as session:
        with pytest.raises(ModelConfigError):
            await session.run("go")
    [ended] = [r.data for r in await deps.store.read(session.id) if isinstance(r, RunEndedRecord)]
    assert (ended.status, ended.error_code, ended.error_message) == ("failed", "A0004", "Model is misconfigured")


async def test_close_is_idempotent(tmp_path: Path, workdir: Path) -> None:
    deps = make_deps(tmp_path)
    session = await Session.create(deps, cwd=workdir, agent="test")
    await session.close()
    await session.close()
    writer, _ = await deps.store.open(session.id)
    await writer.close()
