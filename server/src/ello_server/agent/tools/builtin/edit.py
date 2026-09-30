"""edit 工具：在已读取的文件中做精确字符串替换。"""

from pathlib import Path

from pydantic import BaseModel, Field

from ello_server.errors import ToolError

from ..base import Tool, ToolContext, ToolDisplay
from ._diff import DiffHunk, changed_lines, diff_hunks
from ._fs import display_arg, display_path, file_errors, numbered, resolve

_SNIPPET_CONTEXT_LINES = 4


class EditArgs(BaseModel):
    """edit 参数。"""

    file_path: str = Field(description="Path of the file, absolute or relative to the working directory")
    old_string: str = Field(description="Exact text to replace, including whitespace and indentation")
    new_string: str = Field(description="Replacement text; must differ from old_string")
    replace_all: bool = Field(
        default=False, description="Replace every occurrence; otherwise old_string must occur exactly once"
    )


class EditOutput(BaseModel):
    """替换结果；`snippet` 是给模型的带行号新内容，不写入 metadata。"""

    path: str
    replacements: int
    patch: list[DiffHunk]
    snippet: str = Field(default="", exclude=True)


class EditTool(Tool[EditArgs, EditOutput]):
    """在已读取的文件中做精确字符串替换。"""

    name = "edit"
    description = (
        "Replace an exact string in a file that has been read. old_string must match the file exactly, "
        "including whitespace, and must be unique unless replace_all is set. "
        "Returns the edited region with line numbers."
    )
    args_type = EditArgs
    output_type = EditOutput

    async def call(self, args: EditArgs, ctx: ToolContext) -> EditOutput:
        """执行替换、写回文件，返回 diff 和替换位置附近的新内容。"""
        if not args.old_string:
            raise ToolError("old_string must not be empty. Use write to create a file.")
        if args.old_string == args.new_string:
            raise ToolError("new_string must differ from old_string")
        env = ctx.env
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
        return EditOutput(
            path=display,
            replacements=count if args.replace_all else 1,
            patch=diff_hunks(content, edited),
            snippet=_snippet(edited, content.index(old), new),
        )

    def to_content(self, output: EditOutput) -> str:
        """替换次数与替换位置附近的新内容。"""
        plural = "s" if output.replacements > 1 else ""
        return f"Edited {output.path}: replaced {output.replacements} occurrence{plural}.\n{output.snippet}"

    def display(self, args: EditArgs, cwd: Path | None) -> ToolDisplay:
        """文件路径。"""
        return ToolDisplay(title="Edit", summary=display_arg(args.file_path, cwd))

    def result_summary(self, output: EditOutput) -> str:
        """增删行数。"""
        added, removed = changed_lines(output.patch)
        return f"+{added} -{removed}"


def _match_newlines(content: str, old: str, new: str) -> tuple[str, str]:
    # 只处理一种换行差异：文件使用 CRLF 而模型给出的文本只含 LF。
    if old in content or "\r\n" not in content or "\r\n" in old or "\n" not in old:
        return old, new
    return old.replace("\n", "\r\n"), new.replace("\n", "\r\n")


def _snippet(edited: str, position: int, new: str) -> str:
    lines = edited.splitlines()
    first = edited.count("\n", 0, position)
    last = first + max(len(new.splitlines()), 1) - 1
    start = max(0, first - _SNIPPET_CONTEXT_LINES)
    return numbered(lines[start : last + _SNIPPET_CONTEXT_LINES + 1], start + 1)
