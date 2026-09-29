"""搜索工具 glob 与 grep：在 Environment 内以一条 ripgrep 命令执行。

rg 在搜索根目录下运行，使 `--glob` 相对搜索根目录匹配；输出路径由工具还原并按通用约定显示。
"""

import asyncio
import base64
import json
import os
import shlex
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import datetime
from pathlib import Path
from typing import Literal

from pydantic import BaseModel, Field

from ello_server.environment import CommandResult, Environment, FileType
from ello_server.errors import ToolError, ToolTimeoutError

from ..base import Tool, ToolContext, ToolOutput
from .files import display_path, environment, file_errors, resolve

SEARCH_TIMEOUT = 20
GLOB_LIMIT = 100
MAX_MATCH_CHARS = 500
_STAT_CONCURRENCY = 64
_STDERR_BYTES = 16_384
# 放在用户 glob 之后：rg 中后出现的 --glob 优先。
_EXCLUDE_VCS = ("--glob", "!.git", "--glob", "!.hg", "--glob", "!.svn", "--glob", "!.jj")


@dataclass(frozen=True)
class _Root:
    """rg 的运行目录与搜索目标（`.` 或文件名）。"""

    cwd: Path
    target: str

    def absolute(self, printed: str) -> Path:
        return Path(os.path.normpath(self.cwd / printed))


async def _root(env: Environment, path: str | None, *, directory: bool) -> _Root:
    absolute = resolve(env, path or ".")
    display = display_path(absolute, env.cwd)
    with file_errors(display):
        info = await env.files.get_info(absolute)
    if info.type == FileType.DIR or (info.type == FileType.SYMLINK and directory):
        return _Root(absolute, ".")
    if directory:
        raise ToolError(f"Not a directory: {display}")
    return _Root(absolute.parent, absolute.name)


class _Lines:
    """把增量输出切成完整的行。"""

    def __init__(self, on_line: Callable[[str], None]) -> None:
        self._on_line = on_line
        self._buffer = ""

    def feed(self, text: str) -> None:
        *lines, self._buffer = (self._buffer + text).split("\n")
        for line in lines:
            self._on_line(line)

    def flush(self) -> None:
        if self._buffer:
            self._on_line(self._buffer)
        self._buffer = ""


async def _rg(env: Environment, root: _Root, args: list[str], on_line: Callable[[str], None]) -> CommandResult:
    lines = _Lines(on_line)
    try:
        result = await env.commands.run(
            shlex.join(["rg", *args, root.target]),
            cwd=root.cwd,
            timeout=SEARCH_TIMEOUT,
            max_output_bytes=_STDERR_BYTES,
            on_stdout=lines.feed,
        )
    except TimeoutError:
        raise ToolTimeoutError(f"Search timed out after {SEARCH_TIMEOUT}s. Narrow the path.") from None
    except OSError as exc:
        raise ToolError(f"Cannot run ripgrep: {exc.strerror or exc}") from None
    lines.flush()
    if result.exit_code == 127:
        raise ToolError("ripgrep (rg) is not available in this environment")
    return result


def _stderr_note(result: CommandResult, found: bool) -> str | None:
    """退出码 2：没有结果时是错误，有结果时附上 stderr 第一行。"""
    if result.exit_code != 2:
        return None
    first = next((line for line in result.stderr.splitlines() if line.strip()), "ripgrep failed")
    if not found:
        raise ToolError(first)
    return first


class GlobArgs(BaseModel):
    """glob 参数。"""

    pattern: str = Field(description="Glob pattern, e.g. `**/*.py` or `src/**/test_*.ts`")
    path: str | None = Field(default=None, description="Directory to search; defaults to the working directory")


