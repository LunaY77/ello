"""跨平台本机后台进程、进程组原语、Windows Job Object 与进程树终止。

POSIX 下通过 `start_new_session=True` + `os.killpg` 维护独立进程组；
Windows 下通过 `CREATE_NEW_PROCESS_GROUP` + Win32 Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）
绑定整棵子进程树，终止时优先 `TerminateJobObject` 并以 `taskkill /T /F` 与 `psutil` 兜底清场。
"""

import asyncio
import codecs
import contextlib
import ctypes
import errno
import os
import shutil
import signal
import subprocess
import sys
import time
from asyncio.subprocess import PIPE, STDOUT, SubprocessStreamProtocol
from collections import deque
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Final, Self

import psutil
from loguru import logger

from .base import PROCESS_BUFFER_CHARS, ProcessOutput

KILL_GRACE_SECONDS = 2.0
READ_CHUNK = 65536

_DEFAULT_WIN_PATHEXT: Final[str] = ".COM;.EXE;.BAT;.CMD"
_WIN_DIRECT_EXEC_EXTS: Final[tuple[str, ...]] = (".com", ".exe", ".bat", ".cmd")

if sys.platform == "win32":
    from ctypes import wintypes

    _JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS: Final[int] = 9
    _JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: Final[int] = 0x00002000
    _PROCESS_SET_QUOTA: Final[int] = 0x0100
    _PROCESS_TERMINATE: Final[int] = 0x0001

    class _JobObjectBasicLimitInformation(ctypes.Structure):
        _fields_ = [
            ("PerProcessUserTimeLimit", wintypes.LARGE_INTEGER),
            ("PerJobUserTimeLimit", wintypes.LARGE_INTEGER),
            ("LimitFlags", wintypes.DWORD),
            ("MinimumWorkingSetSize", ctypes.c_size_t),
            ("MaximumWorkingSetSize", ctypes.c_size_t),
            ("ActiveProcessLimit", wintypes.DWORD),
            ("Affinity", ctypes.c_size_t),
            ("PriorityClass", wintypes.DWORD),
            ("SchedulingClass", wintypes.DWORD),
        ]

    class _IoCounters(ctypes.Structure):
        _fields_ = [
            ("ReadOperationCount", ctypes.c_uint64),
            ("WriteOperationCount", ctypes.c_uint64),
            ("OtherOperationCount", ctypes.c_uint64),
            ("ReadTransferCount", ctypes.c_uint64),
            ("WriteTransferCount", ctypes.c_uint64),
            ("OtherTransferCount", ctypes.c_uint64),
        ]

    class _JobObjectExtendedLimitInformation(ctypes.Structure):
        _fields_ = [
            ("BasicLimitInformation", _JobObjectBasicLimitInformation),
            ("IoInfo", _IoCounters),
            ("ProcessMemoryLimit", ctypes.c_size_t),
            ("JobMemoryLimit", ctypes.c_size_t),
            ("PeakProcessMemoryUsed", ctypes.c_size_t),
            ("PeakJobMemoryUsed", ctypes.c_size_t),
        ]

    def _load_kernel32() -> Any:
        k32 = ctypes.WinDLL("kernel32", use_last_error=True)
        k32.CreateJobObjectW.argtypes = [wintypes.LPVOID, wintypes.LPCWSTR]
        k32.CreateJobObjectW.restype = wintypes.HANDLE
        k32.SetInformationJobObject.argtypes = [wintypes.HANDLE, ctypes.c_int, wintypes.LPVOID, wintypes.DWORD]
        k32.SetInformationJobObject.restype = wintypes.BOOL
        k32.OpenProcess.argtypes = [wintypes.DWORD, wintypes.BOOL, wintypes.DWORD]
        k32.OpenProcess.restype = wintypes.HANDLE
        k32.AssignProcessToJobObject.argtypes = [wintypes.HANDLE, wintypes.HANDLE]
        k32.AssignProcessToJobObject.restype = wintypes.BOOL
        k32.TerminateJobObject.argtypes = [wintypes.HANDLE, wintypes.UINT]
        k32.TerminateJobObject.restype = wintypes.BOOL
        k32.CloseHandle.argtypes = [wintypes.HANDLE]
        k32.CloseHandle.restype = wintypes.BOOL
        return k32

    _KERNEL32: Any = _load_kernel32()


