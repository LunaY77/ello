# pyright: strict
"""POSIX PTY 后端实现（`pty.openpty` + `termios` + `TIOCSWINSZ` + 进程组信号阶梯）与统一后端协议。"""

from __future__ import annotations

import asyncio
import contextlib
import errno
import os
import signal
import struct
import sys
from collections.abc import Callable, Mapping, Sequence
from typing import Protocol

from ello.core.logging import log
from ello.services.workspace.pty.env_filter import attach_controlling_tty, configure_pty_termios
from ello.services.workspace.pty.models import (
    FOREGROUND_JOB_SIGNAL_NAMES,
    PtyConfig,
    PtyExitedError,
    TerminalSignalName,
)
from ello.services.workspace.pty.process_tree import (
    collect_session_pgids_sync,
    has_live_session_members_sync,
    signal_pgids_sync,
    wait_session_gone_sync,
)


class PtyBackend(Protocol):
    """跨平台 PTY 终端底层驱动抽象（屏蔽 POSIX `openpty` 与 Windows ConPTY 差异）。"""

    @property
    def pid(self) -> int:
        """底层主 Shell 进程 PID。"""
        ...

    @property
    def pgid(self) -> int:
        """进程组 ID（POSIX 为独立会话组长 PID，Windows 下与主进程 PID 一致）。"""
        ...

    @property
    def is_closed(self) -> bool:
        """底层终端通道是否已关闭。"""
        ...

    def start_reading(
        self,
        loop: asyncio.AbstractEventLoop,
        *,
        terminal_id: str,
        read_chunk_bytes: int,
        on_output: Callable[[bytes], None],
    ) -> None:
        """挂载底层 PTY 异步输出读取通道，将字节块通过 `on_output` 投递至事件循环。"""
        ...

    def drain_output(self, read_chunk_bytes: int, on_output: Callable[[bytes], None]) -> None:
        """非阻塞排空底层 PTY 剩余未读输出缓冲。"""
        ...

    async def write(self, payload: bytes) -> None:
        """向 PTY 输入流写入原始字节（支持异步背压，进程已退出时抛出 `PtyExitedError`）。"""
        ...

    async def resize(self, cols: int, rows: int) -> None:
        """实时调整 PTY 窗口行列尺寸并通知终端内进程。"""
        ...

    async def send_signal(self, sig_name: TerminalSignalName, sig: signal.Signals | None) -> None:
        """向 PTY 终端投递指定信号（POSIX 投递进程组信号，Windows 映射控制序列或进程树操作）。"""
        ...

    def foreground_pgid_nowait(self) -> int | None:
        """非阻塞读取当前前台进程组 PGID（Windows 无此概念，返回 None）。"""
        ...

    async def wait_exit(self) -> int:
        """异步等待底层主 Shell 进程退出并返回退出码。"""
        ...

    async def reap_residual_members(self) -> None:
        """在主 Shell 退出后清理同一终端会话内的残留后台/孤儿子进程。"""
        ...

    async def terminate_gracefully(
        self,
        supervisor_task: asyncio.Task[None],
        config: PtyConfig,
    ) -> None:
        """按平台优雅停机阶梯终止整棵终端进程树。"""
        ...

    async def force_kill(self, config: PtyConfig) -> None:
        """立即强杀终端会话内全部进程并释放底层句柄。"""
        ...

    def close(self) -> None:
        """幂等释放底层文件描述符、事件循环回调与背压等待器。"""
        ...


