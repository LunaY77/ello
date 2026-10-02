"""TransportServer：一个进程的 WebSocket 监听，把每个连接交给同一个 ProtocolServer。"""

import asyncio
import os
import socket
import time
from pathlib import Path

from loguru import logger
from websockets.asyncio.server import Server, ServerConnection, unix_serve
from websockets.exceptions import ConnectionClosedError

from ello_server.protocol import MAX_INBOUND_FRAME, ProtocolServer

from .peer import WebSocketPeer

WRITE_TIMEOUT = 60.0
"""一次 Peer.send 等待发送缓冲的上限（秒）；超过即中止连接。"""

CLOSE_TIMEOUT = 2.0
"""关闭握手的期限（秒）；超过即中止连接。"""

MAX_QUEUE = 4
"""读循环停下时最多缓冲的入站帧数。"""

CLOSE_GOING_AWAY = 1001
CLOSE_UNSUPPORTED = 1003
CLOSE_INTERNAL = 1011


class TransportServer:
    """一个进程的 WebSocket 监听：把每个连接交给同一个 ProtocolServer。"""

    def __init__(
        self, protocol: ProtocolServer, *, write_timeout: float = WRITE_TIMEOUT, close_timeout: float = CLOSE_TIMEOUT
    ) -> None:
        self._protocol = protocol
        self._write_timeout = write_timeout
        self._close_timeout = close_timeout
        self._servers: list[Server] = []
        self._peers: set[WebSocketPeer] = set()
        self._closing = False
        self._closed: asyncio.Task[None] | None = None

    async def listen_unix(self, path: Path) -> None:
        """在 path 绑定 Unix socket、chmod 0600 并开始接受连接；连接的 remote 为 False。

        调用方保证 path 的父目录是当前用户拥有的 0700 目录且 path 不存在。本方法不修改 umask。

        Raises:
            OSError: bind 或 chmod 失败；已绑定的 socket 被关闭，文件被删除。
        """
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        try:
            sock.bind(str(path))
            try:
                os.chmod(path, 0o600)
            except OSError:
                path.unlink(missing_ok=True)
                raise
        except OSError:
            sock.close()
            raise
        server = await unix_serve(
            lambda ws: self._handle(ws, remote=False),
            sock=sock,
            max_size=MAX_INBOUND_FRAME,
            max_queue=MAX_QUEUE,
            compression=None,
            ping_interval=None,
            ping_timeout=None,
            close_timeout=self._close_timeout,
            server_header=None,
        )
        self._servers.append(server)

    # TODO(remote)：listen_tcp 随远端连接（WSS 与 bearer token 认证）实现。

    async def aclose(self) -> None:
        """停止接受连接，以 1001 关闭全部连接（每个最多 close_timeout 秒，超时中止），等待全部连接处理结束。幂等。"""
        if self._closed is None:
            self._closed = asyncio.ensure_future(self._close())
        await asyncio.shield(self._closed)

    async def _close(self) -> None:
        self._closing = True
        await asyncio.gather(*(peer.close(CLOSE_GOING_AWAY, "server shutting down") for peer in list(self._peers)))
        for server in self._servers:
            server.close(close_connections=False)
        await asyncio.gather(*(server.wait_closed() for server in self._servers))

    async def _handle(self, ws: ServerConnection, *, remote: bool) -> None:
        peer = WebSocketPeer(ws, remote=remote, write_timeout=self._write_timeout, close_timeout=self._close_timeout)
        if self._closing:
            await peer.close(CLOSE_GOING_AWAY, "server shutting down")
            return
        started = time.monotonic()
        with logger.contextualize(conn=str(ws.id)[:8]):
            logger.debug("Connection opened (remote={})", remote)
            self._peers.add(peer)
            connection = self._protocol.connect(peer)
            try:
                async for frame in ws:
                    if isinstance(frame, bytes):
                        await peer.close(CLOSE_UNSUPPORTED, "binary frames are not supported")
                        break
                    await connection.receive(frame)
            except ConnectionClosedError:
                pass  # 对端异常断开、被中止
            except Exception:
                logger.exception("Connection handler failed")
                await peer.close(CLOSE_INTERNAL, "internal error")
            finally:
                self._peers.discard(peer)
                try:
                    await connection.aclose()
                except Exception:
                    logger.exception("Closing the protocol connection failed")
                logger.info("Connection closed (code={}, {:.1f}s)", ws.close_code, time.monotonic() - started)
