"""Environment 端口：工具读写文件和运行命令所在的执行环境，以及端口使用的数据类型。

结构参考 E2B 的 `sandbox.files` / `sandbox.commands`。失败使用 Python 内置异常
（FileNotFoundError、IsADirectoryError、NotADirectoryError、PermissionError、
FileExistsError、TimeoutError、BrokenPipeError），不定义平行异常树。
"""

from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from datetime import datetime
from enum import StrEnum
from pathlib import Path
from typing import Literal, Protocol, overload

type OutputHandler = Callable[[str], Awaitable[None] | None]

DEFAULT_MAX_OUTPUT_BYTES = 1_048_576
PROCESS_BUFFER_CHARS = 1_000_000


class FileType(StrEnum):
    """文件系统条目的类型。"""

    FILE = "file"
    DIR = "dir"
    SYMLINK = "symlink"


@dataclass(frozen=True)
class EntryInfo:
    """文件系统条目的信息；`path` 为绝对路径，`modified_time` 为 UTC。"""

    name: str
    path: Path
    type: FileType
    size: int
    mode: int
    modified_time: datetime
    symlink_target: Path | None = None
    real_path: Path | None = None


@dataclass(frozen=True)
class CommandResult:
    """命令结束后的输出和退出码；每个流可能已按上限截断。"""

    stdout: str
    stderr: str
    exit_code: int


class CommandTimeoutError(TimeoutError):
    """命令超时异常，携带超时前已截获的头尾 stdout 与 stderr。"""

    def __init__(self, message: str, *, stdout: str = "", stderr: str = "") -> None:
        super().__init__(message)
        self.stdout = stdout
        self.stderr = stderr


@dataclass(frozen=True)
class ProcessOutput:
    """后台进程从游标起的一段合并输出。

    `text` 是 `[max(offset, start), next_offset)` 的输出；`dropped` 是 offset 之后已被缓冲丢弃、
    没有返回的字符数；`exit_code` 非 None 时 `next_offset` 之后不会再有输出。
    """

    text: str
    next_offset: int
    dropped: int
    exit_code: int | None


class FileSystem(Protocol):
    """执行环境中的文件；相对路径以 Environment.cwd 为基准解析。"""

    @overload
    async def read(self, path: str | Path, format: Literal["text"] = "text") -> str: ...
    @overload
    async def read(self, path: str | Path, format: Literal["bytes"]) -> bytes: ...
    async def read(self, path: str | Path, format: Literal["text", "bytes"] = "text") -> str | bytes:
        """读取文件；text 按 UTF-8 解码，非法字节替换为 U+FFFD。"""
        ...

    async def write(self, path: str | Path, data: str | bytes) -> EntryInfo:
        """覆盖写入文件，自动创建父目录，返回写入后的信息。"""
        ...

    async def get_info(self, path: str | Path) -> EntryInfo:
        """返回条目信息。"""
        ...

    async def exists(self, path: str | Path) -> bool:
        """条目是否存在。"""
        ...

    async def list(self, path: str | Path, depth: int = 1) -> list[EntryInfo]:
        """列出目录下 depth 层以内的条目（depth ≥ 1），不跟随符号链接目录。"""
        ...

    async def remove(self, path: str | Path) -> None:
        """删除文件、符号链接本身或整个目录；递归时不跟随符号链接。"""
        ...

    async def rename(self, old_path: str | Path, new_path: str | Path) -> EntryInfo:
        """移动条目到 new_path，自动创建父目录，返回新位置的信息；new_path 已存在时抛 FileExistsError。"""
        ...

    async def make_dir(self, path: str | Path) -> bool:
        """递归创建目录；新建返回 True，目录已存在返回 False。"""
        ...


class Process(Protocol):
    """一个后台进程：有上限的合并输出缓冲、stdin 管道和进程组终止。"""

    async def read(self, offset: int = 0, *, timeout: float = 0) -> ProcessOutput:
        """返回 offset 起的输出；没有新输出且进程仍在运行时最多等待 timeout 秒。

        Raises:
            ValueError: offset 小于 0 或大于已产生的输出总量。
        """
        ...

    async def write_stdin(self, data: str) -> None:
        """按 UTF-8 写入 stdin 并等待数据交给管道；不追加换行。

        Raises:
            BrokenPipeError: stdin 已关闭、进程已退出或管道已断开。
        """
        ...

    async def close_stdin(self) -> None:
        """关闭 stdin，进程随后读到 EOF；幂等。"""
        ...

    async def wait(self) -> int:
        """等待进程结束且输出读完，返回退出码；被信号终止时为 -signum。"""
        ...

    async def kill(self) -> None:
        """终止整个进程组并等待输出读完；幂等，调用方被取消时终止照常完成。"""
        ...


class Commands(Protocol):
    """在执行环境中运行 shell 命令。"""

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

        `cmd` 为字符串时以 `bash -c` 运行，为非空参数序列时直接以 argv 启动子进程。
        回调收到全部输出；结果中每个流超过 `max_output_bytes` 时保留头尾各一半。
        超时或取消时终止整个进程组。

        Raises:
            TimeoutError: 超过 timeout 秒。
            ValueError: `cmd` 为空序列。
        """
        ...

    async def spawn(
        self,
        cmd: str,
        *,
        cwd: str | Path | None = None,
        envs: Mapping[str, str] | None = None,
    ) -> Process:
        """以 `bash -c` 启动后台进程并立即返回；stdin 是管道，stderr 合并进 stdout。

        Raises:
            OSError: 无法启动 bash，或 cwd 不存在。
            RuntimeError: Environment 已关闭。
        """
        ...


class Environment(Protocol):
    """工具读写文件和运行命令的执行环境；按会话绑定。"""

    @property
    def cwd(self) -> Path:
        """执行目录。"""
        ...

    @property
    def platform(self) -> str:
        """运行环境平台标识（例如 `Darwin 24.3.0` 或 `Linux 6.8.0`）。"""
        ...

    @property
    def files(self) -> FileSystem:
        """文件操作。"""
        ...

    @property
    def commands(self) -> Commands:
        """命令执行。"""
        ...

    async def aclose(self) -> None:
        """终止它 spawn 且仍在运行的全部进程组；幂等。"""
        ...