class WinJobObject:
    """Windows Win32 Job Object 轻量 `ctypes` 封装（默认开启 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）。

    将已启动的子进程加入 Job Object 后，其派生的全部孙进程均自动继承该 Job；
    当调用 `terminate()` 或关闭最后一个句柄（含父进程意外崩溃退出）时，内核原子级回收整棵进程树。
    """

    def __init__(self) -> None:
        self._handle: int | None = None
        if sys.platform != "win32":
            raise NotImplementedError("WinJobObject is only supported on Windows")
        handle = _KERNEL32.CreateJobObjectW(None, None)
        if not handle:
            err = ctypes.get_last_error()
            raise OSError(err, f"CreateJobObjectW failed (winerror={err})")
        self._handle = int(handle)
        info = _JobObjectExtendedLimitInformation()
        info.BasicLimitInformation.LimitFlags = _JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
        ok = _KERNEL32.SetInformationJobObject(
            wintypes.HANDLE(self._handle),
            _JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS,
            ctypes.byref(info),
            ctypes.sizeof(info),
        )
        if not ok:
            err = ctypes.get_last_error()
            self.close()
            raise OSError(err, f"SetInformationJobObject failed (winerror={err})")

    @property
    def handle(self) -> int | None:
        """底层 Win32 HANDLE 整数值；关闭后为 None。"""
        return self._handle

    @property
    def is_closed(self) -> bool:
        """Job Object 句柄是否已关闭。"""
        return self._handle is None

    def assign_pid(self, pid: int) -> bool:
        """将指定 PID 的进程挂载至当前 Job Object；进程已退出或拒绝访问时返回 False。"""
        if sys.platform != "win32" or self._handle is None or pid <= 0:
            return False
        proc_handle = _KERNEL32.OpenProcess(_PROCESS_SET_QUOTA | _PROCESS_TERMINATE, False, pid)
        if not proc_handle:
            logger.debug("OpenProcess failed for pid={} winerror={}", pid, ctypes.get_last_error())
            return False
        try:
            ok = bool(_KERNEL32.AssignProcessToJobObject(wintypes.HANDLE(self._handle), wintypes.HANDLE(proc_handle)))
            if not ok:
                logger.debug("AssignProcessToJobObject failed for pid={} winerror={}", pid, ctypes.get_last_error())
            return ok
        finally:
            _KERNEL32.CloseHandle(wintypes.HANDLE(proc_handle))

    def terminate(self, exit_code: int = 1) -> bool:
        """向 Job Object 内全部进程发出内核级 `TerminateJobObject`。"""
        if sys.platform != "win32" or self._handle is None:
            return False
        ok = bool(_KERNEL32.TerminateJobObject(wintypes.HANDLE(self._handle), exit_code))
        if not ok:
            logger.debug("TerminateJobObject failed winerror={}", ctypes.get_last_error())
        return ok

    def close(self) -> None:
        """幂等关闭 Job Object 句柄；因设置了 `KILL_ON_JOB_CLOSE`，残留子进程树将一并终止。"""
        if sys.platform == "win32" and self._handle is not None:
            handle = self._handle
            self._handle = None
            _KERNEL32.CloseHandle(wintypes.HANDLE(handle))

    def __enter__(self) -> Self:
        return self

    def __exit__(self, *_exc: object) -> None:
        self.close()

    def __del__(self) -> None:
        with contextlib.suppress(Exception):
            self.close()


def process_group_spawn_kwargs() -> dict[str, Any]:
    """返回跨平台独立进程组创建参数：POSIX 为 `start_new_session=True`，Windows 为 `CREATE_NEW_PROCESS_GROUP`。"""
    if sys.platform == "win32":
        return {"creationflags": subprocess.CREATE_NEW_PROCESS_GROUP}
    return {"start_new_session": True}


def attach_process_to_job(pid: int) -> WinJobObject | None:
    """在 Windows 下创建 Job Object 并绑定目标进程；POSIX 或绑定失败时返回 None（调用方回退 `taskkill`）。"""
    if sys.platform != "win32" or pid <= 0:
        return None
    try:
        job = WinJobObject()
    except OSError as exc:
        logger.debug("Failed to create WinJobObject for pid={}: {}", pid, exc)
        return None
    if not job.assign_pid(pid):
        job.close()
        return None
    return job


