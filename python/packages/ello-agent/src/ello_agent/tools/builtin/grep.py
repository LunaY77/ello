"""grep 工具：用 ripgrep 搜索文件内容。"""

import asyncio
import json
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Annotated, Literal

from loguru import logger
from pydantic import BaseModel, Field

from ello_agent.environment import CommandResult, Environment
from ello_agent.errors import ToolError

from ..base import Tool, ToolContext, ToolDisplay
from ._fs import clip, display_arg, display_path
from ._ripgrep import EXCLUDE_VCS, SearchRoot, rg_text, run_rg, search_root, split_globs, stderr_note

MAX_MATCH_CHARS = 500
MAX_GREP_CHARS = 30_000
MAX_HEAD_LIMIT = 200
_STAT_CONCURRENCY = 64

type OutputMode = Literal["files_with_matches", "content", "count"]


class GrepArgs(BaseModel):
    """grep 参数；名称与 Claude Code 对齐。"""

    pattern: str = Field(description="Regular expression (Rust regex syntax, as used by ripgrep)")
    path: str | None = Field(default=None, description="File or directory to search; defaults to the working directory")
    glob: str | None = Field(
        default=None, description="Filter files by glob, e.g. `*.ts` or `*.{ts,tsx}`; separate several with commas"
    )
    type: str | None = Field(default=None, description="ripgrep file type, e.g. `py` or `rust`; faster than glob")
    output_mode: OutputMode = Field(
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
        default=100,
        ge=1,
        le=MAX_HEAD_LIMIT,
        description="Maximum entries to return (1-200): lines for content, files otherwise",
    )
    offset: int = Field(default=0, ge=0, description="Skip this many entries, for paging")


class GrepLine(BaseModel):
    """content 模式的一行：匹配行或上下文行；超过 500 个字符的行已截断。"""

    path: str
    line: int
    text: str
    is_match: bool


class GrepCount(BaseModel):
    """count 模式中一个文件的匹配行数。"""

    path: str
    count: int


class _Page(BaseModel):
    # `total` 是分页前的条目总数，`offset` 是本页第一个条目的序号。
    total: int
    offset: int
    warning: str | None = None
    truncated: bool = False


class GrepFilesOutput(_Page):
    """匹配的文件，最近修改的在前。"""

    mode: Literal["files_with_matches"] = "files_with_matches"
    paths: list[str]


class GrepContentOutput(_Page):
    """匹配行及其上下文行。"""

    mode: Literal["content"] = "content"
    lines: list[GrepLine]


class GrepCountOutput(_Page):
    """每个文件的匹配行数，按路径排序；`total_matches` 是全部文件的匹配行数之和。"""

    mode: Literal["count"] = "count"
    counts: list[GrepCount]
    total_matches: int


type GrepOutput = Annotated[GrepFilesOutput | GrepContentOutput | GrepCountOutput, Field(discriminator="mode")]


class GrepTool(Tool[GrepArgs, GrepOutput]):
    """用 ripgrep 搜索文件内容。"""

    name = "grep"
    description = (
        "Search file contents with ripgrep. Respects .gitignore and includes hidden files. "
        "output_mode `files_with_matches` (default) lists matching files, most recently modified first; "
        "`content` shows matching lines as `path:line:text` with optional context; `count` shows matches per file. "
        "Use head_limit and offset to page through results."
    )
    args_type = GrepArgs
    output_type = GrepOutput
    read_only = True
    concurrent_safe = True

    async def call(self, args: GrepArgs, ctx: ToolContext) -> GrepOutput:
        """按输出模式搜索并分页。

        Raises:
            ToolError: 正则或 glob 无效，或 `offset` 不小于结果总数。
        """
        env = ctx.env
        search = _Search(env, await search_root(env, args.path, directory=False), args)
        match args.output_mode:
            case "content":
                output = await search.content()
            case "count":
                output = await search.count()
            case "files_with_matches":
                output = await search.files()
        if output.total and output.offset >= output.total:
            raise ToolError(f"offset {output.offset} is beyond the {output.total} results")
        return output

    def to_content(self, output: GrepOutput) -> str:
        """与 rg 相同的文本格式；截断时追加分页提示，部分失败时追加 stderr 提示。"""
        if not output.total:
            return "No matches found"
        match output:
            case GrepFilesOutput():
                shown, lines = len(output.paths), list(output.paths)
            case GrepCountOutput():
                shown = len(output.counts)
                lines = [f"{item.path}:{item.count}" for item in output.counts]
                lines.append(f"Found {output.total_matches} matches across {output.total} files")
            case GrepContentOutput():
                shown, lines = len(output.lines), _content_lines(output.lines)
        end = output.offset + shown
        if output.warning:
            lines.append(output.warning)
        rendered: list[str] = []
        used_chars = 0
        char_capped = False
        for line in lines:
            cost = len(line) + 1
            if rendered and used_chars + cost > MAX_GREP_CHARS:
                char_capped = True
                break
            rendered.append(line)
            used_chars += cost
        if char_capped or output.truncated or end < output.total:
            rendered.append(
                f"[Showing results {output.offset + 1}-{end}"
                f"{'+' if output.truncated else f' of {output.total}'}. "
                f"Narrow with path/glob/type/pattern or use offset={end} to see more.]"
            )
        return "\n".join(rendered)

    def display(self, args: GrepArgs, cwd: Path | None) -> ToolDisplay:
        """带引号的模式、非默认的搜索路径和输出模式。"""
        summary = f'"{args.pattern}"'
        if args.path is not None:
            summary += f" in {display_arg(args.path, cwd)}"
        if args.output_mode != "files_with_matches":
            summary += f" ({args.output_mode})"
        return ToolDisplay(title="Grep", summary=summary)

    def result_summary(self, output: GrepOutput) -> str:
        """文件数、匹配行数或输出行数。"""
        match output:
            case GrepFilesOutput():
                return f"{output.total} files"
            case GrepCountOutput():
                return f"{output.total_matches} matches in {output.total} files"
            case GrepContentOutput():
                return f"{output.total} lines"