class PosixPtyBackend:
    """基于真实 POSIX `openpty`、`termios` 与 `asyncio` 事件循环读写的终端后端。"""

    def __init__(self, *, master_fd: int, proc: asyncio.subprocess.Process) -> None:
        self._master_fd: int | None = master_fd
        self._proc = proc
        self._pid = proc.pid
        self._pgid = proc.pid

        self._loop: asyncio.AbstractEventLoop | None = None
        self._terminal_id = ""
        self._read_chunk_bytes = 8192
        self._on_output: Callable[[bytes], None] | None = None
        self._reader_attached = False
        self._writable_waiter: asyncio.Future[None] | None = None

    @property
    def pid(self) -> int:
        """POSIX PTY 主 Shell PID。"""
        return self._pid

    @property
    def pgid(self) -> int:
        """POSIX PTY 会话组长 PGID。"""
        return self._pgid

    @property
    def is_closed(self) -> bool:
        """master fd 是否已关闭。"""
        return self._master_fd is None

    def start_reading(
        self,
        loop: asyncio.AbstractEventLoop,
        *,
        terminal_id: str,
        read_chunk_bytes: int,
        on_output: Callable[[bytes], None],
    ) -> None:
        """向事件循环注册 master fd 可读监听回调。"""
        fd = self._master_fd
        if fd is None:
            return
        self._loop = loop
        self._terminal_id = terminal_id
        self._read_chunk_bytes = read_chunk_bytes
        self._on_output = on_output
        loop.add_reader(fd, self._on_master_readable)
        self._reader_attached = True

    def _on_master_readable(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        try:
            chunk = os.read(fd, self._read_chunk_bytes)
        except BlockingIOError:
            return
        except OSError as exc:
            if exc.errno not in (errno.EIO, errno.EBADF):
                log.debug(
                    "读取 PTY master fd 异常",
                    event_name="workspace_pty_read_error",
                    terminal_id=self._terminal_id,
                    error=str(exc),
                )
            self._detach_reader()
            return

        if not chunk:
            self._detach_reader()
            return
        if self._on_output is not None:
            self._on_output(chunk)

    def drain_output(self, read_chunk_bytes: int, on_output: Callable[[bytes], None]) -> None:
        """非阻塞排空 master fd 残留字节，确保退出前尾日志不丢失。"""
        fd = self._master_fd
        if fd is None:
            return
        for _ in range(32):
            try:
                chunk = os.read(fd, read_chunk_bytes)
            except (BlockingIOError, OSError):
                return
            if not chunk:
                return
            on_output(chunk)

    def _detach_reader(self) -> None:
        fd = self._master_fd
        loop = self._loop
        if fd is not None and loop is not None and self._reader_attached:
            self._reader_attached = False
            with contextlib.suppress(ValueError, RuntimeError):
                loop.remove_reader(fd)

    def _wake_writer(self, exc: BaseException | None = None) -> None:
        waiter = self._writable_waiter
        self._writable_waiter = None
        if waiter is not None and not waiter.done():
            if exc is not None:
                waiter.set_exception(exc)
            else:
                waiter.set_result(None)

    async def _wait_writable(self, fd: int) -> None:
        loop = self._loop or asyncio.get_running_loop()
        if self._master_fd != fd:
            raise PtyExitedError()
        waiter: asyncio.Future[None] = loop.create_future()
        self._writable_waiter = waiter
        loop.add_writer(fd, self._wake_writer)
        try:
            await waiter
        finally:
            with contextlib.suppress(ValueError, RuntimeError):
                loop.remove_writer(fd)
            if self._writable_waiter is waiter:
                self._writable_waiter = None

    async def _write_once(self, view: memoryview, offset: int) -> int:
        fd = self._master_fd
        if fd is None:
            raise PtyExitedError()
        try:
            written = os.write(fd, view[offset:])
        except BlockingIOError:
            await self._wait_writable(fd)
            return offset
        except OSError as exc:
            raise PtyExitedError() from exc
        if written <= 0:
            raise PtyExitedError()
        return offset + written

    async def write(self, payload: bytes) -> None:
        """非阻塞分块写入 master fd，支持事件循环背压等待。"""
        view = memoryview(payload)
        offset = 0
        while offset < len(view):
            offset = await self._write_once(view, offset)

    async def resize(self, cols: int, rows: int) -> None:
        """经 `TIOCSWINSZ` 实时同步窗口尺寸并由内核发送 `SIGWINCH`。"""
        if sys.platform == "win32":
            raise RuntimeError("PosixPtyBackend is not supported on Windows.")
        import fcntl
        import termios

        fd = self._master_fd
        if fd is None:
            raise PtyExitedError()
        winsize = struct.pack("HHHH", rows, cols, 0, 0)
        try:
            fcntl.ioctl(fd, termios.TIOCSWINSZ, winsize)
        except OSError as exc:
            raise PtyExitedError() from exc

    def foreground_pgid_nowait(self) -> int | None:
        """非阻塞调用 `os.tcgetpgrp` 读取当前前台作业进程组。"""
        if sys.platform == "win32":
            return None
        fd = self._master_fd
        if fd is None:
            return None
        try:
            fg = os.tcgetpgrp(fd)
        except OSError:
            return None
        return fg if fg > 0 else None

    async def send_signal(self, sig_name: TerminalSignalName, sig: signal.Signals | None) -> None:
        """向前台作业进程组或会话内全部进程组精准投递 POSIX 信号。"""
        if self._master_fd is None:
            raise PtyExitedError()
        if sig is None:
            return
        fg_pgid = self.foreground_pgid_nowait()
        if sig_name in FOREGROUND_JOB_SIGNAL_NAMES:
            target = fg_pgid if fg_pgid is not None else self._pgid
            await asyncio.to_thread(signal_pgids_sync, [target], sig)
            return
        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if not pgids:
            pgids = [self._pgid]
        await asyncio.to_thread(signal_pgids_sync, pgids, sig)

    async def wait_exit(self) -> int:
        """等待主 Shell 子进程退出并返回退出码。"""
        return await self._proc.wait()

    async def reap_residual_members(self) -> None:
        """主 Shell 退出后向同会话残留成员发送 `SIGHUP -> SIGKILL` 确保零孤儿进程。"""
        if sys.platform == "win32":
            return
        if not await asyncio.to_thread(has_live_session_members_sync, self._pid):
            return
        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, None)
        if not pgids:
            return
        await asyncio.to_thread(signal_pgids_sync, pgids, signal.SIGHUP)
        if not await asyncio.to_thread(wait_session_gone_sync, self._pid, 0.2):
            pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, None)
            await asyncio.to_thread(signal_pgids_sync, pgids, signal.SIGKILL)
            await asyncio.to_thread(wait_session_gone_sync, self._pid, 0.5)

    async def _signal_escalation_stage(
        self,
        sig: signal.Signals,
        grace_sec: float,
        supervisor_task: asyncio.Task[None],
    ) -> None:
        fg_pgid = self.foreground_pgid_nowait()
        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if pgids:
            await asyncio.to_thread(signal_pgids_sync, pgids, sig)
        if not supervisor_task.done():
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(asyncio.shield(supervisor_task), timeout=grace_sec)
        if supervisor_task.done():
            await asyncio.to_thread(wait_session_gone_sync, self._pid, min(0.2, grace_sec))

    async def terminate_gracefully(
        self,
        supervisor_task: asyncio.Task[None],
        config: PtyConfig,
    ) -> None:
        """按 `SIGHUP -> SIGTERM -> SIGKILL` 阶梯优雅终止 POSIX PTY 会话进程组。"""
        if sys.platform == "win32":
            return
        await self._signal_escalation_stage(signal.SIGHUP, config.sighup_grace_sec, supervisor_task)
        if not supervisor_task.done() or await asyncio.to_thread(has_live_session_members_sync, self._pid):
            await self._signal_escalation_stage(signal.SIGTERM, config.sigterm_grace_sec, supervisor_task)
        if not supervisor_task.done() or await asyncio.to_thread(has_live_session_members_sync, self._pid):
            await self._signal_escalation_stage(signal.SIGKILL, config.sigkill_wait_sec, supervisor_task)

    async def force_kill(self, config: PtyConfig) -> None:
        """立即向会话内全部进程组发送 `SIGKILL` 并关闭 master fd。"""
        if sys.platform == "win32":
            return
        fg_pgid = self.foreground_pgid_nowait()
        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if pgids:
            await asyncio.to_thread(signal_pgids_sync, pgids, signal.SIGKILL)
        self.close()
        await asyncio.to_thread(wait_session_gone_sync, self._pid, config.sigkill_wait_sec)

    def close(self) -> None:
        """幂等卸载事件循环读写回调并关闭 master fd。"""
        fd = self._master_fd
        if fd is None:
            return
        self._detach_reader()
        if self._loop is not None:
            with contextlib.suppress(ValueError, RuntimeError):
                self._loop.remove_writer(fd)
        self._master_fd = None
        self._wake_writer(PtyExitedError())
        with contextlib.suppress(OSError):
            os.close(fd)


