"""edit 工具：4 级确定性容错字符串替换与 Top-3 近似行号自纠诊断。"""

import asyncio
import difflib
from dataclasses import dataclass
from pathlib import Path

from pydantic import BaseModel, Field

from ello_agent.errors import ToolError

from ..base import Tool, ToolContext, ToolDisplay
from ._diff import DiffHunk, changed_lines, diff_hunks
from ._fs import display_arg, display_path, file_errors, numbered, resolve

_SNIPPET_CONTEXT_LINES = 4
_MAX_SIMILAR_CANDIDATES = 3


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


@dataclass(frozen=True)
class _LineMatch:
    start_line: int
    end_line: int
    indent_delta: int = 0


class EditTool(Tool[EditArgs, EditOutput]):
    """在已读取的文件中做 4 级确定性容错替换。"""

    name = "edit"
    description = (
        "Replace an exact string in a file that has been read. old_string must match the file, "
        "including whitespace (with deterministic fallback for trailing whitespace or unique uniform indentation "
        "offset), and must be unique unless replace_all is set. Returns the edited region with line numbers."
    )
    args_type = EditArgs
    output_type = EditOutput

    async def call(self, args: EditArgs, ctx: ToolContext) -> EditOutput:
        """执行 4 级容错替换、写回文件，返回 diff 和替换位置附近的新内容。"""
        if not args.old_string:
            raise ToolError("old_string must not be empty. Use write to create a file.")
        if args.old_string == args.new_string:
            raise ToolError("new_string must differ from old_string")
        env = ctx.env
        display = display_path(resolve(env, args.file_path), env.cwd)
        with file_errors(display):
            info = await env.files.get_info(args.file_path)
            content = await env.files.read(args.file_path)
            ctx.file_state.check(info, display, content=content)
            edited, replacements, first_pos, applied_new = await _apply_edit(
                content,
                args.old_string,
                args.new_string,
                replace_all=args.replace_all,
                display=display,
            )
            new_info = await env.files.write(args.file_path, edited)
        ctx.file_state.record(new_info, content=edited)
        return EditOutput(
            path=display,
            replacements=replacements,
            patch=diff_hunks(content, edited),
            snippet=_snippet(edited, first_pos, applied_new),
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


async def _apply_edit(
    content: str,
    old_string: str,
    new_string: str,
    *,
    replace_all: bool,
    display: str,
) -> tuple[str, int, int, str]:
    # 1. 精确匹配（同步修复单行 old + 多行 new 的 CRLF 混杂问题）
    old, new = _match_newlines(content, old_string, new_string)
    exact_positions = _find_all_positions(content, old)
    if exact_positions:
        if len(exact_positions) > 1 and not replace_all:
            lines = ", ".join(str(_line_number_at(content, pos)) for pos in exact_positions)
            raise ToolError(
                f"old_string appears {len(exact_positions)} times in {display} (lines: {lines}). "
                "Add surrounding context to make it unique, or set replace_all."
            )
        edited = content.replace(old, new) if replace_all else content.replace(old, new, 1)
        count = len(exact_positions) if replace_all else 1
        return edited, count, exact_positions[0], new

    # 2. 行尾空白归一匹配
    rstrip_matches = _find_rstrip_line_matches(content, old)
    if rstrip_matches:
        if len(rstrip_matches) > 1 and not replace_all:
            lines = ", ".join(str(m.start_line + 1) for m in rstrip_matches)
            raise ToolError(
                f"old_string appears {len(rstrip_matches)} times in {display} (lines: {lines}). "
                "Add surrounding context to make it unique, or set replace_all."
            )
        targets = rstrip_matches if replace_all else [rstrip_matches[0]]
        edited, first_pos = _replace_line_ranges(content, targets, new)
        return edited, len(targets), first_pos, new

    # 3. 全局唯一缩进偏移匹配：仅当全局唯一匹配时自动平移 new_string 缩进并应用
    indent_matches = _find_indent_shifted_matches(content, old)
    if len(indent_matches) == 1:
        match = indent_matches[0]
        shifted_new = _shift_indentation(new, match.indent_delta)
        edited, first_pos = _replace_line_ranges(content, [match], shifted_new)
        return edited, 1, first_pos, shifted_new
    if len(indent_matches) > 1 and not replace_all:
        lines = ", ".join(str(m.start_line + 1) for m in indent_matches)
        raise ToolError(
            f"old_string matches {len(indent_matches)} indentation-shifted blocks in {display} (lines: {lines}). "
            "Add surrounding context to make it unique."
        )

    # 4. 近似片段诊断（放进工作线程避免 O(N^2) SequenceMatcher 阻塞事件循环）
    suggestions = await asyncio.to_thread(_closest_blocks, content, old)
    hint = f"\nClosest matching sections:\n{suggestions}" if suggestions else ""
    raise ToolError(
        f"old_string not found in {display}. Read the file again and copy the exact text, including whitespace.{hint}"
    )


def _match_newlines(content: str, old: str, new: str) -> tuple[str, str]:
    # 当目标文件使用 CRLF 时，即使 old 是单行也同步将 new 中的 LF 转为 CRLF，避免混杂换行符。
    if "\r\n" not in content:
        return old, new
    norm_old = old if "\r\n" in old else old.replace("\n", "\r\n")
    norm_new = new if "\r\n" in new else new.replace("\n", "\r\n")
    return norm_old, norm_new


def _find_all_positions(content: str, needle: str) -> list[int]:
    positions: list[int] = []
    start = 0
    while (pos := content.find(needle, start)) != -1:
        positions.append(pos)
        start = pos + len(needle)
    return positions


def _line_number_at(content: str, position: int) -> int:
    return content.count("\n", 0, position) + 1


def _find_rstrip_line_matches(content: str, old: str) -> list[_LineMatch]:
    file_lines = content.splitlines()
    old_lines = old.splitlines()
    if not old_lines or len(old_lines) > len(file_lines):
        return []
    target = [line.rstrip() for line in old_lines]
    matches: list[_LineMatch] = []
    i = 0
    limit = len(file_lines) - len(old_lines)
    while i <= limit:
        window = [line.rstrip() for line in file_lines[i : i + len(old_lines)]]
        if window == target:
            matches.append(_LineMatch(start_line=i, end_line=i + len(old_lines)))
            i += len(old_lines)
        else:
            i += 1
    return matches


def _find_indent_shifted_matches(content: str, old: str) -> list[_LineMatch]:
    file_lines = content.splitlines()
    old_lines = old.splitlines()
    if not old_lines or len(old_lines) > len(file_lines) or not any(line.strip() for line in old_lines):
        return []
    matches: list[_LineMatch] = []
    limit = len(file_lines) - len(old_lines)
    for start in range(limit + 1):
        delta = _uniform_indent_delta(old_lines, file_lines[start : start + len(old_lines)])
        if delta is not None:
            matches.append(_LineMatch(start_line=start, end_line=start + len(old_lines), indent_delta=delta))
    return matches


def _uniform_indent_delta(old_lines: list[str], cand_lines: list[str]) -> int | None:
    delta: int | None = None
    for old_line, cand_line in zip(old_lines, cand_lines, strict=True):
        if old_line.strip() != cand_line.strip():
            return None
        if not old_line.strip():
            continue
        old_indent = _leading_spaces(old_line)
        cand_indent = _leading_spaces(cand_line)
        if old_indent is None or cand_indent is None:
            return None
        line_delta = cand_indent - old_indent
        if delta is None:
            delta = line_delta
        elif delta != line_delta:
            return None
    return delta


def _leading_spaces(line: str) -> int | None:
    prefix_len = len(line) - len(line.lstrip(" \t"))
    prefix = line[:prefix_len]
    if "\t" in prefix:
        return None
    return prefix_len


def _shift_indentation(text: str, delta: int) -> str:
    if delta == 0:
        return text
    lines = text.splitlines(keepends=True)
    shifted: list[str] = []
    for line in lines:
        if not line.strip():
            shifted.append(line)
            continue
        if delta > 0:
            shifted.append((" " * delta) + line)
        else:
            remove = min(-delta, len(line) - len(line.lstrip(" ")))
            shifted.append(line[remove:])
    return "".join(shifted)


def _replace_line_ranges(content: str, matches: list[_LineMatch], new_text: str) -> tuple[str, int]:
    newline = "\r\n" if "\r\n" in content else "\n"
    raw_lines = content.splitlines(keepends=True)
    # 规范化 new_text 的行列表，保留原末尾行是否有换行符的语义
    new_lines_no_end = new_text.splitlines()
    first_pos = sum(len(line) for line in raw_lines[: matches[0].start_line])
    result_parts: list[str] = []
    cursor = 0
    for match in matches:
        result_parts.extend(raw_lines[cursor : match.start_line])
        last_replaced = raw_lines[match.end_line - 1]
        has_trailing_nl = last_replaced.endswith(("\n", "\r\n"))
        for idx, line in enumerate(new_lines_no_end):
            is_last = idx == len(new_lines_no_end) - 1
            suffix = newline if (not is_last or has_trailing_nl) else ""
            result_parts.append(line + suffix)
        cursor = match.end_line
    result_parts.extend(raw_lines[cursor:])
    return "".join(result_parts), first_pos


def _closest_blocks(content: str, old: str) -> str:
    file_lines = content.splitlines()
    old_lines = old.splitlines()
    if not file_lines or not old_lines:
        return ""
    window_size = max(1, min(len(old_lines), len(file_lines)))
    target = "\n".join(line.strip() for line in old_lines)
    scored: list[tuple[float, int, list[str]]] = []
    # 对超大文件做步长采样防 O(N^2) 过慢
    step = 1 if len(file_lines) <= 2000 else max(1, len(file_lines) // 2000)
    for start in range(0, len(file_lines) - window_size + 1, step):
        segment = file_lines[start : start + window_size]
        candidate = "\n".join(line.strip() for line in segment)
        ratio = difflib.SequenceMatcher(None, target, candidate).ratio()
        if ratio >= 0.35:
            scored.append((ratio, start + 1, segment))
    scored.sort(key=lambda item: item[0], reverse=True)
    selected: list[tuple[float, int, list[str]]] = []
    for item in scored:
        if all(abs(item[1] - kept[1]) >= window_size for kept in selected):
            selected.append(item)
        if len(selected) >= _MAX_SIMILAR_CANDIDATES:
            break
    blocks = [
        f"--- lines {start}-{start + len(seg) - 1} (similarity {ratio:.0%}) ---\n{numbered(seg, start)}"
        for ratio, start, seg in selected
    ]
    return "\n".join(blocks)


def _snippet(edited: str, position: int, new: str) -> str:
    lines = edited.splitlines()
    first = edited.count("\n", 0, position)
    last = first + max(len(new.splitlines()), 1) - 1
    start = max(0, first - _SNIPPET_CONTEXT_LINES)
    return numbered(lines[start : last + _SNIPPET_CONTEXT_LINES + 1], start + 1)
