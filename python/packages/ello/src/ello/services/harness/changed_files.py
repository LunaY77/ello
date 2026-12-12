# pyright: strict
"""四引擎（Native / Claude / Codex / AGY）单轮文件变更快照采集与归并工具。

每轮运行结束时仅收集本轮实际成功完成的文件写入、编辑、删除或重命名操作，
过滤被拒绝或执行失败的工具调用，并对同一轮内多次修改的同一路径做增量合并，
最终生成有界、稳定的 `ChangedFileEntry` 元组随 `run.ended` 落盘。
"""

from __future__ import annotations

import difflib
import json
import os
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any, cast

from ello_agent.session import ChangedFileEntry, ChangedFileType

# 匹配 Ello 会话临时视觉卡隔离目录 `<ELLO_HOME>/chat-scratch/<sha256[:32]>/...`
_CHAT_SCRATCH_PATH_RE = re.compile(r"(?:^|/)chat-scratch/[0-9a-f]{16,64}(?:/|$)", re.IGNORECASE)

# 单个文件 Patch 与单轮文件列表上限，防止超大生成文件撑爆 .v4.jsonl 日志。
MAX_PATCH_BYTES = 64 * 1024
MAX_CHANGED_FILES = 128
_PATCH_TRUNCATED_MARKER = "\n... [patch truncated]"

_CLAUDE_EDIT_TOOLS = frozenset(
    {"edit", "multiedit", "multi_edit", "notebookedit", "notebook_edit", "str_replace_editor"}
)
_CLAUDE_WRITE_TOOLS = frozenset({"write", "create_file"})
_AGY_WRITE_TOOLS = frozenset({"write_file", "write_to_file", "create_file", "write"})
_AGY_EDIT_TOOLS = frozenset(
    {
        "edit_file",
        "edit",
        "replace_file_content",
        "multi_replace_file_content",
        "str_replace_editor",
        "apply_patch",
    }
)
_AGY_DELETE_TOOLS = frozenset({"delete_file", "remove_file"})


def _truncate_patch(patch: str | None) -> str | None:
    """按 UTF-8 字节上限安全截断统一 diff 文本，避免超长补丁膨胀会话日志。"""
    if not patch:
        return None
    encoded = patch.encode("utf-8")
    if len(encoded) <= MAX_PATCH_BYTES:
        return patch
    marker_bytes = len(_PATCH_TRUNCATED_MARKER.encode("utf-8"))
    keep = max(0, MAX_PATCH_BYTES - marker_bytes)
    return encoded[:keep].decode("utf-8", errors="ignore") + _PATCH_TRUNCATED_MARKER


def normalize_changed_path(raw_path: str, cwd: Path | None = None) -> str:
    """将工具回报的路径规范化为工作区相对 POSIX 路径。

    对于位于 `cwd` 内的绝对路径会剥离工作区前缀；对外部路径或相对路径则统一斜杠并移除前导 `./`。
    """
    cleaned = raw_path.strip().replace("\\", "/")
    if not cleaned:
        return ""
    if cwd is not None:
        candidate = Path(cleaned)
        if candidate.is_absolute():
            # 优先走 resolve() 以消解 macOS /var -> /private/var 等符号链接差异；
            # 若目标文件已被删除导致 resolve 异常，则回退纯字面相对路径计算。
            try:
                rel = candidate.resolve().relative_to(cwd.resolve())
                return rel.as_posix()
            except (OSError, ValueError):
                try:
                    return candidate.relative_to(cwd).as_posix()
                except ValueError:
                    pass
    while cleaned.startswith("./"):
        cleaned = cleaned[2:]
    return cleaned


def count_patch_lines(patch: str) -> tuple[int, int]:
    """统计统一 diff 文本中的实际新增行数与删除行数（排除 `+++` / `---` 文件头）。"""
    additions = 0
    deletions = 0
    for line in patch.splitlines():
        if line.startswith("+++") or line.startswith("---"):
            continue
        if line.startswith("+"):
            additions += 1
        elif line.startswith("-"):
            deletions += 1
    return additions, deletions


