# pyright: strict
"""单个真实 POSIX PTY 终端会话与客户端流式订阅句柄。"""

from __future__ import annotations

import asyncio
import contextlib
import errno
import fcntl
import os
import signal
import struct
import termios
from collections.abc import Callable

from ello.core.logging import log
from ello.services.workspace.pty.models import (
    FOREGROUND_JOB_SIGNALS,
    MAX_COLS,
    MAX_ROWS,
    MIN_COLS,
    MIN_ROWS,
    ByteRingBuffer,
    ClockFn,
    PtyConfig,
    PtyError,
    PtyExitedError,
    PtyStatus,
    PtyStreamItem,
    TerminalProcessMetadata,
    TerminalSignalName,
    TerminalSnapshot,
    format_utc_iso,
    normalize_signal_name,
)
from ello.services.workspace.pty.process_tree import (
    collect_process_metadata_sync,
    collect_session_pgids_sync,
    has_live_session_members_sync,
    signal_pgids_sync,
    wait_session_gone_sync,
)
from ello.services.workspace.pty.subscription import PtySubscription


class PtySession:
    """独立于 HTTP/WebSocket 客户端生命周期的单个真实 POSIX PTY 终端实例。"""

    def __init__(
        self,
        *,
        terminal_id: str,
        worktree_id: str,
        cwd: str,
        shell: str,
        title: str,
        cols: int,
        rows: int,
        master_fd: int,
        proc: asyncio.subprocess.Process,
        config: PtyConfig,
        created_at: str,
        clock: ClockFn,
        on_exit: Callable[[PtySession], None] | None = None,
    ) -> None:
        self.id = terminal_id
        self.worktree_id = worktree_id
        self.cwd = cwd
        self.shell = shell
        self.title = title
        self.created_at = created_at

        self._cols = cols
        self._rows = rows
        self._master_fd: int | None = master_fd
        self._proc = proc
        self._pid = proc.pid
        self._pgid = proc.pid
        self._config = config
        self._clock = clock
        self._on_exit = on_exit

        self._status: PtyStatus = "running"
        self._exit_code: int | None = None
        self._exited_at: str | None = None

        self._loop = asyncio.get_running_loop()
        self._ring = ByteRingBuffer(max_bytes=config.ring_buffer_bytes)
        self._subscribers: set[asyncio.Queue[PtyStreamItem]] = set()
        self._write_lock = asyncio.Lock()
        self._writable_waiter: asyncio.Future[None] | None = None
        self._unregister_lifespan: Callable[[], None] | None = None
        self._terminate_task: asyncio.Task[None] | None = None
        self._reader_attached = False

        self._loop.add_reader(master_fd, self._on_master_readable)
        self._reader_attached = True
        self._supervisor_task: asyncio.Task[None] = asyncio.create_task(
            self._supervise_exit(),
            name=f"pty-supervise:{terminal_id}",
        )

    @property
    def cols(self) -> int:
        """当前终端列宽。"""
        return self._cols

    @property
    def rows(self) -> int:
        """当前终端行数。"""
        return self._rows

    @property
    def status(self) -> PtyStatus:
        """当前终端运行状态（running / exited）。"""
        return self._status

    @property
    def pid(self) -> int:
        """PTY 主 Shell 进程 PID。"""
        return self._pid

    @property
    def pgid(self) -> int:
        """PTY 初始进程组 PGID（即独立会话组长 PID）。"""
        return self._pgid

    @property
    def exit_code(self) -> int | None:
        """进程退出码（运行中时为 None）。"""
        return self._exit_code

    @property
    def exited_at(self) -> str | None:
        """进程退出时间（UTC 毫秒 ISO 8601）。"""
        return self._exited_at

    @property
    def attached_client_count(self) -> int:
        """当前挂载的活跃 WebSocket/流订阅客户端数量。"""
        return len(self._subscribers)

    @property
    def ring_buffer(self) -> ByteRingBuffer:
        """底层 128KB 环形字节缓冲区。"""
        return self._ring

    def bind_lifespan_unregister(self, unregister: Callable[[], None]) -> None:
        """绑定 LifespanCoordinator 的幂等注销回调。"""
        self._unregister_lifespan = unregister
        if self._status == "exited":
            self._call_unregister_lifespan()

    def _call_unregister_lifespan(self) -> None:
        cb = self._unregister_lifespan
        self._unregister_lifespan = None
        if cb is not None:
            cb()

    def _read_fg_pgid_nowait(self) -> int | None:
        fd = self._master_fd
        if fd is None or self._status == "exited":
            return None
        try:
            fg = os.tcgetpgrp(fd)
        except OSError:
            return None
        return fg if fg > 0 else None

    def _on_master_readable(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        try:
            chunk = os.read(fd, self._config.read_chunk_bytes)
        except BlockingIOError:
            return
        except OSError as exc:
            if exc.errno not in (errno.EIO, errno.EBADF):
                log.debug(
                    "读取 PTY master fd 异常",
                    event_name="workspace_pty_read_error",
                    terminal_id=self.id,
                    error=str(exc),
                )
            self._detach_reader()
            return

        if not chunk:
            self._detach_reader()
            return
        self._publish_output(chunk)

    def _drain_master_nonblocking(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        for _ in range(32):
            try:
                chunk = os.read(fd, self._config.read_chunk_bytes)
            except (BlockingIOError, OSError):
                return
            if not chunk:
                return
            self._publish_output(chunk)

    def _broadcast_item(self, item: PtyStreamItem) -> None:
        for queue in tuple(self._subscribers):
            if queue.full():
                with contextlib.suppress(asyncio.QueueEmpty):
                    queue.get_nowait()
            with contextlib.suppress(asyncio.QueueFull):
                queue.put_nowait(item)

    def _publish_output(self, chunk: bytes) -> None:
        self._ring.append(chunk)
        self._broadcast_item(PtyStreamItem(kind="output", data=chunk))

    def _publish_exit(self, exit_code: int | None) -> None:
        self._broadcast_item(PtyStreamItem(kind="exit", exit_code=exit_code))

    def _detach_reader(self) -> None:
        fd = self._master_fd
        if fd is not None and self._reader_attached:
            self._reader_attached = False
            with contextlib.suppress(ValueError, RuntimeError):
                self._loop.remove_reader(fd)

    def _wake_writer(self, exc: BaseException | None = None) -> None:
        waiter = self._writable_waiter
        self._writable_waiter = None
        if waiter is not None and not waiter.done():
            if exc is not None:
                waiter.set_exception(exc)
            else:
                waiter.set_result(None)

    def _close_master_fd(self) -> None:
        fd = self._master_fd
        if fd is None:
            return
        self._detach_reader()
        with contextlib.suppress(ValueError, RuntimeError):
            self._loop.remove_writer(fd)
        self._master_fd = None
        self._wake_writer(PtyExitedError())
        with contextlib.suppress(OSError):
            os.close(fd)

    async def _reap_residual_session_members(self) -> None:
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

    async def _supervise_exit(self) -> None:
        try:
            returncode = await self._proc.wait()
        except asyncio.CancelledError:
            self._close_master_fd()
            self._call_unregister_lifespan()
            raise

        self._drain_master_nonblocking()
        await self._reap_residual_session_members()
        self._drain_master_nonblocking()
        self._status = "exited"
        self._exit_code = returncode
        self._exited_at = format_utc_iso(self._clock())
        self._close_master_fd()
        self._call_unregister_lifespan()
        self._publish_exit(returncode)
        if self._on_exit is not None:
            self._on_exit(self)
        log.debug(
            "PTY 终端退出",
            event_name="workspace_pty_exited",
            terminal_id=self.id,
            pid=self._pid,
            exit_code=returncode,
        )

    def subscribe(self) -> PtySubscription:
        """原子获取 128KB 环形缓冲快照并挂载实时输出队列，保证重放与实时流零丢字节、零重复。"""
        replay = self._ring.snapshot(align_utf8=True)
        queue: asyncio.Queue[PtyStreamItem] = asyncio.Queue(maxsize=self._config.subscriber_queue_size)
        exited = self._status == "exited"
        if not exited:
            self._subscribers.add(queue)
        return PtySubscription(
            self,
            queue,
            replay_bytes=replay,
            exited=exited,
            exit_code=self._exit_code,
        )

    def unsubscribe(self, queue: asyncio.Queue[PtyStreamItem]) -> None:
        """注销单个订阅队列（客户端断连绝不销毁 PTY）。"""
        self._subscribers.discard(queue)

    async def _write_once(self, view: memoryview, offset: int) -> int:
        fd = self._master_fd
        if fd is None or self._status == "exited":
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

    async def write(self, data: bytes | str) -> None:
        """异步向 PTY master fd 写入原始字节或 UTF-8 文本，支持非阻塞背压且绝不阻塞事件循环。"""
        payload = data.encode("utf-8") if isinstance(data, str) else data
        if not payload:
            return
        async with self._write_lock:
            view = memoryview(payload)
            offset = 0
            while offset < len(view):
                offset = await self._write_once(view, offset)

    async def _wait_writable(self, fd: int) -> None:
        if self._master_fd != fd or self._status == "exited":
            raise PtyExitedError()
        waiter: asyncio.Future[None] = self._loop.create_future()
        self._writable_waiter = waiter

        self._loop.add_writer(fd, self._wake_writer)
        try:
            await waiter
        finally:
            with contextlib.suppress(ValueError, RuntimeError):
                self._loop.remove_writer(fd)
            if self._writable_waiter is waiter:
                self._writable_waiter = None

    async def resize(self, cols: int, rows: int) -> None:
        """通过 `TIOCSWINSZ` 实时更新 PTY 窗口尺寸并触发内核 `SIGWINCH`。"""
        if not (MIN_COLS <= cols <= MAX_COLS):
            raise PtyError(f"cols must be between {MIN_COLS} and {MAX_COLS}", details={"cols": cols})
        if not (MIN_ROWS <= rows <= MAX_ROWS):
            raise PtyError(f"rows must be between {MIN_ROWS} and {MAX_ROWS}", details={"rows": rows})
        fd = self._master_fd
        if fd is None or self._status == "exited":
            raise PtyExitedError()
        winsize = struct.pack("HHHH", rows, cols, 0, 0)
        try:
            fcntl.ioctl(fd, termios.TIOCSWINSZ, winsize)
        except OSError as exc:
            raise PtyExitedError() from exc
        self._cols = cols
        self._rows = rows

    async def send_signal(self, raw_signal: str) -> TerminalSignalName:
        """向 PTY 前台作业进程组或会话进程组精准投递 POSIX 信号。"""
        sig_name, sig = normalize_signal_name(raw_signal)
        if self._status == "exited" or self._master_fd is None:
            raise PtyExitedError()
        fg_pgid = self._read_fg_pgid_nowait()
        if sig in FOREGROUND_JOB_SIGNALS:
            target = fg_pgid if fg_pgid is not None else self._pgid
            await asyncio.to_thread(signal_pgids_sync, [target], sig)
            return sig_name

        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if not pgids:
            pgids = [self._pgid]
        await asyncio.to_thread(signal_pgids_sync, pgids, sig)
        return sig_name

    async def inspect_process_metadata(self) -> TerminalProcessMetadata:
        """异步探测当前 PTY 的前台作业进程与活跃子进程元数据。"""
        if self._status == "exited" or self._master_fd is None:
            return TerminalProcessMetadata(
                shell_pid=self._pid,
                pgid=self._pgid,
                foreground_pgid=None,
                has_active_foreground_process=False,
                active_process_count=0,
                foreground_process=None,
            )
        fg_pgid = self._read_fg_pgid_nowait()
        return await asyncio.to_thread(collect_process_metadata_sync, self._pid, self._pgid, fg_pgid)

    async def foreground_process_state(self) -> tuple[bool, str | None]:
        """探测当前是否存在活跃前台进程及可选命令摘要，供 WebSocket `process` 控制帧推送。"""
        meta = await self.inspect_process_metadata()
        if not meta.has_active_foreground_process:
            return False, None
        info = meta.foreground_process
        if info is None:
            return True, None
        raw_label = (info.cmdline or info.name).strip()
        if not raw_label:
            return True, None
        label = raw_label[:120] if len(raw_label) > 120 else raw_label
        return True, label

    async def snapshot(self) -> TerminalSnapshot:
        """构建包含活跃子进程元数据的完整终端快照。"""
        proc_meta = await self.inspect_process_metadata()
        return self.snapshot_with_metadata(proc_meta)

    def snapshot_with_metadata(self, proc_meta: TerminalProcessMetadata) -> TerminalSnapshot:
        """使用已采集的进程元数据同步构建终端快照。"""
        return TerminalSnapshot(
            id=self.id,
            worktree_id=self.worktree_id,
            cwd=self.cwd,
            shell=self.shell,
            title=self.title,
            cols=self._cols,
            rows=self._rows,
            status=self._status,
            pid=self._pid,
            pgid=self._pgid,
            exit_code=self._exit_code,
            has_active_foreground_process=proc_meta.has_active_foreground_process,
            foreground_process=proc_meta.foreground_process,
            active_process_count=proc_meta.active_process_count,
            attached_clients=len(self._subscribers),
            created_at=self.created_at,
            exited_at=self._exited_at,
        )

    async def terminate_gracefully(self) -> None:
        """幂等执行 `SIGHUP -> SIGTERM -> SIGKILL` 进程组阶梯停机，确保零孤儿进程与零 FD 泄漏。"""
        if self._status == "exited" and self._supervisor_task.done():
            self._close_master_fd()
            self._call_unregister_lifespan()
            return
        if self._terminate_task is None:
            self._terminate_task = asyncio.create_task(
                self._run_graceful_shutdown(),
                name=f"pty-terminate:{self.id}",
            )
        await asyncio.shield(self._terminate_task)

    async def _await_supervisor_done(self) -> None:
        if self._supervisor_task.done():
            return
        try:
            await asyncio.wait_for(self._supervisor_task, timeout=self._config.sigkill_wait_sec)
        except TimeoutError:
            self._supervisor_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._supervisor_task

    async def _run_graceful_shutdown(self) -> None:
        if self._status == "running" or not self._supervisor_task.done():
            await self._signal_escalation_stage(signal.SIGHUP, self._config.sighup_grace_sec)
            if not self._supervisor_task.done() or await asyncio.to_thread(has_live_session_members_sync, self._pid):
                await self._signal_escalation_stage(signal.SIGTERM, self._config.sigterm_grace_sec)
            if not self._supervisor_task.done() or await asyncio.to_thread(has_live_session_members_sync, self._pid):
                await self._signal_escalation_stage(signal.SIGKILL, self._config.sigkill_wait_sec)
        self._close_master_fd()
        await self._await_supervisor_done()
        self._call_unregister_lifespan()

    async def _signal_escalation_stage(self, sig: signal.Signals, grace_sec: float) -> None:
        fg_pgid = self._read_fg_pgid_nowait()
        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if pgids:
            await asyncio.to_thread(signal_pgids_sync, pgids, sig)
        if not self._supervisor_task.done():
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(asyncio.shield(self._supervisor_task), timeout=grace_sec)
        if self._supervisor_task.done():
            await asyncio.to_thread(wait_session_gone_sync, self._pid, min(0.2, grace_sec))

    async def force_kill(self) -> None:
        """立即对 PTY 会话内全部进程组发送 `SIGKILL` 并关闭 master fd（供停机宽限期超时升级调用）。"""
        term_task = self._terminate_task
        if term_task is not None and not term_task.done():
            term_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await term_task
        fg_pgid = self._read_fg_pgid_nowait()
        pgids = await asyncio.to_thread(collect_session_pgids_sync, self._pid, self._pgid, fg_pgid)
        if pgids:
            await asyncio.to_thread(signal_pgids_sync, pgids, signal.SIGKILL)
        self._close_master_fd()
        await asyncio.to_thread(wait_session_gone_sync, self._pid, self._config.sigkill_wait_sec)
        await self._await_supervisor_done()
        self._call_unregister_lifespan()

    async def wait_exited(self) -> int | None:
        """等待底层 PTY 进程结束并返回退出码。"""
        await asyncio.shield(self._supervisor_task)
        return self._exit_code


__all__ = ["PtySession", "PtySubscription"]
