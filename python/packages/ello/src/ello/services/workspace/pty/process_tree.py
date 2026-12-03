# pyright: strict
"""PTY 会话进程树探测、活跃前台作业识别与进程组安全信号投递原语。"""

from __future__ import annotations

import contextlib
import os
import signal
import time
from collections.abc import Sequence

import psutil

from ello.services.workspace.pty.models import ForegroundProcessInfo, TerminalProcessMetadata

_MAX_CMDLINE_CHARS = 512


def _format_cmdline(proc: psutil.Process, fallback_name: str) -> str:
    try:
        parts = proc.cmdline()
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return fallback_name
    joined = " ".join(part for part in parts if part).strip()
    if not joined:
        return fallback_name
    return joined[:_MAX_CMDLINE_CHARS] if len(joined) > _MAX_CMDLINE_CHARS else joined


def _read_process_info(proc: psutil.Process) -> ForegroundProcessInfo | None:
    try:
        if proc.status() == psutil.STATUS_ZOMBIE:
            return None
        name = proc.name()
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return None
    return ForegroundProcessInfo(pid=proc.pid, name=name, cmdline=_format_cmdline(proc, name))


def _live_children_sync(shell_pid: int) -> list[psutil.Process] | None:
    try:
        children = psutil.Process(shell_pid).children(recursive=True)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return None
    live: list[psutil.Process] = []
    for child in children:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            if child.status() != psutil.STATUS_ZOMBIE:
                live.append(child)
    return live


def _match_child_by_pgid(fg_pgid: int, live_children: Sequence[psutil.Process]) -> ForegroundProcessInfo | None:
    for child in live_children:
        try:
            if os.getpgid(child.pid) != fg_pgid:
                continue
        except (ProcessLookupError, PermissionError, OSError):
            continue
        info = _read_process_info(child)
        if info is not None:
            return info
    return None


def _find_foreground_info(
    fg_pgid: int | None,
    shell_pgid: int,
    live_children: Sequence[psutil.Process],
) -> ForegroundProcessInfo | None:
    if fg_pgid is not None and fg_pgid != shell_pgid:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            info = _read_process_info(psutil.Process(fg_pgid))
            if info is not None:
                return info
        matched = _match_child_by_pgid(fg_pgid, live_children)
        if matched is not None:
            return matched

    for child in reversed(live_children):
        info = _read_process_info(child)
        if info is not None:
            return info
    return None


def collect_process_metadata_sync(
    shell_pid: int,
    shell_pgid: int,
    fg_pgid: int | None,
) -> TerminalProcessMetadata:
    """在工作线程中采集 PTY Shell 的活跃子进程与前台进程组信息。"""
    live_children = _live_children_sync(shell_pid)
    if live_children is None:
        return TerminalProcessMetadata(
            shell_pid=shell_pid,
            pgid=shell_pgid,
            foreground_pgid=fg_pgid,
            has_active_foreground_process=False,
            active_process_count=0,
            foreground_process=None,
        )

    foreground_info = _find_foreground_info(fg_pgid, shell_pgid, live_children)
    has_active = bool(live_children) or (fg_pgid is not None and fg_pgid != shell_pgid and foreground_info is not None)
    active_count = len(live_children) if live_children else (1 if has_active else 0)
    return TerminalProcessMetadata(
        shell_pid=shell_pid,
        pgid=shell_pgid,
        foreground_pgid=fg_pgid,
        has_active_foreground_process=has_active,
        active_process_count=active_count,
        foreground_process=foreground_info,
    )


def _is_safe_target_pgid(candidate: int | None, own_pgid: int, own_pid: int) -> bool:
    return candidate is not None and candidate > 1 and candidate not in (own_pgid, own_pid)


def _child_pgid_if_safe(child: psutil.Process, own_pgid: int, own_pid: int) -> int | None:
    try:
        if child.status() == psutil.STATUS_ZOMBIE:
            return None
        child_pgid = os.getpgid(child.pid)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError):
        return None
    return child_pgid if _is_safe_target_pgid(child_pgid, own_pgid, own_pid) else None