def build_unified_patch(path: str, old_text: str, new_text: str) -> tuple[int, int, str | None]:
    """根据修改前后文本构造标准 unified diff 补丁，并返回 `(additions, deletions, patch)`。"""
    old_lines = old_text.splitlines()
    new_lines = new_text.splitlines()
    diff_lines = list(
        difflib.unified_diff(
            old_lines,
            new_lines,
            fromfile=f"a/{path}",
            tofile=f"b/{path}",
            lineterm="",
            n=3,
        )
    )
    if not diff_lines:
        return 0, 0, None
    patch = "\n".join(diff_lines)
    additions, deletions = count_patch_lines(patch)
    return additions, deletions, _truncate_patch(patch)


def format_diff_hunks_patch(path: str, hunks: Sequence[Mapping[str, Any]]) -> tuple[int, int, str | None]:
    """将结构化 hunk 列表（兼容 Native `DiffHunk` 与 Claude `structuredPatch`）格式化为统一 diff。"""
    rendered: list[str] = []
    additions = 0
    deletions = 0
    for hunk in hunks:
        raw_lines = hunk.get("lines")
        if not isinstance(raw_lines, Sequence) or isinstance(raw_lines, (str, bytes)):
            continue
        old_start = _as_int(hunk.get("old_start") if "old_start" in hunk else hunk.get("oldStart"), 1)
        old_lines = _as_int(hunk.get("old_lines") if "old_lines" in hunk else hunk.get("oldLines"), 0)
        new_start = _as_int(hunk.get("new_start") if "new_start" in hunk else hunk.get("newStart"), 1)
        new_lines = _as_int(hunk.get("new_lines") if "new_lines" in hunk else hunk.get("newLines"), 0)
        rendered.append(f"@@ -{old_start},{old_lines} +{new_start},{new_lines} @@")
        for raw_line in cast(Sequence[object], raw_lines):
            if not isinstance(raw_line, str):
                continue
            rendered.append(raw_line)
            if raw_line.startswith("+"):
                additions += 1
            elif raw_line.startswith("-"):
                deletions += 1
    if not rendered:
        return 0, 0, None
    patch = f"--- a/{path}\n+++ b/{path}\n" + "\n".join(rendered)
    return additions, deletions, _truncate_patch(patch)


def _as_int(value: object, default: int = 0) -> int:
    if isinstance(value, bool):
        return default
    if isinstance(value, int):
        return value
    return default


def _normalize_change_type(raw: object, *, default: ChangedFileType = "modified") -> ChangedFileType:
    if isinstance(raw, Mapping):
        raw_map = cast(Mapping[str, Any], raw)
        raw = raw_map.get("type") or raw_map.get("kind") or raw_map.get("status")
    text = str(raw or "").strip().lower()
    if text in {"add", "added", "create", "created", "new"}:
        return "added"
    if text in {"delete", "deleted", "remove", "removed"}:
        return "deleted"
    if text in {"rename", "renamed", "move", "moved"}:
        return "renamed"
    if text in {"update", "updated", "modify", "modified", "edit", "edited"}:
        return "modified"
    return default


def _merge_change_type(prev: ChangedFileType, nxt: ChangedFileType) -> ChangedFileType:
    """合并同一轮内对同一文件的连续变更类型。

    - 先新建再修改：对外仍表现为本轮新建（`added`）。
    - 先新建/修改再删除：最终状态为 `deleted`。
    - 先删除再新建：最终表现为原地覆写（`modified`）。
    """
    if nxt == "deleted":
        return "deleted"
    if prev == "added" and nxt == "modified":
        return "added"
    if prev == "deleted" and nxt == "added":
        return "modified"
    return nxt


@dataclass(slots=True)
class _MutableChangedFile:
    path: str
    change_type: ChangedFileType
    additions: int
    deletions: int
    patch: str | None