async def _spawn_subprocess_shielded(
    argv: Sequence[str],
    slave_fd: int,
    cwd: str,
    env: Mapping[str, str],
) -> asyncio.subprocess.Process:
    if sys.platform == "win32":
        raise RuntimeError("PosixPtyBackend is not supported on Windows.")
    spawn_coro = asyncio.create_subprocess_exec(
        *argv,
        stdin=slave_fd,
        stdout=slave_fd,
        stderr=slave_fd,
        cwd=cwd,
        env=dict(env),
        start_new_session=True,
        preexec_fn=attach_controlling_tty,
    )
    spawn_task = asyncio.ensure_future(spawn_coro)
    try:
        return await asyncio.shield(spawn_task)
    except asyncio.CancelledError:
        with contextlib.suppress(OSError, asyncio.CancelledError):
            leaked_proc = await spawn_task
            await asyncio.to_thread(signal_pgids_sync, [leaked_proc.pid], signal.SIGKILL)
            await leaked_proc.wait()
        raise


async def _cleanup_failed_posix_spawn(
    slave_fd: int | None,
    master_fd: int | None,
    proc: asyncio.subprocess.Process | None,
) -> None:
    if slave_fd is not None:
        with contextlib.suppress(OSError):
            os.close(slave_fd)
    if master_fd is not None:
        with contextlib.suppress(OSError):
            os.close(master_fd)
    if proc is not None and proc.returncode is None and sys.platform != "win32":
        with contextlib.suppress(OSError):
            os.killpg(proc.pid, signal.SIGKILL)
        with contextlib.suppress(OSError, asyncio.CancelledError):
            await proc.wait()


async def spawn_posix_pty(
    *,
    argv: Sequence[str],
    cwd: str,
    env: Mapping[str, str],
    cols: int,
    rows: int,
) -> PosixPtyBackend:
    """分配真实 POSIX PTY 设备、初始化 termios 并启动独立会话子进程。"""
    if sys.platform == "win32":
        raise RuntimeError("PosixPtyBackend is not supported on Windows.")
    import pty

    master_fd: int | None = None
    slave_fd: int | None = None
    proc: asyncio.subprocess.Process | None = None
    try:
        master_fd, slave_fd = pty.openpty()
        configure_pty_termios(slave_fd, cols, rows)
        os.set_blocking(master_fd, False)

        proc = await _spawn_subprocess_shielded(argv, slave_fd, cwd, env)
        os.close(slave_fd)
        slave_fd = None

        backend = PosixPtyBackend(master_fd=master_fd, proc=proc)
        master_fd = None
    except BaseException:
        await _cleanup_failed_posix_spawn(slave_fd, master_fd, proc)
        raise
    return backend


__all__ = [
    "PosixPtyBackend",
    "PtyBackend",
    "spawn_posix_pty",
]
