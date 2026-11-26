"""本机后台进程与进程组终止；`LocalCommands.run` 与 `spawn` 共用 `terminate_group`。"""

import asyncio
import codecs
import contextlib
import os
import signal
import time
from asyncio.subprocess import PIPE, STDOUT, SubprocessStreamProtocol
from collections import deque
from collections.abc import Awaitable, Callable, Mapping
from dataclasses import dataclass, field
from pathlib import Path
from typing import Self

import psutil
from loguru import logger

from .base import PROCESS_BUFFER_CHARS, ProcessOutput

KILL_GRACE_SECONDS = 2.0
READ_CHUNK = 65536


def _group_members(pgid: int) -> list[psutil.Process]:
    members: list[psutil.Process] = []
    for proc in psutil.process_iter():
        try:
            if os.getpgid(proc.pid) == pgid and proc.status() != psutil.STATUS_ZOMBIE:
                members.append(proc)
        except (psutil.NoSuchProcess, psutil.AccessDenied, ProcessLookupError, PermissionError, OSError):
            continue
    return members


def _wait_group_sync(pgid: int, timeout: float) -> bool:
    deadline = time.monotonic() + timeout
    while True:
        members = _group_members(pgid)
        if not members:
            return True
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False
        _, alive = psutil.wait_procs(members, timeout=min(remaining, 0.2))
        if not alive and not _group_members(pgid):
            return True


async def _wait_group_gone(pgid: int, timeout: float) -> bool:
    gone = await asyncio.to_thread(_wait_group_sync, pgid, timeout)
    if not gone:
        logger.warning("Process group {} still has live members after {:.1f}s timeout", pgid, timeout)
    return gone


async def terminate_group(pid: int, exited: Callable[[], Awaitable[object]]) -> None:
    """终止组 ID 为 pid 的进程组：SIGTERM，等待 bash 退出最多 2 秒，再无条件 SIGKILL 并等待 bash 被回收。"""
    logger.debug("Terminating process group {}", pid)
    try:
        _signal_group(pid, signal.SIGTERM)
    except PermissionError as exc:
        logger.warning("SIGTERM on process group {} raised PermissionError: {}", pid, exc)
    try:
        await asyncio.wait_for(exited(), KILL_GRACE_SECONDS)
    except TimeoutError:
        logger.debug("Process group {} did not exit within {}s after SIGTERM, sending SIGKILL", pid, KILL_GRACE_SECONDS)
    finally:
        # bash 退出后组内子进程仍可能存活（包括忽略 SIGTERM 的），统一 SIGKILL 收尾。
        await kill_remaining_group(pid)
    await exited()


async def stop_process_group(pgid: int, grace: float) -> None:
    """终止独立进程组，宽限到期强杀；组号消失或超时后返回。调用方负责回收直接子进程。"""
    logger.debug("Stopping process group {} with grace={}s", pgid, grace)
    try:
        os.killpg(pgid, signal.SIGTERM)
    except ProcessLookupError:
        return
    except PermissionError as exc:
        logger.warning("SIGTERM on process group {} raised PermissionError: {}", pgid, exc)
        await _wait_group_gone(pgid, KILL_GRACE_SECONDS)
        return
    if await _wait_group_gone(pgid, grace):
        return
    logger.debug("Process group {} still alive after {}s grace, sending SIGKILL", pgid, grace)
    await kill_remaining_group(pgid)
    await _wait_group_gone(pgid, KILL_GRACE_SECONDS)


async def kill_remaining_group(pid: int) -> None:
    try:
        _signal_group(pid, signal.SIGKILL)
    except PermissionError as exc:
        # macOS 在最后一个成员退出时可能先返回 EPERM，再由 psutil 确认成员已退出。
        logger.warning("SIGKILL on process group {} raised PermissionError: {}", pid, exc)
        if not await _wait_group_gone(pid, KILL_GRACE_SECONDS):
            raise


def _signal_group(pid: int, sig: signal.Signals) -> None:
    with contextlib.suppress(ProcessLookupError):
        os.killpg(pid, sig)


class _Protocol(SubprocessStreamProtocol):
    """在 bash 退出时（而不是管道全部关闭时）发出通知，让进程组能立即被清理。"""

    def __init__(self, loop: asyncio.AbstractEventLoop) -> None:
        super().__init__(limit=READ_CHUNK, loop=loop)
        self.exited = asyncio.Event()

    def process_exited(self) -> None:
        super().process_exited()
        self.exited.set()


@dataclass
class _Buffer:
    """合并输出最近的 limit 个字符；`start` 之前的输出已被丢弃。"""

    limit: int
    chunks: deque[str] = field(default_factory=deque)
    start: int = 0
    total: int = 0

    def append(self, text: str) -> None:
        self.chunks.append(text)
        self.total += len(text)
        while (excess := self.total - self.start - self.limit) > 0:
            head = self.chunks.popleft()
            if len(head) > excess:
                self.chunks.appendleft(head[excess:])
            self.start += min(len(head), excess)

    def since(self, offset: int) -> str:
        if offset >= self.total:
            return ""
        skip = max(0, offset - self.start)
        if skip == 0:
            return "".join(self.chunks)
        parts: list[str] = []
        for chunk in self.chunks:
            if skip >= len(chunk):
                skip -= len(chunk)
                continue
            parts.append(chunk[skip:] if skip else chunk)
            skip = 0
        return "".join(parts)


