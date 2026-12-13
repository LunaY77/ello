"""LocalEnvironment：本机文件系统与子进程。"""

import asyncio
import codecs
import contextlib
import errno
import inspect
import os
import platform
import shutil
import stat
import sys
import sysconfig
import time
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Literal, overload
from uuid import uuid4

from loguru import logger

from ._process import (
    READ_CHUNK,
    LocalProcess,
    WinJobObject,
    attach_process_to_job,
    ensure_win32_executable_in_env,
    kill_remaining_group,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    shell_command_argv,
    terminate_group,
)
from .base import (
    DEFAULT_MAX_OUTPUT_BYTES,
    CommandResult,
    CommandTimeoutError,
    EntryInfo,
    FileType,
    OutputHandler,
)


class LocalEnvironment:
    """在本机执行目录中读写文件和运行命令；完全信任执行，不限制路径范围。

    构造时 cwd 解析为绝对路径；不存在时抛 FileNotFoundError，不是目录时抛 NotADirectoryError。
    `env` 是子进程的完整环境变量，None 时在构造时取 `os.environ` 的快照；本类不修改 PATH。
    """

    def __init__(self, cwd: Path, *, env: Mapping[str, str] | None = None, roots: tuple[Path, ...] = ()) -> None:
        self._cwd = cwd.resolve(strict=True)
        if not self._cwd.is_dir():
            raise NotADirectoryError(str(self._cwd))
        self._platform = f"{platform.system()} {platform.release()}"
        self._files = LocalFileSystem(self._cwd, roots)
        self._commands = LocalCommands(self._cwd, dict(os.environ if env is None else env), roots)

    @property
    def cwd(self) -> Path:
        """执行目录的绝对路径。"""
        return self._cwd

    @property
    def platform(self) -> str:
        """本机操作系统平台标识。"""
        return self._platform

    @property
    def files(self) -> "LocalFileSystem":
        """本机文件操作。"""
        return self._files

    @property
    def commands(self) -> "LocalCommands":
        """本机子进程。"""
        return self._commands

    async def aclose(self) -> None:
        """终止由它 spawn 且仍在运行的全部进程组；之后 spawn 抛 RuntimeError。幂等。"""
        await self._commands.aclose()


