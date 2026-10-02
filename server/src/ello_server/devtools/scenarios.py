"""协议的录制装置：内存 Peer、真实 Engine 与 ProtocolServer、FunctionModel 驱动的会话。

单元测试用它经 `receive` 发帧、读 Peer 收到的帧断言；codegen 用它录制 fixtures，
Engine 的事件顺序变了 `codegen --check` 就会失败。
"""

import asyncio
import itertools
import json
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Literal

from pydantic import JsonValue

from ello_server.agent import AgentDefinition, AgentRuntime, BuiltinCatalog, CompactionPolicy, TaskRegistry
from ello_server.agent.tools import BUILTIN_TOOLS, ToolRegistry
from ello_server.config import ElloConfig
from ello_server.engine import Engine
from ello_server.environment import Environment, LocalEnvironment
from ello_server.models import ModelResolver
from ello_server.protocol import PROTOCOL_VERSION, ProtocolConnection, ProtocolServer, ServerContext
from ello_server.protocol.connection import FrameTooLargeError, PeerClosedError
from ello_server.session import JsonlSessionStore, SessionDeps, fixed_runtime
from ello_server.storage import Database, ProjectedSessionStore, SqliteStateRepository, migrate


@dataclass
class MemoryPeer:
    """记录写出的帧；`blocked` 置位时 send 等待（模拟慢连接），`limit` 模拟出站帧上限。"""

    remote: bool = False
    frames: list[str] = field(default_factory=list)
    closed: tuple[int, str] | None = None
    limit: int | None = None
    blocked: asyncio.Event | None = None
    _arrived: asyncio.Event = field(default_factory=asyncio.Event)

    async def send(self, frame: str) -> None:
        if self.closed is not None:
            raise PeerClosedError()
        if self.limit is not None and len(frame.encode()) > self.limit:
            raise FrameTooLargeError(len(frame.encode()))
        if self.blocked is not None:
            await self.blocked.wait()
        self.frames.append(frame)
        self._arrived.set()

    async def close(self, code: int, reason: str) -> None:
        if self.closed is None:
            self.closed = (code, reason)
        self._arrived.set()

    def messages(self) -> list[dict[str, Any]]:
        """收到的全部消息（已解码）。"""
        return [json.loads(frame) for frame in self.frames]

    async def wait_for(self, predicate: Callable[[dict[str, Any]], bool], timeout: float = 5) -> dict[str, Any]:
        """等到收到满足条件的消息并返回它。"""

        async def scan() -> dict[str, Any]:
            seen = 0
            while True:
                for message in self.messages()[seen:]:
                    if predicate(message):
                        return message
                seen = len(self.frames)
                self._arrived.clear()
                await self._arrived.wait()

        return await asyncio.wait_for(scan(), timeout)


@dataclass
class ShutdownRecorder:
    """记下停止请求的 ShutdownRequester。"""

    requests: list[str] = field(default_factory=list)

    def request(self, mode: Literal["drain", "force"], *, timeout: float | None = None) -> None:
        self.requests.append(mode)


@dataclass
class Client:
    """一个已连接的协议客户端：经 receive 发请求，从 Peer 读响应与通知。"""

    connection: ProtocolConnection
    peer: MemoryPeer
    _ids: "itertools.count[int]" = field(default_factory=lambda: itertools.count(1))

    async def call(self, method: str, params: dict[str, JsonValue] | None = None) -> dict[str, Any]:
        """发送一个请求并等待它的响应（成功或错误）。"""
        request_id = next(self._ids)
        await self.send({"jsonrpc": "2.0", "id": request_id, "method": method, "params": params or {}})
        return await self.peer.wait_for(lambda m: m.get("id") == request_id and "method" not in m)

    async def send(self, message: object) -> None:
        """发送一帧（原样编码）。"""
        await self.connection.receive(message if isinstance(message, str) else json.dumps(message))

    async def handshake(self) -> dict[str, Any]:
        """完成握手。"""
        return await self.call("handshake", {"protocol_version": PROTOCOL_VERSION})

    def events(self, session_id: str | None = None) -> list[dict[str, Any]]:
        """收到的 session.event 的 params，按到达顺序。"""
        return [
            m["params"]
            for m in self.peer.messages()
            if m.get("method") == "session.event" and (session_id is None or m["params"]["session_id"] == session_id)
        ]

    async def until_event(self, predicate: Callable[[dict[str, Any]], bool], timeout: float = 5) -> dict[str, Any]:
        """等到一个满足条件的会话事件。"""
        message = await self.peer.wait_for(
            lambda m: m.get("method") == "session.event" and predicate(m["params"]), timeout
        )
        return message["params"]


@dataclass
class Rig:
    """一个 ProtocolServer 及其依赖；`connect` 建立新的客户端连接。"""

    server: ProtocolServer
    engine: Engine
    state: SqliteStateRepository
    workdir: Path
    shutdown: ShutdownRecorder

    async def connect(self, *, remote: bool = False, handshake: bool = True) -> Client:
        peer = MemoryPeer(remote=remote)
        client = Client(self.server.connect(peer), peer)
        if handshake:
            await client.handshake()
        return client


@asynccontextmanager
async def rig(
    root: Path,
    resolver: ModelResolver,
    *,
    tools: tuple[str, ...] = ("read", "edit"),
    config: ElloConfig | None = None,
    default_cwd: Path | None = None,
    compaction: CompactionPolicy | None = None,
) -> AsyncIterator[Rig]:
    """在 root 下装配真实的存储、Engine 与 ProtocolServer；退出时停止 Engine 并关闭连接。"""
    db_path = root / "state" / "ello.sqlite"
    migrate(db_path)
    database = Database.open(db_path)
    state = SqliteStateRepository(database)
    runtime = AgentRuntime(
        model_resolver=resolver, task_registry=TaskRegistry(), compaction=compaction or CompactionPolicy()
    )
    catalog = _Catalog(tools)
    store = ProjectedSessionStore(JsonlSessionStore(root / "sessions"), state)
    deps = SessionDeps(
        store=store,
        environment=LocalEnvironment,
        definitions=catalog,
        runtime=fixed_runtime(runtime),
    )
    engine = Engine(deps, state)
    workdir = root / "work"
    workdir.mkdir(exist_ok=True)
    settings = config or ElloConfig()

    async def config_for(environment: Environment | None) -> ElloConfig:
        return settings

    shutdown = ShutdownRecorder()
    context = ServerContext(
        engine=engine,
        state=state,
        store=store,
        environment=LocalEnvironment,
        config_for=config_for,
        user_dir=root / "home",
        tools=ToolRegistry(BUILTIN_TOOLS),
        default_agent="test",
        default_cwd=default_cwd,
        daemon_id="daemon-1",
        ello_home=root / "home",
        shutdown=shutdown,
    )
    server = ProtocolServer(context)
    await server.start()
    try:
        yield Rig(server, engine, state, workdir, shutdown)
    finally:
        await server.aclose()
        await engine.stop()
        await database.dispose()


class _Catalog:
    def __init__(self, tools: tuple[str, ...]) -> None:
        self._tools = tools

    def load(self, ref: str) -> AgentDefinition:
        if ref == "test":
            return AgentDefinition(name="test", prompt="You are a test agent.", model="primary", tools=self._tools)
        return BuiltinCatalog().load(ref)