class LocalProcess:
    """`LocalCommands.spawn` 启动的后台进程。

    读取协程持续排空合并输出管道；bash 退出后立即 SIGKILL 进程组，读完剩余输出后才公开退出码，
    然后调用 `on_finished`。
    """

    def __init__(
        self, transport: asyncio.SubprocessTransport, protocol: _Protocol, on_finished: Callable[[Self], None]
    ) -> None:
        self.pid = transport.get_pid()
        self._transport = transport
        self._protocol = protocol
        self._buffer = _Buffer(PROCESS_BUFFER_CHARS)
        # 每次产生输出或结束都会 set 当前 Event 并换上新的，等待者先取 Event 再判断，不会漏唤醒。
        self._changed = asyncio.Event()
        self._exit_code: int | None = None
        self._killer: asyncio.Task[None] | None = None
        self._supervisor = asyncio.create_task(self._supervise(on_finished))

    @classmethod
    async def start(cls, cmd: str, *, cwd: Path, env: Mapping[str, str], on_finished: Callable[[Self], None]) -> Self:
        """以 `bash -c` 在独立进程组中启动 cmd；启动途中被取消时终止整个进程组后再传播取消。

        Raises:
            OSError: 无法启动 bash，或 cwd 不存在。
        """
        loop = asyncio.get_running_loop()
        creating = asyncio.ensure_future(
            loop.subprocess_exec(
                lambda: _Protocol(loop),
                "bash",
                "-c",
                cmd,
                cwd=cwd,
                env=env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=STDOUT,
                start_new_session=True,
            )
        )
        try:
            transport, protocol = await asyncio.shield(creating)
        except asyncio.CancelledError:
            # 直接取消 subprocess_exec 时，标准库只 SIGKILL bash 本身，bash 已经启动的组内子进程会留下。
            with contextlib.suppress(Exception):
                transport, protocol = await creating
                await cls(transport, protocol, on_finished).kill()
            raise
        return cls(transport, protocol, on_finished)

    async def read(self, offset: int = 0, *, timeout: float = 0) -> ProcessOutput:
        """返回 offset 起仍在缓冲中的输出；没有新输出且进程仍在运行时最多等待 timeout 秒。

        Raises:
            ValueError: offset 小于 0 或大于已产生的输出总量。
        """
        if not 0 <= offset <= self._buffer.total:
            raise ValueError(f"offset {offset} is outside [0, {self._buffer.total}]")
        if timeout > 0 and offset == self._buffer.total and self._exit_code is None:
            with contextlib.suppress(TimeoutError):
                async with asyncio.timeout(timeout):
                    await self._changed.wait()
        buffer = self._buffer
        return ProcessOutput(buffer.since(offset), buffer.total, max(0, buffer.start - offset), self._exit_code)

    async def write_stdin(self, data: str) -> None:
        """按 UTF-8 写入 stdin 并等待数据交给管道。

        Raises:
            BrokenPipeError: stdin 已关闭、进程已退出或管道已断开。
        """
        stdin = self._protocol.stdin
        if stdin is None or self._protocol.exited.is_set() or stdin.is_closing():
            raise BrokenPipeError("stdin is closed")
        stdin.write(data.encode())
        try:
            await stdin.drain()
        except ConnectionError as exc:
            raise BrokenPipeError("stdin is closed") from exc

    async def close_stdin(self) -> None:
        """关闭 stdin；幂等，进程已退出时什么也不做。"""
        stdin = self._protocol.stdin
        if stdin is not None:
            stdin.close()

    async def wait(self) -> int:
        """等待进程结束且输出读完，返回退出码；被信号终止时为 -signum。"""
        await asyncio.shield(self._supervisor)
        if self._exit_code is None:
            raise RuntimeError("Process finished without an exit code")
        return self._exit_code

    async def kill(self) -> None:
        """终止进程组并等待输出读完；多个调用方共享同一次终止，调用方被取消不影响终止。"""
        # bash 已退出时进程组已由读取协程清理，再发信号可能命中复用的 pid。
        if self._killer is None and not self._protocol.exited.is_set():
            logger.debug("Killing background process group {}", self.pid)
            self._killer = asyncio.create_task(terminate_group(self.pid, self._protocol.exited.wait))
        if self._killer is not None:
            await asyncio.shield(self._killer)
        await self.wait()

    async def _supervise(self, on_finished: Callable[[Self], None]) -> None:
        try:
            await asyncio.gather(self._drain(), self._reap())
            self._exit_code = self._transport.get_returncode()
            logger.debug("Background process {} exited with code {}", self.pid, self._exit_code)
        finally:
            self._notify()
            on_finished(self)

    async def _drain(self) -> None:
        stdout = self._protocol.stdout
        if stdout is None:
            raise RuntimeError("Process stdout pipe is missing")
        decoder = codecs.getincrementaldecoder("utf-8")(errors="replace")
        while chunk := await stdout.read(READ_CHUNK):
            self._append(decoder.decode(chunk))
        self._append(decoder.decode(b"", final=True))

    async def _reap(self) -> None:
        await self._protocol.exited.wait()
        # `cmd &`、nohup 留下的组内成员随 bash 一起结束，它们持有的输出管道随之关闭。
        await kill_remaining_group(self.pid)

    def _append(self, text: str) -> None:
        if text:
            self._buffer.append(text)
            self._notify()

    def _notify(self) -> None:
        self._changed.set()
        self._changed = asyncio.Event()
