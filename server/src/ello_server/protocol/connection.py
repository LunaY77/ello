"""一个连接的协议状态：握手门、请求 task 与并发上限、订阅转发、断线时的取消规则。"""

import asyncio
import contextvars
import json
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from typing import TYPE_CHECKING, Any, Protocol

from loguru import logger
from pydantic import BaseModel, TypeAdapter, ValidationError

from ello_server.engine import Subscription
from ello_server.errors import (
    ElloError,
    ForbiddenError,
    InvalidParameterError,
    MethodNotFoundError,
    ParamError,
    UnauthorizedError,
)

from .envelope import ErrorResponse, Notification, Request, Response
from .errors import error_response
from .handshake import HANDSHAKE_TIMEOUT
from .methods import SessionUnsubscribed

if TYPE_CHECKING:
    from .server import ProtocolServer

MAX_INFLIGHT = 64
"""同一连接上并发处理的请求上限；达到时 receive 等待，形成背压。"""

BROADCAST_QUEUE = 256
"""每个连接的广播通知队列上限；溢出时以 1013 关闭连接。"""

CLOSE_POLICY = 1008
CLOSE_TRY_AGAIN = 1013


class Peer(Protocol):
    """一个已建立的 WebSocket 连接；传输层实现。"""

    remote: bool

    async def send(self, frame: str) -> None:
        """写入该连接的有界发送缓冲；缓冲满时等待（背压）。帧按调用顺序发出。

        Raises:
            PeerClosedError: 连接已关闭，或等待超过传输层的写超时而被中止。
            FrameTooLargeError: 编码后超过 MAX_OUTBOUND_FRAME；什么都没有写出，连接保持。
        """
        ...

    async def close(self, code: int, reason: str) -> None:
        """以 WebSocket 关闭码关闭连接；幂等，有期限。"""
        ...


class PeerClosedError(Exception):
    """Peer 的连接已经关闭；连接内部的控制信号，不是 ElloError。"""


class FrameTooLargeError(Exception):
    """出站帧超过 MAX_OUTBOUND_FRAME；连接内部的控制信号，不是 ElloError。"""

    def __init__(self, size: int) -> None:
        super().__init__(f"Outbound frame of {size} bytes is too large")
        self.size = size


@dataclass(frozen=True)
class Method[P: BaseModel, R]:
    """方法表中的一项：params 模型、result 类型、处理函数与断线规则。"""

    name: str
    params: type[P]
    result: TypeAdapter[R]
    handler: Callable[["ProtocolConnection", P], Awaitable[R]]
    write: bool
    local_only: bool = False


# 当前请求的响应写出后置位：订阅转发 task 等它，保证响应先于该订阅的第一条事件。
_RESPONDED: contextvars.ContextVar[asyncio.Event] = contextvars.ContextVar("responded")