def _lookup_env_ci(env: Mapping[str, str] | None, key: str) -> str | None:
    """按平台语义查找环境变量（Windows 大小写不敏感，如 `Path` 与 `PATH`）。"""
    if env is None:
        return os.environ.get(key)
    if key in env:
        return env[key]
    if sys.platform == "win32":
        target = key.upper()
        for env_key, value in env.items():
            if env_key.upper() == target:
                return value
    return None


def _windows_pathext_list(env: Mapping[str, str] | None) -> tuple[str, ...]:
    """解析 Windows `PATHEXT`，仅保留与 `.com`/`.exe`/`.bat`/`.cmd` 的交集并按优先级补齐缺失默认项。

    过滤 `.ps1`/`.vbs`/`.js`/`.msc`/`.cpl` 等不可直接交给 `CreateProcess` 的扩展名，
    避免 `asyncio.create_subprocess_exec` 命中非原生可执行脚本后报 `WinError 193`。
    """
    raw = _lookup_env_ci(env, "PATHEXT") or os.environ.get("PATHEXT") or _DEFAULT_WIN_PATHEXT
    exts: list[str] = []
    for item in raw.split(os.pathsep):
        cleaned = item.strip().lower()
        if not cleaned:
            continue
        if not cleaned.startswith("."):
            cleaned = f".{cleaned}"
        if cleaned not in _WIN_DIRECT_EXEC_EXTS:
            continue
        if cleaned not in exts:
            exts.append(cleaned)
    for fallback in _WIN_DIRECT_EXEC_EXTS:
        if fallback not in exts:
            exts.append(fallback)
    return tuple(exts)


def _has_known_windows_exec_suffix(path: Path, exts: tuple[str, ...]) -> bool:
    """判断路径后缀是否已是可识别的 Windows 可执行扩展名（位于 `exts` 或 `.ps1`）。"""
    suffix = path.suffix.lower()
    return bool(suffix) and (suffix in exts or suffix == ".ps1")


def _resolve_windows_path_candidate(candidate: Path, exts: tuple[str, ...]) -> str | None:
    if _has_known_windows_exec_suffix(candidate, exts):
        return str(candidate) if candidate.is_file() else None
    for ext in exts:
        with_ext = candidate.with_name(candidate.name + ext)
        if with_ext.is_file():
            return str(with_ext)
    return str(candidate) if candidate.is_file() else None


def _search_windows_path(binary: str, search_path: str, exts: tuple[str, ...]) -> str | None:
    has_exec_ext = _has_known_windows_exec_suffix(Path(binary), exts)
    for raw_dir in search_path.split(os.pathsep):
        cleaned_dir = raw_dir.strip().strip('"')
        if not cleaned_dir:
            continue
        base = Path(cleaned_dir) / binary
        if has_exec_ext:
            if base.is_file():
                return str(base)
            continue
        for ext in exts:
            candidate = Path(cleaned_dir) / f"{binary}{ext}"
            if candidate.is_file():
                return str(candidate)
    return None


def resolve_executable_path(binary: str, *, env: Mapping[str, str] | None = None) -> str | None:
    """跨平台定位可执行文件路径。

    - POSIX：支持绝对/相对路径（检查 `X_OK`）与 `PATH` 查找。
    - Windows：识别 `/` 与 `\\`，仅保留 `PATHEXT` 与 `.com`/`.exe`/`.bat`/`.cmd` 的交集并补齐默认项，
      过滤 `.ps1`/`.vbs`/`.js` 等不可直接 `CreateProcess` 执行的扩展名，同时支持 `python3.12`/`my.cli`
      等带点号命令名，避免 `WinError 2` / `WinError 193`。
    """
    if not binary or not binary.strip():
        return None
    candidate = Path(binary)
    if sys.platform != "win32":
        if candidate.is_absolute() or os.sep in binary:
            if candidate.is_file() and os.access(candidate, os.X_OK):
                return str(candidate)
            return None
        search_path = _lookup_env_ci(env, "PATH")
        return shutil.which(binary, path=search_path)

    exts = _windows_pathext_list(env)
    has_sep = os.sep in binary or "/" in binary
    if candidate.is_absolute() or has_sep:
        return _resolve_windows_path_candidate(candidate, exts)
    explicit_path = _lookup_env_ci(env, "PATH")
    search_path = explicit_path if explicit_path is not None else (os.environ.get("PATH") or "")
    return _search_windows_path(binary, search_path, exts)


