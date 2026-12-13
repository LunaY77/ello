# pyright: strict
"""跨四大引擎（`native`/`claude`/`codex`/`agy`）零 Prompt 依赖的自动产物采集器（RFC-1D §2.1）。

Run 结束时自动聚合三路产物并输出结构化列表写入 Assistant Message `metadata.deliverables`：
1. 来源 1（跨全引擎主力）：本轮成功的写/改工具调用目标路径（含 `outcome.changed_files`）；
2. 来源 2：本会话 `ELLO_CHAT_SCRATCH_DIR` 在本轮 Run 期间新增或更新的文件；
3. 来源 3：回复正文（剔除围栏代码块）中的 `file://` URL 与工作区真实存在的相对路径。

严格去噪规则：剔除 `node_modules/`、`.git/`、`__pycache__/`、`.venv/`、`venv/`、
`*.lock`、`*.pyc`、`*.pyo`、`*.map`、`*.snap`、`*.tsbuildinfo`、`.DS_Store` 及隐藏点文件。
优先级排序：`.html/.htm` > `.md/.mdx` > 图片 > 数据文档（`.pdf/.csv/.json/.yaml/.yml`）> 源码。
"""

from __future__ import annotations

import asyncio
import json
import os
import re
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Final, Literal, cast

from pydantic import BaseModel, ConfigDict, JsonValue

from ello_agent.session import ChangedFileEntry

from .visual_scratch import (
    file_url_to_local_path,
    is_path_within_root_normcase,
    snapshot_dir_mtimes_sync,
)

type DeliverableCategory = Literal["html", "markdown", "image", "data", "code"]
type DeliverableSource = Literal["tool", "scratch", "text"]

_NOISE_SEGMENTS: Final[frozenset[str]] = frozenset(
    {
        "node_modules",
        ".git",
        "__pycache__",
        ".venv",
        "venv",
        ".pytest_cache",
        ".mypy_cache",
        ".ruff_cache",
    }
)

_NOISE_FILE_RE: Final[re.Pattern[str]] = re.compile(
    r"(?:\.lock|\.pyc|\.pyo|\.map|\.snap|\.tsbuildinfo|\.DS_Store)$",
    re.IGNORECASE,
)

_WRITE_TOOL_NAMES: Final[frozenset[str]] = frozenset(
    {
        "write",
        "write_file",
        "create_file",
        "edit",
        "edit_file",
        "replace_file_content",
        "multi_replace_file_content",
        "apply_patch",
        "notebookedit",
        "notebook_edit",
    }
)

_FENCED_CODE_RE: Final[re.Pattern[str]] = re.compile(r"```[\s\S]*?```")
_TEXT_PATH_RE: Final[re.Pattern[str]] = re.compile(
    r"(?:file://[^\s)`'\"，。；：！？）】》]+|(?:[\w.-]+/)+[\w.-]+\.(?:html?|mdx?|png|jpe?g|webp|gif|svg|pdf|csv|json|ya?ml|tsx?|jsx?|py|rs|go|css|sh))",
    re.IGNORECASE,
)
_VISUAL_DIRECTIVE_FILE_RE: Final[re.Pattern[str]] = re.compile(
    r"""::ello-visual\{[^}\n]*\bfile\s*=\s*(?:"([^"]+)"|'([^']+)')""",
)

_PRIORITY_BY_CATEGORY: Final[Mapping[DeliverableCategory, int]] = {
    "html": 0,
    "markdown": 1,
    "image": 2,
    "data": 3,
    "code": 4,
}


class CollectedToolEvent(BaseModel):
    """跨引擎归一化工具调用记录摘要（供 `RunArtifactCollector` 消费）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str
    arguments_json: str = "{}"
    failed: bool = False


class DeliverableArtifact(BaseModel):
    """写入 Assistant Message `metadata.deliverables` 的单个产物条目，与前端 `DeliverablePillsBar` 严格兼容。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    label: str
    category: DeliverableCategory
    source: DeliverableSource
    embedded_visual: bool = False

    def to_metadata_dict(self) -> dict[str, JsonValue]:
        """序列化为可写入 `ItemMeta.metadata["deliverables"]` 的紧凑 JSON 字典。"""
        data: dict[str, JsonValue] = {
            "path": self.path,
            "label": self.label,
            "category": self.category,
            "source": self.source,
        }
        if self.embedded_visual:
            data["embedded_visual"] = True
        return data


def is_noisy_deliverable_path(raw_path: str) -> bool:
    """判断路径是否属于依赖目录、缓存、锁文件或隐藏文件等中间噪音。"""
    normalized = raw_path.replace("\\", "/").strip()
    if not normalized:
        return True
    segments = [seg for seg in normalized.split("/") if seg]
    if not segments:
        return True
    if any(seg in _NOISE_SEGMENTS for seg in segments):
        return True
    if _NOISE_FILE_RE.search(normalized):
        return True
    return segments[-1].startswith(".")