class ProtocolConnection:
    """一个连接：握手完成前只接受 handshake；之后每个请求一个 task，并发处理。"""

    def __init__(self, server: "ProtocolServer", peer: Peer) -> None:
        self.server = server
        self.peer = peer
        self.handshaken = False
        self._closed = False
        self._slots = asyncio.Semaphore(MAX_INFLIGHT)
        self._requests: dict[asyncio.Task[None], bool] = {}  # task -> write
        self._subscriptions: dict[str, tuple[Subscription, asyncio.Task[None]]] = {}
        self._broadcast: asyncio.Queue[str] = asyncio.Queue(BROADCAST_QUEUE)
        self._broadcaster: asyncio.Task[None] | None = None
        self._timer = asyncio.get_running_loop().call_later(HANDSHAKE_TIMEOUT, self._handshake_expired)

    @property
    def remote(self) -> bool:
        """是否远端连接（TCP 上的 WebSocket）。"""
        return self.peer.remote

    async def receive(self, frame: str) -> None:
        """处理一帧：解码、路由、为请求创建 task；在途请求达到 MAX_INFLIGHT 时等待。"""
        if self._closed:
            return
        request = await self._decode(frame)
        if request is None:
            return
        if not self.handshaken:
            await self._handshake(request)
            return
        method = self.server.methods.get(request.method)
        if request.method == "handshake":
            await self._send_error(InvalidParameterError("Handshake already completed"), request.id)
            return
        if method is None:
            await self._send_error(MethodNotFoundError(f"Method not found: {request.method}"), request.id)
            return
        if method.local_only and self.remote:
            await self._send_error(ForbiddenError(f"{method.name} is not available remotely"), request.id)
            return
        await self._slots.acquire()
        task = asyncio.create_task(self._handle(method, request), name=f"rpc-{request.method}")
        self._requests[task] = method.write
        task.add_done_callback(self._finished)

    async def aclose(self) -> None:
        """连接结束：取消读类请求、等待写类请求、关闭全部订阅、离开广播集合。幂等。"""
        if self._closed:
            return
        self._closed = True
        self._timer.cancel()
        self.server.leave(self)
        for task, write in list(self._requests.items()):
            if not write:
                task.cancel()
        await asyncio.gather(*self._requests, return_exceptions=True)
        for session_id in list(self._subscriptions):
            self.unsubscribe(session_id)
        if self._broadcaster is not None:
            self._broadcaster.cancel()
            await asyncio.gather(self._broadcaster, return_exceptions=True)

    # 处理函数使用

    def subscribe(self, session_id: str, subscription: Subscription) -> None:
        """登记本连接对该会话的订阅：替换旧订阅（不通知），在当前请求的响应写出后开始转发。"""
        self.unsubscribe(session_id)
        responded = _RESPONDED.get(None)
        task = asyncio.create_task(self._forward(session_id, subscription, responded), name=f"forward-{session_id}")
        self._subscriptions[session_id] = (subscription, task)

    def unsubscribe(self, session_id: str) -> None:
        """关闭本连接对该会话的订阅；没有订阅时什么也不做。不发送 session.unsubscribed。"""
        entry = self._subscriptions.pop(session_id, None)
        if entry is not None:
            subscription, task = entry
            subscription.close()
            task.cancel()

    def enqueue_broadcast(self, frame: str) -> None:
        """排入一条广播通知；队列满时以 1013 关闭连接，Client 重连后重新取列表。"""
        if self._closed or not self.handshaken:
            return
        try:
            self._broadcast.put_nowait(frame)
        except asyncio.QueueFull:
            logger.warning("Broadcast queue overflowed; closing the connection")
            asyncio.get_running_loop().create_task(self.peer.close(CLOSE_TRY_AGAIN, "Broadcast queue overflowed"))

    # 内部

    async def _decode(self, frame: str) -> Request | None:
        try:
            data = json.loads(frame)
        except ValueError:
            await self._send_error(ParamError("Frame is not valid JSON"), None)
            return None
        if not isinstance(data, dict):
            await self._send_error(ParamError("Frame must be a JSON object; batches are not supported"), None)
            return None
        frame_id = data.get("id")
        if "id" not in data:
            return None  # Client 发来的通知被忽略
        try:
            return Request.model_validate(data)
        except ValidationError as exc:
            request_id = frame_id if isinstance(frame_id, str | int) and not isinstance(frame_id, bool) else None
            await self._send_error(ParamError(f"Invalid request: {_first_error(exc)}"), request_id)
            return None

    async def _handshake(self, request: Request) -> None:
        if request.method != "handshake":
            await self._send_error(UnauthorizedError("Handshake required"), request.id)
            await self.peer.close(CLOSE_POLICY, "Handshake required")
            return
        try:
            handshake = await self.server.handshake(self, request.params)
        except ElloError as error:
            await self._send_error(error, request.id)
            await self.peer.close(CLOSE_POLICY, error.message)
            return
        self.handshaken = True
        self._timer.cancel()
        await self._send(Response(id=request.id, result=handshake.model_dump(mode="json")).model_dump_json())
        self._broadcaster = asyncio.create_task(self._broadcasts(), name="broadcast")
        self.server.join(self)

    async def _handle(self, method: Method[Any, Any], request: Request) -> None:
        responded = asyncio.Event()
        _RESPONDED.set(responded)
        try:
            try:
                params = method.params.model_validate(request.params)
            except ValidationError as exc:
                raise ParamError(_first_error(exc)) from None
            result = await method.handler(self, params)
            frame = Response(id=request.id, result=method.result.dump_python(result, mode="json")).model_dump_json()
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            await self._send_error(exc, request.id)
        else:
            if not await self._send(frame) and not self._closed:
                await self._send_error(RuntimeError(f"Response to {method.name} is too large"), request.id)
        finally:
            responded.set()

    def _finished(self, task: asyncio.Task[None]) -> None:
        self._requests.pop(task, None)
        self._slots.release()
        if not task.cancelled() and (exc := task.exception()) is not None:
            logger.opt(exception=exc).error("Request task failed")

    async def _forward(self, session_id: str, subscription: Subscription, responded: asyncio.Event | None) -> None:
        if responded is not None:
            await responded.wait()
        try:
            async for event in subscription:
                frame = Notification(method="session.event", params=event.model_dump(mode="json")).model_dump_json()
                if not await self._send(frame):
                    logger.error("Session event of {} is too large to send; closing the subscription", session_id)
                    subscription.end("overflow")
                    break
        except PeerClosedError:
            subscription.close()
            return
        if (
            subscription.closed in ("overflow", "session_closed")
            and self._subscriptions.get(session_id, (None,))[0] is subscription
        ):
            del self._subscriptions[session_id]
            notice = SessionUnsubscribed(session_id=session_id, reason=subscription.closed)
            await self._send(
                Notification(method="session.unsubscribed", params=notice.model_dump(mode="json")).model_dump_json()
            )

    async def _broadcasts(self) -> None:
        while True:
            frame = await self._broadcast.get()
            try:
                if not await self._send(frame, raising=True):
                    logger.error("Broadcast notification is too large; dropped")
            except PeerClosedError:
                return

    async def _send(self, frame: str, *, raising: bool = False) -> bool:
        """发出一帧；帧过大时返回 False。连接已关闭时 raising 为 False 则静默返回 True。"""
        try:
            await self.peer.send(frame)
        except FrameTooLargeError as exc:
            logger.error("Outbound frame of {} bytes exceeds the limit", exc.size)
            return False
        except PeerClosedError:
            if raising:
                raise
        return True

    async def _send_error(self, exc: BaseException, request_id: str | int | None) -> None:
        response: ErrorResponse = error_response(exc, request_id)
        await self._send(response.model_dump_json())

    def _handshake_expired(self) -> None:
        if not self.handshaken and not self._closed:
            asyncio.get_running_loop().create_task(self.peer.close(CLOSE_POLICY, "Handshake timed out"))


def _first_error(exc: ValidationError) -> str:
    error = exc.errors()[0]
    location = ".".join(str(part) for part in error["loc"])
    return f"{location}: {error['msg']}" if location else error["msg"]
