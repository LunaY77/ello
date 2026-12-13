# pyright: strict
"""Windows Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`）轻量 `ctypes` 封装。

设计目的：
- 在 Windows 上为 ConPTY 交互终端（`WinConPtyBackend`）与 `WorkbenchLeaseManager` 托管进程树绑定独立 Job Object；
- 开启 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`（且不开启 `BREAKAWAY_OK`），即使短命父进程退出并留下脱离控制台的
  `CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` 孙进程，或服务端异常崩溃，操作系统内核也会自动销毁 Job 内
  全部子孙进程，彻底杜绝孤儿进程与端口占用；
- 显式声明 64 位兼容的 `argtypes`/`restype`（`HANDLE` 严格使用 `c_void_p`），杜绝 32 位句柄截断；
- 在非 Windows 平台或挂载受限时安全降级并记录 `win_error` 日志，绝不阻断主流程。
"""

from __future__ import annotations

import contextlib
import ctypes
import os
import sys
from typing import Any, Final

from ello.core.logging import log

_JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS: Final[int] = 9
_JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: Final[int] = 0x00002000
_PROCESS_SET_QUOTA: Final[int] = 0x0100
_PROCESS_TERMINATE: Final[int] = 0x0001


class _IoCounters(ctypes.Structure):
    _fields_ = (
        ("ReadOperationCount", ctypes.c_uint64),
        ("WriteOperationCount", ctypes.c_uint64),
        ("OtherOperationCount", ctypes.c_uint64),
        ("ReadTransferCount", ctypes.c_uint64),
        ("WriteTransferCount", ctypes.c_uint64),
        ("OtherTransferCount", ctypes.c_uint64),
    )


class _JobObjectBasicLimitInformation(ctypes.Structure):
    _fields_ = (
        ("PerProcessUserTimeLimit", ctypes.c_int64),
        ("PerJobUserTimeLimit", ctypes.c_int64),
        ("LimitFlags", ctypes.c_uint32),
        ("MinimumWorkingSetSize", ctypes.c_size_t),
        ("MaximumWorkingSetSize", ctypes.c_size_t),
        ("ActiveProcessLimit", ctypes.c_uint32),
        ("Affinity", ctypes.c_size_t),
        ("PriorityClass", ctypes.c_uint32),
        ("SchedulingClass", ctypes.c_uint32),
    )


class _JobObjectExtendedLimitInformation(ctypes.Structure):
    _fields_ = (
        ("BasicLimitInformation", _JobObjectBasicLimitInformation),
        ("IoInfo", _IoCounters),
        ("ProcessMemoryLimit", ctypes.c_size_t),
        ("JobMemoryLimit", ctypes.c_size_t),
        ("PeakProcessMemoryUsed", ctypes.c_size_t),
        ("PeakJobMemoryUsed", ctypes.c_size_t),
    )


def _load_kernel32() -> Any | None:
    if sys.platform != "win32":
        return None
    win_dll_cls: Any = getattr(ctypes, "WinDLL", None)
    if win_dll_cls is None:
        return None
    kernel32: Any = win_dll_cls("kernel32", use_last_error=True)

    kernel32.CreateJobObjectW.argtypes = [ctypes.c_void_p, ctypes.c_wchar_p]
    kernel32.CreateJobObjectW.restype = ctypes.c_void_p

    kernel32.SetInformationJobObject.argtypes = [
        ctypes.c_void_p,
        ctypes.c_int,
        ctypes.c_void_p,
        ctypes.c_uint32,
    ]
    kernel32.SetInformationJobObject.restype = ctypes.c_int

    kernel32.OpenProcess.argtypes = [ctypes.c_uint32, ctypes.c_int, ctypes.c_uint32]
    kernel32.OpenProcess.restype = ctypes.c_void_p

    kernel32.AssignProcessToJobObject.argtypes = [ctypes.c_void_p, ctypes.c_void_p]
    kernel32.AssignProcessToJobObject.restype = ctypes.c_int

    kernel32.TerminateJobObject.argtypes = [ctypes.c_void_p, ctypes.c_uint32]
    kernel32.TerminateJobObject.restype = ctypes.c_int

    kernel32.CloseHandle.argtypes = [ctypes.c_void_p]
    kernel32.CloseHandle.restype = ctypes.c_int
    return kernel32


def _get_win_last_error() -> int:
    getter: Any = getattr(ctypes, "get_last_error", None)
    if callable(getter):
        val: object = getter()
        if isinstance(val, int):
            return val
    return 0


