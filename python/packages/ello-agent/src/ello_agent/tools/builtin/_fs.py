"""文件类工具共用的路径解析、路径显示、异常转换和行号格式。"""

import os
from collections.abc import Generator
from contextlib import contextmanager
from pathlib import Path

from ello_agent.environment import EntryInfo, Environment
from ello_agent.errors import ToolError

MAX_LINE_CHARS = 2000


def resolve(env: Environment, path: str | Path) -> Path:
    """把参数中的路径解析为规范化的绝对路径；相对路径以执行目录为基准。"""
    return Path(os.path.normpath(env.cwd / path))


def display_path(path: Path, cwd: Path) -> str:
    """位于执行目录内时显示为相对路径（统一使用 `/` 分隔符），否则显示绝对路径。"""
    return path.relative_to(cwd).as_posix() if path.is_relative_to(cwd) else str(path)


def display_arg(path: str, cwd: Path | None) -> str:
    """参数中的路径按 `display_path` 的约定显示；没有执行目录时原样返回。"""
    return path if cwd is None else display_path(Path(os.path.normpath(cwd / path)), cwd)


@contextmanager
def file_errors(display: str) -> Generator[None]:
    """把 Environment 的内置文件异常转换为给模型看的 ToolError。"""
    try:
        yield
    except FileNotFoundError:
        raise ToolError(f"File not found: {display}") from None
    except IsADirectoryError:
        raise ToolError(f"{display} is a directory") from None
    except NotADirectoryError:
        raise ToolError(f"Not a directory: {display}") from None
    except PermissionError as exc:
        raise ToolError(str(exc) if exc.errno is None else f"Permission denied: {display}") from None
    except FileExistsError as exc:
        raise ToolError(f"File already exists: {display}") from exc
    except OSError as exc:
        raise ToolError(f"{exc.strerror or exc}: {display}") from exc


async def existing(env: Environment, path: str) -> EntryInfo | None:
    """文件信息；不存在时返回 None。"""
    try:
        return await env.files.get_info(path)
    except FileNotFoundError:
        return None


def numbered(lines: list[str], start: int) -> str:
    """`cat -n` 格式：行号右对齐到 6 位，后接制表符；过长的行截断。"""
    return "\n".join(f"{number:>6}\t{clip(line)}" for number, line in enumerate(lines, start))


def clip(line: str, limit: int = MAX_LINE_CHARS) -> str:
    """超过 limit 个字符的行截断并标注。"""
    return line if len(line) <= limit else f"{line[:limit]}… [line truncated]"
