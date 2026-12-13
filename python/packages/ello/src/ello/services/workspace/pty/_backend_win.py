# pyright: strict
"""Windows ConPTY 终端后端实现（基于 `pywinpty` / `winpty.PtyProcess`）。

设计要点：
1. 动态导入 `winpty` 并通过 `Protocol` 强类型约束，保证 macOS/Linux 上无 `pywinpty` 时
   `pyright --strict` 与单测仍零告警；
2. `PtyProcess.spawn` 接收 `dimensions=(rows, cols)`，且内部按区分大小写的 `env.get("PATH")`
   查找命令，因此启动前统一规范化 Windows 环境变量大小写并确保 `PATH` 键存在；
3. 独立守护读线程阻塞读取 ConPTY 输出并通过 `loop.call_soon_threadsafe` 投递给 `PtySession`，
   彻底避免占满默认 `ThreadPoolExecutor` 或阻塞事件循环；
4. 收到 `SIGINT` 时向 ConPTY 写入 `\\x03`（Ctrl+C），由 ConPTY 仅中断前台控制台子进程，
   绝不调用 `os.kill(pid, signal.SIGINT)`（Windows 下该调用会误伤宿主控制台进程组）；
5. 退出与清场时采用 `psutil` 进程树递归回收 + `taskkill /T /F` 兜底，并显式置 `proc.closed = True`
   阻止 `PtyProcess.__del__` 重复触发关闭。
"""

from __future__ import annotations

import asyncio
import codecs
import contextlib
import importlib
import signal
import sys
import threading
from collections.abc import Callable, Mapping, Sequence
from typing import Protocol, cast

from ello.core.logging import log
from ello.services.workspace.pty._win_job import WindowsJobObject
from ello.services.workspace.pty.models import PtyConfig, PtyError, PtyExitedError, TerminalSignalName
from ello.services.workspace.pty.process_tree import (
    collect_session_pgids_sync,
    has_live_session_members_sync,
    terminate_process_tree_win_sync,
    wait_session_gone_sync,
)


class _WinPtyProcessProto(Protocol):
    """`winpty.PtyProcess` 运行时最小接口协议（兼容 pywinpty 2.x 与 3.x）。"""

    pid: int
    closed: bool

    @property
    def exitstatus(self) -> int | None: ...

    def isalive(self) -> bool: ...

    def read(self, size: int = 1024) -> str: ...

    def write(self, s: str) -> int: ...

    def setwinsize(self, rows: int, cols: int) -> None: ...


class _WinPtyProcessClassProto(Protocol):
    """`winpty.PtyProcess` 类构造协议。"""

    def spawn(
        self,
        argv: list[str],
        cwd: str | None = None,
        env: dict[str, str] | None = None,
        dimensions: tuple[int, int] = (24, 80),
    ) -> _WinPtyProcessProto: ...


def _prepare_win_env(env: Mapping[str, str]) -> dict[str, str]:
    """按大小写不敏感规则去重 Windows 环境变量，并确保 `PATH` 使用大写键供 `pywinpty` 查找。"""
    deduped: dict[str, tuple[str, str]] = {}
    for key, value in env.items():
        upper = key.upper()
        canonical_key = "PATH" if upper == "PATH" else key
        deduped[upper] = (canonical_key, value)
    return {k: v for k, v in deduped.values()}


def _load_winpty_process_class() -> _WinPtyProcessClassProto:
    if sys.platform != "win32":
        raise PtyError("Windows ConPTY backend is only available on win32.")
    try:
        mod = importlib.import_module("winpty")
    except ImportError as exc:
        raise PtyError(
            "pywinpty is required for interactive terminals on Windows. Run `uv sync` to install it.",
            details={"dependency": "pywinpty"},
        ) from exc
    cls = getattr(mod, "PtyProcess", None)
    if cls is None:
        raise PtyError("Installed winpty package does not expose PtyProcess.")
    return cast(_WinPtyProcessClassProto, cls)