class LocalFileSystem:
    """本机文件操作；阻塞 IO 通过 `asyncio.to_thread` 执行。"""

    def __init__(self, cwd: Path, roots: tuple[Path, ...] = ()) -> None:
        self._roots = tuple(p.resolve() for p in roots)
        self._cwd = cwd

    @overload
    async def read(self, path: str | Path, format: Literal["text"] = "text") -> str: ...
    @overload
    async def read(self, path: str | Path, format: Literal["bytes"]) -> bytes: ...
    async def read(self, path: str | Path, format: Literal["text", "bytes"] = "text") -> str | bytes:
        """读取文件；text 按 UTF-8 解码，非法字节替换为 U+FFFD。"""

        def _read_bytes() -> bytes:
            target = self._resolve(path)
            if target.is_dir():
                raise IsADirectoryError(errno.EISDIR, os.strerror(errno.EISDIR), str(target))
            return target.read_bytes()

        data = await asyncio.to_thread(_read_bytes)
        return data if format == "bytes" else data.decode("utf-8", errors="replace")

    async def write(self, path: str | Path, data: str | bytes) -> EntryInfo:
        """覆盖写入文件，自动创建父目录；内容原样写入，不转换换行符。"""
        payload = data.encode("utf-8") if isinstance(data, str) else data

        def write() -> EntryInfo:
            target = self._resolve(path)
            if target.is_dir():
                raise IsADirectoryError(errno.EISDIR, os.strerror(errno.EISDIR), str(target))
            target.parent.mkdir(parents=True, exist_ok=True)
            temporary = target.parent / f".{target.name}.tmp-{os.getpid()}-{uuid4().hex[:8]}"
            try:
                temporary.write_bytes(payload)
                _replace_atomic(temporary, target)
            except BaseException:
                temporary.unlink(missing_ok=True)
                raise
            return _entry(target)

        return await asyncio.to_thread(write)

    async def get_info(self, path: str | Path) -> EntryInfo:
        """返回条目信息；符号链接的大小、权限和修改时间取自链接目标。"""
        return await asyncio.to_thread(lambda: _entry(self._resolve(path)))

    async def exists(self, path: str | Path) -> bool:
        """条目是否存在。"""

        def check() -> bool:
            try:
                target = self._resolve(path)
            except PermissionError:
                return False
            return target.exists()

        return await asyncio.to_thread(check)

    async def list(self, path: str | Path, depth: int = 1) -> list[EntryInfo]:
        """按名称顺序列出 depth 层以内的条目，不进入符号链接目录。

        Raises:
            ValueError: depth 小于 1。
        """
        if depth < 1:
            raise ValueError("depth must be at least 1")
        return await asyncio.to_thread(lambda: _walk(self._resolve(path), depth))

    async def remove(self, path: str | Path) -> None:
        """删除文件、符号链接本身或连同内容删除目录；递归时不跟随符号链接。

        Raises:
            FileNotFoundError: 条目不存在。
        """
        await asyncio.to_thread(lambda: _remove(self._resolve(path)))

    async def rename(self, old_path: str | Path, new_path: str | Path) -> EntryInfo:
        """移动条目，自动创建 new_path 的父目录，返回新位置的信息；不覆盖已有条目。

        同一文件系统内是一次原子 `os.rename`；跨文件系统时复制后删除。

        Raises:
            FileNotFoundError: old_path 不存在。
            FileExistsError: new_path 已存在（含悬空符号链接）。
        """
        return await asyncio.to_thread(lambda: _rename(self._resolve(old_path), self._resolve(new_path)))

    async def make_dir(self, path: str | Path) -> bool:
        """递归创建目录；新建返回 True，目录已存在返回 False。

        Raises:
            FileExistsError: 同名的非目录条目已存在。
            NotADirectoryError: 某一级父路径是文件。
        """
        return await asyncio.to_thread(lambda: _make_dir(self._resolve(path)))

    def _resolve(self, path: str | Path) -> Path:
        target = Path(os.path.normpath(self._cwd / path))
        if self._roots and not any(target.resolve().is_relative_to(root) for root in self._roots):
            raise PermissionError("路径不在授权目录内")
        return target


def _entry(path: Path) -> EntryInfo:
    link = path.lstat()
    is_link = stat.S_ISLNK(link.st_mode)
    try:
        info = path.stat() if is_link else link
    except FileNotFoundError:
        info = link  # 悬空链接
    kind = FileType.SYMLINK if is_link else FileType.DIR if stat.S_ISDIR(info.st_mode) else FileType.FILE
    return EntryInfo(
        name=path.name,
        path=path,
        type=kind,
        size=info.st_size,
        mode=stat.S_IMODE(info.st_mode),
        modified_time=datetime.fromtimestamp(info.st_mtime, UTC),
        symlink_target=Path(os.readlink(path)) if is_link else None,
        real_path=Path(os.path.realpath(path)),
    )


def _remove(path: Path) -> None:
    if stat.S_ISDIR(path.lstat().st_mode):
        shutil.rmtree(path)
    else:
        path.unlink()


def _rename(old: Path, new: Path) -> EntryInfo:
    old_stat = old.lstat()  # 不存在时抛 FileNotFoundError，悬空符号链接也可以移动
    if os.path.lexists(new):
        raise FileExistsError(errno.EEXIST, os.strerror(errno.EEXIST), str(new))
    if stat.S_ISDIR(old_stat.st_mode) and new.is_relative_to(old):
        raise OSError(errno.EINVAL, "Cannot move a directory into itself", str(new))
    new.parent.mkdir(parents=True, exist_ok=True)
    shutil.move(old, new)
    return _entry(new)


