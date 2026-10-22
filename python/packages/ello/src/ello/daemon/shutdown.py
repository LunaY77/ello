"""ShutdownController：把信号和 server.shutdown 请求统一成 drain 或强制停止。"""

import asyncio
import signal
from typing import Literal, Protocol

from loguru import logger

type ShutdownMode = Literal["drain", "force"]

SIGNAL_DRAIN_TIMEOUT = 5.0
"""第一次 SIGTERM/SIGINT 的 drain 期限（秒）。"""


class _Engine(Protocol):
    async def drain(self, timeout: float | None) -> bool: ...
    async def stop(self) -> None: ...


class ShutdownController:
    """一个 Server 进程的停止请求：第一次请求决定 drain 或强制，drain 期间的 force 请求升级为强制。"""

    def __init__(self) -> None:
        self._mode: ShutdownMode | None = None
        self._timeout: float | None = None
        self._first = asyncio.Event()
        self._forced = asyncio.Event()

    def request(self, mode: ShutdownMode, *, timeout: float | None = None) -> None:
        """登记停止请求；同步、幂等。timeout 只对第一次 drain 请求有效。"""
        if self._mode is None:
            self._mode = mode
            self._timeout = timeout
            logger.info("Shutdown requested ({}, timeout={})", mode, timeout)
            self._first.set()
        if mode == "force" and not self._forced.is_set():
            if self._mode == "drain":
                logger.info("Shutdown escalated to force")
            self._mode = "force"
            self._forced.set()

    def install_signals(self, loop: asyncio.AbstractEventLoop) -> None:
        """SIGTERM、SIGINT：第一次是有期限的 drain，之后是强制停止。"""

        def handle() -> None:
            if self._mode is None:
                self.request("drain", timeout=SIGNAL_DRAIN_TIMEOUT)
            else:
                self.request("force")

        for sig in (signal.SIGTERM, signal.SIGINT):
            loop.add_signal_handler(sig, handle)

    async def requested(self) -> ShutdownMode:
        """等待第一次停止请求并返回它的模式；已有请求时立即返回。"""
        await self._first.wait()
        assert self._mode is not None
        return self._mode

    async def run(self, engine: _Engine) -> ShutdownMode:
        """等待第一次请求后执行 drain 或 stop；drain 期间收到 force 时调用 stop。返回最终生效的模式。"""
        mode = await self.requested()
        if mode == "force":
            await engine.stop()
            return "force"
        drain = asyncio.create_task(engine.drain(self._timeout))
        forced = asyncio.create_task(self._forced.wait())
        await asyncio.wait({drain, forced}, return_when=asyncio.FIRST_COMPLETED)
        if not drain.done():
            await engine.stop()  # drain 随之返回 False
        await drain
        forced.cancel()
        natural = drain.result()
        logger.info("Engine stopped ({})", "drained" if natural else "interrupted")
        return "force" if self._forced.is_set() else "drain"
