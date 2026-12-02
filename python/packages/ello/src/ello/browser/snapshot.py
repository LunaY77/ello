# pyright: strict
"""增量 `--delta` 快照压缩器、空容器净化器与定长密码遮罩（吸收 `09` 增量快照 + PinchTab MaskedValue）。"""

from __future__ import annotations

import difflib
import re
from collections import OrderedDict

from pydantic import BaseModel, ConfigDict, Field

FIXED_PASSWORD_MASK = "••••••••"  # noqa: S105 — 定长展示遮罩占位符，非硬编码密码

_BULLET_RUN_RE = re.compile(r"[•●]{3,}")
_REF_TOKEN_RE = re.compile(r"(?:\[ref=[A-Za-z0-9_-]+\]|@e\d+)")
_UNSTABLE_LOC_RE = re.compile(r"\s+loc=(?:ambiguous|unstable)\b")
_EMPTY_CONTAINER_LINE_RE = re.compile(
    r"^\s*-?\s*(?:generic|container|group|none|presentation|text)\s*(?:\"\"|\'\')?\s*$",
    re.IGNORECASE,
)
_PASSWORD_TEXTBOX_LINE_RE = re.compile(
    r"(?i)(textbox\s+[\"'][^\"']*(?:password|passcode|secret|pin|token|api\s*key)[^\"']*[\"'][^:\n]*:\s*)(.+)$"
)


