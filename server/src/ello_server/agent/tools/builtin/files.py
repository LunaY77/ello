"""文件工具 read、write、edit，读取状态 FileReadState，以及工具输出中的路径显示。"""

import os
from collections.abc import Iterator
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path

from pydantic import BaseModel, Field

from ello_server.environment import EntryInfo, Environment, FileType
from ello_server.errors import ToolError

from ..base import Tool, ToolContext, ToolOutput

MAX_READ_BYTES = 20 * 1024 * 1024
MAX_LINE_CHARS = 2000
_BINARY_PROBE_BYTES = 8192
_EDIT_CONTEXT_LINES = 4


class FileReadState:
    """记录 read 过的文件及其修改时间，防止模型基于过期内容覆盖文件。"""

    def __init__(self) -> None:
        self._seen: dict[Path, datetime] = {}

    def record(self, info: EntryInfo) -> None:
        """记录文件当前的修改时间；read、write、edit 成功后调用。"""
        self._seen[info.path] = info.modified_time

    def check(self, info: EntryInfo, display: str) -> None:
        """要求文件读取过且之后未被修改。

        Raises:
            ToolError: 文件没有读取过，或读取后已被修改。
        """
        seen = self._seen.get(info.path)
        if seen is None:
            raise ToolError(f"{display} exists but has not been read. Read it first before overwriting.")
        if seen != info.modified_time:
            raise ToolError(f"{display} has been modified since it was last read. Read it again before overwriting.")


def environment(ctx: ToolContext) -> Environment:
    """工具所在 Agent 的执行环境。

    Raises:
        ToolError: Agent 创建时没有提供执行环境。
    """
    if ctx.environment is None:
        raise ToolError("This agent has no execution environment")
    return ctx.environment


def resolve(env: Environment, path: str | Path) -> Path:
    """把参数中的路径解析为规范化的绝对路径；相对路径以执行目录为基准。"""
    return Path(os.path.normpath(env.cwd / path))


def display_path(path: Path, cwd: Path) -> str:
    """位于执行目录内时显示为相对路径，否则显示绝对路径。"""
    return str(path.relative_to(cwd)) if path.is_relative_to(cwd) else str(path)


@contextmanager
def file_errors(display: str) -> Iterator[None]:
    """把 Environment 的内置文件异常转换为给模型看的 ToolError。"""
    try:
        yield
    except FileNotFoundError:
        raise ToolError(f"File not found: {display}") from None
    except IsADirectoryError:
        raise ToolError(f"{display} is a directory") from None
    except NotADirectoryError:
        raise ToolError(f"Not a directory: {display}") from None
    except PermissionError:
        raise ToolError(f"Permission denied: {display}") from None
    except FileExistsError:
        raise ToolError(f"File already exists: {display}") from None


def numbered(lines: list[str], start: int) -> str:
    """`cat -n` 格式：行号右对齐到 6 位，后接制表符；过长的行截断。"""
    return "\n".join(f"{number:>6}\t{_clip(line)}" for number, line in enumerate(lines, start))


def _clip(line: str) -> str:
    return line if len(line) <= MAX_LINE_CHARS else f"{line[:MAX_LINE_CHARS]}… [line truncated]"


class ReadArgs(BaseModel):
    """read 参数。"""

    file_path: str = Field(description="Path of the file, absolute or relative to the working directory")
    offset: int = Field(default=1, ge=1, description="Line number to start reading from, starting at 1")
    limit: int = Field(default=2000, ge=1, description="Maximum number of lines to return")


class ReadTool(Tool[ReadArgs]):
    """按行读取文本文件。"""

    name = "read"
    description = (
        "Read a text file and return its lines in `cat -n` format (line number, tab, content). "
        "Reads up to 2000 lines from `offset`; use `offset` and `limit` to page through long files. "
        "A file must be read before it can be edited or overwritten."
    )
    args_type = ReadArgs
    read_only = True
    concurrent_safe = True

    async def call(self, args: ReadArgs, ctx: ToolContext) -> ToolOutput:
        """返回带行号的内容，并记录文件已读取。"""
        env = environment(ctx)
        display = display_path(resolve(env, args.file_path), env.cwd)
        with file_errors(display):
            info = await env.files.get_info(args.file_path)
            if info.type == FileType.DIR:
                raise ToolError(f"{display} is a directory. Use glob or bash `ls` to list it.")
            if info.size > MAX_READ_BYTES:
                raise ToolError(
                    f"{display} is {info.size} bytes, larger than the 20 MB limit. "
                    "Use grep or bash `head`/`sed -n` to read part of it."
                )
            data = await env.files.read(args.file_path, format="bytes")
        if b"\0" in data[:_BINARY_PROBE_BYTES]:
            raise ToolError(f"{display} appears to be a binary file")
        ctx.file_state.record(info)
        return _page(data.decode("utf-8", errors="replace").splitlines(), args.offset, args.limit)


