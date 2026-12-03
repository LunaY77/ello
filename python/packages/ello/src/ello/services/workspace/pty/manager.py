# pyright: strict
"""工作区真 PTY 终端生命周期管理器，支持多实例分屏、Worktree 休眠回收与 LifespanCoordinator 对接。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import pty
import signal
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import Literal

from pydantic import JsonValue

from ello.core.errors import ResourceNotFoundError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.core.logging import log
from ello.models.enums import generate_id
from ello.services.realtime import RealtimeHub
from ello.services.workspace.pty.env_filter import (
    CredentialFilter,
    attach_controlling_tty,
    build_shell_argv,
    configure_pty_termios,
    resolve_shell_sync,
    validate_cwd_sync,
)
from ello.services.workspace.pty.models import (
    ID_PREFIX_TERMINAL,
    MAX_COLS,
    MAX_ROWS,
    MIN_COLS,
    MIN_ROWS,
    ClockFn,
    PtyConfig,
    PtyError,
    PtyLimitReachedError,
    TerminalSignalName,
    TerminalSnapshot,
    format_utc_iso,
)
from ello.services.workspace.pty.process_tree import signal_pgids_sync
from ello.services.workspace.pty.session import PtySession
from ello.services.workspace.repository import WorktreeRepository

_MAX_EXITED_SESSIONS = 32


class PtyManager:
    """工作区真 PTY 终端生命周期管理器，支持多实例分屏、Worktree 休眠回收与 LifespanCoordinator 对接。"""

    def __init__(
        self,
        *,
        worktree_repo: WorktreeRepository | None = None,
        config: PtyConfig | None = None,
        credential_filter: CredentialFilter | None = None,
        realtime_hub: RealtimeHub | None = None,
        lifespan: LifespanCoordinator | None = None,
        clock: ClockFn | None = None,
    ) -> None:
        self._worktree_repo = worktree_repo
        self._config = config or PtyConfig()
        self._credential_filter = credential_filter or CredentialFilter(
            secret_registry=realtime_hub.redactor.registry if realtime_hub is not None else None
        )
        self._realtime_hub = realtime_hub
        self._lifespan = lifespan
        self._clock: ClockFn = clock if clock is not None else (lambda: datetime.now(UTC))

        self._sessions: dict[str, PtySession] = {}
        self._pending_total = 0
        self._pending_by_worktree: dict[str, int] = {}
        self._closing = False

    @property
    def config(self) -> PtyConfig:
        """当前 PTY 管理器配置。"""
        return self._config

    @property
    def active_count(self) -> int:
        """当前运行中的 PTY 终端总数。"""
        return sum(1 for session in self._sessions.values() if session.status == "running")

    @property
    def is_draining(self) -> bool:
        """PTY 管理器或关联的 LifespanCoordinator 是否已进入停机排水状态。"""
        return self._closing or (self._lifespan is not None and self._lifespan.is_draining)

    def _assert_accepting(self) -> None:
        if self._closing:
            raise ServerDrainingError()
        if self._lifespan is not None:
            self._lifespan.assert_accepting()

    async def _resolve_worktree_root(self, worktree_id: str, worktree_path: str | Path | None) -> Path:
        if worktree_path is not None:
            return Path(worktree_path)
        if self._worktree_repo is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        row = await self._worktree_repo.get(worktree_id)
        if row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        return Path(row.path)

    def _reserve_capacity(self, worktree_id: str) -> None:
        running_total = self.active_count + self._pending_total
        if running_total >= self._config.max_total_terminals:
            raise PtyLimitReachedError(
                f"Global active terminal limit reached ({self._config.max_total_terminals}).",
                details={"max_total_terminals": self._config.max_total_terminals},
            )
        running_wt = sum(
            1 for sess in self._sessions.values() if sess.worktree_id == worktree_id and sess.status == "running"
        ) + self._pending_by_worktree.get(worktree_id, 0)
        if running_wt >= self._config.max_terminals_per_worktree:
            raise PtyLimitReachedError(
                f"Worktree '{worktree_id}' active terminal limit reached ({self._config.max_terminals_per_worktree}).",
                details={
                    "worktree_id": worktree_id,
                    "max_terminals_per_worktree": self._config.max_terminals_per_worktree,
                },
            )
        self._pending_total += 1
        self._pending_by_worktree[worktree_id] = self._pending_by_worktree.get(worktree_id, 0) + 1

    def _release_capacity(self, worktree_id: str) -> None:
        self._pending_total = max(0, self._pending_total - 1)
        remaining = self._pending_by_worktree.get(worktree_id, 0) - 1
        if remaining > 0:
            self._pending_by_worktree[worktree_id] = remaining
        else:
            self._pending_by_worktree.pop(worktree_id, None)

    def _prune_exited_sessions(self) -> None:
        exited = [sess for sess in self._sessions.values() if sess.status == "exited"]
        overflow = len(exited) - _MAX_EXITED_SESSIONS
        if overflow <= 0:
            return
        exited.sort(key=lambda sess: sess.exited_at or sess.created_at)
        for sess in exited[:overflow]:
            self._sessions.pop(sess.id, None)

    def _emit_global_event(
        self,
        op: Literal["created", "updated", "deleted"],
        session: PtySession,
        *,
        extra: Mapping[str, JsonValue] | None = None,
    ) -> None:
        if self._realtime_hub is None or self._realtime_hub.is_closed:
            return
        payload: dict[str, JsonValue] = {
            "worktree_id": session.worktree_id,
            "status": session.status,
            "pid": session.pid,
            "cols": session.cols,
            "rows": session.rows,
            "exit_code": session.exit_code,
        }
        if extra is not None:
            payload.update(extra)
        self._realtime_hub.publish_global(
            "terminal",
            session.id,
            op,
            scope={"worktree_id": session.worktree_id},
            payload=payload,
        )

    def _handle_session_exited(self, session: PtySession) -> None:
        self._emit_global_event("updated", session)
        self._prune_exited_sessions()

    async def create_terminal(
        self,
        worktree_id: str,
        *,
        cwd: str | None = None,
        worktree_path: str | Path | None = None,
        cols: int | None = None,
        rows: int | None = None,
        shell: str | None = None,
        args: Sequence[str] | None = None,
        title: str | None = None,
        env: Mapping[str, str] | None = None,
    ) -> TerminalSnapshot:
        """在指定 Worktree 下创建并启动真实 POSIX PTY 终端（经严格 realpath 与凭据过滤）。"""
        self._assert_accepting()

        eff_cols = self._config.default_cols if cols is None else cols
        eff_rows = self._config.default_rows if rows is None else rows
        if not (MIN_COLS <= eff_cols <= MAX_COLS):
            raise PtyError(f"cols must be between {MIN_COLS} and {MAX_COLS}", details={"cols": eff_cols})
        if not (MIN_ROWS <= eff_rows <= MAX_ROWS):
            raise PtyError(f"rows must be between {MIN_ROWS} and {MAX_ROWS}", details={"rows": eff_rows})

        self._reserve_capacity(worktree_id)
        try:
            worktree_root = await self._resolve_worktree_root(worktree_id, worktree_path)
            resolved_cwd = await asyncio.to_thread(validate_cwd_sync, worktree_root, cwd)
            resolved_shell = await asyncio.to_thread(resolve_shell_sync, shell, self._config.default_shell)
            argv = build_shell_argv(resolved_shell, args, login_shell=self._config.login_shell)

            sanitized_env = self._credential_filter.sanitize_env(
                overrides=env,
                cwd=str(resolved_cwd),
                term=self._config.term_env,
            )
            self._assert_accepting()

            session = await self._spawn_pty_session(
                worktree_id=worktree_id,
                cwd=str(resolved_cwd),
                shell=resolved_shell,
                argv=argv,
                title=(title.strip() if title and title.strip() else os.path.basename(resolved_shell)),
                cols=eff_cols,
                rows=eff_rows,
                env=sanitized_env,
            )
            self._sessions[session.id] = session
        finally:
            self._release_capacity(worktree_id)
        self._emit_global_event("created", session)
        return await session.snapshot()

    async def _spawn_subprocess_shielded(
        self,
        argv: Sequence[str],
        slave_fd: int,
        cwd: str,
        env: Mapping[str, str],
    ) -> asyncio.subprocess.Process:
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

    async def _register_with_lifespan(self, session: PtySession) -> None:
        if self._lifespan is None:
            return
        try:
            unregister = self._lifespan.registry.register_pty_group(
                session.id,
                on_graceful_stop=session.terminate_gracefully,
                on_force_kill=session.force_kill,
            )
        except ServerDrainingError:
            await session.terminate_gracefully()
            raise
        session.bind_lifespan_unregister(unregister)

    async def _cleanup_failed_spawn(
        self,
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
        if proc is not None and proc.returncode is None:
            with contextlib.suppress(OSError):
                os.killpg(proc.pid, signal.SIGKILL)
            with contextlib.suppress(OSError, asyncio.CancelledError):
                await proc.wait()

    async def _spawn_pty_session(
        self,
        *,
        worktree_id: str,
        cwd: str,
        shell: str,
        argv: Sequence[str],
        title: str,
        cols: int,
        rows: int,
        env: Mapping[str, str],
    ) -> PtySession:
        master_fd: int | None = None
        slave_fd: int | None = None
        proc: asyncio.subprocess.Process | None = None
        try:
            master_fd, slave_fd = pty.openpty()
            configure_pty_termios(slave_fd, cols, rows)
            os.set_blocking(master_fd, False)

            proc = await self._spawn_subprocess_shielded(argv, slave_fd, cwd, env)
            os.close(slave_fd)
            slave_fd = None

            terminal_id = generate_id(ID_PREFIX_TERMINAL)
            session = PtySession(
                terminal_id=terminal_id,
                worktree_id=worktree_id,
                cwd=cwd,
                shell=shell,
                title=title,
                cols=cols,
                rows=rows,
                master_fd=master_fd,
                proc=proc,
                config=self._config,
                created_at=format_utc_iso(self._clock()),
                clock=self._clock,
                on_exit=self._handle_session_exited,
            )
            master_fd = None
            await self._register_with_lifespan(session)
            log.info(
                "已启动 PTY 终端",
                event_name="workspace_pty_started",
                terminal_id=terminal_id,
                worktree_id=worktree_id,
                pid=proc.pid,
                shell=shell,
            )
        except BaseException:
            await self._cleanup_failed_spawn(slave_fd, master_fd, proc)
            raise
        else:
            return session

    def get_session(self, terminal_id: str) -> PtySession:
        """按终端 ID 获取内存中的 PtySession，不存在时抛出 404 ResourceNotFoundError。"""
        session = self._sessions.get(terminal_id)
        if session is None:
            raise ResourceNotFoundError(entity="terminal", entity_id=terminal_id)
        return session

    async def get_terminal(self, terminal_id: str) -> TerminalSnapshot:
        """查询单个 PTY 终端快照（含实时活跃前台子进程元数据）。"""
        return await self.get_session(terminal_id).snapshot()

    async def list_terminals(
        self,
        worktree_id: str,
        *,
        include_exited: bool = False,
    ) -> list[TerminalSnapshot]:
        """列举指定 Worktree 下的 PTY 终端列表及活跃子进程元数据。"""
        if self._worktree_repo is not None:
            row = await self._worktree_repo.get(worktree_id)
            if row is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)

        matching = [
            session
            for session in self._sessions.values()
            if session.worktree_id == worktree_id and (include_exited or session.status == "running")
        ]
        matching.sort(key=lambda sess: (sess.created_at, sess.id))
        if not matching:
            return []
        return list(await asyncio.gather(*(session.snapshot() for session in matching)))

    async def resize_terminal(self, terminal_id: str, *, cols: int, rows: int) -> TerminalSnapshot:
        """调整指定 PTY 终端尺寸并返回最新快照。"""
        session = self.get_session(terminal_id)
        await session.resize(cols, rows)
        return await session.snapshot()

    async def send_signal(self, terminal_id: str, signal_name: str) -> tuple[TerminalSignalName, TerminalSnapshot]:
        """向指定 PTY 终端发送 POSIX 信号并返回规范信号名与最新快照。"""
        session = self.get_session(terminal_id)
        delivered = await session.send_signal(signal_name)
        return delivered, await session.snapshot()

    async def delete_terminal(self, terminal_id: str) -> TerminalSnapshot:
        """优雅终止（SIGHUP -> SIGTERM -> SIGKILL）指定 PTY 进程组并从管理器移除。"""
        session = self.get_session(terminal_id)
        await session.terminate_gracefully()
        self._sessions.pop(terminal_id, None)
        self._emit_global_event("deleted", session)
        return await session.snapshot()

    async def sleep_worktree(self, worktree_id: str) -> int:
        """在 Worktree 休眠时优雅终止其名下全部 PTY 进程组并返回回收数量。"""
        targets = [session for session in list(self._sessions.values()) if session.worktree_id == worktree_id]
        if not targets:
            return 0
        await asyncio.gather(*(session.terminate_gracefully() for session in targets))
        for session in targets:
            self._sessions.pop(session.id, None)
            self._emit_global_event("deleted", session)
        return len(targets)

    def get_worktree_root_pids(self, worktree_id: str) -> list[tuple[str | None, int]]:
        """返回指定 Worktree 当前运行中 PTY 终端的 `(terminal_id, shell_pid)` 列表，供端口发现使用。"""
        return [
            (session.id, session.pid)
            for session in self._sessions.values()
            if session.worktree_id == worktree_id and session.status == "running"
        ]

    async def close(self) -> None:
        """幂等关闭全部活跃 PTY 终端进程组并确保零泄漏任务与文件描述符。"""
        self._closing = True
        sessions = list(self._sessions.values())
        self._sessions.clear()
        if sessions:
            await asyncio.gather(*(session.terminate_gracefully() for session in sessions), return_exceptions=True)

    async def __aenter__(self) -> PtyManager:
        return self

    async def __aexit__(
        self,
        _exc_type: type[BaseException] | None,
        _exc_val: BaseException | None,
        _exc_tb: object,
    ) -> None:
        await self.close()


__all__ = ["PtyManager"]
