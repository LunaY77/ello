"""realtime 单元测试共用的内存 WebSocket 传输替身与单调时钟替身。"""

from __future__ import annotations

import asyncio

from ello.services.realtime import WS_CLOSE_NORMAL


class FakeWebSocketTransport:
    """实现 WebSocketTransport 协议的内存测试替身。"""

    def __init__(self) -> None:
        self.accepted = False
        self.subprotocol: str | None = None
        self.closed = False
        self.close_code: int | None = None
        self.close_reason: str | None = None
        self.sent_text: list[str] = []
        self.sent_bytes: list[bytes] = []
        self._incoming_text: asyncio.Queue[str] = asyncio.Queue()
        self._incoming_bytes: asyncio.Queue[bytes] = asyncio.Queue()

    async def accept(self, subprotocol: str | None = None) -> None:
        """记录握手已接受。"""
        self.accepted = True
        self.subprotocol = subprotocol

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str | None = None) -> None:
        """记录关闭状态码与原因。"""
        self.closed = True
        self.close_code = code
        self.close_reason = reason

    async def send_text(self, data: str) -> None:
        """缓存出站文本帧。"""
        if self.closed:
            raise RuntimeError("transport closed")
        self.sent_text.append(data)

    async def send_bytes(self, data: bytes) -> None:
        """缓存出站二进制帧。"""
        if self.closed:
            raise RuntimeError("transport closed")
        self.sent_bytes.append(data)

    async def receive_text(self) -> str:
        """读取队列中的入站文本帧。"""
        return await self._incoming_text.get()

    async def receive_bytes(self) -> bytes:
        """读取队列中的入站二进制帧。"""
        return await self._incoming_bytes.get()

    def push_text(self, data: str) -> None:
        """向入站队列投递文本帧。"""
        self._incoming_text.put_nowait(data)

    def push_bytes(self, data: bytes) -> None:
        """向入站队列投递二进制帧。"""
        self._incoming_bytes.put_nowait(data)