def _get_winpty_error_type() -> type[BaseException]:
    """动态获取 `winpty.WinptyError` 异常类，确保非 Windows 平台零硬依赖。"""
    if sys.platform != "win32":
        return OSError
    with contextlib.suppress(ImportError):
        mod = importlib.import_module("winpty")
        err_cls: object = getattr(mod, "WinptyError", None)
        if isinstance(err_cls, type) and issubclass(err_cls, BaseException):
            return err_cls
    return OSError


def _noop_close(*_args: object, **_kwargs: object) -> None:
    """中和 `pywinpty.PtyProcess.__del__` 中的 `close()` 调用，杜绝析构误调 `os.kill(SIGINT)`。"""


def _bind_conpty_job_object_sync(root_pid: int) -> WindowsJobObject | None:
    """为新启动的 ConPTY 主 Shell 及当前进程树挂载 `KILL_ON_JOB_CLOSE` Windows Job Object。"""
    if sys.platform != "win32":
        return None
    job = WindowsJobObject.create()
    if job is None:
        return None
    job.assign_pid(root_pid)
    for pid in collect_session_pgids_sync(root_pid, root_pid, None):
        job.assign_pid(pid)
    return job


def _close_winpty_transport_sync(proc: _WinPtyProcessProto) -> None:
    """安全关闭 `PtyProcess` 底层 socket 与 ConPTY I/O，并中和析构方法避免误调 `os.kill(SIGINT)`。"""
    winpty_err = _get_winpty_error_type()
    pty_obj: object = getattr(proc, "pty", None)
    cancel_io = getattr(pty_obj, "cancel_io", None)
    if callable(cancel_io):
        with contextlib.suppress(OSError, RuntimeError, winpty_err):
            cancel_io()

    for attr_name in ("fileobj", "_server"):
        sock: object = getattr(proc, attr_name, None)
        close_fn = getattr(sock, "close", None)
        if callable(close_fn):
            with contextlib.suppress(OSError, RuntimeError, winpty_err):
                close_fn()

    with contextlib.suppress(AttributeError):
        proc.closed = True
    # 通过实例 __dict__ 中和 proc.close，防止读线程并发调用 isalive() 将 proc.closed 翻回 False 后
    # 触发 PtyProcess.__del__ -> os.kill(self.pid, signal.SIGINT) 误杀宿主控制台进程组
    proc_dict: object = getattr(proc, "__dict__", None)
    if isinstance(proc_dict, dict):
        cast(dict[str, object], proc_dict)["close"] = _noop_close


