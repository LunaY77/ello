"""Engine 测试的辅助：真实 JSONL 会话存储与 SQLite 投影（实现 InputQueue），脚本模型由测试控制。"""

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from dataclasses import dataclass, field
from pathlib import Path

from ello.runtime import Engine, SessionEvent, Subscription
from ello.store import Database, SqliteStateRepository
from ello_agent import AgentDefinition, TaskRegistry
from ello_agent.errors import ModelConfigError
from ello_agent.messages import JsonObject, content_text
from ello_agent.models import ResolvedModel, ScriptedCompletion, ScriptInfo
from ello_agent.session import SessionDeps

type Chunk = str | JsonObject
type Reply = Callable[[list[JsonObject], ScriptInfo], AsyncIterator[Chunk]]


def user_texts(messages: list[JsonObject]) -> list[str]:
    """请求中的用户文本（图片输入取其文本部分）。"""
    return [content_text(message["content"]) for message in messages if message["role"] == "user"]


async def echo(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
    """回答目前为止全部用户文本，以逗号连接。"""
    yield ",".join(user_texts(messages))


@dataclass
class Models:
    """按名称解析的脚本模型；`replies` 可以在测试中替换。"""

    replies: dict[str, Reply] = field(default_factory=lambda: {"primary": echo})
    calls: list[tuple[str, list[str]]] = field(default_factory=list)

    def resolve(self, ref: str) -> ResolvedModel:
        if ref not in self.replies:
            raise ModelConfigError(f"Model {ref} is not configured")

        async def stream(messages: list[JsonObject], info: ScriptInfo) -> AsyncIterator[Chunk]:
            self.calls.append((ref, user_texts(messages)))
            async for chunk in self.replies[ref](messages, info):
                yield chunk

        return ScriptedCompletion(stream).resolved()


class Catalog:
    """`asker` 定义另外选用 request_user_input，其余定义只有 echo。"""

    def load(self, ref: str) -> AgentDefinition:
        tools = ("echo", "request_user_input") if ref == "asker" else ("echo",)
        return AgentDefinition(name=ref, prompt="test", model="primary", tools=tools)


@dataclass
class Harness:
    """一个 Engine 及其存储；`reopen` 用同一存储重建 Engine（模拟进程重启）。"""

    root: Path
    models: Models
    database: Database
    repository: SqliteStateRepository
    deps: SessionDeps
    registry: TaskRegistry
    engine: Engine
    workdir: Path

    def rebuild(self) -> Engine:
        self.engine = Engine(self.deps, self.repository)
        return self.engine


async def collect(
    subscription: Subscription, until: Callable[[SessionEvent], bool], timeout: float = 5
) -> list[SessionEvent]:
    """取订阅中的事件，直到某个事件满足条件（含该事件）。"""
    events: list[SessionEvent] = []

    async def run() -> None:
        async for event in subscription:
            events.append(event)
            if until(event):
                return

    await asyncio.wait_for(run(), timeout)
    return events


def run_ended(event: SessionEvent) -> bool:
    """一条 run.ended 记录事件。"""
    return event.body.type == "record" and event.body.record.kind == "run.ended"  # type: ignore[union-attr]


def idle(event: SessionEvent) -> bool:
    """会话回到空闲。"""
    return event.body.type == "status.changed" and event.body.status.state == "idle"  # type: ignore[union-attr]


async def gate() -> tuple[asyncio.Event, asyncio.Event, Callable[[], Awaitable[None]]]:
    """(entered, release, hold)：hold 置位 entered 后等待 release。"""
    entered, release = asyncio.Event(), asyncio.Event()

    async def hold() -> None:
        entered.set()
        await release.wait()

    return entered, release, hold