def _content_lines(lines: list[GrepLine]) -> list[str]:
    # 匹配行用 `path:line:text`，上下文行用 `path-line-text`，不相邻的组之间用 `--` 分隔。
    rendered: list[str] = []
    previous: GrepLine | None = None
    for item in lines:
        if previous is not None and (previous.path, previous.line + 1) != (item.path, item.line):
            rendered.append("--")
        separator = ":" if item.is_match else "-"
        rendered.append(f"{item.path}{separator}{item.line}{separator}{item.text}")
        previous = item
    return rendered


@dataclass
class _Search:
    env: Environment
    root: SearchRoot
    args: GrepArgs

    async def files(self) -> GrepFilesOutput:
        printed: list[str] = []
        result = await self._run(["--files-with-matches"], printed.append)
        warning = stderr_note(result, bool(printed))
        ordered = await self._by_mtime([self.root.absolute(line) for line in printed])
        paths = [display_path(path, self.env.cwd) for path in ordered]
        return GrepFilesOutput(paths=self._page(paths), total=len(paths), offset=self.args.offset, warning=warning)

    async def count(self) -> GrepCountOutput:
        counts: list[GrepCount] = []

        def collect(line: str) -> None:
            path, _, number = line.rpartition(":")
            counts.append(GrepCount(path=display_path(self.root.absolute(path), self.env.cwd), count=int(number)))

        result = await self._run(["--count", "--with-filename"], collect)
        warning = stderr_note(result, bool(counts))
        counts.sort(key=lambda item: item.path)
        return GrepCountOutput(
            counts=self._page(counts),
            total=len(counts),
            total_matches=sum(item.count for item in counts),
            offset=self.args.offset,
            warning=warning,
        )

    async def content(self) -> GrepContentOutput:
        args = self.args
        stop = args.offset + args.head_limit
        lines = _ContentLines(self.root, self.env.cwd, args.offset, stop)
        context = [
            *(["-A", str(args.after)] if args.after is not None else []),
            *(["-B", str(args.before)] if args.before is not None else []),
            *(["-C", str(args.context)] if args.context is not None else []),
        ]
        result = await self._run(
            ["--json", *context],
            lines.add,
            should_stop=lambda: lines.reached_limit,
        )
        warning = stderr_note(result, bool(lines.total))
        return GrepContentOutput(
            lines=lines.kept,
            total=lines.total,
            offset=args.offset,
            warning=warning,
            truncated=lines.reached_limit,
        )

    async def _run(
        self,
        mode: list[str],
        on_line: Callable[[str], None],
        *,
        should_stop: Callable[[], bool] | None = None,
    ) -> CommandResult:
        args = self.args
        options = [
            "--hidden",
            "--no-require-git",
            *(["-i"] if args.ignore_case else []),
            *(["-U", "--multiline-dotall"] if args.multiline else []),
            *(["--type", args.type] if args.type else []),
            *(item for glob in split_globs(args.glob or "") for item in ("--glob", glob)),
            *EXCLUDE_VCS,
            *mode,
            "-e",
            args.pattern,
        ]
        return await run_rg(self.env, self.root, options, on_line, should_stop=should_stop)

    async def _by_mtime(self, paths: list[Path]) -> list[Path]:
        limit = asyncio.Semaphore(_STAT_CONCURRENCY)

        async def modified(path: Path) -> datetime:
            async with limit:
                try:
                    return (await self.env.files.get_info(path)).modified_time
                except OSError as exc:
                    logger.debug("Failed to stat {} during mtime sort: {}", path, exc)
                    return datetime.min.replace(tzinfo=UTC)

        times = await asyncio.gather(*(modified(path) for path in paths))
        return [path for _, path in sorted(zip(times, paths, strict=True), key=lambda item: item[0], reverse=True)]

    def _page[T](self, items: list[T]) -> list[T]:
        start = self.args.offset
        return items[start : start + self.args.head_limit] if self.args.head_limit else items[start:]


@dataclass
class _ContentLines:
    """解析 rg JSON 事件，只保留 `[start, stop)` 范围内的行，其余只计数。"""

    root: SearchRoot
    cwd: Path
    start: int
    stop: int | None
    total: int = 0
    kept: list[GrepLine] = field(default_factory=list[GrepLine])
    reached_limit: bool = False

    def add(self, raw: str) -> None:
        if self.reached_limit:
            return
        event = json.loads(raw)
        if event["type"] not in ("match", "context"):
            return
        data = event["data"]
        path = display_path(self.root.absolute(rg_text(data["path"])), self.cwd)
        for index, text in enumerate(rg_text(data["lines"]).splitlines() or [""]):
            position, self.total = self.total, self.total + 1
            if position < self.start:
                continue
            if self.stop is not None and position >= self.stop:
                self.reached_limit = True
                return
            number = data["line_number"] + index
            match = event["type"] == "match"
            self.kept.append(GrepLine(path=path, line=number, text=clip(text, MAX_MATCH_CHARS), is_match=match))
