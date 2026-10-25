"""TransportServer：一个进程的 WebSocket 监听，把每个连接交给同一个 ProtocolServer。"""

import asyncio
import os
import socket
import time
from pathlib import Path
from ssl import SSLContext

from loguru import logger
from websockets.asyncio.server import Server, ServerConnection, serve, unix_serve
from websockets.exceptions import ConnectionClosedError

from ello.protocol import MAX_INBOUND_FRAME, ProtocolServer

from .peer import WebSocketPeer
from .static import route

WRITE_TIMEOUT = 60.0
"""一次 Peer.send 等待发送缓冲的上限（秒）；超过即中止连接。"""

CLOSE_TIMEOUT = 2.0
"""关闭握手的期限（秒）；超过即中止连接。"""

MAX_QUEUE = 4
"""读循环停下时最多缓冲的入站帧数。"""

KEEPALIVE_INTERVAL = 20.0
"""远端连接的 ping 间隔与 pong 期限（秒）：空闲连接在网络中断、NAT 超时后约 40 s 内关闭。"""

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

    async def listen_tcp(
        self, host: str, port: int, *, ssl: SSLContext | None = None, app_dir: Path | None = None
    ) -> int:
        """在 host:port 接受远端连接（连接的 remote 为 True），返回实际监听的端口（port 为 0 时由系统分配）。

        WebSocket 端点固定为 `/ws`；给出 app_dir 时其他 GET 路径从该目录提供 App 的 Web 构建产物。
        ssl 不为 None 时由本进程终止 TLS（WSS）；为 None 时监听明文 WS，TLS 由前置的反向代理终止。
        远端连接启用 keepalive：20 s 一次 ping，20 s 内没有 pong 即以 1011 关闭。

        Raises:
            ValueError: protocol.context.authenticator 为 None：远端连接必须认证。
            OSError: 绑定失败。
        """
        if self._protocol.context.authenticator is None:
            raise ValueError("listen_tcp requires an authenticator: remote connections must be authenticated")
        server = await serve(
            lambda ws: self._handle(ws, remote=True),
            host,
            port,
            ssl=ssl,
            process_request=lambda _connection, request: route(app_dir, request),
            max_size=MAX_INBOUND_FRAME,
            max_queue=MAX_QUEUE,
            compression=None,
            ping_interval=KEEPALIVE_INTERVAL,
            ping_timeout=KEEPALIVE_INTERVAL,
            close_timeout=self._close_timeout,
            server_header=None,
        )
        self._servers.append(server)
        return int(server.sockets[0].getsockname()[1])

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
