# pyright: strict
"""4 级 PGID 租约（Lease）防端口与僵尸进程泄漏管理器（RFC-1D §1.3）。

租约等级与自动回收时机：
- `run`（默认）：本次 Agent Run 到达任意终态时立即按 PGID 回收并释放端口；
- `session`：伴随整个对话持续使用，对话被归档/删除或用户关闭终端时回收；
- `acceptance`：绑定验收 Item / PR，工作项结单/取消、对话归档/删除或空闲超过 2h TTL 时自动回收；
- `manual`：用户显式要求长期保留，仅在显式 `cleanup` 或应用停机时回收。

安全清场铁律：
- 严格按 `terminal_id -> pgid` 执行 `os.killpg`（先 `SIGTERM`，等待宽限期后补 `SIGKILL`），**严禁 `pkill`/`killall`**；
- 强制保护宿主进程自身 PID/PGID，严禁误杀；
- 每次清场校验进程组是否彻底退出并输出结构化 `ProcessStopVerdict`，活进程残留显式告警；
- 回收成功后向会话流广播 `workbench.command(action="cleanup_lease")` 并写入安静的 `system.notice` 清场回执。
"""

from __future__ import annotations

import asyncio
import contextlib
import errno
import os
import signal
import sys
import time
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Final, Literal, Protocol
from uuid import uuid4

import psutil
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.workspace.pty import PtyManager
from ello.services.workspace.pty.process_tree import (
    collect_session_pgids_sync,
    has_live_session_members_sync,
    terminate_process_tree_win_sync,
    wait_session_gone_sync,
)
from ello_agent.session import SystemNoticeData

from ._win_job import WindowsJobObject
from .errors import WorkbenchScopeForbiddenError


class SessionNoticeJournalPort(Protocol):
    """写入会话 `system.notice` 清场回执的最小协议接口（避免与 `services.runs` 产生循环依赖）。"""

    async def append_notice(
        self,
        session_id: str,
        data: SystemNoticeData,
        *,
        run_id: str | None = None,
    ) -> object: ...


type LeaseLevel = Literal["run", "session", "acceptance", "manual"]
type StopSignalUsed = Literal["none", "SIGTERM", "SIGKILL"]

DEFAULT_ACCEPTANCE_TTL_SECONDS: Final[float] = 7200.0
DEFAULT_SIGTERM_GRACE_SECONDS: Final[float] = 3.0
DEFAULT_SIGKILL_WAIT_SECONDS: Final[float] = 1.0
DEFAULT_SWEEP_INTERVAL_SECONDS: Final[float] = 60.0


def _utc_now_iso() -> str:
    return datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class ProcessStopVerdict(BaseModel):
    """单个托管 PTY 进程组按 PGID 精准停止后的核验裁决。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    terminal_id: str = Field(min_length=1)
    name: str = ""
    pgid: int = Field(ge=1)
    stopped: bool
    signal_used: StopSignalUsed = "none"
    still_alive_pids: tuple[int, ...] = ()
    released_ports: tuple[int, ...] = ()
    error: str | None = None


class LeaseTerminalView(BaseModel):
    """单条租约名下托管终端的只读快照。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    terminal_id: str
    name: str
    pgid: int
    ports: tuple[int, ...] = ()
    status: Literal["running", "exited", "unknown"] = "unknown"


class WorkbenchLeaseView(BaseModel):
    """对外暴露的单个工作台资源租约快照。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    lease_id: str
    level: LeaseLevel
    bot_id: str
    session_id: str
    run_id: str | None = None
    worktree_id: str | None = None
    item_id: str | None = None
    terminals: tuple[LeaseTerminalView, ...] = ()
    browser_tab_ids: tuple[str, ...] = ()
    tab_ids: tuple[str, ...] = ()
    ttl_seconds: float | None = None
    created_at: str
    released: bool = False


class LeaseCleanupReport(BaseModel):
    """单次租约清场的聚合报告（含每个进程的 `stop_verdict` 与已释放端口）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    lease_ids: tuple[str, ...] = ()
    reason: str
    stopped_count: int = 0
    failed_count: int = 0
    released_ports: tuple[int, ...] = ()
    verdicts: tuple[ProcessStopVerdict, ...] = ()
    receipt_text: str = ""


def _empty_int_set() -> set[int]:
    return set()


def _empty_terminal_map() -> dict[str, _TrackedTerminal]:
    return {}


def _empty_str_list() -> list[str]:
    return []


@dataclass(slots=True)
class _TrackedTerminal:
    terminal_id: str
    pgid: int
    name: str
    ports: set[int] = field(default_factory=_empty_int_set)
    job_object: WindowsJobObject | None = None


@dataclass(slots=True)
class _LeaseRecord:
    lease_id: str
    level: LeaseLevel
    bot_id: str
    session_id: str
    harness: HarnessId
    run_id: str | None = None
    worktree_id: str | None = None
    item_id: str | None = None
    terminals: dict[str, _TrackedTerminal] = field(default_factory=_empty_terminal_map)
    browser_tab_ids: list[str] = field(default_factory=_empty_str_list)
    tab_ids: list[str] = field(default_factory=_empty_str_list)
    created_at: str = field(default_factory=_utc_now_iso)
    last_active_mono: float = field(default_factory=time.monotonic)
    ttl_seconds: float | None = None
    released: bool = False