def _strip_redundant_diff_headers(patch: str) -> str:
    """合并同一文件的后续补丁时，剥离重复的前置 unified diff 文件头（保留 `@@` hunk 与内容行）。"""
    lines = patch.splitlines()
    idx = 0
    while idx < len(lines):
        line = lines[idx]
        if (
            line.startswith("diff --git ")
            or line.startswith("index ")
            or line.startswith("--- ")
            or line.startswith("+++ ")
        ):
            idx += 1
            continue
        break
    return "\n".join(lines[idx:]) if idx > 0 and idx < len(lines) else patch


def is_claude_mutating_tool(tool_name: str) -> bool:
    """判定 Claude Code 工具名是否为写/改文件类工具，防止 `Read` 等只读工具误消费 `structuredPatch`。"""
    lowered = tool_name.strip().lower()
    return lowered in _CLAUDE_EDIT_TOOLS or lowered in _CLAUDE_WRITE_TOOLS


def _path_is_within(candidate: Path, root: Path) -> bool:
    """判断路径 `candidate` 是否位于 `root` 之下（先尝试 resolve 消除符号链接别名，再回退字面相对路径）。"""
    try:
        candidate.resolve().relative_to(root.resolve())
    except (OSError, ValueError):
        pass
    else:
        return True
    try:
        candidate.relative_to(root)
    except ValueError:
        return False
    return True


def is_chat_scratch_path(raw_path: str, *, exclude_roots: Sequence[Path] = ()) -> bool:
    """判断路径是否属于 `$ELLO_CHAT_SCRATCH_DIR` 或 `<ELLO_HOME>/chat-scratch/` 临时视觉卡目录。

    此类临时视觉文件仍由 `RunArtifactCollector` 与 `::ello-visual` 消费，但严禁污染工作区 `ChangedFilesCard`。
    """
    cleaned = raw_path.strip().replace("\\", "/")
    if not cleaned:
        return False
    if _CHAT_SCRATCH_PATH_RE.search(cleaned):
        return True

    candidate = Path(cleaned)
    roots: list[Path] = list(exclude_roots)
    env_scratch = os.environ.get("ELLO_CHAT_SCRATCH_DIR", "").strip()
    if env_scratch:
        roots.append(Path(env_scratch))
    env_ello_home = os.environ.get("ELLO_HOME", "").strip()
    if env_ello_home:
        roots.append(Path(env_ello_home) / "chat-scratch")

    if candidate.is_absolute():
        return any(_path_is_within(candidate, root) for root in roots)
    return False


class ChangedFilesTracker:
    """单轮运行期文件变更聚合器。

    按首次出现顺序保序去重，同一轮对同一路径的多次编辑自动累加增删行数并串联补丁；
    自动过滤 `$ELLO_CHAT_SCRATCH_DIR` / `<ELLO_HOME>/chat-scratch/` 临时视觉文件噪音。
    """

    def __init__(self, *, exclude_roots: Sequence[Path] = ()) -> None:
        self._entries: dict[str, _MutableChangedFile] = {}
        self._exclude_roots: tuple[Path, ...] = tuple(exclude_roots)

    def record(
        self,
        raw_path: str,
        *,
        cwd: Path | None = None,
        change_type: ChangedFileType = "modified",
        additions: int = 0,
        deletions: int = 0,
        patch: str | None = None,
    ) -> None:
        """登记一次成功的文件变更；空路径、chat-scratch 临时路径或超出条目上限时安全忽略。"""
        if is_chat_scratch_path(raw_path, exclude_roots=self._exclude_roots):
            return
        path = normalize_changed_path(raw_path, cwd=cwd)
        if not path or is_chat_scratch_path(path, exclude_roots=self._exclude_roots):
            return
        safe_patch = _truncate_patch(patch)
        safe_add = max(0, additions)
        safe_del = max(0, deletions)
        existing = self._entries.get(path)
        if existing is None:
            if len(self._entries) >= MAX_CHANGED_FILES:
                return
            self._entries[path] = _MutableChangedFile(
                path=path,
                change_type=change_type,
                additions=safe_add,
                deletions=safe_del,
                patch=safe_patch,
            )
            return
        existing.change_type = _merge_change_type(existing.change_type, change_type)
        existing.additions += safe_add
        existing.deletions += safe_del
        if safe_patch:
            if existing.patch:
                next_segment = _strip_redundant_diff_headers(safe_patch)
                combined = f"{existing.patch}\n{next_segment}" if next_segment else existing.patch
            else:
                combined = safe_patch
            existing.patch = _truncate_patch(combined)

    def snapshot(self) -> tuple[ChangedFileEntry, ...]:
        """导出不可变 `ChangedFileEntry` 元组，供 `RunEndedData` 持久化。"""
        return tuple(
            ChangedFileEntry(
                path=item.path,
                change_type=item.change_type,
                additions=item.additions,
                deletions=item.deletions,
                patch=item.patch,
            )
            for item in self._entries.values()
        )