class GlobTool(Tool[GlobArgs]):
    """按 glob 模式查找文件。"""

    name = "glob"
    description = (
        "Find files by glob pattern, most recently modified first. Respects .gitignore, includes hidden files. "
        "A pattern without `/` matches file names at any depth. Returns at most 100 paths."
    )
    args_type = GlobArgs
    read_only = True
    concurrent_safe = True

    async def call(self, args: GlobArgs, ctx: ToolContext) -> ToolOutput:
        """返回匹配的路径，每行一个。"""
        env = environment(ctx)
        root = await _root(env, args.path, directory=True)
        files: list[str] = []
        total = 0

        def collect(line: str) -> None:
            nonlocal total
            total += 1
            if len(files) < GLOB_LIMIT:
                files.append(display_path(root.absolute(line), env.cwd))

        result = await _rg(
            env,
            root,
            ["--files", "--hidden", "--no-require-git", "--sortr=modified", "--glob", args.pattern, *_EXCLUDE_VCS],
            collect,
        )
        _stderr_note(result, bool(total))
        if not total:
            return "No files found"
        if total > GLOB_LIMIT:
            files.append(f"[Showing {GLOB_LIMIT} of {total} files. Use a more specific pattern or path.]")
        return "\n".join(files)


class GrepArgs(BaseModel):
    """grep 参数；名称与 Claude Code 对齐。"""

    pattern: str = Field(description="Regular expression (Rust regex syntax, as used by ripgrep)")
    path: str | None = Field(default=None, description="File or directory to search; defaults to the working directory")
    glob: str | None = Field(
        default=None, description="Filter files by glob, e.g. `*.ts` or `*.{ts,tsx}`; separate several with commas"
    )
    type: str | None = Field(default=None, description="ripgrep file type, e.g. `py` or `rust`; faster than glob")
    output_mode: Literal["files_with_matches", "content", "count"] = Field(
        default="files_with_matches",
        description="`files_with_matches` lists files, `content` shows matching lines, `count` counts per file",
    )
    after: int | None = Field(default=None, ge=0, alias="-A", description="Lines after each match (content only)")
    before: int | None = Field(default=None, ge=0, alias="-B", description="Lines before each match (content only)")
    context: int | None = Field(
        default=None, ge=0, alias="-C", description="Lines before and after each match (content only)"
    )
    ignore_case: bool = Field(default=False, alias="-i", description="Case insensitive search")
    multiline: bool = Field(default=False, description="Allow patterns to span lines; `.` also matches newlines")
    head_limit: int = Field(
        default=250,
        ge=0,
        description="Maximum entries to return: lines for content, files otherwise; 0 means no limit",
    )
    offset: int = Field(default=0, ge=0, description="Skip this many entries, for paging")


class GrepTool(Tool[GrepArgs]):
    """用 ripgrep 搜索文件内容。"""

    name = "grep"
    description = (
        "Search file contents with ripgrep. Respects .gitignore and includes hidden files. "
        "output_mode `files_with_matches` (default) lists matching files, most recently modified first; "
        "`content` shows matching lines as `path:line:text` with optional context; `count` shows matches per file. "
        "Use head_limit and offset to page through results."
    )
    args_type = GrepArgs
    read_only = True
    concurrent_safe = True

    async def call(self, args: GrepArgs, ctx: ToolContext) -> ToolOutput:
        """按输出模式返回搜索结果。"""
        env = environment(ctx)
        root = await _root(env, args.path, directory=False)
        search = _Search(env, root, args)
        if args.output_mode == "content":
            return await search.content()
        if args.output_mode == "count":
            return await search.count()
        return await search.files()