def _collect_descendant_pgids(shell_pid: int, shell_pgid: int, own_pgid: int, own_pid: int) -> tuple[bool, set[int]]:
    pgids: set[int] = set()
    try:
        shell_proc = psutil.Process(shell_pid)
        shell_alive = shell_proc.status() != psutil.STATUS_ZOMBIE
        children = shell_proc.children(recursive=True)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return False, pgids
    if shell_alive and _is_safe_target_pgid(shell_pgid, own_pgid, own_pid):
        pgids.add(shell_pgid)
    for child in children:
        child_pgid = _child_pgid_if_safe(child, own_pgid, own_pid)
        if child_pgid is not None:
            pgids.add(child_pgid)
    return shell_alive, pgids


def _sid_member_pgid(proc: psutil.Process, shell_pid: int, own_pgid: int, own_pid: int) -> int | None:
    try:
        pid = proc.pid
        if pid <= 1 or pid == own_pid:
            return None
        if os.getsid(pid) != shell_pid or proc.status() == psutil.STATUS_ZOMBIE:
            return None
        member_pgid = os.getpgid(pid)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError):
        return None
    return member_pgid if _is_safe_target_pgid(member_pgid, own_pgid, own_pid) else None


def _collect_session_sid_pgids(shell_pid: int, own_pgid: int, own_pid: int) -> set[int]:
    pgids: set[int] = set()
    for proc in psutil.process_iter():
        member_pgid = _sid_member_pgid(proc, shell_pid, own_pgid, own_pid)
        if member_pgid is not None:
            pgids.add(member_pgid)
    return pgids


def collect_session_pgids_sync(shell_pid: int, shell_pgid: int, fg_pgid: int | None) -> list[int]:
    """收集属于该 PTY 会话的所有安全可发信号进程组 ID（严格排除当前宿主机进程组）。"""
    own_pgid = os.getpgrp()
    own_pid = os.getpid()
    shell_alive, pgids = _collect_descendant_pgids(shell_pid, shell_pgid, own_pgid, own_pid)
    if _is_safe_target_pgid(fg_pgid, own_pgid, own_pid) and fg_pgid is not None:
        pgids.add(fg_pgid)
    pgids.update(_collect_session_sid_pgids(shell_pid, own_pgid, own_pid))
    if not shell_alive and not pgids:
        return []
    return sorted(pgids, key=lambda gid: (gid == shell_pgid, gid))


def signal_pgids_sync(pgids: Sequence[int], sig: signal.Signals) -> None:
    """向指定进程组列表投递 POSIX 信号（严格保护宿主机自身进程组）。"""
    own_pgid = os.getpgrp()
    own_pid = os.getpid()
    for pgid in pgids:
        if pgid <= 1 or pgid in (own_pgid, own_pid):
            continue
        with contextlib.suppress(ProcessLookupError, PermissionError, OSError):
            os.killpg(pgid, sig)


def has_live_session_members_sync(shell_pid: int) -> bool:
    """检测指定 PTY 会话内是否仍存在存活的非僵尸成员进程。"""
    own_pid = os.getpid()
    try:
        if psutil.Process(shell_pid).status() != psutil.STATUS_ZOMBIE:
            return True
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        pass

    for proc in psutil.process_iter():
        try:
            if proc.pid <= 1 or proc.pid == own_pid:
                continue
            if os.getsid(proc.pid) == shell_pid and proc.status() != psutil.STATUS_ZOMBIE:
                return True
        except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, ProcessLookupError, OSError):
            continue
    return False


def wait_session_gone_sync(shell_pid: int, timeout: float) -> bool:
    """在超时窗口内轮询等待 PTY 会话全部成员退出。"""
    deadline = time.monotonic() + timeout
    while True:
        if not has_live_session_members_sync(shell_pid):
            return True
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False
        time.sleep(min(remaining, 0.03))


__all__ = [
    "collect_process_metadata_sync",
    "collect_session_pgids_sync",
    "has_live_session_members_sync",
    "signal_pgids_sync",
    "wait_session_gone_sync",
]
