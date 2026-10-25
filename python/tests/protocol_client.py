"""测试用的协议客户端：经真实 socket 收发协议 JSON，按 id 关联响应，按到达顺序收集通知。"""

import asyncio
import itertools
import json
import ssl as ssl_module
from collections.abc import Callable
from pathlib import Path
from typing import Any, Self

from websockets.asyncio.client import ClientConnection, connect, unix_connect
from websockets.exceptions import ConnectionClosed

from ello.protocol import MAX_OUTBOUND_FRAME, PROTOCOL_VERSION


class RpcError(Exception):
    """一条 JSON-RPC 错误响应。"""

    def __init__(self, error: dict[str, Any]) -> None:
        super().__init__(f"{error['code']}: {error['message']}")
        self.code: str = error["code"]
        self.message: str = error["message"]
        self.data: Any = error.get("data")


class ProtocolClient:
    """一个协议连接：后台读 task 把响应交给等待者、把通知放进列表。"""

    def __init__(self, ws: ClientConnection) -> None:
        self._ws = ws
        self._ids = itertools.count(1)
        self._waiting: dict[int, asyncio.Future[dict[str, Any]]] = {}
        self.notifications: list[dict[str, Any]] = []
        self._arrived = asyncio.Event()
        self._consumed = 0
        self.handshake_result: dict[str, Any] | None = None
        self._reader = asyncio.create_task(self._read())

    @classmethod
    async def unix(cls, path: Path, *, handshake: bool = True) -> Self:
        """连接 Unix socket 上的 Server；handshake 为真时立即握手，失败抛 RpcError。"""
        ws = await unix_connect(
            str(path), uri="ws://localhost/", max_size=MAX_OUTBOUND_FRAME, compression=None, ping_interval=None
        )
        client = cls(ws)
        if handshake:
            client.handshake_result = await client.request("handshake", {"protocol_version": PROTOCOL_VERSION})
        return client

    @classmethod
    async def tcp(
        cls,
        url: str,
        *,
        token: str | None = None,
        ssl: ssl_module.SSLContext | None = None,
        handshake: bool = True,
    ) -> Self:
        """连接远端监听（`ws://` 或 `wss://`）；handshake 为真时带 token 握手，失败抛 RpcError。"""
        ws = await connect(url, ssl=ssl, max_size=MAX_OUTBOUND_FRAME, compression=None, ping_interval=None)
        client = cls(ws)
        if handshake:
            params: dict[str, Any] = {"protocol_version": PROTOCOL_VERSION}
            if token is not None:
                params["token"] = token
            client.handshake_result = await client.request("handshake", params)
        return client

    async def request(self, method: str, params: dict[str, Any] | None = None, *, timeout: float = 10) -> Any:
        """发送请求并返回 result；错误响应抛 RpcError；连接在响应前关闭抛 ConnectionError。"""
        request_id = next(self._ids)
        future: asyncio.Future[dict[str, Any]] = asyncio.get_running_loop().create_future()
        self._waiting[request_id] = future
        await self._ws.send(json.dumps({"jsonrpc": "2.0", "id": request_id, "method": method, "params": params or {}}))
        response = await asyncio.wait_for(future, timeout)
        if "error" in response:
            raise RpcError(response["error"])
        return response["result"]

    async def send_raw(self, frame: str | bytes) -> None:
        """原样发送一帧。"""
        await self._ws.send(frame)

    async def notification(self, method: str | None = None, *, timeout: float = 10) -> dict[str, Any]:
        """返回下一条（method 匹配的）尚未取过的通知的 params。"""

        async def scan() -> dict[str, Any]:
            while True:
                for index in range(self._consumed, len(self.notifications)):
                    message = self.notifications[index]
                    if method is None or message["method"] == method:
                        self._consumed = index + 1
                        return message["params"]
                self._arrived.clear()
                if self._reader.done():
                    raise ConnectionError("connection closed")
                await self._arrived.wait()

        return await asyncio.wait_for(scan(), timeout)

    async def events(
        self, session_id: str, *, until: Callable[[dict[str, Any]], bool], timeout: float = 30
    ) -> list[dict[str, Any]]:
        """收集该会话的 session.event params，直到 until 对某一条返回 True（含该条）。"""
        collected: list[dict[str, Any]] = []

        async def run() -> None:
            while True:
                event = await self.notification("session.event", timeout=timeout)
                if event["session_id"] != session_id:
                    continue
                collected.append(event)
                if until(event):
                    return

        await asyncio.wait_for(run(), timeout)
        return collected

    def pause_reading(self) -> None:
        """停止从 socket 读取：模拟慢 Client 与卡死的 Client。"""
        transport = self._ws.transport
        assert transport is not None
        transport.pause_reading()

    def resume_reading(self) -> None:
        transport = self._ws.transport
        assert transport is not None
        transport.resume_reading()

    async def wait_closed(self, *, timeout: float = 10) -> int | None:
        """等待连接关闭，返回收到的关闭码；没有关闭帧（中止）时为 None。"""
        await asyncio.wait_for(asyncio.shield(self._reader), timeout)
        received = self._ws.protocol.close_rcvd
        return received.code if received is not None else None

    async def close(self) -> None:
        await self._ws.close()
        await asyncio.gather(self._reader, return_exceptions=True)

    async def _read(self) -> None:
        try:
            async for frame in self._ws:
                message = json.loads(frame)
                if "method" in message:
                    self.notifications.append(message)
                elif (future := self._waiting.pop(message.get("id"), None)) is not None and not future.done():
                    future.set_result(message)
                self._arrived.set()
        except ConnectionClosed:
            pass
        finally:
            for future in self._waiting.values():
                if not future.done():
                    future.set_exception(ConnectionError("connection closed before the response"))
            self._arrived.set()
