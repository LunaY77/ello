"""write 工具：创建文件或整体覆盖已读取的文件。"""

from pathlib import Path

from pydantic import BaseModel, Field

from ello_agent.environment import FileType
from ello_agent.errors import ToolError

from ..base import Tool, ToolContext, ToolDisplay
from ._diff import DiffHunk, changed_lines, diff_hunks
from ._fs import display_arg, display_path, existing, file_errors, resolve


class WriteArgs(BaseModel):
    """write 参数。"""

    file_path: str = Field(description="Path of the file, absolute or relative to the working directory")
    content: str = Field(description="The complete file content")


class WriteOutput(BaseModel):
    """写入结果；覆盖已有文件时 `patch` 是相对旧内容的 diff，新建文件时为 None。"""

    path: str
    created: bool
    num_lines: int
    patch: list[DiffHunk] | None


class WriteTool(Tool[WriteArgs, WriteOutput]):
    """创建文件或整体覆盖已读取的文件。"""

    name = "write"
    description = (
        "Create a new file, or replace the whole content of an existing file. Parent directories are created. "
        "An existing file must be read first. Prefer edit for changing part of an existing file."
    )
    args_type = WriteArgs
    output_type = WriteOutput

    async def call(self, args: WriteArgs, ctx: ToolContext) -> WriteOutput:
        """写入完整内容并更新读取状态。"""
        env = ctx.env
        display = display_path(resolve(env, args.file_path), env.cwd)
        with file_errors(display):
            current = await existing(env, args.file_path)
            old = ""
            if current is not None:
                if current.type == FileType.DIR:
                    raise ToolError(f"{display} is a directory")
                old = await env.files.read(args.file_path)
                ctx.file_state.check(current, display, content=old)
            info = await env.files.write(args.file_path, args.content)
        ctx.file_state.record(info, content=args.content)
        return WriteOutput(
            path=display,
            created=current is None,
            num_lines=len(args.content.splitlines()),
            patch=None if current is None else diff_hunks(old, args.content),
        )

    def to_content(self, output: WriteOutput) -> str:
        """创建或更新了哪个文件、共多少行。"""
        return f"{'Created' if output.created else 'Updated'} {output.path} ({output.num_lines} lines)"

    def display(self, args: WriteArgs, cwd: Path | None) -> ToolDisplay:
        """文件路径。"""
        return ToolDisplay(title="Write", summary=display_arg(args.file_path, cwd))

    def result_summary(self, output: WriteOutput) -> str:
        """新建的行数，或覆盖时的增删行数。"""
        if output.patch is None:
            return f"created, {output.num_lines} lines"
        added, removed = changed_lines(output.patch)
        return f"+{added} -{removed}"