class WindowsJobObject:
    """单个 Windows Job Object 句柄封装：支持 `KILL_ON_JOB_CLOSE`、按 PID 挂载与原子清场。"""

    def __init__(self, *, handle: int, kernel32: Any) -> None:
        self._handle: int | None = handle
        self._kernel32: Any = kernel32
        self._assigned_pids: set[int] = set()

    @classmethod
    def create(cls) -> WindowsJobObject | None:
        """创建并配置 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Job Object（非 Windows 返回 None）。"""
        kernel32 = _load_kernel32()
        if kernel32 is None:
            return None
        raw_handle = kernel32.CreateJobObjectW(None, None)
        if not raw_handle:
            log.debug(
                "CreateJobObjectW 失败",
                event_name="win_job_create_failed",
                win_error=_get_win_last_error(),
            )
            return None
        handle = int(raw_handle)
        info = _JobObjectExtendedLimitInformation()
        info.BasicLimitInformation.LimitFlags = _JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
        ok = kernel32.SetInformationJobObject(
            ctypes.c_void_p(handle),
            _JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS,
            ctypes.byref(info),
            ctypes.sizeof(info),
        )
        if not ok:
            err = _get_win_last_error()
            kernel32.CloseHandle(ctypes.c_void_p(handle))
            log.debug(
                "SetInformationJobObject 失败",
                event_name="win_job_limit_failed",
                win_error=err,
            )
            return None
        return cls(handle=handle, kernel32=kernel32)

    @property
    def is_open(self) -> bool:
        """Job Object 内核句柄是否仍处于打开状态。"""
        return self._handle is not None

    @property
    def assigned_pids(self) -> frozenset[int]:
        """已成功挂载到该 Job Object 的 PID 集合快照。"""
        return frozenset(self._assigned_pids)

    def assign_pid(self, pid: int) -> bool:
        """将指定目标进程挂载到当前 Job Object（严格拒绝挂载宿主机自身 PID，失败记录 `win_error`）。"""
        handle = self._handle
        own_pid = os.getpid()
        if handle is None or pid <= 1 or pid == own_pid:
            return False
        if pid in self._assigned_pids:
            return True

        proc_handle = self._kernel32.OpenProcess(
            _PROCESS_SET_QUOTA | _PROCESS_TERMINATE,
            0,
            pid,
        )
        if not proc_handle:
            log.debug(
                "OpenProcess 失败，无法挂载进程到 Windows Job Object",
                event_name="win_job_open_process_failed",
                pid=pid,
                win_error=_get_win_last_error(),
            )
            return False
        try:
            ok = bool(
                self._kernel32.AssignProcessToJobObject(
                    ctypes.c_void_p(handle),
                    ctypes.c_void_p(int(proc_handle)),
                )
            )
            if ok:
                self._assigned_pids.add(pid)
            else:
                log.debug(
                    "AssignProcessToJobObject 失败",
                    event_name="win_job_assign_failed",
                    pid=pid,
                    win_error=_get_win_last_error(),
                )
            return ok
        finally:
            self._kernel32.CloseHandle(ctypes.c_void_p(int(proc_handle)))

    def terminate_and_close(self, *, exit_code: int = 1) -> bool:
        """原子调用 `TerminateJobObject` 终止 Job 内全部进程及孤儿孙进程并关闭句柄（幂等）。"""
        handle = self._handle
        if handle is None:
            return False
        self._handle = None
        try:
            terminated = bool(
                self._kernel32.TerminateJobObject(
                    ctypes.c_void_p(handle),
                    exit_code,
                )
            )
        finally:
            with contextlib.suppress(OSError):
                self._kernel32.CloseHandle(ctypes.c_void_p(handle))
        return terminated

    def close_without_kill(self) -> None:
        """清除 `KILL_ON_JOB_CLOSE` 标志后再关闭 Job 句柄，避免释放重复句柄时误杀已挂载存活进程（幂等）。"""
        handle = self._handle
        if handle is None:
            return
        self._handle = None
        try:
            cleared = _JobObjectExtendedLimitInformation()
            cleared.BasicLimitInformation.LimitFlags = 0
            ok = self._kernel32.SetInformationJobObject(
                ctypes.c_void_p(handle),
                _JOB_OBJECT_EXTENDED_LIMIT_INFORMATION_CLASS,
                ctypes.byref(cleared),
                ctypes.sizeof(cleared),
            )
            if not ok:
                log.debug(
                    "SetInformationJobObject 清零 LimitFlags 失败",
                    event_name="win_job_clear_limit_failed",
                    win_error=_get_win_last_error(),
                )
        finally:
            with contextlib.suppress(OSError):
                self._kernel32.CloseHandle(ctypes.c_void_p(handle))

    def close(self) -> None:
        """幂等关闭 Job Object 句柄（受 `KILL_ON_JOB_CLOSE` 约束会同步触发内核回收）。"""
        handle = self._handle
        if handle is None:
            return
        self._handle = None
        with contextlib.suppress(OSError):
            self._kernel32.CloseHandle(ctypes.c_void_p(handle))

    def __del__(self) -> None:
        with contextlib.suppress(Exception):
            self.close()


__all__ = ["WindowsJobObject"]