def _as_mapping(value: object) -> Mapping[str, Any] | None:
    if isinstance(value, Mapping):
        return cast(Mapping[str, Any], value)
    if isinstance(value, str):
        stripped = value.strip()
        if stripped.startswith("{"):
            try:
                parsed: object = json.loads(stripped)
            except ValueError:
                return None
            if isinstance(parsed, Mapping):
                return cast(Mapping[str, Any], parsed)
    return None


def _pick_str(mapping: Mapping[str, Any] | None, *keys: str) -> str | None:
    if mapping is None:
        return None
    for key in keys:
        val = mapping.get(key)
        if isinstance(val, str) and val.strip():
            return val
    return None


def _pick_raw_str(mapping: Mapping[str, Any] | None, *keys: str) -> str | None:
    if mapping is None:
        return None
    for key in keys:
        val = mapping.get(key)
        if isinstance(val, str):
            return val
    return None


def _record_claude_hunks(
    tracker: ChangedFilesTracker,
    norm_path: str,
    change_type: ChangedFileType,
    tool_res: Mapping[str, Any] | None,
) -> bool:
    raw_hunks = tool_res.get("structuredPatch") if tool_res is not None else None
    if not isinstance(raw_hunks, Sequence) or isinstance(raw_hunks, (str, bytes)):
        return False
    hunk_maps = [cast(Mapping[str, Any], h) for h in cast(Sequence[object], raw_hunks) if isinstance(h, Mapping)]
    if not hunk_maps:
        return False
    adds, dels, patch = format_diff_hunks_patch(norm_path, hunk_maps)
    tracker.record(norm_path, change_type=change_type, additions=adds, deletions=dels, patch=patch)
    return True


def _record_claude_edit_args(
    tracker: ChangedFilesTracker,
    norm_path: str,
    args_map: Mapping[str, Any] | None,
) -> bool:
    if args_map is None:
        return False
    raw_edits = args_map.get("edits")
    if isinstance(raw_edits, Sequence) and not isinstance(raw_edits, (str, bytes)):
        recorded_any = False
        for edit_obj in cast(Sequence[object], raw_edits):
            edit_map = _as_mapping(edit_obj)
            if edit_map is None:
                continue
            old_s = _pick_raw_str(edit_map, "old_string", "oldString") or ""
            new_s = _pick_raw_str(edit_map, "new_string", "newString") or ""
            if old_s or new_s:
                adds, dels, patch = build_unified_patch(norm_path, old_s, new_s)
                tracker.record(norm_path, change_type="modified", additions=adds, deletions=dels, patch=patch)
                recorded_any = True
        if recorded_any:
            return True
    old_s = _pick_raw_str(args_map, "old_string", "oldString")
    new_s = _pick_raw_str(args_map, "new_string", "newString")
    if old_s is not None or new_s is not None:
        adds, dels, patch = build_unified_patch(norm_path, old_s or "", new_s or "")
        tracker.record(norm_path, change_type="modified", additions=adds, deletions=dels, patch=patch)
        return True
    return False


