# pyright: strict
"""单个跨平台 PTY 终端会话（POSIX PTY / Windows ConPTY）与客户端流式订阅句柄。"""

from __future__ import annotations

import asyncio
import contextlib
from collections.abc import Callable

from ello.core.logging import log
from ello.services.workspace.pty._backend_posix import PtyBackend
from ello.services.workspace.pty.models import (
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
from ello.services.workspace.pty.process_tree import collect_process_metadata_sync
from ello.services.workspace.pty.subscription import PtySubscription


class PtySession:
    """独立于 HTTP/WebSocket 客户端生命周期的单个跨平台真实 PTY 终端实例。"""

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
        backend: PtyBackend,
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
        self._backend = backend
        self._pid = backend.pid
        self._pgid = backend.pgid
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
        self._unregister_lifespan: Callable[[], None] | None = None
        self._terminate_task: asyncio.Task[None] | None = None

        self._backend.start_reading(
            self._loop,
            terminal_id=terminal_id,
            read_chunk_bytes=config.read_chunk_bytes,
            on_output=self._publish_output,
        )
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
        """PTY 初始进程组 PGID（POSIX 为独立会话组长 PID，Windows 为主进程 PID）。"""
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

    async def _supervise_exit(self) -> None:
        try:
            returncode = await self._backend.wait_exit()
        except asyncio.CancelledError:
            self._backend.close()
            self._call_unregister_lifespan()
            raise

        self._backend.drain_output(self._config.read_chunk_bytes, self._publish_output)
        await self._backend.reap_residual_members()
        self._backend.drain_output(self._config.read_chunk_bytes, self._publish_output)
        self._status = "exited"
        self._exit_code = returncode
        self._exited_at = format_utc_iso(self._clock())
        self._backend.close()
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

    async def write(self, data: bytes | str) -> None:
        """异步向 PTY 写入原始字节或 UTF-8 文本，支持背压且绝不阻塞事件循环。"""
        payload = data.encode("utf-8") if isinstance(data, str) else data
        if not payload:
            return
        async with self._write_lock:
            if self._status == "exited" or self._backend.is_closed:
                raise PtyExitedError()
            await self._backend.write(payload)

    async def resize(self, cols: int, rows: int) -> None:
        """实时更新 PTY 窗口尺寸（POSIX `TIOCSWINSZ` / Windows ConPTY `setwinsize`）。"""
        if not (MIN_COLS <= cols <= MAX_COLS):
            raise PtyError(f"cols must be between {MIN_COLS} and {MAX_COLS}", details={"cols": cols})
        if not (MIN_ROWS <= rows <= MAX_ROWS):
            raise PtyError(f"rows must be between {MIN_ROWS} and {MAX_ROWS}", details={"rows": rows})
        if self._status == "exited" or self._backend.is_closed:
            raise PtyExitedError()
        await self._backend.resize(cols, rows)
        self._cols = cols
        self._rows = rows

    async def send_signal(self, raw_signal: str) -> TerminalSignalName:
        """向 PTY 投递终端信号（POSIX 进程组信号 / Windows ConPTY Ctrl+C 等语义映射）。

        对于经由 PTY 输入流写入控制字符的信号（`SIGINT` / `SIGQUIT` / `SIGTSTP`），
        与 `write()` 共用 `self._write_lock` 串行化投递，防止与多字节 UTF-8 写入产生并发交错。
        """
        sig_name, sig = normalize_signal_name(raw_signal)
        if sig_name in ("SIGINT", "SIGQUIT", "SIGTSTP"):
            async with self._write_lock:
                if self._status == "exited" or self._backend.is_closed:
                    raise PtyExitedError()
                await self._backend.send_signal(sig_name, sig)
            return sig_name
        if self._status == "exited" or self._backend.is_closed:
            raise PtyExitedError()
        await self._backend.send_signal(sig_name, sig)
        return sig_name

    async def inspect_process_metadata(self) -> TerminalProcessMetadata:
        """异步探测当前 PTY 的前台作业进程与活跃子进程元数据。"""
        if self._status == "exited" or self._backend.is_closed:
            return TerminalProcessMetadata(
                shell_pid=self._pid,
                pgid=self._pgid,
                foreground_pgid=None,
                has_active_foreground_process=False,
                active_process_count=0,
                foreground_process=None,
            )
        fg_pgid = self._backend.foreground_pgid_nowait()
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
        """幂等执行平台优雅停机阶梯，确保零孤儿进程与零句柄泄漏。"""
        if self._status == "exited" and self._supervisor_task.done():
            self._backend.close()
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
            await self._backend.terminate_gracefully(self._supervisor_task, self._config)
        self._backend.close()
        await self._await_supervisor_done()
        self._call_unregister_lifespan()

    async def force_kill(self) -> None:
        """立即强杀 PTY 会话内全部进程并关闭底层通道（供停机宽限期超时升级调用）。"""
        term_task = self._terminate_task
        if term_task is not None and not term_task.done():
            term_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await term_task
        await self._backend.force_kill(self._config)
        await self._await_supervisor_done()
        self._call_unregister_lifespan()

    async def wait_exited(self) -> int | None:
        """等待底层 PTY 进程结束并返回退出码。"""
        await asyncio.shield(self._supervisor_task)
        return self._exit_code


__all__ = ["PtySession", "PtySubscription"]