def classify_deliverable(file_path: str) -> DeliverableCategory:
    """按文件扩展名归类产物类型（决定胶囊图标与排序优先级）。"""
    lower = file_path.lower()
    if lower.endswith((".html", ".htm")):
        return "html"
    if lower.endswith((".md", ".mdx")):
        return "markdown"
    if lower.endswith((".png", ".jpg", ".jpeg", ".webp", ".gif", ".svg")):
        return "image"
    if lower.endswith((".pdf", ".csv", ".json", ".yaml", ".yml")):
        return "data"
    return "code"


def _normalize_raw_path(raw: str) -> str:
    clean = raw.strip().strip("\"'`").rstrip(".,;:)），。；：！？】》")
    if clean.lower().startswith("file://"):
        try:
            clean = file_url_to_local_path(clean)
        except ValueError:
            clean = clean[len("file://") :]
    clean = clean.replace("\\", "/")
    while clean.startswith("./"):
        clean = clean[2:]
    return clean.rstrip("/")


def _extract_paths_from_tool_args(arguments_json: str) -> list[str]:
    if not arguments_json:
        return []
    try:
        parsed: object = json.loads(arguments_json)
    except ValueError:
        return []
    if not isinstance(parsed, dict):
        return []
    parsed_map = cast(dict[str, object], parsed)
    paths: list[str] = []
    for key in ("path", "file_path", "filePath", "Path", "TargetFile", "target_file", "notebook_path"):
        val = parsed_map.get(key)
        if isinstance(val, str) and val.strip():
            paths.append(val.strip())
    return paths


def _extract_embedded_visual_files(assistant_text: str) -> set[str]:
    names: set[str] = set()
    for match in _VISUAL_DIRECTIVE_FILE_RE.finditer(assistant_text):
        fname = match.group(1) or match.group(2)
        if fname and fname.strip():
            names.add(fname.strip())
    return names


def _relative_under_workspace(path_real: Path, ws_real: Path) -> str | None:
    if not is_path_within_root_normcase(ws_real, path_real):
        return None
    try:
        rel = os.path.relpath(str(path_real), str(ws_real))
    except ValueError:
        return None
    rel_str = rel.replace("\\", "/")
    if rel_str in ("", ".") or rel_str.startswith("../") or rel_str == "..":
        return None
    return None if is_noisy_deliverable_path(rel_str) else rel_str


def _is_under_root(path_real: Path, root_real: Path) -> bool:
    return is_path_within_root_normcase(root_real, path_real)


def _resolve_absolute_display_path(
    candidate: Path,
    *,
    normalized: str,
    ws_real: Path | None,
    sc_real: Path | None,
    require_exists: bool,
) -> str | None:
    cand_real = Path(os.path.realpath(candidate))
    if require_exists and not cand_real.is_file():
        return None
    if ws_real is not None:
        rel = _relative_under_workspace(cand_real, ws_real)
        if rel is not None:
            return rel
    if sc_real is not None and _is_under_root(cand_real, sc_real):
        return str(cand_real).replace(os.sep, "/")
    return None if require_exists else normalized


def _resolve_relative_display_path(
    candidate: Path,
    *,
    normalized: str,
    ws_real: Path | None,
    sc_real: Path | None,
    require_exists: bool,
) -> str | None:
    if not require_exists:
        return normalized
    if ws_real is not None:
        probe = Path(os.path.realpath(ws_real / candidate))
        if probe.is_file():
            return _relative_under_workspace(probe, ws_real)
    if sc_real is not None:
        probe = Path(os.path.realpath(sc_real / candidate))
        if probe.is_file() and _is_under_root(probe, sc_real):
            return str(probe).replace(os.sep, "/")
    return None


def _resolve_display_path(
    raw_path: str,
    *,
    workspace_root: Path | None,
    scratch_dir: Path | None,
    require_exists: bool,
) -> str | None:
    """将绝对或相对路径规范化为工作区相对路径（优先）或会话隔离目录绝对路径，并按需核验磁盘存在性。"""
    normalized = _normalize_raw_path(raw_path)
    if not normalized or is_noisy_deliverable_path(normalized):
        return None

    ws_real = Path(os.path.realpath(workspace_root)) if workspace_root is not None and workspace_root.exists() else None
    sc_real = Path(os.path.realpath(scratch_dir)) if scratch_dir is not None and scratch_dir.exists() else None
    candidate = Path(normalized)
    if candidate.is_absolute():
        return _resolve_absolute_display_path(
            candidate,
            normalized=normalized,
            ws_real=ws_real,
            sc_real=sc_real,
            require_exists=require_exists,
        )
    return _resolve_relative_display_path(
        candidate,
        normalized=normalized,
        ws_real=ws_real,
        sc_real=sc_real,
        require_exists=require_exists,
    )


