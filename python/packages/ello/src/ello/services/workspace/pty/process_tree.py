# pyright: strict
"""PTY 会话进程树探测、活跃前台作业识别与跨平台进程树安全信号/清场原语。

平台策略：
- **POSIX（macOS / Linux）**：基于 `os.getpgid`、`os.getsid` 与 `os.killpg` 精准识别会话内全部进程组并按
  `SIGHUP -> SIGTERM -> SIGKILL` 阶梯投递信号；
- **Windows（ConPTY）**：无 POSIX 进程组/会话 ID 概念，使用 `psutil` 递归进程树展开（自动排除
  `conhost.exe` / `OpenConsole.exe` 宿主辅助进程）并在终止时采用 `psutil.terminate()` -> `psutil.kill()`
  -> `taskkill /T /F /PID <pid>` 兜底，严格保护宿主机自身进程绝不误杀。
"""

from __future__ import annotations

import contextlib
import os
import shutil
import signal
import subprocess
import sys
import time
from collections.abc import Sequence

import psutil

from ello.services.workspace.pty.models import ForegroundProcessInfo, TerminalProcessMetadata

_MAX_CMDLINE_CHARS = 512
_WIN_CONSOLE_HELPER_NAMES: frozenset[str] = frozenset({"conhost.exe", "openconsole.exe"})
_CREATE_NO_WINDOW: int = int(getattr(subprocess, "CREATE_NO_WINDOW", 0x08000000))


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


def _is_win_console_helper(proc: psutil.Process) -> bool:
    if sys.platform != "win32":
        return False
    with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return proc.name().lower() in _WIN_CONSOLE_HELPER_NAMES
    return False


def _live_children_sync(shell_pid: int) -> list[psutil.Process] | None:
    try:
        children = psutil.Process(shell_pid).children(recursive=True)
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return None
    live: list[psutil.Process] = []
    for child in children:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
            if child.status() != psutil.STATUS_ZOMBIE and not _is_win_console_helper(child):
                live.append(child)
    return live


def _match_child_by_pgid(fg_pgid: int, live_children: Sequence[psutil.Process]) -> ForegroundProcessInfo | None:
    if sys.platform == "win32":
        return None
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
    has_active = bool(live_children) or (fg_pgid is not None and fg_pgid != shell_pgid)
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


def _collect_win_tree_procs_sync(root_pid: int) -> list[psutil.Process]:
    """收集 Windows 下以 `root_pid` 为根的存活进程树（后代在前、根进程在后，排除宿主机自身）。"""
    own_pid = os.getpid()
    if root_pid <= 1 or root_pid == own_pid:
        return []
    try:
        root_proc = psutil.Process(root_pid)
        if root_proc.status() == psutil.STATUS_ZOMBIE:
            return []
    except (psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        return []

    procs: list[psutil.Process] = []
    with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
        for child in reversed(root_proc.children(recursive=True)):
            if child.pid <= 1 or child.pid == own_pid:
                continue
            with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, psutil.ZombieProcess, OSError):
                if child.status() != psutil.STATUS_ZOMBIE:
                    procs.append(child)
    procs.append(root_proc)
    return procs


def _run_taskkill_tree_sync(pid: int) -> None:
    """调用系统 `taskkill /T /F /PID <pid>` 强制回收顽固进程树（仅限 Windows 兜底）。"""
    own_pid = os.getpid()
    if sys.platform != "win32" or pid <= 1 or pid == own_pid:
        return
    taskkill_bin = shutil.which("taskkill") or "taskkill"
    with contextlib.suppress(OSError, subprocess.SubprocessError):
        subprocess.run(  # noqa: S603 — 仅执行系统 taskkill 清理已知正整数 PID 进程树
            [taskkill_bin, "/T", "/F", "/PID", str(pid)],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=5.0,
            check=False,
            creationflags=_CREATE_NO_WINDOW,
        )


def terminate_process_tree_win_sync(
    root_pid: int,
    *,
    force: bool = False,
    grace_sec: float = 0.5,
) -> list[int]:
    """终止 Windows 下的受管进程树（`psutil` 递归终止 + 强杀 + `taskkill /T /F` 兜底），返回残留 PID。"""
    own_pid = os.getpid()
    if root_pid <= 1 or root_pid == own_pid:
        return []

    procs = _collect_win_tree_procs_sync(root_pid)
    if not procs:
        return []

    if not force:
        for proc in procs:
            with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
                proc.terminate()
        _gone, alive = psutil.wait_procs(procs, timeout=max(0.05, grace_sec))
        if not alive:
            return []
        procs = alive

    for proc in procs:
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
            proc.kill()
    _gone, alive = psutil.wait_procs(procs, timeout=0.3)

    if alive:
        _run_taskkill_tree_sync(root_pid)
        for proc in alive:
            if proc.pid != root_pid:
                _run_taskkill_tree_sync(proc.pid)
        _gone, alive = psutil.wait_procs(alive, timeout=0.4)

    return sorted(p.pid for p in alive if p.pid > 1 and p.pid != own_pid)


def _child_pgid_if_safe(child: psutil.Process, own_pgid: int, own_pid: int) -> int | None:
    if sys.platform == "win32":
        return None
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
    if sys.platform == "win32":
        return None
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
    if sys.platform == "win32":
        return set()
    pgids: set[int] = set()
    for proc in psutil.process_iter():
        member_pgid = _sid_member_pgid(proc, shell_pid, own_pgid, own_pid)
        if member_pgid is not None:
            pgids.add(member_pgid)
    return pgids


def collect_session_pgids_sync(shell_pid: int, shell_pgid: int, fg_pgid: int | None) -> list[int]:
    """收集属于该 PTY 会话的所有安全可操作进程组 ID（Windows 返回存活进程树 PID 列表）。"""
    if sys.platform == "win32":
        return [proc.pid for proc in _collect_win_tree_procs_sync(shell_pid)]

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
    """向指定进程组列表投递 POSIX 信号（Windows 下使用进程树终止原语，严格保护宿主机）。"""
    if sys.platform == "win32":
        own_pid = os.getpid()
        for pid in pgids:
            if pid <= 1 or pid == own_pid:
                continue
            terminate_process_tree_win_sync(pid, force=(sig != signal.SIGTERM), grace_sec=0.3)
        return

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
    if shell_pid <= 1 or shell_pid == own_pid:
        return False
    if sys.platform == "win32":
        return bool(_collect_win_tree_procs_sync(shell_pid))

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
    "terminate_process_tree_win_sync",
    "wait_session_gone_sync",
]
