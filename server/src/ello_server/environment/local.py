"""LocalEnvironment：本机文件系统与子进程。"""

import asyncio
import codecs
import inspect
import os
import shutil
import signal
import stat
import sysconfig
from collections.abc import Mapping
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Literal, overload

from .base import DEFAULT_MAX_OUTPUT_BYTES, CommandResult, EntryInfo, FileType, OutputHandler

_KILL_GRACE_SECONDS = 2.0
_READ_CHUNK = 65536


class LocalEnvironment:
    """在本机执行目录中读写文件和运行命令；完全信任执行，不限制路径范围。

    构造时 cwd 解析为绝对路径；不存在时抛 FileNotFoundError，不是目录时抛 NotADirectoryError。
    `env` 是子进程的完整环境变量，None 时在构造时取 `os.environ` 的快照；本类不修改 PATH。
    """

    def __init__(self, cwd: Path, *, env: Mapping[str, str] | None = None) -> None:
        self._cwd = cwd.resolve(strict=True)
        if not self._cwd.is_dir():
            raise NotADirectoryError(str(self._cwd))
        self._files = LocalFileSystem(self._cwd)
        self._commands = LocalCommands(self._cwd, dict(os.environ if env is None else env))

    @property
    def cwd(self) -> Path:
        """执行目录的绝对路径。"""
        return self._cwd

    @property
    def files(self) -> "LocalFileSystem":
        """本机文件操作。"""
        return self._files

    @property
    def commands(self) -> "LocalCommands":
        """本机子进程。"""
        return self._commands


class LocalFileSystem:
    """本机文件操作；阻塞 IO 通过 `asyncio.to_thread` 执行。"""

    def __init__(self, cwd: Path) -> None:
        self._cwd = cwd

    @overload
    async def read(self, path: str | Path, format: Literal["text"] = "text") -> str: ...
    @overload
    async def read(self, path: str | Path, format: Literal["bytes"]) -> bytes: ...
    async def read(self, path: str | Path, format: Literal["text", "bytes"] = "text") -> str | bytes:
        """读取文件；text 按 UTF-8 解码，非法字节替换为 U+FFFD。"""
        data = await asyncio.to_thread(self._resolve(path).read_bytes)
        return data if format == "bytes" else data.decode("utf-8", errors="replace")

    async def write(self, path: str | Path, data: str | bytes) -> EntryInfo:
        """覆盖写入文件，自动创建父目录；内容原样写入，不转换换行符。"""
        target = self._resolve(path)
        payload = data.encode("utf-8") if isinstance(data, str) else data

        def write() -> EntryInfo:
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(payload)
            return _entry(target)

        return await asyncio.to_thread(write)

    async def get_info(self, path: str | Path) -> EntryInfo:
        """返回条目信息；符号链接的大小、权限和修改时间取自链接目标。"""
        return await asyncio.to_thread(_entry, self._resolve(path))

    async def exists(self, path: str | Path) -> bool:
        """条目是否存在。"""
        return await asyncio.to_thread(self._resolve(path).exists)

    async def list(self, path: str | Path, depth: int = 1) -> list[EntryInfo]:
        """按名称顺序列出 depth 层以内的条目，不进入符号链接目录。

        Raises:
            ValueError: depth 小于 1。
        """
        if depth < 1:
            raise ValueError("depth must be at least 1")
        return await asyncio.to_thread(_walk, self._resolve(path), depth)

    def _resolve(self, path: str | Path) -> Path:
        return Path(os.path.normpath(self._cwd / path))


def _entry(path: Path) -> EntryInfo:
    link = path.lstat()
    is_link = stat.S_ISLNK(link.st_mode)
    try:
        info = path.stat() if is_link else link
    except FileNotFoundError:
        info = link  # 悬空链接
    if is_link:
        kind = FileType.SYMLINK
    else:
        kind = FileType.DIR if stat.S_ISDIR(info.st_mode) else FileType.FILE
    return EntryInfo(
        name=path.name,
        path=path,
        type=kind,
        size=info.st_size,
        mode=stat.S_IMODE(info.st_mode),
        modified_time=datetime.fromtimestamp(info.st_mtime, UTC),
        symlink_target=Path(os.readlink(path)) if is_link else None,
    )