@dataclass
class _Search:
    env: Environment
    root: _Root
    args: GrepArgs

    async def files(self) -> str:
        printed: list[str] = []
        result = await self._run(["--files-with-matches"], printed.append)
        note = _stderr_note(result, bool(printed))
        ordered = await self._by_mtime([self.root.absolute(line) for line in printed])
        page = self._page([display_path(path, self.env.cwd) for path in ordered])
        return _join(page, len(printed), self.args.offset, note)

    async def count(self) -> str:
        counts: list[tuple[str, int]] = []

        def collect(line: str) -> None:
            path, _, number = line.rpartition(":")
            counts.append((display_path(self.root.absolute(path), self.env.cwd), int(number)))

        result = await self._run(["--count"], collect)
        note = _stderr_note(result, bool(counts))
        counts.sort()
        page = self._page([f"{path}:{number}" for path, number in counts])
        summary = f"Found {sum(number for _, number in counts)} matches across {len(counts)} files" if counts else None
        return _join(page, len(counts), self.args.offset, summary, note)

    async def content(self) -> str:
        args = self.args
        stop = args.offset + args.head_limit if args.head_limit else None
        lines = _ContentLines(self.root, self.env.cwd, args.offset, stop)
        context = [
            *(["-A", str(args.after)] if args.after is not None else []),
            *(["-B", str(args.before)] if args.before is not None else []),
            *(["-C", str(args.context)] if args.context is not None else []),
        ]
        result = await self._run(["--json", *context], lines.add)
        note = _stderr_note(result, bool(lines.total))
        return _join(lines.kept, lines.total, args.offset, note, entries=lines.entries)

    async def _run(self, mode: list[str], on_line: Callable[[str], None]) -> CommandResult:
        args = self.args
        options = [
            "--hidden",
            "--no-require-git",
            *(["-i"] if args.ignore_case else []),
            *(["-U", "--multiline-dotall"] if args.multiline else []),
            *(["--type", args.type] if args.type else []),
            *(item for glob in split_globs(args.glob or "") for item in ("--glob", glob)),
            *_EXCLUDE_VCS,
            *mode,
            "-e",
            args.pattern,
        ]
        return await _rg(self.env, self.root, options, on_line)

    async def _by_mtime(self, paths: list[Path]) -> list[Path]:
        limit = asyncio.Semaphore(_STAT_CONCURRENCY)

        async def modified(path: Path) -> datetime:
            async with limit:
                return (await self.env.files.get_info(path)).modified_time

        times = await asyncio.gather(*(modified(path) for path in paths))
        return [path for _, path in sorted(zip(times, paths, strict=True), key=lambda item: item[0], reverse=True)]

    def _page(self, items: list[str]) -> list[str]:
        start = self.args.offset
        return items[start : start + self.args.head_limit] if self.args.head_limit else items[start:]


@dataclass
class _ContentLines:
    """解析 rg JSON 事件，只保留 `[start, stop)` 范围内的行，其余只计数。"""

    root: _Root
    cwd: Path
    start: int
    stop: int | None
    total: int = 0
    entries: int = 0
    kept: list[str] = field(default_factory=list)
    _previous: tuple[str, int] | None = None

    def add(self, raw: str) -> None:
        event = json.loads(raw)
        if event["type"] not in ("match", "context"):
            return
        data = event["data"]
        path = display_path(self.root.absolute(_text(data["path"])), self.cwd)
        separator = ":" if event["type"] == "match" else "-"
        for index, text in enumerate(_text(data["lines"]).splitlines() or [""]):
            self._line(path, data["line_number"] + index, separator, text)

    def _line(self, path: str, number: int, separator: str, text: str) -> None:
        adjacent = self._previous == (path, number - 1)
        self._previous = (path, number)
        position, self.total = self.total, self.total + 1
        if position < self.start or (self.stop is not None and position >= self.stop):
            return
        if self.kept and not adjacent:
            self.kept.append("--")
        if len(text) > MAX_MATCH_CHARS:
            text = f"{text[:MAX_MATCH_CHARS]}… [line truncated]"
        self.kept.append(f"{path}{separator}{number}{separator}{text}")
        self.entries += 1


def _text(value: dict[str, str]) -> str:
    # rg 对非 UTF-8 的路径或内容给出 base64 的 bytes 字段。
    if "text" in value:
        return value["text"]
    return base64.b64decode(value["bytes"]).decode("utf-8", errors="replace")


def split_globs(value: str) -> list[str]:
    """按逗号或空白拆分多个 glob；花括号内不拆分。"""
    globs: list[str] = []
    current, depth = "", 0
    for char in value:
        if char == "{":
            depth += 1
        elif char == "}" and depth:
            depth -= 1
        elif depth == 0 and (char == "," or char.isspace()):
            if current:
                globs.append(current)
            current = ""
            continue
        current += char
    if current:
        globs.append(current)
    return globs


def _join(page: list[str], total: int, offset: int, *notes: str | None, entries: int | None = None) -> str:
    if not total:
        return "No matches found"
    shown = len(page) if entries is None else entries
    if not shown:
        raise ToolError(f"offset {offset} is beyond the {total} results")
    end = offset + shown
    tail = [note for note in notes if note]
    if end < total:
        tail.append(f"[Showing results {offset + 1}-{end} of {total}. Use offset={end} to see more.]")
    return "\n".join([*page, *tail])


SEARCH_TOOLS: tuple[GlobTool, GrepTool] = (GlobTool(), GrepTool())