def _make_dir(path: Path) -> bool:
    try:
        path.mkdir(parents=True)
    except FileExistsError:
        for parent in path.parents:
            if parent.exists() and not parent.is_dir():
                raise NotADirectoryError(errno.ENOTDIR, os.strerror(errno.ENOTDIR), str(parent)) from None
        if not path.is_dir():
            raise
        return False
    return True


def _walk(root: Path, depth: int) -> list[EntryInfo]:
    if not root.exists():
        raise FileNotFoundError(errno.ENOENT, os.strerror(errno.ENOENT), str(root))
    if not root.is_dir():
        raise NotADirectoryError(errno.ENOTDIR, os.strerror(errno.ENOTDIR), str(root))
    entries: list[EntryInfo] = []
    for child in sorted(root.iterdir()):
        entry = _entry(child)
        entries.append(entry)
        if depth > 1 and entry.type == FileType.DIR:
            entries.extend(_walk(child, depth - 1))
    return entries


class LocalCommands:
    """以独立进程组运行 `bash -c`：`run` 等待结束，`spawn` 启动后台进程并追踪到它结束。"""

    def __init__(self, cwd: Path, env: Mapping[str, str], roots: tuple[Path, ...] = ()) -> None:
        self._cwd = cwd
        self._env = env
        self._roots = tuple(p.resolve() for p in roots)
        self._processes: set[LocalProcess] = set()
        self._closed = False

    @property
    def base_env(self) -> Mapping[str, str]:
        """命令执行器的只读基础环境变量快照。"""
        return self._env

    async def run(
        self,
        cmd: str | Sequence[str],
        *,
        cwd: str | Path | None = None,
        envs: Mapping[str, str] | None = None,
        timeout: float | None = None,
        max_output_bytes: int = DEFAULT_MAX_OUTPUT_BYTES,
        on_stdout: OutputHandler | None = None,
        on_stderr: OutputHandler | None = None,
    ) -> CommandResult:
        """运行命令直到结束；非零退出码不抛异常。

        `cmd` 为字符串时以 `bash -c` 运行，为非空序列时直接以 argv 启动。
        超时或取消时向进程组发送 SIGTERM，2 秒后 SIGKILL。stdin 为 /dev/null。

        Raises:
            TimeoutError: 超过 timeout 秒。
            ValueError: `cmd` 为空序列。
        """
        merged_env = {**self._env, **(envs or {})}
        argv = _command_argv(cmd, env=merged_env)
        workdir = await asyncio.to_thread(self._workdir, cwd)
        creating = asyncio.ensure_future(
            asyncio.create_subprocess_exec(
                *argv,
                cwd=workdir,
                env=merged_env,
                stdin=asyncio.subprocess.DEVNULL,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.PIPE,
                **process_group_spawn_kwargs(),
            )
        )
        try:
            process = await asyncio.shield(creating)
        except asyncio.CancelledError:
            with contextlib.suppress(Exception):
                process = await creating
                if process.returncode is None:
                    job_cancel = attach_process_to_job(process.pid)
                    try:
                        await asyncio.shield(terminate_group(process.pid, process.wait, job_handle=job_cancel))
                    finally:
                        if job_cancel is not None:
                            job_cancel.close()
            raise
        if process.stdout is None or process.stderr is None:
            raise RuntimeError("subprocess pipes missing")
        job = attach_process_to_job(process.pid)
        logger.debug("Started command pid={} cwd={}", process.pid, workdir)
        stdout, stderr = _Capture(max_output_bytes, on_stdout), _Capture(max_output_bytes, on_stderr)
        stdout_task = asyncio.create_task(stdout.consume(process.stdout))
        stderr_task = asyncio.create_task(stderr.consume(process.stderr))
        watcher_task = asyncio.create_task(_watch_exited_children(process, stdout_task, stderr_task, job=job))
        try:
            async with asyncio.timeout(timeout):
                await asyncio.gather(stdout_task, stderr_task)
                exit_code = await process.wait()
        except TimeoutError as exc:
            logger.warning("Command pid={} timed out after {}s", process.pid, timeout)
            await _cleanup_run_group(process, job=job)
            await _cancel_tasks(watcher_task, stdout_task, stderr_task)
            raise CommandTimeoutError(
                f"Command timed out after {timeout}s",
                stdout=stdout.text(),
                stderr=stderr.text(),
            ) from exc
        except BaseException:
            await _cleanup_run_group(process, job=job)
            await _cancel_tasks(watcher_task, stdout_task, stderr_task)
            raise
        finally:
            await _cancel_tasks(watcher_task)
            if job is not None:
                job.close()
        await asyncio.shield(kill_remaining_group(process.pid))
        logger.debug("Command pid={} exited with code={}", process.pid, exit_code)
        return CommandResult(stdout.text(), stderr.text(), exit_code)

    async def spawn(
        self,
        cmd: str,
        *,
        cwd: str | Path | None = None,
        envs: Mapping[str, str] | None = None,
    ) -> LocalProcess:
        """启动后台进程并立即返回；stdin 是管道，stderr 合并进 stdout，没有超时。

        Raises:
            OSError: 无法启动 bash，或 cwd 不存在；不留下进程。
            RuntimeError: Environment 已关闭。
        """
        if self._closed:
            raise RuntimeError("Environment is closed")
        workdir = await asyncio.to_thread(self._workdir, cwd)
        process = await LocalProcess.start(
            cmd, cwd=workdir, env={**self._env, **(envs or {})}, on_finished=self._processes.discard
        )
        # aclose 可能在启动途中发生，那时它看不到这个进程。
        if self._closed:
            await process.kill()
            raise RuntimeError("Environment is closed")
        self._processes.add(process)
        logger.debug("Spawned background process pid={} cwd={}", process.pid, workdir)
        return process

    async def aclose(self) -> None:
        """拒绝之后的 spawn，并发终止仍在运行的后台进程并等待它们结束；幂等。"""
        self._closed = True
        if self._processes:
            logger.debug("Closing LocalCommands with {} active background processes", len(self._processes))
        await asyncio.gather(*(process.kill() for process in self._processes))

    def _workdir(self, cwd: str | Path | None) -> Path:
        target = Path(os.path.normpath(self._cwd / cwd)) if cwd is not None else self._cwd
        if self._roots and not any(target.resolve().is_relative_to(root) for root in self._roots):
            raise PermissionError("工作目录不在授权目录内")
        return target


