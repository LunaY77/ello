"""read 工具：按行读取文本文件（40K 字符上限 + 大文件流式切片）；读取图片时把图片交给模型查看。"""

import asyncio
from pathlib import Path

from pydantic import BaseModel, Field

from ello_agent.environment import EntryInfo, FileType, LocalEnvironment
from ello_agent.errors import ToolError
from ello_agent.images import MAX_IMAGE_BYTES, image_part, sniff_image_type
from ello_agent.messages import text_part

from ..base import Tool, ToolContent, ToolContext, ToolDisplay
from ._fs import display_arg, display_path, file_errors, numbered, resolve

MAX_READ_BYTES = 20 * 1024 * 1024
MAX_READ_CHARS = 40_000
DEFAULT_LIMIT = 2000
_STREAMING_THRESHOLD_BYTES = 1 * 1024 * 1024
_BINARY_PROBE_BYTES = 8192


class ReadArgs(BaseModel):
    """read 参数。"""

    file_path: str = Field(description="Path of the file, absolute or relative to the working directory")
    offset: int = Field(default=1, ge=1, description="Line number to start reading from, starting at 1")
    limit: int = Field(default=DEFAULT_LIMIT, ge=1, le=DEFAULT_LIMIT, description="Maximum number of lines to return")


class ReadOutput(BaseModel):
    """读取到的行范围或图片；正文 `lines` 与图片字节 `image` 只用于模型内容，不写入 metadata。

    图片输出的行范围均为 0，`media_type` 为图片类型；文本输出的 `media_type` 为 None。
    """

    path: str
    start_line: int
    num_lines: int
    total_lines: int
    media_type: str | None = None
    size: int = 0
    truncated_by_chars: bool = Field(default=False, exclude=True)
    lines: list[str] = Field(default_factory=list, exclude=True)
    image: bytes | None = Field(default=None, exclude=True)


class ReadTool(Tool[ReadArgs, ReadOutput]):
    """按行读取文本文件；PNG、JPEG、GIF、WebP 图片按内容识别，原样交给模型。"""

    name = "read"
    description = (
        "Read a text file and return its lines in `cat -n` format (line number, tab, content). "
        "Reads up to 2000 lines and 40,000 characters from `offset`; use `offset` and `limit` to page through "
        "long files. Images (PNG, JPEG, GIF, WebP) are returned as images for you to view. "
        "A file must be read before it can be edited or overwritten."
    )
    args_type = ReadArgs
    output_type = ReadOutput
    read_only = True
    concurrent_safe = True

    async def call(self, args: ReadArgs, ctx: ToolContext) -> ReadOutput:
        """读取图片或指定的行范围，并记录文件已读取。"""
        env = ctx.env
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
            # 本机环境下的大文本文件直接在工作线程流式按行切片，事件循环零同步 stat/is_file
            if info.size > _STREAMING_THRESHOLD_BYTES and isinstance(env, LocalEnvironment):
                return await _stream_read_large_file(info, args, ctx, display)
            data = await env.files.read(args.file_path, format="bytes")
        if (media_type := sniff_image_type(data)) is not None:
            if len(data) > MAX_IMAGE_BYTES:
                raise ToolError(
                    f"{display} is an image of {len(data)} bytes, larger than the 3.75 MB image limit. "
                    "Resize it first, for example with bash."
                )
            ctx.file_state.record(info, content=data)
            return ReadOutput(
                path=display,
                start_line=0,
                num_lines=0,
                total_lines=0,
                media_type=media_type,
                size=len(data),
                image=data,
            )
        if b"\0" in data[:_BINARY_PROBE_BYTES]:
            raise ToolError(f"{display} appears to be a binary file")
        decoded = data.decode("utf-8", errors="replace")
        ctx.file_state.record(info, content=decoded)
        lines = decoded.splitlines()
        if lines and args.offset > len(lines):
            raise ToolError(f"offset {args.offset} is beyond end of file ({len(lines)} lines)")
        raw_page = lines[args.offset - 1 : args.offset - 1 + args.limit]
        page, truncated = _cap_page_chars(raw_page, MAX_READ_CHARS)
        return ReadOutput(
            path=display,
            start_line=args.offset,
            num_lines=len(page),
            total_lines=len(lines),
            size=len(data),
            truncated_by_chars=truncated,
            lines=page,
        )

    def to_content(self, output: ReadOutput) -> ToolContent:
        """图片为一行说明加图片本身；文本为 `cat -n` 格式的行，还有后续行时追加分页提示。"""
        if output.media_type is not None and output.image is not None:
            header = f"Image {output.path} ({output.media_type}, {output.size} bytes)"
            return [text_part(header), image_part(output.image, output.media_type)]
        if not output.total_lines:
            return "(File is empty)"
        text = numbered(output.lines, output.start_line)
        end = output.start_line + output.num_lines - 1
        if output.truncated_by_chars:
            text += (
                f"\n[Showing lines {output.start_line}-{end} of {output.total_lines} "
                f"(capped at {MAX_READ_CHARS} chars). Use offset={end + 1} to read more.]"
            )
        elif end < output.total_lines:
            text += f"\n[Showing lines {output.start_line}-{end} of {output.total_lines}. Use offset to read more.]"
        return text

    def display(self, args: ReadArgs, cwd: Path | None) -> ToolDisplay:
        """文件路径；指定了范围时附上起止行。"""
        summary = display_arg(args.file_path, cwd)
        if args.offset != 1 or args.limit != DEFAULT_LIMIT:
            summary += f" · lines {args.offset}-{args.offset + args.limit - 1}"
        return ToolDisplay(title="Read", summary=summary)

    def result_summary(self, output: ReadOutput) -> str:
        """图片的字节数，或读取的行数。"""
        if output.media_type is not None:
            return f"image, {output.size} bytes"
        if output.num_lines == output.total_lines:
            return f"{output.num_lines} lines"
        return f"{output.num_lines} of {output.total_lines} lines"


