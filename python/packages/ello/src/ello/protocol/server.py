"""ProtocolServer：一个进程内的协议服务，持有方法表、广播集合与 session.changed 刷新。"""

import asyncio
import os
from collections.abc import Awaitable, Callable, Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal, Protocol

from loguru import logger
from pydantic import JsonValue, ValidationError

from ello import __version__
from ello.build_info import GIT_COMMIT
from ello.config import ElloConfig
from ello.runtime import Engine
from ello_agent.environment import Environment
from ello_agent.errors import (
    ParamError,
    ProtocolUnsupportedError,
    SessionInvalidError,
    SessionNotFoundError,
    UnauthorizedError,
)
from ello_agent.library import UserLibrary
from ello_agent.session import EnvironmentFactory, SessionStore
from ello_agent.tools import ToolRegistry

from .connection import Method, Peer, ProtocolConnection
from .envelope import Notification
from .handshake import PROTOCOL_VERSION, Authenticator, Handshake, HandshakeParams
from .methods import SessionChanged
from .routes import METHODS


class ShutdownRequester(Protocol):
    """登记一次停止请求；daemon 的 ShutdownController 满足它。"""

    def request(self, mode: Literal["drain", "force"], *, timeout: float | None = None) -> None:
        """登记停止；立即返回。"""
        ...


@dataclass(frozen=True)
class ServerContext:
    """协议处理函数需要的全部 Server 依赖；由 daemon 与 claw server 入口从 Assembly 和 Engine 构造。"""

    engine: Engine
    store: SessionStore
    environment: EnvironmentFactory
    config_for: Callable[[Environment | None], Awaitable[ElloConfig]]
    library: UserLibrary | None
    tools: ToolRegistry
    default_agent: str
    default_cwd: Path | None
    daemon_id: str
    ello_home: Path
    shutdown: ShutdownRequester | None = None
    authenticator: Authenticator | None = None


class ProtocolServer:
    """一个进程内的协议服务：为每个连接创建 ProtocolConnection，向已握手的连接广播。"""

    def __init__(self, context: ServerContext, methods: Mapping[str, Method[Any, Any]] = METHODS) -> None:
        self.context = context
        self.methods = methods
        self._connections: set[ProtocolConnection] = set()
        self._unsubscribe: Callable[[], None] | None = None
        self._refreshing: dict[str, bool] = {}  # session_id -> 刷新期间又有提交
        self._refreshes: set[asyncio.Task[None]] = set()

    async def start(self) -> None:
        """订阅会话存储的摘要变化，以 session.changed 广播。"""
        self._unsubscribe = self.context.store.subscribe(self._changed)

    def connect(self, peer: Peer) -> ProtocolConnection:
        """为一个已建立的连接创建协议状态。"""
        return ProtocolConnection(self, peer)

    async def aclose(self) -> None:
        """取消订阅、结束刷新、关闭全部连接的协议状态。"""
        if self._unsubscribe is not None:
            self._unsubscribe()
            self._unsubscribe = None
        for task in self._refreshes:
            task.cancel()
        await asyncio.gather(*self._refreshes, return_exceptions=True)
        await asyncio.gather(*(connection.aclose() for connection in list(self._connections)))

    async def handshake(self, connection: ProtocolConnection, params: dict[str, JsonValue]) -> Handshake:
        """校验握手：远端先认证，再检查版本。

        Raises:
            ParamError: params 不合法。
            UnauthorizedError, TokenInvalidError, TokenExpiredError: 远端认证失败。
            ProtocolUnsupportedError: 协议版本不受支持。
        """
        try:
            handshake = HandshakeParams.model_validate(params)
        except ValidationError as exc:
            raise ParamError(f"Invalid handshake: {exc.errors()[0]['msg']}") from None
        if connection.remote:
            if self.context.authenticator is None:
                raise UnauthorizedError("Remote connections are not accepted")
            token = handshake.token.get_secret_value() if handshake.token is not None else None
            await self.context.authenticator.authenticate(token)
        if handshake.protocol_version != PROTOCOL_VERSION:
            raise ProtocolUnsupportedError(
                f"Protocol version {handshake.protocol_version} is not supported; the server speaks {PROTOCOL_VERSION}",
                data={"protocol_version": PROTOCOL_VERSION, "server_version": __version__},
            )
        return Handshake(
            server_version=__version__,
            git_commit=GIT_COMMIT,
            daemon_id=self.context.daemon_id,
            ello_home=None if connection.remote else os.path.realpath(self.context.ello_home),
        )

    def join(self, connection: ProtocolConnection) -> None:
        """握手完成的连接加入广播集合。"""
        self._connections.add(connection)

    def leave(self, connection: ProtocolConnection) -> None:
        """连接离开广播集合。"""
        self._connections.discard(connection)

    def broadcast(self, method: str, params: JsonValue) -> None:
        """向全部已握手的连接排入一条通知。"""
        frame = Notification(method=method, params=params).model_dump_json()
        for connection in list(self._connections):
            connection.enqueue_broadcast(frame)

    def _changed(self, session_id: str) -> None:
        # 同一会话串行刷新：刷新期间再次提交时只补一次，最后广播的一定是最新状态。
        if session_id in self._refreshing:
            self._refreshing[session_id] = True
            return
        self._refreshing[session_id] = False
        task = asyncio.get_running_loop().create_task(self._refresh(session_id))
        self._refreshes.add(task)
        task.add_done_callback(self._refreshes.discard)

    async def _refresh(self, session_id: str) -> None:
        try:
            while True:
                try:
                    summary = await self.context.store.get_session(session_id)
                except (SessionNotFoundError, SessionInvalidError):
                    summary = None
                changed = SessionChanged(session_id=session_id, summary=summary)
                self.broadcast("session.changed", changed.model_dump(mode="json"))
                if not self._refreshing.get(session_id):
                    return
                self._refreshing[session_id] = False
        except Exception:
            logger.exception("Refreshing the summary of session {} failed", session_id)
        finally:
            self._refreshing.pop(session_id, None)