def _replace_atomic(src: Path, dst: Path) -> None:
    """原子替换目标文件；Windows 下对杀软/索引短暂占用引发的 `PermissionError` 做短退避重试。"""
    if sys.platform != "win32":
        os.replace(src, dst)
        return
    for attempt in range(5):
        try:
            os.replace(src, dst)
        except PermissionError:
            if attempt == 4:
                raise
            time.sleep(0.05 * (attempt + 1))
        else:
            return


def _command_argv(cmd: str | Sequence[str], *, env: Mapping[str, str] | None = None) -> tuple[str, ...]:
    if isinstance(cmd, str):
        argv = shell_command_argv(cmd, env=env)
    else:
        raw = tuple(cmd)
        if not raw:
            raise ValueError("command argv must not be empty")
        argv = resolve_argv_executable(raw, env=env)
    ensure_win32_executable_in_env(argv, env=env)
    return argv


async def _cleanup_run_group(process: asyncio.subprocess.Process, *, job: WinJobObject | None = None) -> None:
    if process.returncode is None:
        await asyncio.shield(terminate_group(process.pid, process.wait, job_handle=job))
    else:
        await asyncio.shield(kill_remaining_group(process.pid, job_handle=job))


async def _cancel_tasks(*tasks: asyncio.Task[None]) -> None:
    for task in tasks:
        if not task.done():
            task.cancel()
    await asyncio.gather(*tasks, return_exceptions=True)