class WinConPtyBackend:
    """基于 `pywinpty` ConPTY 与 Windows Job Object 的真实交互终端后端。"""

    def __init__(
        self,
        *,
        proc: _WinPtyProcessProto,
        cols: int,
        rows: int,
        job_object: WindowsJobObject | None = None,
    ) -> None:
        self._proc: _WinPtyProcessProto | None = proc
        self._job_object: WindowsJobObject | None = job_object
        self._pid = int(proc.pid)
        self._pgid = int(proc.pid)
        self._cols = cols
        self._rows = rows
        self._closed = False
        self._exit_status: int | None = None

        self._state_lock = threading.Lock()
        self._io_write_lock = threading.Lock()
        self._utf8_decoder = codecs.getincrementaldecoder("utf-8")("replace")
        self._winpty_error: type[BaseException] = _get_winpty_error_type()
        self._eof_event = threading.Event()
        self._reader_thread: threading.Thread | None = None
        self._loop: asyncio.AbstractEventLoop | None = None
        self._terminal_id = ""
        self._on_output: Callable[[bytes], None] | None = None

    @property
    def pid(self) -> int:
        """ConPTY 主 Shell PID。"""
        return self._pid

    @property
    def pgid(self) -> int:
        """Windows 下无 POSIX PGID 概念，统一映射为主 Shell PID。"""
        return self._pgid

    @property
    def is_closed(self) -> bool:
        """ConPTY 通道是否已关闭。"""
        return self._closed or self._proc is None

    def start_reading(
        self,
        loop: asyncio.AbstractEventLoop,
        *,
        terminal_id: str,
        read_chunk_bytes: int,
        on_output: Callable[[bytes], None],
    ) -> None:
        """启动后台守护线程持续读取 ConPTY 输出流并线程安全回调事件循环。"""
        if self._proc is None or self._reader_thread is not None:
            return
        self._loop = loop
        self._terminal_id = terminal_id
        self._on_output = on_output
        thread = threading.Thread(
            target=self._reader_loop,
            args=(self._proc, loop, read_chunk_bytes, on_output),
            name=f"winpty-reader:{terminal_id}",
            daemon=True,
        )
        self._reader_thread = thread
        thread.start()

    def _is_proc_alive_safe(self, proc: _WinPtyProcessProto) -> bool:
        """在状态锁保护下查询 `proc.isalive()`，防止关闭竞态下将 `proc.closed` 翻回 `False`。"""
        with self._state_lock:
            if self._closed:
                with contextlib.suppress(AttributeError):
                    proc.closed = True
                return False
            alive = proc.isalive()
            if self._closed:
                with contextlib.suppress(AttributeError):
                    proc.closed = True
                return False
            return alive

    def _reader_loop(
        self,
        proc: _WinPtyProcessProto,
        loop: asyncio.AbstractEventLoop,
        read_chunk_bytes: int,
        on_output: Callable[[bytes], None],
    ) -> None:
        try:
            while not self._closed:
                try:
                    text = proc.read(read_chunk_bytes)
                except (EOFError, OSError, RuntimeError, self._winpty_error):
                    break
                if not text:
                    try:
                        if not self._is_proc_alive_safe(proc):
                            break
                    except (OSError, RuntimeError, self._winpty_error):
                        break
                    continue
                encoded = text.encode("utf-8", errors="replace")
                if not encoded:
                    continue
                if loop.is_closed():
                    break
                with contextlib.suppress(RuntimeError):
                    loop.call_soon_threadsafe(on_output, encoded)
        finally:
            if self._closed:
                with contextlib.suppress(AttributeError):
                    proc.closed = True
            self._eof_event.set()

    def drain_output(self, read_chunk_bytes: int, on_output: Callable[[bytes], None]) -> None:
        """Windows 读线程已负责实时排空 ConPTY 管道，此处无需额外阻塞读取。"""
        _ = (read_chunk_bytes, on_output)

    def _decode_and_write_sync(self, payload: bytes) -> None:
        """在独占写锁内经增量 UTF-8 解码器解码并写入 ConPTY，保证多字节字符状态线程安全。"""
        with self._io_write_lock:
            proc = self._proc
            if proc is None or self._closed:
                raise PtyExitedError()
            text = self._utf8_decoder.decode(payload, final=False)
            if not text:
                return
            try:
                proc.write(text)
            except (EOFError, OSError, RuntimeError, self._winpty_error) as exc:
                raise PtyExitedError() from exc

    def _write_control_sync(self, control_char: str) -> None:
        """在独占写锁内直写 ASCII 控制字符（如 `\\x03`），绝不触碰或重置增量 UTF-8 解码器状态。"""
        with self._io_write_lock:
            proc = self._proc
            if proc is None or self._closed:
                raise PtyExitedError()
            try:
                proc.write(control_char)
            except (EOFError, OSError, RuntimeError, self._winpty_error) as exc:
                raise PtyExitedError() from exc

    async def write(self, payload: bytes) -> None:
        """异步向 ConPTY 写入 UTF-8 字节流（经写锁与增量解码器防止跨分块中文截断）。"""
        if self._closed or self._proc is None:
            raise PtyExitedError()
        await asyncio.to_thread(self._decode_and_write_sync, payload)

    def _resize_sync(self, rows: int, cols: int) -> None:
        proc = self._proc
        if proc is None or self._closed:
            raise PtyExitedError()
        try:
            proc.setwinsize(rows, cols)
        except (EOFError, OSError, RuntimeError, self._winpty_error) as exc:
            raise PtyExitedError() from exc

    async def resize(self, cols: int, rows: int) -> None:
        """异步调用 ConPTY `setwinsize(rows, cols)` 同步伪终端窗口尺寸。"""
        if self._closed or self._proc is None:
            raise PtyExitedError()
        await asyncio.to_thread(self._resize_sync, rows, cols)
        self._cols = cols
        self._rows = rows

    def foreground_pgid_nowait(self) -> int | None:
        """Windows ConPTY 无 `tcgetpgrp` 前台进程组概念，统一返回 `None`。"""
        return None

    def _terminate_job_object_sync(self) -> bool:
        """原子终止并关闭关联的 Windows Job Object（清除已脱离父 PID 链的孤儿孙进程）。"""
        with self._state_lock:
            job = self._job_object
            self._job_object = None
        if job is None:
            return False
        return job.terminate_and_close(exit_code=1)

    async def send_signal(self, sig_name: TerminalSignalName, sig: signal.Signals | None) -> None:
        """将标准终端信号语义映射为 Windows ConPTY 控制字符、Job Object 或进程树操作。"""
        _ = sig
        if self._closed or self._proc is None:
            raise PtyExitedError()
        if sig_name == "SIGINT":
            # 在同一写锁内直写 Ctrl+C (0x03)，仅中断前台命令且不破坏正在拼装的 UTF-8 字节序列
            await asyncio.to_thread(self._write_control_sync, "\x03")
            return
        if sig_name == "SIGQUIT":
            await asyncio.to_thread(self._write_control_sync, "\x1c")
            return
        if sig_name == "SIGTSTP":
            await asyncio.to_thread(self._write_control_sync, "\x1a")
            return
        if sig_name == "SIGWINCH":
            await self.resize(self._cols, self._rows)
            return
        if sig_name == "SIGCONT":
            return
        if sig_name in ("SIGHUP", "SIGTERM"):
            await asyncio.to_thread(terminate_process_tree_win_sync, self._pid, force=False, grace_sec=0.4)
            return
        if sig_name == "SIGKILL":
            await asyncio.to_thread(self._terminate_job_object_sync)
            await asyncio.to_thread(terminate_process_tree_win_sync, self._pid, force=True, grace_sec=0.1)

    def _poll_alive_and_status(self) -> tuple[bool, int | None]:
        proc = self._proc
        if self._closed or proc is None:
            return False, self._exit_status
        try:
            alive = self._is_proc_alive_safe(proc)
        except (OSError, RuntimeError, self._winpty_error):
            return False, self._exit_status
        if not alive:
            with contextlib.suppress(OSError, RuntimeError, self._winpty_error):
                status = proc.exitstatus
                if isinstance(status, int):
                    self._exit_status = status
            return False, self._exit_status
        return True, None

    async def wait_exit(self) -> int:
        """异步等待 ConPTY 主 Shell 退出并尽量等读线程排空尾日志后返回退出码。"""
        while True:
            alive, status = self._poll_alive_and_status()
            if not alive:
                break
            await asyncio.sleep(0.025)

        # 给守护读线程短暂窗口把退出前最后的 stdout 字节投递到事件循环
        await asyncio.to_thread(self._eof_event.wait, 0.25)
        # 让出一次事件循环调度，确保 call_soon_threadsafe 排入的输出全部进入环形缓冲
        await asyncio.sleep(0)

        if status is None:
            _, status = self._poll_alive_and_status()
        return int(status) if status is not None else 0

    async def reap_residual_members(self) -> None:
        """主 Shell 退出后通过 `TerminateJobObject` 与进程树强杀清场全部残留/脱离孤儿孙进程。"""
        await asyncio.to_thread(self._terminate_job_object_sync)
        if not await asyncio.to_thread(has_live_session_members_sync, self._pid):
            return
        await asyncio.to_thread(terminate_process_tree_win_sync, self._pid, force=True, grace_sec=0.2)
        await asyncio.to_thread(wait_session_gone_sync, self._pid, 0.5)

    async def terminate_gracefully(
        self,
        supervisor_task: asyncio.Task[None],
        config: PtyConfig,
    ) -> None:
        """先尝试优雅终止进程树，随后由 `TerminateJobObject` + `psutil.kill`/`taskkill /T /F` 彻底清场。"""
        grace = min(config.sigterm_grace_sec, 0.5)
        await asyncio.to_thread(terminate_process_tree_win_sync, self._pid, force=False, grace_sec=grace)
        if not supervisor_task.done():
            with contextlib.suppress(TimeoutError):
                await asyncio.wait_for(asyncio.shield(supervisor_task), timeout=min(0.4, config.sigterm_grace_sec))
        # 无条件收口 Job Object（即使主 Shell 已退出，仍可能残留脱离父 PID 链的孤儿孙进程）
        await asyncio.to_thread(self._terminate_job_object_sync)
        if not supervisor_task.done() or await asyncio.to_thread(has_live_session_members_sync, self._pid):
            await asyncio.to_thread(terminate_process_tree_win_sync, self._pid, force=True, grace_sec=0.2)
            await asyncio.to_thread(wait_session_gone_sync, self._pid, config.sigkill_wait_sec)
        self.close()

    async def force_kill(self, config: PtyConfig) -> None:
        """立即通过 `TerminateJobObject` 与进程树强杀 ConPTY 全部后代并关闭底层句柄。"""
        await asyncio.to_thread(self._terminate_job_object_sync)
        await asyncio.to_thread(terminate_process_tree_win_sync, self._pid, force=True, grace_sec=0.1)
        self.close()
        await asyncio.to_thread(wait_session_gone_sync, self._pid, config.sigkill_wait_sec)

    def close(self) -> None:
        """幂等关闭 ConPTY 通道、内部读 socket 与 Windows Job Object，防止资源泄漏或析构误杀。"""
        with self._state_lock:
            if self._closed:
                return
            self._closed = True
            proc = self._proc
            self._proc = None
            job = self._job_object
            self._job_object = None
        if job is not None:
            job.terminate_and_close(exit_code=1)
        if proc is not None:
            _close_winpty_transport_sync(proc)


