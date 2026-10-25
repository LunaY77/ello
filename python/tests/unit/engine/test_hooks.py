"""会话钩子：注册后 attach、记录与事件按序转发、关闭与删除各通知一次、钩子异常不影响会话。"""

from dataclasses import dataclass, field

from ello.runtime import Engine
from ello_agent import AgentDefinition, AgentEvent
from ello_agent.session import SessionRecord
from tests.unit.engine.helpers import Harness, collect, run_ended


@dataclass
class Observer:
    records: list[str] = field(default_factory=list)
    events: list[str] = field(default_factory=list)
    broken: bool = False

    def record(self, record: SessionRecord) -> None:
        self.records.append(record.kind)
        if self.broken:
            raise RuntimeError("observer")

    def emit(self, event: AgentEvent) -> None:
        self.events.append(type(event).__name__)
        if self.broken:
            raise RuntimeError("observer")


@dataclass
class Hook:
    broken: bool = False
    observers: dict[str, Observer] = field(default_factory=dict)
    closed_calls: list[tuple[str, bool]] = field(default_factory=list)

    def attach(self, session_id: str, definition: AgentDefinition) -> Observer:
        self.observers[session_id] = Observer(broken=self.broken)
        return self.observers[session_id]

    def closed(self, session_id: str, *, deleted: bool) -> None:
        self.closed_calls.append((session_id, deleted))
        if self.broken:
            raise RuntimeError("closed")


def with_hooks(harness: Harness, *hooks: Hook) -> Engine:
    harness.engine = Engine(harness.deps, harness.stores.queue, hooks=hooks)
    return harness.engine


async def test_records_and_events_are_forwarded_after_registration(harness: Harness) -> None:
    hook = Hook()
    engine = with_hooks(harness, hook)
    active = await engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("hi")
    await collect(subscription, run_ended)

    observer = hook.observers[active.id]
    assert observer.records[0] == "run.started" and observer.records[-1] == "run.ended"
    assert "message" in observer.records and "RunCompleted" in observer.events

    await engine.close(active.id)
    await engine.close(active.id)
    assert hook.closed_calls == [(active.id, False)]


async def test_delete_notifies_once_with_deleted(harness: Harness) -> None:
    hook = Hook()
    engine = with_hooks(harness, hook)
    active = await engine.create(cwd=harness.workdir, agent="test")
    await engine.delete(active.id)
    assert hook.closed_calls == [(active.id, True)]


async def test_broken_hooks_do_not_affect_the_session(harness: Harness) -> None:
    broken, healthy = Hook(broken=True), Hook()
    engine = with_hooks(harness, broken, healthy)
    active = await engine.create(cwd=harness.workdir, agent="test")
    _, subscription = active.subscribe()
    await active.submit("hi")
    events = await collect(subscription, run_ended)

    assert events[-1].body.record.data.status == "completed"  # type: ignore[union-attr]
    assert healthy.observers[active.id].records == broken.observers[active.id].records
    await engine.close(active.id)
    assert healthy.closed_calls == [(active.id, False)]