def _is_claude_create(lowered: str, tool_res: Mapping[str, Any] | None, result_text: str) -> bool:
    res_type = str(tool_res.get("type") or "").strip().lower() if tool_res is not None else ""
    if res_type == "create":
        return True
    if lowered not in _CLAUDE_WRITE_TOOLS:
        return False
    if tool_res is not None and tool_res.get("originalFile") is None and res_type != "update":
        return True
    return "created" in result_text.lower()


def record_claude_tool_change(
    tracker: ChangedFilesTracker,
    *,
    tool_name: str,
    arguments: object,
    frame: Mapping[str, Any],
    result_text: str = "",
    cwd: Path | None = None,
) -> None:
    """从 Claude Code 成功的 `Edit`/`Write`/`MultiEdit` 工具结果与参数提取单轮文件快照。

    优先消费 Claude `tool_use_result.structuredPatch`；若缺失（如纯新建文件或精简帧），
    则回退至缓存的 `tool_use.input` 参数计算行级 unified diff。
    """
    lowered = tool_name.strip().lower()
    if not is_claude_mutating_tool(lowered):
        return
    args_map = _as_mapping(arguments)
    tool_res = _as_mapping(frame.get("tool_use_result"))
    args_raw_path = _pick_str(args_map, "file_path", "path", "notebook_path")
    res_raw_path = _pick_str(tool_res, "filePath", "file_path", "path")
    # 单条 user 帧包含多个并发 tool_result 时，仅当顶层 tool_use_result 路径与本调用一致才消费其 structuredPatch
    if args_raw_path and res_raw_path:
        norm_args = normalize_changed_path(args_raw_path, cwd=cwd)
        norm_res = normalize_changed_path(res_raw_path, cwd=cwd)
        if norm_args and norm_res and norm_args != norm_res:
            tool_res = None

    raw_path = _pick_str(tool_res, "filePath", "file_path", "path") or args_raw_path
    norm_path = normalize_changed_path(raw_path, cwd=cwd) if raw_path else ""
    if not norm_path:
        return

    is_create = _is_claude_create(lowered, tool_res, result_text)
    change_type: ChangedFileType = "added" if is_create else "modified"
    if _record_claude_hunks(tracker, norm_path, change_type, tool_res):
        return
    if lowered in _CLAUDE_WRITE_TOOLS or is_create:
        new_content = _pick_raw_str(tool_res, "content")
        if new_content is None:
            new_content = _pick_raw_str(args_map, "content") or ""
        old_content = _pick_raw_str(tool_res, "originalFile") or ""
        adds, dels, patch = build_unified_patch(norm_path, old_content, new_content)
        if adds == 0 and dels == 0 and new_content:
            adds = len(new_content.splitlines())
        tracker.record(norm_path, change_type=change_type, additions=adds, deletions=dels, patch=patch)
        return
    if not _record_claude_edit_args(tracker, norm_path, args_map):
        tracker.record(norm_path, change_type=change_type)


