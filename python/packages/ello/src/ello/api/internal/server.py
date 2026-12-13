# pyright: strict
"""Internal Agent Bridge 本地回环 / Unix Domain Socket 内嵌 Uvicorn 宿主。"""

from __future__ import annotations

import asyncio
import contextlib
import ipaddress
import os
import socket
import sys
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from pathlib import Path

import uvicorn
from fastapi import FastAPI

from ello.core.logging import log


def validate_bridge_bind_target(
    *,
    host: str | None = None,
    uds_path: Path | None = None,
) -> None:
    """严格校验内部桥接监听目标：仅允许本机回环地址（`127.0.0.1`/`::1`/`localhost`）或 Unix Domain Socket。"""
    if host is not None and uds_path is not None:
        raise ValueError("Specify either loopback host or uds_path, not both.")
    if uds_path is not None:
        if not str(uds_path).strip() or "\x00" in str(uds_path):
            raise ValueError("Invalid Unix Domain Socket path.")
        return
    target = (host or "127.0.0.1").strip()
    if target == "localhost":
        return
    try:
        addr = ipaddress.ip_address(target)
    except ValueError as exc:
        raise ValueError(f"Internal bridge host must be loopback (127.0.0.1/::1/localhost), got {host!r}.") from exc
    if not addr.is_loopback:
        raise ValueError(f"Refusing to bind Internal Agent Bridge to non-loopback host {host!r}.")


class _NoSignalUvicornServer(uvicorn.Server):
    """不接管进程信号的 Uvicorn 实例，适配内嵌事件循环生命周期管理。"""

    def install_signal_handlers(self) -> None:
        return None


class LocalInternalBridgeServer:
    """仅绑定 `127.0.0.1` 或 `0600` Unix Domain Socket 的内嵌 Internal Agent Bridge 服务器。"""

    def __init__(
        self,
        app: FastAPI,
        *,
        host: str | None = None,
        port: int = 0,
        uds_path: Path | None = None,
    ) -> None:
        validate_bridge_bind_target(host=host, uds_path=uds_path)
        self._app = app
        self._host = host if uds_path is None else None
        self._port = port
        self._uds_path = uds_path
        self._socket: socket.socket | None = None
        self._server: _NoSignalUvicornServer | None = None
        self._task: asyncio.Task[None] | None = None
        self._bridge_url: str | None = None

    @property
    def bridge_url(self) -> str:
        """服务器启动后的 `ELLO_BRIDGE_URL`（`http://127.0.0.1:<port>` 或 `unix://<path>`）。"""
        if self._bridge_url is None:
            raise RuntimeError("LocalInternalBridgeServer has not been started.")
        return self._bridge_url

    def _bind_socket_sync(self) -> tuple[socket.socket, str]:
        if self._uds_path is not None:
            if sys.platform != "win32" and hasattr(socket, "AF_UNIX"):
                self._uds_path.parent.mkdir(parents=True, exist_ok=True)
                if self._uds_path.exists():
                    self._uds_path.unlink()
                sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                sock.bind(str(self._uds_path))
                os.chmod(self._uds_path, 0o600)
                sock.listen(128)
                sock.setblocking(False)
                return sock, f"unix://{self._uds_path}"
            # Windows 不稳定支持 UDS/0600 权限语义，自动回退本地回环随机端口 127.0.0.1:0
            log.debug(
                "Windows 平台不支持内部桥接 UDS，已回退至本地回环 127.0.0.1:0",
                event_name="internal_bridge_uds_fallback_loopback",
                requested_uds=str(self._uds_path),
            )
            self._uds_path = None
            self._host = "127.0.0.1"
            self._port = 0

        bind_host = self._host or "127.0.0.1"
        family = socket.AF_INET6 if ":" in bind_host else socket.AF_INET
        sock = socket.socket(family, socket.SOCK_STREAM)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind((bind_host, self._port))
        sock.listen(128)
        sock.setblocking(False)
        bound_port = int(sock.getsockname()[1])
        formatted_host = f"[{bind_host}]" if ":" in bind_host else bind_host
        return sock, f"http://{formatted_host}:{bound_port}"

    async def start(self) -> str:
        """绑定本地套接字并在当前事件循环后台启动内部桥接服务，返回 `ELLO_BRIDGE_URL`。"""
        if self._task is not None:
            return self.bridge_url
        sock, url = await asyncio.to_thread(self._bind_socket_sync)
        self._socket = sock
        self._bridge_url = url
        config = uvicorn.Config(
            self._app,
            access_log=False,
            log_level="warning",
            lifespan="off",
        )
        server = _NoSignalUvicornServer(config)
        self._server = server
        self._task = asyncio.create_task(server.serve(sockets=[sock]))
        while not server.started:
            if self._task.done():
                exc = self._task.exception()
                raise RuntimeError(f"Internal bridge failed to start: {exc}") from exc
            await asyncio.sleep(0.01)
        log.info("Internal Agent Bridge 已启动", event_name="internal_bridge_started", url=url)
        return url

    async def stop(self) -> None:
        """幂等停止内部桥接服务并清理监听套接字与 UDS 文件。"""
        server = self._server
        task = self._task
        self._server = None
        self._task = None
        if server is not None:
            server.should_exit = True
        if task is not None:
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.wait_for(task, timeout=5.0)
        if self._socket is not None:
            with contextlib.suppress(OSError):
                self._socket.close()
            self._socket = None
        if self._uds_path is not None:
            await asyncio.to_thread(self._uds_path.unlink, missing_ok=True)
        self._bridge_url = None

    @asynccontextmanager
    async def running(self) -> AsyncGenerator[str]:
        """异步上下文管理器：启动服务并在退出时自动回收套接字。"""
        url = await self.start()
        try:
            yield url
        finally:
            await self.stop()


__all__ = ["LocalInternalBridgeServer", "validate_bridge_bind_target"]
