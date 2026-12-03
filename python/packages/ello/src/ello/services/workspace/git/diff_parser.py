# pyright: strict
"""Git Diff 原始输出解析器：`--numstat -z`、`--name-status -z`、Unified Diff Hunk 状态机与未跟踪文件检查。"""

from __future__ import annotations

import os
import re
import stat

from ello.services.workspace._subprocess import resolve_contained_path_sync
from ello.services.workspace.git.models import (
    MAX_DIFF_FILE_BYTES,
    DiffFileEntry,
    DiffFileStatus,
    DiffHunk,
    DiffLine,
)

_HUNK_HEADER_RE = re.compile(r"^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$")
_BINARY_SNIFF_BYTES = 8192


def _map_diff_status_char(code: str) -> DiffFileStatus:
    mapping: dict[str, DiffFileStatus] = {
        "A": "added",
        "M": "modified",
        "D": "deleted",
        "R": "renamed",
        "C": "copied",
    }
    return mapping.get(code[:1], "modified")


def parse_numstat_z(raw: bytes) -> list[tuple[str, str | None, int, int, bool]]:
    """解析 `git diff --numstat -z` 输出，返回 `(path, old_path, added, deleted, is_binary)` 列表。"""
    entries: list[tuple[str, str | None, int, int, bool]] = []
    tokens = raw.split(b"\x00")
    idx = 0
    while idx < len(tokens):
        tok = tokens[idx]
        idx += 1
        if not tok:
            continue
        parts = tok.decode("utf-8", errors="replace").split("\t", 2)
        if len(parts) < 3:
            continue
        added_raw, deleted_raw, path_field = parts
        is_binary = added_raw == "-" or deleted_raw == "-"
        added = 0 if is_binary else int(added_raw)
        deleted = 0 if is_binary else int(deleted_raw)
        if path_field == "":
            old_path = tokens[idx].decode("utf-8", errors="replace") if idx < len(tokens) else ""
            new_path = tokens[idx + 1].decode("utf-8", errors="replace") if idx + 1 < len(tokens) else ""
            idx += 2
            entries.append((new_path, old_path or None, added, deleted, is_binary))
        else:
            entries.append((path_field, None, added, deleted, is_binary))
    return entries


def parse_name_status_z(raw: bytes) -> dict[str, tuple[DiffFileStatus, str | None]]:
    """解析 `git diff --name-status -z` 输出，返回 `path -> (status, old_path)` 映射。"""
    mapping: dict[str, tuple[DiffFileStatus, str | None]] = {}
    tokens = raw.split(b"\x00")
    idx = 0
    while idx < len(tokens):
        code_bytes = tokens[idx]
        idx += 1
        if not code_bytes:
            continue
        code = code_bytes.decode("utf-8", errors="replace")
        status = _map_diff_status_char(code)
        if code.startswith(("R", "C")):
            if idx + 1 >= len(tokens):
                break
            old_path = tokens[idx].decode("utf-8", errors="replace")
            new_path = tokens[idx + 1].decode("utf-8", errors="replace")
            idx += 2
            mapping[new_path] = (status, old_path)
        else:
            if idx >= len(tokens):
                break
            path = tokens[idx].decode("utf-8", errors="replace")
            idx += 1
            mapping[path] = (status, None)
    return mapping