def _find_windows_powershell(env: Mapping[str, str] | None = None) -> str | None:
    for name in ("pwsh", "powershell.exe", "powershell"):
        found = resolve_executable_path(name, env=env)
        if found is not None:
            return found
    return None


def shell_command_argv(cmd: str, *, env: Mapping[str, str] | None = None) -> tuple[str, ...]:
    """构造跨平台字符串命令的 shell 启动参数数组。

    POSIX 保持 `("bash", "-c", cmd)`；
    Windows 按 `pwsh` -> `powershell.exe -NoProfile -Command` -> `cmd.exe /c` 依次回退。
    若调用方显式覆写了 `PATH` 且未提供 `COMSPEC`，不会越权回退到宿主 `os.environ["COMSPEC"]`。
    """
    if sys.platform != "win32":
        return ("bash", "-c", cmd)
    ps = _find_windows_powershell(env)
    if ps is not None:
        return (ps, "-NoProfile", "-Command", cmd)
    explicit_comspec = _lookup_env_ci(env, "COMSPEC")
    if explicit_comspec and Path(explicit_comspec).is_file():
        return (explicit_comspec, "/c", cmd)
    found_cmd = resolve_executable_path("cmd.exe", env=env)
    if found_cmd is not None:
        return (found_cmd, "/c", cmd)
    if _lookup_env_ci(env, "PATH") is None:
        fallback_comspec = os.environ.get("COMSPEC")
        if fallback_comspec and Path(fallback_comspec).is_file():
            return (fallback_comspec, "/c", cmd)
    return ("cmd.exe", "/c", cmd)


def ensure_win32_executable_in_env(argv: Sequence[str], *, env: Mapping[str, str] | None = None) -> None:
    """Windows 下阻止 `CreateProcessW` 绕过子进程 `env["PATH"]` 泄漏宿主可执行文件。

    POSIX `execvpe` 只在传入的 `env["PATH"]` 中搜索裸命令名，找不到即抛 `FileNotFoundError`；
    而 Windows `CreateProcessW` 对裸命令名会搜索父进程 `PATH`。此处对未解析为路径的裸命令名
    按 `env` 做二次校验，确保受限 `PATH` 行为与 POSIX 一致。
    """
    if sys.platform != "win32" or not argv:
        return
    binary = argv[0]
    if any(sep in binary for sep in ("/", "\\", ":")):
        return
    if resolve_executable_path(binary, env=env) is None:
        raise FileNotFoundError(errno.ENOENT, os.strerror(errno.ENOENT), binary)