def _find_live_win_tree_pids_sync(root_pid: int, extra_pids: Sequence[int] = ()) -> list[int]:
    """扫描 Windows 下以 `root_pid` 为根的进程树（及 Job 已登记 PID 的后代）中仍存活的 PID。"""
    own_pid = os.getpid()
    seeds: set[int] = {pid for pid in (root_pid, *extra_pids) if pid > 1 and pid != own_pid}
    alive: set[int] = set()
    for seed in seeds:
        try:
            proc = psutil.Process(seed)
            if proc.status() == psutil.STATUS_ZOMBIE:
                continue
            alive.add(proc.pid)
            for child in proc.children(recursive=True):
                if child.pid <= 1 or child.pid == own_pid:
                    continue
                with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
                    if child.status() != psutil.STATUS_ZOMBIE:
                        alive.add(child.pid)
        except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            continue
    return sorted(alive)


def _bind_win_job_object_sync(job: WindowsJobObject | None, root_pid: int) -> WindowsJobObject | None:
    """在 Windows 下为受管进程及其现有子进程创建并绑定 `KILL_ON_JOB_CLOSE` Job Object。"""
    if sys.platform != "win32":
        return None
    active_job = job if (job is not None and job.is_open) else WindowsJobObject.create()
    if active_job is None:
        return None
    for pid in _find_live_win_tree_pids_sync(root_pid):
        active_job.assign_pid(pid)
    return active_job


def _find_live_pgid_pids_sync(pgid: int) -> list[int]:
    """扫描指定进程组 `pgid`（Windows 为进程树 `root_pid`）内仍存活的非僵尸进程 PID。"""
    if sys.platform == "win32":
        return _find_live_win_tree_pids_sync(pgid)

    own_pid = os.getpid()
    own_pgid = os.getpgrp()
    if pgid <= 1 or pgid in (own_pid, own_pgid):
        return []
    alive: list[int] = []
    # 先快速探活进程组自身，若内核返回 ESRCH 则确定已无成员
    try:
        os.killpg(pgid, 0)
    except ProcessLookupError:
        return []
    except PermissionError:
        pass
    except OSError:
        return []

    for proc in psutil.process_iter():
        try:
            pid = proc.pid
            if pid <= 1 or pid == own_pid:
                continue
            if os.getpgid(pid) == pgid and proc.status() != psutil.STATUS_ZOMBIE:
                alive.append(pid)
        except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError):
            continue
    return sorted(alive)