async def _watch_exited_children(
    process: asyncio.subprocess.Process,
    stdout_task: asyncio.Task[None],
    stderr_task: asyncio.Task[None],
    *,
    job: WinJobObject | None = None,
) -> None:
    """主进程退出后等待 0.5s 刷缓冲，若残留子进程仍占用管道 FD 则强杀进程组防挂死。"""
    while process.returncode is None:
        if stdout_task.done() and stderr_task.done():
            return
        await asyncio.sleep(0.025)
    if stdout_task.done() and stderr_task.done():
        return
    await asyncio.sleep(0.5)
    if not (stdout_task.done() and stderr_task.done()):
        await asyncio.shield(kill_remaining_group(process.pid, job_handle=job))


def _bundled_rg_up_to_date(link: Path, target: Path) -> bool:
    if link.is_symlink():
        with contextlib.suppress(OSError):
            return Path(os.readlink(link)) == target
    if sys.platform == "win32" and link.is_file():
        with contextlib.suppress(OSError):
            lst, tst = link.stat(), target.stat()
            if (lst.st_dev, lst.st_ino) == (tst.st_dev, tst.st_ino):
                return True
            return lst.st_size == tst.st_size and lst.st_mtime_ns == tst.st_mtime_ns
    return False


def _materialize_bundled_rg(temporary: Path, target: Path) -> None:
    try:
        temporary.symlink_to(target)
    except OSError:
        if sys.platform != "win32":
            raise
    else:
        return
    try:
        os.link(target, temporary)
    except OSError:
        shutil.copy2(target, temporary)


def link_bundled_tools(directory: Path) -> Path:
    """在 directory 中建立只指向 bundled `rg` 的链接并返回 directory。

    bundled rg 由 Server 依赖 `ripgrep-bin` 安装在 Python 环境的 scripts 目录；只暴露它，同目录中
    Server 自己的 `python`、`pytest` 不会因此出现在命令的 PATH 上。找不到时只创建空目录。
    POSIX 使用符号链接；Windows 下若缺少符号链接权限则自动回退硬链接或复制，并保留 `.exe` 后缀。

    Raises:
        OSError: 目录无法创建。
    """
    directory.mkdir(parents=True, exist_ok=True)
    if (found := shutil.which("rg", path=sysconfig.get_path("scripts"))) is None:
        return directory
    target = Path(found).resolve()
    link = directory / target.name
    if _bundled_rg_up_to_date(link, target):
        return directory
    temporary = directory / f".{target.name}-{os.getpid()}-{uuid4().hex[:8]}"
    try:
        _materialize_bundled_rg(temporary, target)
        os.replace(temporary, link)
    except BaseException:
        temporary.unlink(missing_ok=True)
        raise
    return directory


@dataclass
class _Capture:
    """一个输出流：回调收到全部增量文本，结果只保留头尾各一半字节。"""

    limit: int
    handler: OutputHandler | None
    total: int = 0
    head: bytearray = field(default_factory=bytearray)
    tail: bytearray = field(default_factory=bytearray)
    decoder: codecs.IncrementalDecoder = field(
        default_factory=lambda: codecs.getincrementaldecoder("utf-8")(errors="replace")
    )

    async def consume(self, stream: asyncio.StreamReader) -> None:
        while chunk := await stream.read(READ_CHUNK):
            self._keep(chunk)
            await self._emit(self.decoder.decode(chunk))
        await self._emit(self.decoder.decode(b"", final=True))

    def text(self) -> str:
        omitted = self.total - len(self.head) - len(self.tail)
        if omitted <= 0:
            return (self.head + self.tail).decode("utf-8", errors="replace")
        head, tail = self.head.decode("utf-8", errors="replace"), self.tail.decode("utf-8", errors="replace")
        return f"{head}\n[... {omitted} bytes omitted ...]\n{tail}"

    def _keep(self, chunk: bytes) -> None:
        self.total += len(chunk)
        room = self.limit // 2 - len(self.head)
        if room > 0:
            self.head += chunk[:room]
            chunk = chunk[room:]
        self.tail += chunk
        del self.tail[: max(0, len(self.tail) - (self.limit - self.limit // 2))]

    async def _emit(self, text: str) -> None:
        if text and self.handler is not None and inspect.isawaitable(result := self.handler(text)):
            await result