def _cap_page_chars(lines: list[str], max_chars: int) -> tuple[list[str], bool]:
    kept: list[str] = []
    used = 0
    truncated = False
    for line in lines:
        cost = len(line) + 12  # 含行号与制表符开销
        if kept and used + cost > max_chars:
            truncated = True
            break
        if not kept and len(line) > max_chars:
            kept.append(
                f"{line[:max_chars]}... [line truncated at {max_chars} chars; use bash `cut -c` to slice columns]"
            )
            truncated = True
            break
        kept.append(line)
        used += cost
    return kept, truncated


async def _stream_read_large_file(info: EntryInfo, args: ReadArgs, ctx: ToolContext, display: str) -> ReadOutput:
    def _scan() -> tuple[str | None, bool, list[str], int]:
        with info.path.open("rb") as fh:
            head = fh.read(_BINARY_PROBE_BYTES)
        if (media := sniff_image_type(head)) is not None:
            return media, False, [], 0
        if b"\0" in head:
            return None, True, [], 0
        page: list[str] = []
        total = 0
        start_idx = args.offset
        end_idx = args.offset + args.limit - 1
        with info.path.open("r", encoding="utf-8", errors="replace") as fh:
            for line_no, raw_line in enumerate(fh, start=1):
                total = line_no
                if start_idx <= line_no <= end_idx:
                    page.append(raw_line.rstrip("\r\n"))
        return None, False, page, total

    media_type, is_binary, raw_page, total_lines = await asyncio.to_thread(_scan)
    if media_type is not None:
        if info.size > MAX_IMAGE_BYTES:
            raise ToolError(
                f"{display} is an image of {info.size} bytes, larger than the 3.75 MB image limit. "
                "Resize it first, for example with bash."
            )
        data = await ctx.env.files.read(args.file_path, format="bytes")
        ctx.file_state.record(info, content=data)
        return ReadOutput(
            path=display,
            start_line=0,
            num_lines=0,
            total_lines=0,
            media_type=media_type,
            size=len(data),
            image=data,
        )
    if is_binary:
        raise ToolError(f"{display} appears to be a binary file")
    ctx.file_state.record(info)
    if total_lines and args.offset > total_lines:
        raise ToolError(f"offset {args.offset} is beyond end of file ({total_lines} lines)")
    page, truncated = _cap_page_chars(raw_page, MAX_READ_CHARS)
    return ReadOutput(
        path=display,
        start_line=args.offset,
        num_lines=len(page),
        total_lines=total_lines,
        size=info.size,
        truncated_by_chars=truncated,
        lines=page,
    )