def _iter_scratch_delta_paths(
    scratch_dir: Path | None,
    scratch_baseline_mtimes: Mapping[str, int] | None,
) -> list[str]:
    if scratch_dir is None or not scratch_dir.is_dir():
        return []
    current_mtimes = snapshot_dir_mtimes_sync(scratch_dir)
    baseline = scratch_baseline_mtimes or {}
    scratch_real = Path(os.path.realpath(scratch_dir))
    return [
        str(scratch_real / rel_name)
        for rel_name, mtime_ns in sorted(current_mtimes.items())
        if baseline.get(rel_name) != mtime_ns
    ]


def _iter_tool_write_paths(
    tool_events: Sequence[CollectedToolEvent],
    changed_files: Sequence[ChangedFileEntry],
) -> list[str]:
    paths: list[str] = [entry.path for entry in changed_files if entry.change_type != "deleted"]
    for call in tool_events:
        if not call.failed and call.name.strip().lower() in _WRITE_TOOL_NAMES:
            paths.extend(_extract_paths_from_tool_args(call.arguments_json))
    return paths


def collect_run_artifacts_sync(
    *,
    tool_events: Sequence[CollectedToolEvent] = (),
    changed_files: Sequence[ChangedFileEntry] = (),
    scratch_dir: Path | None = None,
    scratch_baseline_mtimes: Mapping[str, int] | None = None,
    assistant_text: str = "",
    workspace_root: Path | None = None,
) -> list[DeliverableArtifact]:
    """同步执行三路产物聚合、严格去噪与优先级排序（供 `asyncio.to_thread` 调用）。"""
    embedded_visuals = _extract_embedded_visual_files(assistant_text)
    by_path: dict[str, DeliverableArtifact] = {}

    def _register(raw_path: str, *, source: DeliverableSource, require_exists: bool) -> None:
        resolved = _resolve_display_path(
            raw_path,
            workspace_root=workspace_root,
            scratch_dir=scratch_dir,
            require_exists=require_exists,
        )
        if not resolved or resolved in by_path:
            return
        base_name = resolved.rsplit("/", 1)[-1] or resolved
        by_path[resolved] = DeliverableArtifact(
            path=resolved,
            label=base_name,
            category=classify_deliverable(resolved),
            source=source,
            embedded_visual=(base_name in embedded_visuals or resolved in embedded_visuals),
        )

    for path_item in _iter_tool_write_paths(tool_events, changed_files):
        _register(path_item, source="tool", require_exists=False)
    for scratch_path in _iter_scratch_delta_paths(scratch_dir, scratch_baseline_mtimes):
        _register(scratch_path, source="scratch", require_exists=True)
    if assistant_text.strip():
        stripped = _FENCED_CODE_RE.sub("", assistant_text)
        for match in _TEXT_PATH_RE.finditer(stripped):
            _register(match.group(0), source="text", require_exists=True)

    return sorted(by_path.values(), key=lambda item: (_PRIORITY_BY_CATEGORY[item.category], item.path))


class RunArtifactCollector:
    """跨全引擎 Run 产物自动采集器门面（异步包装磁盘扫描，零阻塞事件循环）。"""

    async def collect(
        self,
        *,
        tool_events: Sequence[CollectedToolEvent] = (),
        changed_files: Sequence[ChangedFileEntry] = (),
        scratch_dir: Path | None = None,
        scratch_baseline_mtimes: Mapping[str, int] | None = None,
        assistant_text: str = "",
        workspace_root: Path | None = None,
    ) -> list[DeliverableArtifact]:
        """在工作线程中聚合本轮全部产物，返回去噪排序后的 `DeliverableArtifact` 列表。"""
        return await asyncio.to_thread(
            collect_run_artifacts_sync,
            tool_events=tuple(tool_events),
            changed_files=tuple(changed_files),
            scratch_dir=scratch_dir,
            scratch_baseline_mtimes=dict(scratch_baseline_mtimes) if scratch_baseline_mtimes else None,
            assistant_text=assistant_text,
            workspace_root=workspace_root,
        )


__all__ = [
    "CollectedToolEvent",
    "DeliverableArtifact",
    "DeliverableCategory",
    "DeliverableSource",
    "RunArtifactCollector",
    "classify_deliverable",
    "collect_run_artifacts_sync",
    "is_noisy_deliverable_path",
]
