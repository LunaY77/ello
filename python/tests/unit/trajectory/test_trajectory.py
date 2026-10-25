"""Trajectory：切片与角色、用量、质量、文件先于 run.ended、失败与中断、路径校验、回填、关闭时不写。"""

import json
from collections.abc import AsyncIterator
from datetime import UTC, datetime
from pathlib import Path

import pytest

from ello.trajectory import Trajectory, TrajectoryRecorder, build_trajectory, trajectory_path
from ello_agent import AgentDefinition, AgentEvent, AgentRuntime
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import InternalError
from ello_agent.messages import JsonObject, Message
from ello_agent.models import ScriptedCompletion, ScriptInfo, StaticResolver, tool_call
from ello_agent.session import (
    JsonlSessionStore,
    RunEndedData,
    Session,
    SessionDeps,
    SessionRecord,
    fixed_runtime,
)
from tests.support import EchoTool

DEFINITION = AgentDefinition(name="traj", prompt="test", model="primary", tools=("echo",))


class Catalog:
    def load(self, ref: str) -> AgentDefinition:
        return DEFINITION


async def tool_then_answer(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str | JsonObject]:
    if messages[-1]["role"] == "tool":
        yield "done"
    else:
        yield tool_call("echo", '{"value": "hi"}', "c1")


def make_deps(tmp_path: Path, script: object = tool_then_answer, *, record: bool = True) -> SessionDeps:
    store = JsonlSessionStore(tmp_path / "sessions")
    runtime = AgentRuntime(
        model_resolver=StaticResolver(ScriptedCompletion(script).resolved()),  # type: ignore[arg-type]
        tools=(EchoTool(),),
    )
    recorder = TrajectoryRecorder(store, tmp_path / "trajectories", profile="local") if record else None
    return SessionDeps(
        store=store,
        environment=LocalEnvironment,
        definitions=Catalog(),
        runtime=fixed_runtime(runtime),
        trajectories=recorder,
    )


def load(tmp_path: Path) -> list[Trajectory]:
    paths = sorted((tmp_path / "trajectories").glob("*/*.json"))
    return [Trajectory.model_validate_json(path.read_text()) for path in paths]


async def test_one_run_is_sliced_and_classified(tmp_path: Path) -> None:
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        await session.run("please echo")
        records = await deps.store.read(session.id)

    [trajectory] = load(tmp_path)
    assert [step.role for step in trajectory.steps] == ["observation", "action", "result", "action"]
    assert trajectory.outcome.status == "completed" and trajectory.quality.usable
    ended = next(r for r in records if r.kind == "run.ended")
    assert trajectory.outcome.usage == ended.data.usage  # type: ignore[union-attr]
    assert trajectory.metadata.tools == ["echo"] and trajectory.metadata.profile == "local"
    assert trajectory.metadata.environment.instance == session.id
    assert trajectory.history_seq == next(r.seq for r in records if r.kind == "run.started")
    assert Trajectory.model_validate_json(trajectory.model_dump_json()) == trajectory


async def test_second_run_only_contains_its_own_steps(tmp_path: Path) -> None:
    async def answer(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        yield "ok"

    deps = make_deps(tmp_path, answer)
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        await session.run("first")
        await session.run("second")

    first, second = sorted(load(tmp_path), key=lambda t: t.history_seq)
    assert [s.record.data.text for s in second.steps if s.role == "observation"] == ["second"]  # type: ignore[union-attr]
    assert second.history_seq > first.history_seq


async def test_file_exists_before_run_ended_is_published(tmp_path: Path) -> None:
    deps = make_deps(tmp_path)
    seen: list[bool] = []

    class Observer:
        def record(self, record: SessionRecord) -> None:
            if record.kind == "run.ended":
                seen.append(any((tmp_path / "trajectories").glob("*/*.json")))

        def emit(self, event: AgentEvent) -> None:
            pass

    async with await Session.create(deps, cwd=tmp_path, agent="traj", observer=Observer()) as session:
        await session.run("go")
    assert seen == [True]


async def test_failed_first_request_has_no_response(tmp_path: Path) -> None:
    async def broken(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[str]:
        raise ValueError("boom")
        yield ""

    deps = make_deps(tmp_path, broken)
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        with pytest.raises(InternalError):
            await session.run("go")

    [trajectory] = load(tmp_path)
    assert trajectory.outcome.status == "failed" and trajectory.outcome.error_code == "A0001"
    assert trajectory.quality.flags == ["no_response"] and not trajectory.quality.usable


async def test_interrupted_run_is_captured_on_resume(tmp_path: Path) -> None:
    deps = make_deps(tmp_path)
    store = deps.store
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        session_id = session.id
    writer, _ = await store.open(session_id)
    from ello_agent.session import RunStartedData

    run_id = "a" * 32
    writer.write(RunStartedData(run_id=run_id, at=datetime.now(UTC)))
    writer.append(Message.user("go"))
    call = {"id": "c9", "type": "function", "function": {"name": "echo", "arguments": "{}"}}
    writer.append(Message(chat={"role": "assistant", "content": None, "tool_calls": [call]}))
    await writer.sync()
    await writer.close()

    async with await Session.resume(deps, session_id):
        pass

    [trajectory] = load(tmp_path)
    assert trajectory.run_id == run_id and trajectory.outcome.status == "interrupted"
    assert trajectory.steps[-1].role == "result"
    ended_seq = next(r.seq for r in await store.read(session_id) if r.kind == "run.ended")
    assert trajectory.steps[-1].record.seq < ended_seq


def test_build_requires_the_run_started(tmp_path: Path) -> None:
    ended = RunEndedData(run_id="b" * 32, at=datetime.now(UTC), status="completed")
    from ello_agent.session import HeaderRecord, SessionHeader

    header = HeaderRecord(seq=0, data=SessionHeader(id="s", created_at=ended.at, cwd="/", agent="a", model="m"))
    with pytest.raises(ValueError, match="no run.started"):
        build_trajectory([header], definition=DEFINITION, ended=ended, profile=None)


@pytest.mark.parametrize("bad", ["../x", "A" * 32, "a" * 31])
def test_path_rejects_unsafe_ids(tmp_path: Path, bad: str) -> None:
    with pytest.raises(ValueError):
        trajectory_path(tmp_path, bad, "c" * 32)


async def test_external_backfill_round_trips(tmp_path: Path) -> None:
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        await session.run("go")
    [path] = (tmp_path / "trajectories").glob("*/*.json")
    data = json.loads(path.read_text())
    data["outcome"]["reward"] = 1.0
    data["metadata"]["environment"]["replay"] = {"image": "img@sha256:x", "patch": "diff"}
    assert Trajectory.model_validate(data).outcome.reward == 1.0
    data["version"] = 2
    with pytest.raises(ValueError):
        Trajectory.model_validate(data)


async def test_disabled_writes_nothing(tmp_path: Path) -> None:
    deps = make_deps(tmp_path, record=False)
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        await session.run("go")
    assert not (tmp_path / "trajectories").exists()


async def test_capture_failure_does_not_affect_the_run(tmp_path: Path) -> None:
    (tmp_path / "trajectories").write_text("not a directory")
    deps = make_deps(tmp_path)
    async with await Session.create(deps, cwd=tmp_path, agent="traj") as session:
        result = await session.run("go")
        records = await deps.store.read(session.id)
    assert result.output == "done" and records[-1].kind == "run.ended"
