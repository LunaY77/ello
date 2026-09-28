"""Environment 端口：工具读写文件和运行命令所在的执行环境，以及端口使用的数据类型。

结构参考 E2B 的 `sandbox.files` / `sandbox.commands`。失败使用 Python 内置异常
（FileNotFoundError、IsADirectoryError、NotADirectoryError、PermissionError、
FileExistsError、TimeoutError），不定义平行异常树。
"""

from collections.abc import Awaitable, Callable, Mapping
from dataclasses import dataclass
from datetime import datetime
from enum import StrEnum
from pathlib import Path
from typing import Literal, Protocol, overload

type OutputHandler = Callable[[str], None | Awaitable[None]]

DEFAULT_MAX_OUTPUT_BYTES = 1_048_576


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


@dataclass(frozen=True)
class CommandResult:
    """命令结束后的输出和退出码；每个流可能已按上限截断。"""

    stdout: str
    stderr: str
    exit_code: int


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


class Commands(Protocol):
    """在执行环境中运行 shell 命令。"""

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
        """以 `bash -c` 运行命令直到结束；非零退出码不抛异常。

        回调收到全部输出；结果中每个流超过 `max_output_bytes` 时保留头尾各一半。
        超时或取消时终止整个进程组。

        Raises:
            TimeoutError: 超过 timeout 秒。
        """
        ...


class Environment(Protocol):
    """工具读写文件和运行命令的执行环境；按会话绑定。"""

    @property
    def cwd(self) -> Path:
        """执行目录。"""
        ...

    @property
    def files(self) -> FileSystem:
        """文件操作。"""
        ...

    @property
    def commands(self) -> Commands:
        """命令执行。"""
        ...
