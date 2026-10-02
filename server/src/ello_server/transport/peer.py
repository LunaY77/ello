"""协议层 Peer 端口的 websockets 实现：出站帧上限、发送背压与写超时、有期限的关闭。"""

import asyncio

from loguru import logger
from websockets.asyncio.server import ServerConnection
from websockets.exceptions import ConnectionClosed

from ello_server.protocol import MAX_OUTBOUND_FRAME, FrameTooLargeError, PeerClosedError


class WebSocketPeer:
    """一个 WebSocket 连接；每个连接一个。"""

    def __init__(self, ws: ServerConnection, *, remote: bool, write_timeout: float, close_timeout: float) -> None:
        self.remote = remote
        self._ws = ws
        self._write_timeout = write_timeout
        self._close_timeout = close_timeout

    async def send(self, frame: str) -> None:
        """编码为 UTF-8 后作为文本帧写入发送缓冲；缓冲超过高水位时等待，最多 write_timeout 秒。

        Raises:
            FrameTooLargeError: 编码后超过 MAX_OUTBOUND_FRAME；什么都没有写出，连接保持。
            PeerClosedError: 连接已关闭，或等待超时而被中止（不发关闭帧：发送缓冲已满）。
        """
        data = frame.encode()
        if len(data) > MAX_OUTBOUND_FRAME:
            raise FrameTooLargeError(len(data))
        try:
            async with asyncio.timeout(self._write_timeout):
                await self._ws.send(data, text=True)
        except TimeoutError:
            logger.warning(
                "Write to the connection stalled for {}s ({} bytes); aborting", self._write_timeout, len(data)
            )
            self._abort()
            raise PeerClosedError() from None
        except ConnectionClosed:
            raise PeerClosedError() from None

    async def close(self, code: int, reason: str) -> None:
        """以关闭码关闭连接，最多等待 close_timeout 秒，超时中止传输。幂等。"""
        try:
            async with asyncio.timeout(self._close_timeout):
                await self._ws.close(code, reason)
        except TimeoutError:
            self._abort()

    def _abort(self) -> None:
        transport = self._ws.transport
        if transport is not None:
            transport.abort()