def record_codex_file_change(
    tracker: ChangedFilesTracker,
    item_map: Mapping[str, Any],
    *,
    cwd: Path | None = None,
) -> None:
    """从 Codex `fileChange` / `file_change` 已完成项中提取单轮文件变更快照。"""
    changes = item_map.get("changes")
    if isinstance(changes, Sequence) and not isinstance(changes, (str, bytes)):
        for raw_entry in cast(Sequence[object], changes):
            entry = _as_mapping(raw_entry)
            if entry is None:
                continue
            raw_path = _pick_str(entry, "path", "file_path", "filePath")
            if not raw_path:
                continue
            ctype = _normalize_change_type(entry.get("kind") or entry.get("change_type") or entry.get("status"))
            diff_text = _pick_raw_str(entry, "diff", "patch")
            if diff_text:
                adds, dels = count_patch_lines(diff_text)
                tracker.record(raw_path, cwd=cwd, change_type=ctype, additions=adds, deletions=dels, patch=diff_text)
            else:
                adds = _as_int(entry.get("additions"), 0)
                dels = _as_int(entry.get("deletions"), 0)
                tracker.record(raw_path, cwd=cwd, change_type=ctype, additions=adds, deletions=dels)
        return

    # 兼容单文件形态（顶层直接携带 path + diff/patch）
    raw_path = _pick_str(item_map, "path", "file_path", "filePath")
    if not raw_path:
        args_map = _as_mapping(item_map.get("arguments") or item_map.get("input"))
        raw_path = _pick_str(args_map, "path", "file_path", "filePath")
    if not raw_path:
        return
    ctype = _normalize_change_type(item_map.get("kind") or item_map.get("change_type"))
    diff_text = _pick_raw_str(item_map, "diff", "patch")
    if diff_text:
        adds, dels = count_patch_lines(diff_text)
        tracker.record(raw_path, cwd=cwd, change_type=ctype, additions=adds, deletions=dels, patch=diff_text)
    else:
        tracker.record(raw_path, cwd=cwd, change_type=ctype)


def _record_agy_diff_blocks(
    tracker: ChangedFilesTracker,
    diff_blocks: Sequence[Mapping[str, Any]],
    *,
    cwd: Path | None,
) -> bool:
    recorded = False
    for block in diff_blocks:
        raw_path = _pick_str(block, "path", "filePath", "file_path")
        norm_path = normalize_changed_path(raw_path, cwd=cwd) if raw_path else ""
        if not norm_path:
            continue
        old_raw = block.get("oldText")
        new_raw = block.get("newText")
        old_text = old_raw if isinstance(old_raw, str) else ""
        new_text = new_raw if isinstance(new_raw, str) else ""
        ctype: ChangedFileType = "added" if old_raw is None else "modified"
        adds, dels, patch = build_unified_patch(norm_path, old_text, new_text)
        tracker.record(norm_path, change_type=ctype, additions=adds, deletions=dels, patch=patch)
        recorded = True
    return recorded


def _record_agy_edit_args(
    tracker: ChangedFilesTracker,
    norm_path: str,
    args_map: Mapping[str, Any] | None,
) -> bool:
    if args_map is None:
        return False
    chunks = args_map.get("ReplacementChunks") or args_map.get("Edits") or args_map.get("edits")
    if isinstance(chunks, Sequence) and not isinstance(chunks, (str, bytes)):
        recorded_chunk = False
        for chunk in cast(Sequence[object], chunks):
            cmap = _as_mapping(chunk)
            if cmap is None:
                continue
            old_s = _pick_raw_str(cmap, "TargetContent", "Target", "old_string", "oldText") or ""
            new_s = _pick_raw_str(cmap, "ReplacementContent", "Replacement", "new_string", "newText") or ""
            if old_s or new_s:
                adds, dels, patch = build_unified_patch(norm_path, old_s, new_s)
                tracker.record(norm_path, change_type="modified", additions=adds, deletions=dels, patch=patch)
                recorded_chunk = True
        if recorded_chunk:
            return True
    old_s = _pick_raw_str(args_map, "TargetContent", "Target", "old_string", "oldText")
    new_s = _pick_raw_str(args_map, "ReplacementContent", "Replacement", "new_string", "newText")
    if old_s is not None or new_s is not None:
        adds, dels, patch = build_unified_patch(norm_path, old_s or "", new_s or "")
        tracker.record(norm_path, change_type="modified", additions=adds, deletions=dels, patch=patch)
        return True
    return False