class SnapshotDiff(BaseModel):
    """单次快照压缩与 `--delta` 差分计算结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    text: str
    is_delta: bool
    changed_lines: int = Field(ge=0)
    full_char_count: int = Field(ge=0)
    output_char_count: int = Field(ge=0)
    savings_ratio: float = Field(ge=0.0, le=1.0)
    preserved_refs: tuple[str, ...] = ()


def normalize_password_masks(text: str) -> str:
    """将任意长度密码圆点掩码统一归一为定长 8 字符 `••••••••`，消除密码长度侧信道。"""
    if not text:
        return text
    masked = _BULLET_RUN_RE.sub(FIXED_PASSWORD_MASK, text)
    lines = masked.splitlines()
    normalized_lines: list[str] = []
    for line in lines:
        m = _PASSWORD_TEXTBOX_LINE_RE.search(line)
        if m is not None:
            val = m.group(2).strip()
            if val and val != "[REDACTED]" and val != FIXED_PASSWORD_MASK:
                line = line[: m.start(2)] + FIXED_PASSWORD_MASK
        normalized_lines.append(line)
    return "\n".join(normalized_lines)


def _truncate_line_preserving_refs(line: str, max_line_chars: int) -> str:
    if len(line) <= max_line_chars:
        return line
    refs = _REF_TOKEN_RE.findall(line)
    suffix = " " + " ".join(dict.fromkeys(refs)) if refs else ""
    budget = max(16, max_line_chars - len(suffix) - 1)
    head = line[:budget].rstrip()
    if suffix:
        for ref in refs:
            if ref in head:
                suffix = suffix.replace(f" {ref}", "")
        suffix = suffix.rstrip()
    return f"{head}…{suffix}"


def compact_snapshot_text(
    raw: str,
    *,
    max_chars: int = 6000,
    max_line_chars: int = 200,
) -> tuple[str, tuple[str, ...]]:
    """清理空匿名容器与不稳定定位器、归一化密码遮罩并在截断时强制保留 `[ref=eN]` / `@eN`。"""
    if not raw or not raw.strip():
        return "", ()

    cleaned = normalize_password_masks(raw)
    kept_lines: list[str] = []
    for raw_line in cleaned.splitlines():
        stripped = raw_line.strip()
        if not stripped:
            continue
        without_bad_loc = _UNSTABLE_LOC_RE.sub("", raw_line).rstrip()
        if _EMPTY_CONTAINER_LINE_RE.match(without_bad_loc) and not _REF_TOKEN_RE.search(without_bad_loc):
            continue
        kept_lines.append(_truncate_line_preserving_refs(without_bad_loc, max_line_chars))

    joined = "\n".join(kept_lines)
    if len(joined) > max_chars:
        marker = "\n... [truncated]"
        cut = joined[: max(0, max_chars - len(marker))].rstrip()
        joined = cut + marker

    refs = tuple(dict.fromkeys(_REF_TOKEN_RE.findall(joined)))
    return joined, refs


class SnapshotDeltaTracker:
    """按 `browser_tab_id` 维护紧凑快照基线并计算 `--delta` 增量切片，大幅降低 LLM 上下文 Token。"""

    def __init__(
        self,
        *,
        max_tabs: int = 256,
        max_chars: int = 6000,
        max_line_chars: int = 200,
        max_delta_ratio: float = 0.65,
    ) -> None:
        if max_tabs < 1:
            raise ValueError("max_tabs must be >= 1")
        self._max_tabs = max_tabs
        self._max_chars = max_chars
        self._max_line_chars = max_line_chars
        self._max_delta_ratio = max_delta_ratio
        self._baselines: OrderedDict[str, str] = OrderedDict()

    @property
    def tracked_tab_count(self) -> int:
        """当前缓存了基线快照的标签页数量。"""
        return len(self._baselines)

    def get_baseline(self, browser_tab_id: str) -> str | None:
        """读取指定标签页的最近一次基线快照文本。"""
        return self._baselines.get(browser_tab_id)

    def _store_baseline(self, browser_tab_id: str, compacted: str) -> None:
        self._baselines[browser_tab_id] = compacted
        self._baselines.move_to_end(browser_tab_id)
        while len(self._baselines) > self._max_tabs:
            self._baselines.popitem(last=False)

    def compute_delta(
        self,
        browser_tab_id: str,
        current_snapshot: str,
        *,
        delta: bool = True,
    ) -> SnapshotDiff:
        """压缩当前快照；当 `delta=True` 且存在同页基线时计算最小行级增量补丁。"""
        compacted, full_refs = compact_snapshot_text(
            current_snapshot,
            max_chars=self._max_chars,
            max_line_chars=self._max_line_chars,
        )
        full_len = len(compacted)
        previous = self._baselines.get(browser_tab_id)
        self._store_baseline(browser_tab_id, compacted)

        if not delta or previous is None:
            return SnapshotDiff(
                text=compacted,
                is_delta=False,
                changed_lines=len(compacted.splitlines()) if compacted else 0,
                full_char_count=full_len,
                output_char_count=full_len,
                savings_ratio=0.0,
                preserved_refs=full_refs,
            )

        if previous == compacted:
            unchanged = "[delta: no changes]"
            savings = max(0.0, min(1.0, 1.0 - (len(unchanged) / full_len))) if full_len > 0 else 0.0
            return SnapshotDiff(
                text=unchanged,
                is_delta=True,
                changed_lines=0,
                full_char_count=full_len,
                output_char_count=len(unchanged),
                savings_ratio=round(savings, 4),
                preserved_refs=(),
            )

        prev_lines = previous.splitlines()
        curr_lines = compacted.splitlines()
        matcher = difflib.SequenceMatcher(a=prev_lines, b=curr_lines, autojunk=False)
        delta_lines: list[str] = ["[delta]"]
        changed = 0
        for tag, i1, i2, j1, j2 in matcher.get_opcodes():
            if tag == "equal":
                continue
            if tag in {"replace", "delete"}:
                for removed in prev_lines[i1:i2]:
                    delta_lines.append(f"- {removed}")
                    changed += 1
            if tag in {"replace", "insert"}:
                for added in curr_lines[j1:j2]:
                    delta_lines.append(f"+ {added}")
                    changed += 1

        delta_text = "\n".join(delta_lines)
        if full_len > 0 and len(delta_text) >= int(full_len * self._max_delta_ratio):
            # 变更幅度过大（如整页跳转）时返回全量紧凑快照，避免局部补丁造成上下文歧义
            return SnapshotDiff(
                text=compacted,
                is_delta=False,
                changed_lines=changed,
                full_char_count=full_len,
                output_char_count=full_len,
                savings_ratio=0.0,
                preserved_refs=full_refs,
            )

        delta_refs = tuple(dict.fromkeys(_REF_TOKEN_RE.findall(delta_text)))
        savings = max(0.0, min(1.0, 1.0 - (len(delta_text) / full_len))) if full_len > 0 else 0.0
        return SnapshotDiff(
            text=delta_text,
            is_delta=True,
            changed_lines=changed,
            full_char_count=full_len,
            output_char_count=len(delta_text),
            savings_ratio=round(savings, 4),
            preserved_refs=delta_refs,
        )

    def clear(self, browser_tab_id: str) -> None:
        """清除单个标签页的快照基线（用于关闭标签页或手动复位）。"""
        self._baselines.pop(browser_tab_id, None)

    def reset(self) -> None:
        """清空全部缓存基线。"""
        self._baselines.clear()


__all__ = [
    "FIXED_PASSWORD_MASK",
    "SnapshotDeltaTracker",
    "SnapshotDiff",
    "compact_snapshot_text",
    "normalize_password_masks",
]