def _walk(root: Path, depth: int) -> list[EntryInfo]:
    entries: list[EntryInfo] = []
    for child in sorted(root.iterdir()):
        entry = _entry(child)
        entries.append(entry)
        if depth > 1 and entry.type == FileType.DIR:
            entries.extend(_walk(child, depth - 1))
    return entries


class LocalCommands:
    """以独立进程组运行 `bash -c`；stdin 为 /dev/null。"""

    def __init__(self, cwd: Path, env: Mapping[str, str]) -> None:
        self._cwd = cwd
        self._env = env

    async def run(
        self,
        cmd: str,
        *,
        cwd: str | Path | None = None,
        envs: Mapping[str, str] | None = None,
        timeout: float | None = None,
        max_output_bytes: int = DEFAULT_MAX_OUTPUT_BYTES,
        on_stdout: OutputHandler | None = None,
        on_stderr: OutputHandler | None = None,
    ) -> CommandResult:
        """运行命令直到结束；非零退出码不抛异常。

        超时或取消时向进程组发送 SIGTERM，2 秒后 SIGKILL。

        Raises:
            TimeoutError: 超过 timeout 秒。
        """
        process = await asyncio.create_subprocess_exec(
            "bash",
            "-c",
            cmd,
            cwd=self._cwd / cwd if cwd is not None else self._cwd,
            env={**self._env, **(envs or {})},
            stdin=asyncio.subprocess.DEVNULL,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            start_new_session=True,
        )
        assert process.stdout is not None and process.stderr is not None
        stdout, stderr = _Capture(max_output_bytes, on_stdout), _Capture(max_output_bytes, on_stderr)
        try:
            async with asyncio.timeout(timeout):
                await asyncio.gather(stdout.consume(process.stdout), stderr.consume(process.stderr))
                exit_code = await process.wait()
        except BaseException:
            await _terminate(process)
            raise
        return CommandResult(stdout.text(), stderr.text(), exit_code)


def link_bundled_tools(directory: Path) -> Path:
    """在 directory 中建立只指向 bundled `rg` 的符号链接并返回 directory。

    bundled rg 由 Server 依赖 `ripgrep-bin` 安装在 Python 环境的 scripts 目录；只链接它，同目录中
    Server 自己的 `python`、`pytest` 不会因此出现在命令的 PATH 上。找不到时只创建空目录。链接
    已存在且指向同一目标时不改动；否则以临时名创建后 `os.replace`，多个进程同时调用也安全。

    Raises:
        OSError: 目录无法创建。
    """
    directory.mkdir(parents=True, exist_ok=True)
    if (found := shutil.which("rg", path=sysconfig.get_path("scripts"))) is None:
        return directory
    target, link = Path(found).resolve(), directory / "rg"
    if link.is_symlink() and Path(os.readlink(link)) == target:
        return directory
    temporary = directory / f".rg-{os.getpid()}"
    temporary.unlink(missing_ok=True)
    temporary.symlink_to(target)
    os.replace(temporary, link)
    return directory


async def _terminate(process: asyncio.subprocess.Process) -> None:
    _signal_group(process.pid, signal.SIGTERM)
    try:
        await asyncio.wait_for(process.wait(), _KILL_GRACE_SECONDS)
    except TimeoutError:
        pass
    finally:
        # bash 退出后组内子进程仍可能存活，统一 SIGKILL 收尾。
        _signal_group(process.pid, signal.SIGKILL)
    await process.wait()


def _signal_group(pid: int, sig: signal.Signals) -> None:
    try:
        os.killpg(pid, sig)
    except ProcessLookupError:
        pass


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
        while chunk := await stream.read(_READ_CHUNK):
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