class _UnifiedDiffParser:
    """增量状态机：将 Unified Diff 文本解析为结构化 `DiffHunk` 列表并强制 2MB 截断守卫。"""

    def __init__(self) -> None:
        self.result: dict[str, tuple[list[DiffHunk], bool]] = {}
        self._path: str | None = None
        self._hunks: list[DiffHunk] = []
        self._hunk: DiffHunk | None = None
        self._lines: list[DiffLine] = []
        self._old_ln = 0
        self._new_ln = 0
        self._file_bytes = 0
        self._truncated = False

    def _flush_hunk(self) -> None:
        if self._hunk is not None:
            self._hunks.append(self._hunk.model_copy(update={"lines": self._lines}))
            self._hunk = None
            self._lines = []

    def _flush_file(self) -> None:
        self._flush_hunk()
        if self._path is not None:
            self.result[self._path] = (self._hunks, self._truncated)
        self._path = None
        self._hunks = []
        self._file_bytes = 0
        self._truncated = False

    def _handle_hunk_header(self, match: re.Match[str], line: str) -> None:
        self._flush_hunk()
        if self._truncated:
            return
        old_start = int(match.group(1))
        old_count = int(match.group(2)) if match.group(2) is not None else 1
        new_start = int(match.group(3))
        new_count = int(match.group(4)) if match.group(4) is not None else 1
        self._old_ln = old_start
        self._new_ln = new_start
        self._hunk = DiffHunk(
            header=line,
            old_start=old_start,
            old_count=old_count,
            new_start=new_start,
            new_count=new_count,
            lines=[],
        )

    def _handle_body_line(self, line: str) -> None:
        if self._hunk is None or self._truncated or line.startswith("\\ No newline at end of file"):
            return
        line_size = len(line.encode("utf-8", errors="replace")) + 1
        if self._file_bytes + line_size > MAX_DIFF_FILE_BYTES:
            self._truncated = True
            return
        self._file_bytes += line_size
        if line.startswith("+"):
            self._lines.append(DiffLine(kind="add", old_line=None, new_line=self._new_ln, text=line[1:]))
            self._new_ln += 1
        elif line.startswith("-"):
            self._lines.append(DiffLine(kind="del", old_line=self._old_ln, new_line=None, text=line[1:]))
            self._old_ln += 1
        elif line.startswith(" "):
            self._lines.append(DiffLine(kind="ctx", old_line=self._old_ln, new_line=self._new_ln, text=line[1:]))
            self._old_ln += 1
            self._new_ln += 1

    def feed(self, line: str) -> None:
        if line.startswith("diff --git "):
            self._flush_file()
            return
        if line.startswith("+++ "):
            target = line[4:]
            if target != "/dev/null":
                self._path = target[2:] if target.startswith("b/") else target
            return
        if line.startswith("--- "):
            source = line[4:]
            if self._path is None and source != "/dev/null":
                self._path = source[2:] if source.startswith("a/") else source
            return
        if self._path is None:
            return
        hunk_match = _HUNK_HEADER_RE.match(line)
        if hunk_match is not None:
            self._handle_hunk_header(hunk_match, line)
            return
        self._handle_body_line(line)

    def finish(self) -> dict[str, tuple[list[DiffHunk], bool]]:
        self._flush_file()
        return self.result


def parse_unified_diff_hunks(raw_diff: str) -> dict[str, tuple[list[DiffHunk], bool]]:
    """将 `git diff --unified=3` 文本解析为 `path -> (hunks, truncated)` 映射。"""
    parser = _UnifiedDiffParser()
    for line in raw_diff.splitlines():
        parser.feed(line)
    return parser.finish()


def inspect_untracked_file_sync(
    repo_dir: str,
    rel_path: str,
    *,
    include_hunks: bool,
) -> DiffFileEntry | None:
    """读取单个未跟踪文件的大小、二进制特征与可选新增 Hunk（遵循 2MB 截断阈值与路径 containment）。"""
    resolved = resolve_contained_path_sync(repo_dir, rel_path, label="path")
    try:
        st = os.stat(resolved)
    except OSError:
        return None
    if not stat.S_ISREG(st.st_mode):
        return None
    size_bytes = st.st_size
    try:
        with open(resolved, "rb") as fh:
            sample = fh.read(_BINARY_SNIFF_BYTES)
    except OSError:
        return None
    if b"\x00" in sample:
        return DiffFileEntry(
            path=rel_path,
            status="untracked",
            added=0,
            deleted=0,
            is_binary=True,
            truncated=False,
            size_bytes=size_bytes,
            hunks=[],
        )
    if size_bytes > MAX_DIFF_FILE_BYTES:
        return DiffFileEntry(
            path=rel_path,
            status="untracked",
            added=0,
            deleted=0,
            is_binary=False,
            truncated=True,
            size_bytes=size_bytes,
            hunks=[],
        )
    try:
        with open(resolved, "rb") as fh:
            raw_bytes = fh.read(MAX_DIFF_FILE_BYTES + 1)
    except OSError:
        return None
    lines = raw_bytes.decode("utf-8", errors="replace").splitlines()
    hunks: list[DiffHunk] = []
    if include_hunks and lines:
        hunks = [
            DiffHunk(
                header=f"@@ -0,0 +1,{len(lines)} @@",
                old_start=0,
                old_count=0,
                new_start=1,
                new_count=len(lines),
                lines=[DiffLine(kind="add", old_line=None, new_line=i + 1, text=line) for i, line in enumerate(lines)],
            )
        ]
    return DiffFileEntry(
        path=rel_path,
        status="untracked",
        added=len(lines),
        deleted=0,
        is_binary=False,
        truncated=False,
        size_bytes=size_bytes,
        hunks=hunks,
    )


__all__ = [
    "inspect_untracked_file_sync",
    "parse_name_status_z",
    "parse_numstat_z",
    "parse_unified_diff_hunks",
]
