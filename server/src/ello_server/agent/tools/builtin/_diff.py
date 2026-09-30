"""edit 与 write 共用的结构化 diff，形态与 unified diff 的 hunk 一致。"""

import difflib

from pydantic import BaseModel

_CONTEXT_LINES = 3


class DiffHunk(BaseModel):
    """unified diff 的一个 hunk；`lines` 的每行以 ` `、`-` 或 `+` 开头，起始行号从 1 开始。"""

    old_start: int
    old_lines: int
    new_start: int
    new_lines: int
    lines: list[str]


def diff_hunks(old: str, new: str) -> list[DiffHunk]:
    """按行比较两段文本，给出带 3 行上下文的 hunk。"""
    before, after = old.splitlines(), new.splitlines()
    matcher = difflib.SequenceMatcher(a=before, b=after, autojunk=False)
    return [_hunk(before, after, group) for group in matcher.get_grouped_opcodes(_CONTEXT_LINES)]


def _hunk(before: list[str], after: list[str], group: list[tuple[str, int, int, int, int]]) -> DiffHunk:
    lines: list[str] = []
    for tag, i1, i2, j1, j2 in group:
        if tag == "equal":
            lines.extend(f" {line}" for line in before[i1:i2])
            continue
        lines.extend(f"-{line}" for line in before[i1:i2])
        lines.extend(f"+{line}" for line in after[j1:j2])
    first, last = group[0], group[-1]
    old_lines, new_lines = last[2] - first[1], last[4] - first[3]
    return DiffHunk(
        # unified diff 约定：空范围的起始行号是其前一行。
        old_start=first[1] + 1 if old_lines else first[1],
        old_lines=old_lines,
        new_start=first[3] + 1 if new_lines else first[3],
        new_lines=new_lines,
        lines=lines,
    )


def changed_lines(hunks: list[DiffHunk]) -> tuple[int, int]:
    """新增与删除的行数。"""
    added = sum(line.startswith("+") for hunk in hunks for line in hunk.lines)
    removed = sum(line.startswith("-") for hunk in hunks for line in hunk.lines)
    return added, removed