def resolve_argv_executable(argv: Sequence[str], *, env: Mapping[str, str] | None = None) -> tuple[str, ...]:
    """预解析参数数组首项可执行文件路径；Windows 下若目标为 `.ps1` 则自动以 PowerShell `-File` 封装。"""
    items = tuple(argv)
    if not items or sys.platform != "win32":
        return items
    resolved = resolve_executable_path(items[0], env=env)
    if resolved is None:
        return items
    if resolved.lower().endswith(".ps1"):
        ps = _find_windows_powershell(env) or "powershell.exe"
        return (ps, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", resolved, *items[1:])
    return (resolved, *items[1:])


def _group_members(pgid: int) -> list[psutil.Process]:
    if sys.platform == "win32":
        return _win_tree_members(pgid)
    members: list[psutil.Process] = []
    for proc in psutil.process_iter():
        try:
            if os.getpgid(proc.pid) == pgid and proc.status() != psutil.STATUS_ZOMBIE:
                members.append(proc)
        except (psutil.NoSuchProcess, psutil.AccessDenied, ProcessLookupError, PermissionError, OSError):
            continue
    return members


def _win_tree_members(pid: int) -> list[psutil.Process]:
    try:
        root = psutil.Process(pid)
    except (psutil.NoSuchProcess, psutil.AccessDenied, OSError):
        return []
    members: list[psutil.Process] = []
    with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
        members.extend(root.children(recursive=True))
    if root.is_running():
        members.append(root)
    return members


def _wait_group_sync(pgid: int, timeout: float) -> bool:
    deadline = time.monotonic() + timeout
    while True:
        if not _group_members(pgid):
            return True
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return False
        # 不能用 psutil.wait_procs：它会对直接子进程调用 os.waitpid 抢先回收，
        # 导致 asyncio 子进程观察者读不到退出码（回退为 255）。
        time.sleep(min(remaining, 0.05))


async def _wait_group_gone(pgid: int, timeout: float) -> bool:
    gone = await asyncio.to_thread(_wait_group_sync, pgid, timeout)
    if not gone:
        logger.warning("Process group {} still has live members after {:.1f}s timeout", pgid, timeout)
    return gone


def _terminate_win_job_handle(job_handle: WinJobObject | int) -> bool:
    if sys.platform != "win32":
        return False
    if isinstance(job_handle, WinJobObject):
        return job_handle.terminate()
    if job_handle <= 0:
        return False
    return bool(_KERNEL32.TerminateJobObject(wintypes.HANDLE(job_handle), 1))


def _taskkill_tree_sync(pid: int) -> None:
    if sys.platform != "win32" or pid <= 0:
        return
    taskkill = shutil.which("taskkill") or "taskkill"
    with contextlib.suppress(OSError, subprocess.SubprocessError):
        subprocess.run(  # noqa: S603  # 固定系统工具按 PID 强制回收进程树
            [taskkill, "/T", "/F", "/PID", str(pid)],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            timeout=5.0,
            check=False,
            creationflags=subprocess.CREATE_NO_WINDOW,
        )


def _kill_psutil_tree_sync(pid: int) -> None:
    for proc in _win_tree_members(pid):
        with contextlib.suppress(psutil.NoSuchProcess, psutil.AccessDenied, OSError):
            proc.kill()


async def _terminate_windows_process_tree(
    pid: int,
    *,
    job_handle: WinJobObject | int | None = None,
    grace_sec: float = KILL_GRACE_SECONDS,
) -> None:
    if job_handle is not None:
        terminated = await asyncio.to_thread(_terminate_win_job_handle, job_handle)
        if terminated and (pid <= 0 or await _wait_group_gone(pid, max(0.5, min(grace_sec, 2.0)))):
            return
    if pid <= 0:
        return
    if not _win_tree_members(pid):
        return
    await asyncio.to_thread(_taskkill_tree_sync, pid)
    if not await _wait_group_gone(pid, max(0.5, min(grace_sec, 2.0))):
        await asyncio.to_thread(_kill_psutil_tree_sync, pid)
        await _wait_group_gone(pid, 1.0)


async def terminate_process_tree(
    pid: int,
    *,
    job_handle: WinJobObject | int | None = None,
    grace_sec: float = KILL_GRACE_SECONDS,
) -> None:
    """跨平台终止进程树：Windows 优先终止 Job Object 并兜底 `taskkill /T /F`，POSIX 执行进程组 `SIGTERM -> SIGKILL`。"""
    if sys.platform == "win32":
        await _terminate_windows_process_tree(pid, job_handle=job_handle, grace_sec=grace_sec)
        return
    await stop_process_group(pid, grace_sec)


async def terminate_group(
    pid: int,
    exited: Callable[[], Awaitable[object]],
    *,
    job_handle: WinJobObject | int | None = None,
) -> None:
    """终止组 ID 为 pid 的进程组（Windows 为 Job Object / 进程树）并等待主进程被回收。"""
    if sys.platform == "win32":
        logger.debug("Terminating Windows process tree pid={}", pid)
        await terminate_process_tree(pid, job_handle=job_handle, grace_sec=KILL_GRACE_SECONDS)
        await exited()
        return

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


async def stop_process_group(
    pgid: int,
    grace: float,
    *,
    job_handle: WinJobObject | int | None = None,
) -> None:
    """终止独立进程组（Windows 下回收 Job Object / 进程树），宽限到期强杀；调用方负责回收直接子进程。"""
    if sys.platform == "win32":
        await _terminate_windows_process_tree(pgid, job_handle=job_handle, grace_sec=grace)
        return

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


async def kill_remaining_group(pid: int, *, job_handle: WinJobObject | int | None = None) -> None:
    """强杀进程组或 Windows Job Object 中仍存活的残留成员。"""
    if sys.platform == "win32":
        await _terminate_windows_process_tree(pid, job_handle=job_handle, grace_sec=0.5)
        return
    try:
        _signal_group(pid, signal.SIGKILL)
    except PermissionError as exc:
        # macOS 在最后一个成员退出时可能先返回 EPERM，再由 psutil 确认成员已退出。
        logger.warning("SIGKILL on process group {} raised PermissionError: {}", pid, exc)
        if not await _wait_group_gone(pid, KILL_GRACE_SECONDS):
            raise


def _signal_group(pid: int, sig: signal.Signals) -> None:
    if sys.platform == "win32":
        return
    with contextlib.suppress(ProcessLookupError):
        os.killpg(pid, sig)


class _Protocol(SubprocessStreamProtocol):
    """在主 shell 退出时（而不是管道全部关闭时）发出通知，让进程组能立即被清理。"""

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
    chunks: deque[str] = field(default_factory=deque[str])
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

    读取协程持续排空合并输出管道；主 shell 退出后立即回收整个进程组/Job Object，
    读完剩余输出后才公开退出码，然后调用 `on_finished`。
    """

    def __init__(
        self,
        transport: asyncio.SubprocessTransport,
        protocol: _Protocol,
        on_finished: Callable[[Self], None],
        *,
        job: WinJobObject | None = None,
    ) -> None:
        self.pid = transport.get_pid()
        self._transport = transport
        self._protocol = protocol
        self._job = job
        self._buffer = _Buffer(PROCESS_BUFFER_CHARS)
        # 每次产生输出或结束都会 set 当前 Event 并换上新的，等待者先取 Event 再判断，不会漏唤醒。
        self._changed = asyncio.Event()
        self._exit_code: int | None = None
        self._killer: asyncio.Task[None] | None = None
        self._supervisor = asyncio.create_task(self._supervise(on_finished))

    @classmethod
    async def start(cls, cmd: str, *, cwd: Path, env: Mapping[str, str], on_finished: Callable[[Self], None]) -> Self:
        """在独立进程组/Job Object 中启动后台 shell 命令；启动途中被取消时终止整棵进程树后再传播取消。

        Raises:
            OSError: 无法启动 shell，或 cwd 不存在。
        """
        loop = asyncio.get_running_loop()
        argv = shell_command_argv(cmd, env=env)
        ensure_win32_executable_in_env(argv, env=env)
        creating = asyncio.ensure_future(
            loop.subprocess_exec(
                lambda: _Protocol(loop),
                *argv,
                cwd=cwd,
                env=env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=STDOUT,
                **process_group_spawn_kwargs(),
            )
        )
        try:
            transport, protocol = await asyncio.shield(creating)
        except asyncio.CancelledError:
            # 直接取消 subprocess_exec 时，标准库只终止直接子进程，其派生的孙进程可能残留。
            with contextlib.suppress(Exception):
                transport, protocol = await creating
                job = attach_process_to_job(transport.get_pid())
                await cls(transport, protocol, on_finished, job=job).kill()
            raise
        job = attach_process_to_job(transport.get_pid())
        return cls(transport, protocol, on_finished, job=job)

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
        """等待进程结束且输出读完，返回退出码；POSIX 被信号终止时为 -signum。"""
        await asyncio.shield(self._supervisor)
        if self._exit_code is None:
            raise RuntimeError("Process finished without an exit code")
        return self._exit_code

    async def kill(self) -> None:
        """终止进程组/进程树并等待输出读完；多个调用方共享同一次终止，调用方被取消不影响终止。"""
        # 主进程已退出时进程组已由读取协程清理，再发信号可能命中复用的 pid。
        if self._killer is None and not self._protocol.exited.is_set():
            logger.debug("Killing background process group {}", self.pid)
            if self._job is not None:
                self._killer = asyncio.create_task(
                    terminate_group(self.pid, self._protocol.exited.wait, job_handle=self._job)
                )
            else:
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
            if self._job is not None:
                self._job.close()
                self._job = None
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
        # `cmd &`、nohup 或子进程派生留下的成员随主 shell 一起结束，它们持有的输出管道随之关闭。
        if self._job is not None:
            await kill_remaining_group(self.pid, job_handle=self._job)
        else:
            await kill_remaining_group(self.pid)

    def _append(self, text: str) -> None:
        if text:
            self._buffer.append(text)
            self._notify()

    def _notify(self) -> None:
        self._changed.set()
        self._changed = asyncio.Event()