def _spawn_win_pty_sync(
    argv: Sequence[str],
    cwd: str,
    env: Mapping[str, str],
    cols: int,
    rows: int,
) -> WinConPtyBackend:
    pty_cls = _load_winpty_process_class()
    winpty_err = _get_winpty_error_type()
    win_env = _prepare_win_env(env)
    try:
        proc = pty_cls.spawn(list(argv), cwd=cwd, env=win_env, dimensions=(rows, cols))
    except (OSError, RuntimeError, ValueError, winpty_err) as exc:
        log.warning(
            "启动 Windows ConPTY 终端失败",
            event_name="workspace_winpty_spawn_failed",
            argv=list(argv[:2]),
            cwd=cwd,
            error=str(exc),
        )
        raise PtyError(f"Failed to spawn Windows ConPTY terminal: {exc}") from exc
    job_object = _bind_conpty_job_object_sync(int(proc.pid))
    return WinConPtyBackend(proc=proc, cols=cols, rows=rows, job_object=job_object)


async def spawn_win_pty(
    *,
    argv: Sequence[str],
    cwd: str,
    env: Mapping[str, str],
    cols: int,
    rows: int,
) -> WinConPtyBackend:
    """在工作线程中启动 Windows ConPTY 终端进程，绝不阻塞事件循环。"""
    spawn_task = asyncio.ensure_future(asyncio.to_thread(_spawn_win_pty_sync, argv, cwd, env, cols, rows))
    try:
        return await asyncio.shield(spawn_task)
    except asyncio.CancelledError:
        with contextlib.suppress(BaseException):
            leaked = await spawn_task
            await asyncio.to_thread(terminate_process_tree_win_sync, leaked.pid, force=True, grace_sec=0.1)
            leaked.close()
        raise


__all__ = [
    "WinConPtyBackend",
    "spawn_win_pty",
]