def record_agy_tool_change(
    tracker: ChangedFilesTracker,
    *,
    tool_name: str,
    tool_kind: str,
    raw_input: object,
    diff_blocks: Sequence[Mapping[str, Any]],
    cwd: Path | None = None,
) -> None:
    """从 AGY ACP 已完成的 `tool_call_update`（`diff` 块或成功写/改文件调用）提取单轮快照。"""
    if _record_agy_diff_blocks(tracker, diff_blocks, cwd=cwd):
        return

    lowered_name = tool_name.strip().lower()
    lowered_kind = tool_kind.strip().lower()
    is_write = lowered_name in _AGY_WRITE_TOOLS
    is_edit = lowered_name in _AGY_EDIT_TOOLS or lowered_kind == "edit"
    is_delete = lowered_name in _AGY_DELETE_TOOLS or lowered_kind == "delete"
    if not (is_write or is_edit or is_delete):
        return

    args_map = _as_mapping(raw_input)
    raw_path = _pick_str(args_map, "TargetFile", "Path", "file_path", "path", "target_file")
    norm_path = normalize_changed_path(raw_path, cwd=cwd) if raw_path else ""
    if not norm_path:
        return

    if is_delete:
        tracker.record(norm_path, change_type="deleted")
        return
    if is_write:
        content = _pick_raw_str(args_map, "CodeContent", "Content", "content", "new_content") or ""
        overwrite = bool(args_map.get("Overwrite")) if args_map is not None else False
        ctype: ChangedFileType = "modified" if overwrite else "added"
        adds, dels, patch = build_unified_patch(norm_path, "", content)
        tracker.record(norm_path, change_type=ctype, additions=adds, deletions=dels, patch=patch)
        return
    if not _record_agy_edit_args(tracker, norm_path, args_map):
        tracker.record(norm_path, change_type="modified")


def record_native_tool_change(
    tracker: ChangedFilesTracker,
    *,
    tool_name: str,
    args: Mapping[str, Any],
    meta: Mapping[str, Any],
    cwd: Path | None = None,
) -> None:
    """从 Native 内核成功完成的 `edit`/`write` 工具 metadata 与参数提取单轮文件快照。"""
    if tool_name not in {"edit", "write"}:
        return
    raw_path = _pick_str(meta, "path") or _pick_str(args, "file_path")
    norm_path = normalize_changed_path(raw_path, cwd=cwd) if raw_path else ""
    if not norm_path:
        return

    raw_patch = meta.get("patch")
    hunks: list[Mapping[str, Any]] = (
        [cast(Mapping[str, Any], h) for h in cast(Sequence[object], raw_patch) if isinstance(h, Mapping)]
        if isinstance(raw_patch, Sequence) and not isinstance(raw_patch, (str, bytes))
        else []
    )
    if tool_name == "edit":
        if hunks:
            adds, dels, patch = format_diff_hunks_patch(norm_path, hunks)
        else:
            old_s = _pick_raw_str(args, "old_string") or ""
            new_s = _pick_raw_str(args, "new_string") or ""
            adds, dels, patch = build_unified_patch(norm_path, old_s, new_s)
        tracker.record(norm_path, change_type="modified", additions=adds, deletions=dels, patch=patch)
        return

    ctype: ChangedFileType = "added" if bool(meta.get("created")) else "modified"
    if hunks:
        adds, dels, patch = format_diff_hunks_patch(norm_path, hunks)
    elif isinstance(args.get("content"), str):
        adds, dels, patch = build_unified_patch(norm_path, "", str(args["content"]))
    else:
        adds = _as_int(meta.get("num_lines"), 0)
        dels = 0
        patch = None
    tracker.record(norm_path, change_type=ctype, additions=adds, deletions=dels, patch=patch)


__all__ = [
    "MAX_CHANGED_FILES",
    "MAX_PATCH_BYTES",
    "ChangedFilesTracker",
    "build_unified_patch",
    "count_patch_lines",
    "format_diff_hunks_patch",
    "normalize_changed_path",
    "record_agy_tool_change",
    "record_claude_tool_change",
    "record_codex_file_change",
    "record_native_tool_change",
]