def _page(lines: list[str], offset: int, limit: int) -> str:
    if not lines:
        return "(File is empty)"
    if offset > len(lines):
        raise ToolError(f"offset {offset} is beyond end of file ({len(lines)} lines)")
    end = min(len(lines), offset - 1 + limit)
    text = numbered(lines[offset - 1 : end], offset)
    if end < len(lines):
        text += f"\n[Showing lines {offset}-{end} of {len(lines)}. Use offset to read more.]"
    return text


class WriteArgs(BaseModel):
    """write 参数。"""

    file_path: str = Field(description="Path of the file, absolute or relative to the working directory")
    content: str = Field(description="The complete file content")


class WriteTool(Tool[WriteArgs]):
    """创建文件或整体覆盖已读取的文件。"""

    name = "write"
    description = (
        "Create a new file, or replace the whole content of an existing file. Parent directories are created. "
        "An existing file must be read first. Prefer edit for changing part of an existing file."
    )
    args_type = WriteArgs

    async def call(self, args: WriteArgs, ctx: ToolContext) -> ToolOutput:
        """写入完整内容并更新读取状态。"""
        env = environment(ctx)
        display = display_path(resolve(env, args.file_path), env.cwd)
        with file_errors(display):
            current = await _existing(env, args.file_path)
            if current is not None:
                if current.type == FileType.DIR:
                    raise ToolError(f"{display} is a directory")
                ctx.file_state.check(current, display)
            info = await env.files.write(args.file_path, args.content)
        ctx.file_state.record(info)
        return f"{'Created' if current is None else 'Updated'} {display} ({len(args.content.splitlines())} lines)"


async def _existing(env: Environment, path: str) -> EntryInfo | None:
    try:
        return await env.files.get_info(path)
    except FileNotFoundError:
        return None


class EditArgs(BaseModel):
    """edit 参数。"""

    file_path: str = Field(description="Path of the file, absolute or relative to the working directory")
    old_string: str = Field(description="Exact text to replace, including whitespace and indentation")
    new_string: str = Field(description="Replacement text; must differ from old_string")
    replace_all: bool = Field(
        default=False, description="Replace every occurrence; otherwise old_string must occur exactly once"
    )


class EditTool(Tool[EditArgs]):
    """在已读取的文件中做精确字符串替换。"""

    name = "edit"
    description = (
        "Replace an exact string in a file that has been read. old_string must match the file exactly, "
        "including whitespace, and must be unique unless replace_all is set. "
        "Returns the edited region with line numbers."
    )
    args_type = EditArgs

    async def call(self, args: EditArgs, ctx: ToolContext) -> ToolOutput:
        """执行替换、写回文件，返回替换位置附近的新内容。"""
        if not args.old_string:
            raise ToolError("old_string must not be empty. Use write to create a file.")
        if args.old_string == args.new_string:
            raise ToolError("new_string must differ from old_string")
        env = environment(ctx)
        display = display_path(resolve(env, args.file_path), env.cwd)
        with file_errors(display):
            ctx.file_state.check(await env.files.get_info(args.file_path), display)
            content = await env.files.read(args.file_path)
            old, new = _match_newlines(content, args.old_string, args.new_string)
            count = content.count(old)
            if count == 0:
                raise ToolError(
                    f"old_string not found in {display}. "
                    "Read the file again and copy the exact text, including whitespace."
                )
            if count > 1 and not args.replace_all:
                raise ToolError(
                    f"old_string appears {count} times in {display}. "
                    "Add surrounding context to make it unique, or set replace_all."
                )
            edited = content.replace(old, new) if args.replace_all else content.replace(old, new, 1)
            info = await env.files.write(args.file_path, edited)
        ctx.file_state.record(info)
        replaced = count if args.replace_all else 1
        summary = f"Edited {display}: replaced {replaced} occurrence{'s' if replaced > 1 else ''}."
        return f"{summary}\n{_snippet(edited, content.index(old), new)}"


def _match_newlines(content: str, old: str, new: str) -> tuple[str, str]:
    # 只处理一种换行差异：文件使用 CRLF 而模型给出的文本只含 LF。
    if old in content or "\r\n" not in content or "\r\n" in old or "\n" not in old:
        return old, new
    return old.replace("\n", "\r\n"), new.replace("\n", "\r\n")


def _snippet(edited: str, position: int, new: str) -> str:
    lines = edited.splitlines()
    first = edited.count("\n", 0, position)
    last = first + max(len(new.splitlines()), 1) - 1
    start = max(0, first - _EDIT_CONTEXT_LINES)
    return numbered(lines[start : last + _EDIT_CONTEXT_LINES + 1], start + 1)


FILE_TOOLS: tuple[ReadTool, WriteTool, EditTool] = (ReadTool(), WriteTool(), EditTool())