def _pgid_group_alive_sync(pgid: int) -> bool:
    """判断进程组（Windows 下为进程树）是否仍存在存活成员。"""
    if sys.platform == "win32":
        return bool(_find_live_win_tree_pids_sync(pgid))
    if _find_live_pgid_pids_sync(pgid):
        return True
    try:
        os.killpg(pgid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    except OSError:
        return False
    # 某些平台僵死组长在 wait 之前 killpg(0) 仍成功，需以非僵尸 PID 列表为准
    return bool(_find_live_pgid_pids_sync(pgid))


def _signal_pgid_safe_sync(pgid: int, sig: signal.Signals) -> bool:
    """向单个合法 POSIX 进程组发送信号，严格保护宿主机自身进程组。返回是否发送成功（非 ESRCH）。"""
    if sys.platform == "win32":
        return False
    own_pid = os.getpid()
    own_pgid = os.getpgrp()
    if pgid <= 1 or pgid in (own_pid, own_pgid):
        raise ValueError(f"Refused to signal protected PGID {pgid}")
    try:
        os.killpg(pgid, sig)
    except ProcessLookupError:
        return False
    except OSError as exc:
        if exc.errno == errno.ESRCH:
            return False
        raise
    else:
        return True


def _collect_live_pgids_for_root(pgid: int) -> list[int]:
    pgids = collect_session_pgids_sync(pgid, pgid, None)
    if pgid not in pgids and _pgid_group_alive_sync(pgid):
        pgids.append(pgid)
    return pgids


def _wait_pgid_gone_sync(pgid: int, timeout_sec: float) -> bool:
    deadline = time.monotonic() + max(0.05, timeout_sec)
    while time.monotonic() < deadline:
        if not has_live_session_members_sync(pgid) and not _pgid_group_alive_sync(pgid):
            return True
        time.sleep(min(0.05, max(0.01, deadline - time.monotonic())))
    return not has_live_session_members_sync(pgid) and not _pgid_group_alive_sync(pgid)


def _wait_win_pids_gone_sync(root_pid: int, tracked_pids: Sequence[int], timeout_sec: float) -> bool:
    deadline = time.monotonic() + max(0.05, timeout_sec)
    while True:
        if not _find_live_win_tree_pids_sync(root_pid, tracked_pids):
            return True
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False
        time.sleep(min(0.05, max(0.01, remaining)))


def _execute_win_tree_termination_sync(
    *,
    pgid: int,
    initial_alive: Sequence[int],
    tracked_pids: Sequence[int],
    sigterm_grace_sec: float,
    sigkill_wait_sec: float,
    job_object: WindowsJobObject | None,
) -> StopSignalUsed:
    """执行 Windows 进程树两阶段停机：优雅终止 -> `TerminateJobObject` + `psutil`/`taskkill /T /F`。"""
    signal_used: StopSignalUsed = "none"
    for pid in reversed(initial_alive):
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
            psutil.Process(pid).terminate()
            signal_used = "SIGTERM"

    if _wait_win_pids_gone_sync(pgid, tracked_pids, sigterm_grace_sec):
        if job_object is not None:
            job_object.close()
        return signal_used

    signal_used = "SIGKILL"
    if job_object is not None:
        job_object.terminate_and_close(exit_code=1)

    for pid in _find_live_win_tree_pids_sync(pgid, tracked_pids):
        terminate_process_tree_win_sync(pid, force=True, grace_sec=0.15)
    _wait_win_pids_gone_sync(pgid, tracked_pids, max(0.1, sigkill_wait_sec))
    return signal_used


def _terminate_pid_tree_win_sync(
    *,
    terminal_id: str,
    pgid: int,
    name: str,
    sorted_ports: tuple[int, ...],
    sigterm_grace_sec: float,
    sigkill_wait_sec: float,
    job_object: WindowsJobObject | None,
) -> ProcessStopVerdict:
    """Windows 4 级租约进程树清场：优雅终止 -> `TerminateJobObject` -> `psutil`/`taskkill /T /F` 兜底。"""
    if pgid <= 1 or pgid == os.getpid():
        if job_object is not None:
            job_object.close()
        return ProcessStopVerdict(
            terminal_id=terminal_id,
            name=name,
            pgid=max(1, pgid),
            stopped=False,
            signal_used="none",
            released_ports=(),
            error=f"Refused to signal protected host PID {pgid}.",
        )

    tracked_pids: set[int] = set(job_object.assigned_pids) if job_object is not None else set()
    initial_alive = _find_live_win_tree_pids_sync(pgid, tuple(tracked_pids))
    tracked_pids.update(initial_alive)
    if not initial_alive:
        if job_object is not None:
            job_object.close()
        return ProcessStopVerdict(
            terminal_id=terminal_id,
            name=name,
            pgid=pgid,
            stopped=True,
            signal_used="none",
            released_ports=sorted_ports,
        )

    tracked_tuple = tuple(tracked_pids)
    signal_used: StopSignalUsed = "none"
    err_msg: str | None = None
    try:
        signal_used = _execute_win_tree_termination_sync(
            pgid=pgid,
            initial_alive=initial_alive,
            tracked_pids=tracked_tuple,
            sigterm_grace_sec=sigterm_grace_sec,
            sigkill_wait_sec=sigkill_wait_sec,
            job_object=job_object,
        )
    except OSError as exc:
        if job_object is not None:
            job_object.close()
        err_msg = str(exc)

    still_alive = _find_live_win_tree_pids_sync(pgid, tracked_tuple)
    if err_msg is None and still_alive:
        err_msg = f"Process tree {pgid} still has live PIDs after termination: {still_alive}"
    return ProcessStopVerdict(
        terminal_id=terminal_id,
        name=name,
        pgid=pgid,
        stopped=not still_alive,
        signal_used=signal_used,
        still_alive_pids=tuple(still_alive),
        released_ports=sorted_ports if not still_alive else (),
        error=err_msg,
    )


def terminate_pgid_sync(
    *,
    terminal_id: str,
    pgid: int,
    name: str = "",
    ports: Sequence[int] = (),
    sigterm_grace_sec: float = DEFAULT_SIGTERM_GRACE_SECONDS,
    sigkill_wait_sec: float = DEFAULT_SIGKILL_WAIT_SECONDS,
    job_object: WindowsJobObject | None = None,
) -> ProcessStopVerdict:
    """严格按 `pgid` 执行跨平台进程组/进程树清场并核验退出裁决（POSIX `killpg` / Windows Job Object）。"""
    sorted_ports = tuple(sorted({p for p in ports if p > 0}))
    if sys.platform == "win32":
        return _terminate_pid_tree_win_sync(
            terminal_id=terminal_id,
            pgid=pgid,
            name=name,
            sorted_ports=sorted_ports,
            sigterm_grace_sec=sigterm_grace_sec,
            sigkill_wait_sec=sigkill_wait_sec,
            job_object=job_object,
        )

    own_pid = os.getpid()
    own_pgid = os.getpgrp()
    if pgid <= 1 or pgid in (own_pid, own_pgid):
        return ProcessStopVerdict(
            terminal_id=terminal_id,
            name=name,
            pgid=max(1, pgid),
            stopped=False,
            signal_used="none",
            released_ports=(),
            error=f"Refused to signal protected host PGID {pgid}.",
        )

    target_pgids = _collect_live_pgids_for_root(pgid)
    if not target_pgids and not has_live_session_members_sync(pgid):
        return ProcessStopVerdict(
            terminal_id=terminal_id,
            name=name,
            pgid=pgid,
            stopped=True,
            signal_used="none",
            released_ports=sorted_ports,
        )

    signal_used: StopSignalUsed = "none"
    try:
        if any(_signal_pgid_safe_sync(gid, signal.SIGTERM) for gid in target_pgids):
            signal_used = "SIGTERM"
        if _wait_pgid_gone_sync(pgid, sigterm_grace_sec):
            return ProcessStopVerdict(
                terminal_id=terminal_id,
                name=name,
                pgid=pgid,
                stopped=True,
                signal_used=signal_used,
                released_ports=sorted_ports,
            )

        for gid in _collect_live_pgids_for_root(pgid):
            _signal_pgid_safe_sync(gid, signal.SIGKILL)
        signal_used = "SIGKILL"
        wait_session_gone_sync(pgid, max(0.1, sigkill_wait_sec))
    except OSError as exc:
        still_alive = _find_live_pgid_pids_sync(pgid)
        return ProcessStopVerdict(
            terminal_id=terminal_id,
            name=name,
            pgid=pgid,
            stopped=not still_alive,
            signal_used=signal_used,
            still_alive_pids=tuple(still_alive),
            released_ports=sorted_ports if not still_alive else (),
            error=str(exc),
        )

    still_alive = _find_live_pgid_pids_sync(pgid)
    return ProcessStopVerdict(
        terminal_id=terminal_id,
        name=name,
        pgid=pgid,
        stopped=not still_alive,
        signal_used=signal_used,
        still_alive_pids=tuple(still_alive),
        released_ports=sorted_ports if not still_alive else (),
        error=(f"Process group {pgid} still has live PIDs after SIGKILL: {still_alive}" if still_alive else None),
    )


class WorkbenchLeaseManager:
    """4 级 PGID 租约管理器：按 `run/session/acceptance/manual` 托管临时进程、TTL 回收与清场回执。"""

    def __init__(
        self,
        *,
        pty_manager: PtyManager | None = None,
        realtime_hub: RealtimeHub | None = None,
        session_journal: SessionNoticeJournalPort | None = None,
        acceptance_ttl_seconds: float = DEFAULT_ACCEPTANCE_TTL_SECONDS,
        sigterm_grace_seconds: float = DEFAULT_SIGTERM_GRACE_SECONDS,
        sigkill_wait_seconds: float = DEFAULT_SIGKILL_WAIT_SECONDS,
        sweep_interval_seconds: float = DEFAULT_SWEEP_INTERVAL_SECONDS,
        monotonic: Callable[[], float] = time.monotonic,
    ) -> None:
        self._pty = pty_manager
        self._hub = realtime_hub
        self._journal = session_journal
        self._acceptance_ttl = acceptance_ttl_seconds
        self._sigterm_grace = sigterm_grace_seconds
        self._sigkill_wait = sigkill_wait_seconds
        self._sweep_interval = sweep_interval_seconds
        self._monotonic = monotonic

        self._leases: dict[str, _LeaseRecord] = {}
        self._lock = asyncio.Lock()
        self._win_job_bind_locks: dict[tuple[str, str], asyncio.Lock] = {}
        self._sweeper_task: asyncio.Task[None] | None = None
        self._closed = False

    def start_sweeper(self) -> None:
        """启动 `acceptance` 租约 2h 空闲 TTL 后台巡检任务（幂等）。"""
        if self._closed or (self._sweeper_task is not None and not self._sweeper_task.done()):
            return
        self._sweeper_task = asyncio.create_task(self._sweep_loop(), name="workbench-lease-ttl-sweeper")

    async def _sweep_loop(self) -> None:
        try:
            while not self._closed:
                await asyncio.sleep(self._sweep_interval)
                await self.reclaim_expired_acceptance()
        except asyncio.CancelledError:
            return

    async def close(self) -> None:
        """停机清场：停止后台 TTL 巡检并回收全部尚未释放的托管进程组。"""
        self._closed = True
        task = self._sweeper_task
        self._sweeper_task = None
        if task is not None and not task.done():
            task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await task
        await self.reclaim_all(reason="server_shutdown", emit_receipt=False)

    async def create_or_reuse_lease(
        self,
        *,
        level: LeaseLevel,
        bot_id: str,
        session_id: str,
        harness: HarnessId = "native",
        run_id: str | None = None,
        worktree_id: str | None = None,
        item_id: str | None = None,
        lease_id: str | None = None,
        ttl_seconds: float | None = None,
    ) -> WorkbenchLeaseView:
        """创建新租约或复用已归属同一 `(bot_id, session_id)` 的活跃租约。"""
        async with self._lock:
            if lease_id is not None:
                existing = self._leases.get(lease_id)
                if existing is not None and not existing.released:
                    if existing.bot_id != bot_id or existing.session_id != session_id:
                        raise WorkbenchScopeForbiddenError(
                            f"Lease '{lease_id}' belongs to another bot/session scope.",
                            details={"lease_id": lease_id},
                        )
                    existing.last_active_mono = self._monotonic()
                    return self._to_view(existing)

            effective_ttl = ttl_seconds
            if effective_ttl is None and level == "acceptance":
                effective_ttl = self._acceptance_ttl
            new_id = lease_id or f"lease_{uuid4().hex[:12]}"
            record = _LeaseRecord(
                lease_id=new_id,
                level=level,
                bot_id=bot_id,
                session_id=session_id,
                harness=harness,
                run_id=run_id,
                worktree_id=worktree_id,
                item_id=item_id,
                last_active_mono=self._monotonic(),
                ttl_seconds=effective_ttl,
            )
            self._leases[new_id] = record
            return self._to_view(record)

    def _upsert_tracked_terminal_locked(
        self,
        record: _LeaseRecord,
        *,
        terminal_id: str,
        pgid: int,
        name: str,
        ports: Sequence[int],
        tab_id: str | None,
    ) -> WindowsJobObject | None:
        tracked = record.terminals.get(terminal_id)
        if tracked is None:
            tracked = _TrackedTerminal(
                terminal_id=terminal_id,
                pgid=pgid,
                name=name or terminal_id,
                ports={p for p in ports if p > 0},
            )
            record.terminals[terminal_id] = tracked
        else:
            tracked.pgid = pgid
            if name:
                tracked.name = name
            tracked.ports.update(p for p in ports if p > 0)
        if tab_id and tab_id not in record.tab_ids:
            record.tab_ids.append(tab_id)
        record.last_active_mono = self._monotonic()
        return tracked.job_object

    async def attach_terminal(
        self,
        lease_id: str,
        *,
        terminal_id: str,
        pgid: int,
        name: str = "",
        ports: Sequence[int] = (),
        tab_id: str | None = None,
    ) -> WorkbenchLeaseView:
        """将已启动的 PTY 终端与精确 PGID 绑定到指定租约（Windows Job Object 挂载在锁外同终端单飞执行）。"""
        bind_key = (lease_id, terminal_id)
        async with self._lock:
            record = self._leases.get(lease_id)
            if record is None or record.released:
                raise ResourceNotFoundError(entity="workbench_lease", entity_id=lease_id)
            self._upsert_tracked_terminal_locked(
                record,
                terminal_id=terminal_id,
                pgid=pgid,
                name=name,
                ports=ports,
                tab_id=tab_id,
            )
            if sys.platform != "win32":
                return self._to_view(record)
            bind_lock = self._win_job_bind_locks.setdefault(bind_key, asyncio.Lock())

        # 按 `(lease_id, terminal_id)` 单飞并在全局锁外工作线程执行 psutil 进程树扫描与 Job 挂载，
        # 既不阻塞其他租约操作，又防止并发为同一存活 PID 重复创建多份 KILL_ON_JOB_CLOSE Job Object
        async with bind_lock:
            async with self._lock:
                record = self._leases.get(lease_id)
                if record is None or record.released:
                    raise ResourceNotFoundError(entity="workbench_lease", entity_id=lease_id)
                tracked = record.terminals.get(terminal_id)
                existing_job = tracked.job_object if tracked is not None else None

            bound_job = await asyncio.to_thread(_bind_win_job_object_sync, existing_job, pgid)
            async with self._lock:
                return self._commit_bound_win_job_locked(
                    lease_id=lease_id,
                    terminal_id=terminal_id,
                    existing_job=existing_job,
                    bound_job=bound_job,
                )

    def _commit_bound_win_job_locked(
        self,
        *,
        lease_id: str,
        terminal_id: str,
        existing_job: WindowsJobObject | None,
        bound_job: WindowsJobObject | None,
    ) -> WorkbenchLeaseView:
        record = self._leases.get(lease_id)
        if record is None or record.released:
            if bound_job is not None and bound_job is not existing_job:
                bound_job.close_without_kill()
            self._win_job_bind_locks.pop((lease_id, terminal_id), None)
            raise ResourceNotFoundError(entity="workbench_lease", entity_id=lease_id)
        tracked = record.terminals.get(terminal_id)
        if tracked is None:
            if bound_job is not None and bound_job is not existing_job:
                bound_job.close_without_kill()
            return self._to_view(record)
        if tracked.job_object is None or tracked.job_object is existing_job:
            tracked.job_object = bound_job
        elif bound_job is not None and bound_job is not tracked.job_object:
            # 并发 attach 已绑定了另一份有效 Job Object，必须先清零 KILL_ON_JOB_CLOSE 再关句柄，严禁误杀存活进程
            bound_job.close_without_kill()
        record.last_active_mono = self._monotonic()
        return self._to_view(record)

    async def attach_browser_tab(
        self,
        lease_id: str,
        *,
        browser_tab_id: str | None = None,
        tab_id: str | None = None,
    ) -> WorkbenchLeaseView:
        """将关联的内置浏览器标签绑定到指定租约，清场时同步关闭。"""
        async with self._lock:
            record = self._leases.get(lease_id)
            if record is None or record.released:
                raise ResourceNotFoundError(entity="workbench_lease", entity_id=lease_id)
            if browser_tab_id and browser_tab_id not in record.browser_tab_ids:
                record.browser_tab_ids.append(browser_tab_id)
            if tab_id and tab_id not in record.tab_ids:
                record.tab_ids.append(tab_id)
            record.last_active_mono = self._monotonic()
            return self._to_view(record)

    async def touch_lease(self, lease_id: str) -> None:
        """刷新租约活跃时间戳（延长 `acceptance` 租约空闲 TTL 计时）。"""
        async with self._lock:
            record = self._leases.get(lease_id)
            if record is not None and not record.released:
                record.last_active_mono = self._monotonic()

    async def list_leases(
        self,
        *,
        bot_id: str | None = None,
        session_id: str | None = None,
        include_released: bool = False,
    ) -> list[WorkbenchLeaseView]:
        """按可选 `(bot_id, session_id)` 过滤列举租约快照。"""
        async with self._lock:
            items: list[WorkbenchLeaseView] = []
            for record in self._leases.values():
                if not include_released and record.released:
                    continue
                if bot_id is not None and record.bot_id != bot_id:
                    continue
                if session_id is not None and record.session_id != session_id:
                    continue
                items.append(self._to_view(record))
            return items

    async def find_reusable_terminal(
        self,
        *,
        bot_id: str,
        session_id: str,
        name: str,
    ) -> tuple[str, str] | None:
        """查找同一 `(bot_id, session_id)` 下同名且仍在运行中的终端 `(lease_id, terminal_id)`。"""
        target_name = name.strip()
        if not target_name:
            return None
        async with self._lock:
            for record in self._leases.values():
                if record.released or record.bot_id != bot_id or record.session_id != session_id:
                    continue
                for tracked in record.terminals.values():
                    if tracked.name != target_name:
                        continue
                    if self._is_terminal_running(tracked.terminal_id, tracked.pgid):
                        return record.lease_id, tracked.terminal_id
        return None

    def _is_terminal_running(self, terminal_id: str, pgid: int) -> bool:
        if self._pty is not None:
            try:
                sess = self._pty.get_session(terminal_id)
            except ResourceNotFoundError:
                return False
            else:
                return sess.status == "running"
        return _pgid_group_alive_sync(pgid)

    def _to_view(self, record: _LeaseRecord) -> WorkbenchLeaseView:
        terms: list[LeaseTerminalView] = []
        for tracked in record.terminals.values():
            status_val: Literal["running", "exited", "unknown"] = "unknown"
            if self._pty is not None:
                try:
                    status_val = self._pty.get_session(tracked.terminal_id).status
                except ResourceNotFoundError:
                    status_val = "exited"
            terms.append(
                LeaseTerminalView(
                    terminal_id=tracked.terminal_id,
                    name=tracked.name,
                    pgid=tracked.pgid,
                    ports=tuple(sorted(tracked.ports)),
                    status=status_val,
                )
            )
        return WorkbenchLeaseView(
            lease_id=record.lease_id,
            level=record.level,
            bot_id=record.bot_id,
            session_id=record.session_id,
            run_id=record.run_id,
            worktree_id=record.worktree_id,
            item_id=record.item_id,
            terminals=tuple(terms),
            browser_tab_ids=tuple(record.browser_tab_ids),
            tab_ids=tuple(record.tab_ids),
            ttl_seconds=record.ttl_seconds,
            created_at=record.created_at,
            released=record.released,
        )

    async def reclaim_lease(
        self,
        lease_id: str,
        *,
        caller_bot_id: str | None = None,
        caller_session_id: str | None = None,
        reason: str = "explicit_cleanup",
        emit_receipt: bool = True,
    ) -> LeaseCleanupReport:
        """按 `lease_id` 精准回收租约下全部 PGID 进程组并关闭关联标签；跨作用域调用返回 403。"""
        async with self._lock:
            record = self._leases.get(lease_id)
            if record is None:
                raise ResourceNotFoundError(entity="workbench_lease", entity_id=lease_id)
            if caller_bot_id is not None and record.bot_id != caller_bot_id:
                raise WorkbenchScopeForbiddenError(
                    f"Lease '{lease_id}' does not belong to bot '{caller_bot_id}'.",
                    details={"lease_id": lease_id, "caller_bot_id": caller_bot_id},
                )
            if caller_session_id is not None and record.session_id != caller_session_id:
                raise WorkbenchScopeForbiddenError(
                    f"Lease '{lease_id}' does not belong to session '{caller_session_id}'.",
                    details={"lease_id": lease_id, "caller_session_id": caller_session_id},
                )
            if record.released:
                return LeaseCleanupReport(lease_ids=(lease_id,), reason=reason)
            record.released = True

        return await self._reclaim_records([record], reason=reason, emit_receipt=emit_receipt)

    async def reclaim_for_run(self, run_id: str) -> LeaseCleanupReport:
        """Run 终态钩子：立即回收该 `run_id` 下全部 `level == 'run'` 租约。"""
        async with self._lock:
            targets = [
                rec for rec in self._leases.values() if not rec.released and rec.level == "run" and rec.run_id == run_id
            ]
            for rec in targets:
                rec.released = True
        if not targets:
            return LeaseCleanupReport(reason="run_completed")
        return await self._reclaim_records(targets, reason="run_completed", emit_receipt=True)

    async def reclaim_for_session(self, session_id: str, *, reason: str = "session_closed") -> LeaseCleanupReport:
        """会话归档/删除钩子：回收该会话下 `run`/`session`/`acceptance` 租约。"""
        async with self._lock:
            targets = [
                rec
                for rec in self._leases.values()
                if not rec.released and rec.session_id == session_id and rec.level != "manual"
            ]
            for rec in targets:
                rec.released = True
        if not targets:
            return LeaseCleanupReport(reason=reason)
        return await self._reclaim_records(targets, reason=reason, emit_receipt=True)

    async def reclaim_for_item(self, item_id: str, *, reason: str = "item_closed") -> LeaseCleanupReport:
        """工作项结单/取消钩子：回收绑定到该 `item_id` 的全部 `acceptance` 租约。"""
        async with self._lock:
            targets = [
                rec
                for rec in self._leases.values()
                if not rec.released and rec.level == "acceptance" and rec.item_id == item_id
            ]
            for rec in targets:
                rec.released = True
        if not targets:
            return LeaseCleanupReport(reason=reason)
        return await self._reclaim_records(targets, reason=reason, emit_receipt=True)

    async def reclaim_expired_acceptance(self) -> LeaseCleanupReport:
        """定时回收超过 2h 空闲 TTL 的 `acceptance` 租约。"""
        now_mono = self._monotonic()
        async with self._lock:
            targets = [
                rec
                for rec in self._leases.values()
                if not rec.released
                and rec.level == "acceptance"
                and rec.ttl_seconds is not None
                and (now_mono - rec.last_active_mono) >= rec.ttl_seconds
            ]
            for rec in targets:
                rec.released = True
        if not targets:
            return LeaseCleanupReport(reason="acceptance_ttl_expired")
        return await self._reclaim_records(targets, reason="acceptance_ttl_expired", emit_receipt=True)

    async def reclaim_all_owned(
        self,
        *,
        bot_id: str,
        session_id: str,
        reason: str = "explicit_cleanup_all",
    ) -> LeaseCleanupReport:
        """按 `ello space cleanup --all-owned` 回收当前 `(bot_id, session_id)` 名下全部活跃租约。"""
        async with self._lock:
            targets = [
                rec
                for rec in self._leases.values()
                if not rec.released and rec.bot_id == bot_id and rec.session_id == session_id
            ]
            for rec in targets:
                rec.released = True
        if not targets:
            return LeaseCleanupReport(reason=reason)
        return await self._reclaim_records(targets, reason=reason, emit_receipt=True)

    async def reclaim_all(self, *, reason: str = "shutdown", emit_receipt: bool = False) -> LeaseCleanupReport:
        """全量回收所有未释放租约（用于停机安全清场）。"""
        async with self._lock:
            targets = [rec for rec in self._leases.values() if not rec.released]
            for rec in targets:
                rec.released = True
        if not targets:
            return LeaseCleanupReport(reason=reason)
        return await self._reclaim_records(targets, reason=reason, emit_receipt=emit_receipt)

    async def _reclaim_records(
        self,
        records: Sequence[_LeaseRecord],
        *,
        reason: str,
        emit_receipt: bool,
    ) -> LeaseCleanupReport:
        all_verdicts: list[ProcessStopVerdict] = []
        all_ports: set[int] = set()
        lease_ids = tuple(rec.lease_id for rec in records)
        released_set = set(lease_ids)
        for key in [k for k in self._win_job_bind_locks if k[0] in released_set]:
            self._win_job_bind_locks.pop(key, None)

        # 按会话分组汇总清场回执，避免单次回收产生多条碎片通知
        by_session: dict[str, list[tuple[_LeaseRecord, list[ProcessStopVerdict]]]] = {}

        for record in records:
            rec_verdicts: list[ProcessStopVerdict] = []
            for tracked in list(record.terminals.values()):
                verdict = await self._stop_tracked_terminal(tracked)
                rec_verdicts.append(verdict)
                all_verdicts.append(verdict)
                all_ports.update(verdict.released_ports)

            self._emit_cleanup_command(record)
            by_session.setdefault(record.session_id, []).append((record, rec_verdicts))

        receipt_texts: list[str] = []
        if emit_receipt:
            for session_id, session_entries in by_session.items():
                receipt = await self._write_cleanup_receipt(session_id, session_entries, reason=reason)
                if receipt:
                    receipt_texts.append(receipt)

        stopped_count = sum(1 for v in all_verdicts if v.stopped)
        failed_count = sum(1 for v in all_verdicts if not v.stopped)
        log.info(
            "工作台 PGID 租约清场完成",
            event_name="workbench_lease_reclaimed",
            lease_ids=list(lease_ids),
            reason=reason,
            stopped_count=stopped_count,
            failed_count=failed_count,
            released_ports=sorted(all_ports),
        )
        return LeaseCleanupReport(
            lease_ids=lease_ids,
            reason=reason,
            stopped_count=stopped_count,
            failed_count=failed_count,
            released_ports=tuple(sorted(all_ports)),
            verdicts=tuple(all_verdicts),
            receipt_text="\n".join(receipt_texts),
        )

    async def _stop_tracked_terminal(self, tracked: _TrackedTerminal) -> ProcessStopVerdict:
        # 先使用精确 PGID/Job Object 终止并核验裁决，再从 PtyManager 摘除句柄，确保零残留与零泄漏 fd
        job = tracked.job_object
        tracked.job_object = None
        verdict = await asyncio.to_thread(
            terminate_pgid_sync,
            terminal_id=tracked.terminal_id,
            pgid=tracked.pgid,
            name=tracked.name,
            ports=tuple(tracked.ports),
            sigterm_grace_sec=self._sigterm_grace,
            sigkill_wait_sec=self._sigkill_wait,
            job_object=job,
        )
        if self._pty is not None:
            with contextlib.suppress(ResourceNotFoundError, Exception):
                await self._pty.delete_terminal(tracked.terminal_id)
        return verdict

    def _emit_cleanup_command(self, record: _LeaseRecord) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        payload: dict[str, JsonValue] = {
            "command_id": f"cmd_{uuid4().hex[:12]}",
            "action": "cleanup_lease",
            "bot_id": record.bot_id,
            "lease_id": record.lease_id,
        }
        with contextlib.suppress(RuntimeError):
            self._hub.publish_session(
                record.session_id,
                SessionEventType.WORKBENCH_COMMAND,
                harness=record.harness,
                run_id=record.run_id,
                payload=payload,
            )

    async def _write_cleanup_receipt(
        self,
        session_id: str,
        entries: Sequence[tuple[_LeaseRecord, list[ProcessStopVerdict]]],
        *,
        reason: str,
    ) -> str:
        verdicts = [v for _, vs in entries for v in vs]
        if not verdicts:
            return ""
        first_rec = entries[0][0]
        stopped = [v for v in verdicts if v.stopped]
        failed = [v for v in verdicts if not v.stopped]
        names = [v.name or v.terminal_id for v in stopped]
        ports = sorted({p for v in stopped for p in v.released_ports})

        parts: list[str] = []
        if stopped:
            name_str = " / ".join(names[:4]) + (" 等" if len(names) > 4 else "")
            port_str = f"，释放端口 {', '.join(str(p) for p in ports)}" if ports else ""
            parts.append(f"已自动清场：停止 {len(stopped)} 个临时进程（{name_str}）{port_str}")
        if failed:
            stuck = ", ".join(f"{v.name or v.terminal_id}(pgid={v.pgid})" for v in failed)
            parts.append(f"警告：{len(failed)} 个进程未能确认退出（{stuck}），请手动检查")
        receipt_text = "；".join(parts)

        meta: dict[str, JsonValue] = {
            "reason": reason,
            "lease_ids": [rec.lease_id for rec, _ in entries],
            "stopped_count": len(stopped),
            "failed_count": len(failed),
            "released_ports": list(ports),
            "verdicts": [v.model_dump(mode="json") for v in verdicts],
        }
        if self._journal is not None:
            with contextlib.suppress(Exception):
                await self._journal.append_notice(
                    session_id,
                    SystemNoticeData(
                        code="workbench.lease_reclaimed",
                        text=receipt_text,
                        metadata=meta,
                    ),
                    run_id=first_rec.run_id,
                )
        if self._hub is not None and not self._hub.is_closed:
            with contextlib.suppress(RuntimeError):
                self._hub.publish_session(
                    session_id,
                    SessionEventType.SYSTEM_NOTICE,
                    harness=first_rec.harness,
                    run_id=first_rec.run_id,
                    payload={
                        "code": "workbench.lease_reclaimed",
                        "text": receipt_text,
                        "metadata": meta,
                    },
                )
        return receipt_text


__all__ = [
    "DEFAULT_ACCEPTANCE_TTL_SECONDS",
    "DEFAULT_SIGKILL_WAIT_SECONDS",
    "DEFAULT_SIGTERM_GRACE_SECONDS",
    "DEFAULT_SWEEP_INTERVAL_SECONDS",
    "LeaseCleanupReport",
    "LeaseLevel",
    "LeaseTerminalView",
    "ProcessStopVerdict",
    "StopSignalUsed",
    "WorkbenchLeaseManager",
    "WorkbenchLeaseView",
    "terminate_pgid_sync",
]
