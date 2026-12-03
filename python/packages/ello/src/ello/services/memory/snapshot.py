# pyright: strict
"""Bot 记忆磁盘快照引擎：索引锁同步、整理前置快照、过期裁剪与原子回滚。"""

from __future__ import annotations

import difflib
import json
import shutil
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

import yaml
from filelock import FileLock

from ello.core.uris import bot_memory_uri
from ello_agent.memory import MemoryTopic, MemoryType, valid_name

from .errors import SnapshotNotFoundError
from .layout import (
    DEFAULT_MEMORY_INDEX_CONTENT,
    MEMORY_INDEX_FILENAME,
    MemoryLayout,
    compute_etag,
    compute_topic_revision,
    read_regular_file_bytes,
    replace_file_atomic,
)
from .models import InferredMemoryCandidate, SkippedModifiedTopic, UndoScope

if TYPE_CHECKING:
    from .store import TidyMutationResult

_MANIFEST_FILENAME = "manifest.json"
_TOPICS_SNAPSHOT_DIRNAME = "topics"


def _render_inferred_md(candidate: InferredMemoryCandidate) -> str:
    """将自我建模候选记忆渲染为带 frontmatter 的 Markdown 文档。"""
    fields: dict[str, str] = {
        "name": candidate.topic_name,
        "description": candidate.description,
        "type": MemoryType.USER.value,
    }
    front = yaml.safe_dump(fields, sort_keys=False, allow_unicode=True, width=1000)
    return f"---\n{front}---\n\n{candidate.body.strip()}\n"


@dataclass(frozen=True, slots=True)
class PreTidySnapshot:
    """整理执行前采集的 `MEMORY.md` 与主题文件磁盘基线。"""

    before_memory_bytes: bytes
    before_memory_existed: bool
    before_memory_text: str
    topics_before_manifest: dict[str, dict[str, Any]]


@dataclass(frozen=True, slots=True)
class UndoExecutionOutcome:
    """磁盘快照回滚执行结果。"""

    memory_md_restored: bool
    restored_topics: tuple[str, ...]
    deleted_topics: tuple[str, ...]
    skipped_modified_topics: tuple[SkippedModifiedTopic, ...]


class MemorySnapshotStore:
    """封装 Bot 记忆目录的 `MEMORY.md` 索引同步、前置快照采集、过期裁剪与原子回滚。"""

    def __init__(self, layout: MemoryLayout, *, max_snapshots: int) -> None:
        self._layout = layout
        self._max_snapshots = max_snapshots

    def sync_bot_top_index_locked_sync(self, bot_id: str) -> None:
        """在目录锁保护下将 `memory/MEMORY.md` 同步到 Bot 根目录 `MEMORY.md`。"""
        paths = self._layout.bot_paths(bot_id)
        paths.memory_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(paths.memory_dir / ".lock"):
            inner_loaded = read_regular_file_bytes(self._layout.home, paths.memory_dir / MEMORY_INDEX_FILENAME)
            index_bytes = inner_loaded[0] if inner_loaded is not None else DEFAULT_MEMORY_INDEX_CONTENT.encode("utf-8")
            replace_file_atomic(self._layout.home, paths.memory_index_file, index_bytes)

    def write_internal_index_locked_sync(self, memory_dir: Path, rendered: bytes) -> None:
        """在目录锁保护下原子覆盖 `memory/MEMORY.md`。"""
        memory_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(memory_dir / ".lock"):
            replace_file_atomic(self._layout.home, memory_dir / MEMORY_INDEX_FILENAME, rendered)

    def write_inferred_files_sync(
        self,
        bot_id: str,
        candidates: Sequence[InferredMemoryCandidate],
    ) -> None:
        """将推断候选记忆落盘至 `memory/inferred/<topic>.md`。"""
        if not candidates:
            return
        paths = self._layout.bot_paths(bot_id)
        paths.inferred_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        for candidate in candidates:
            if not valid_name(candidate.topic_name):
                continue
            inferred_path = paths.inferred_dir / f"{candidate.topic_name}.md"
            replace_file_atomic(self._layout.home, inferred_path, _render_inferred_md(candidate).encode("utf-8"))

    def capture_pre_tidy_snapshot_sync(
        self,
        bot_id: str,
        abs_snapshot_dir: Path,
        topics: Sequence[MemoryTopic],
    ) -> PreTidySnapshot:
        """整理前在目录锁保护下拷贝 `MEMORY.md` 与全部主题文件到快照目录。"""
        paths = self._layout.bot_paths(bot_id)
        paths.memory_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(paths.memory_dir / ".lock"):
            abs_snapshot_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
            (abs_snapshot_dir / _TOPICS_SNAPSHOT_DIRNAME).mkdir(mode=0o700, parents=True, exist_ok=True)

            before_index_loaded = read_regular_file_bytes(self._layout.home, paths.memory_index_file)
            before_memory_bytes = before_index_loaded[0] if before_index_loaded is not None else b""
            before_memory_existed = before_index_loaded is not None
            before_memory_text = before_memory_bytes.decode("utf-8", errors="replace")
            replace_file_atomic(self._layout.home, abs_snapshot_dir / MEMORY_INDEX_FILENAME, before_memory_bytes)

            topics_before_manifest: dict[str, dict[str, Any]] = {}
            for topic in topics:
                topic_path = paths.memory_dir / f"{topic.name}.md"
                loaded_raw = read_regular_file_bytes(self._layout.home, topic_path)
                if loaded_raw is None:
                    continue
                snap_rel = f"{_TOPICS_SNAPSHOT_DIRNAME}/{topic.name}.md"
                replace_file_atomic(self._layout.home, abs_snapshot_dir / snap_rel, loaded_raw[0])
                topics_before_manifest[topic.name] = {
                    "uri": bot_memory_uri(bot_id, topic.name),
                    "revision": topic.revision,
                    "maintenance": topic.maintenance,
                    "snapshot_file": snap_rel,
                }
            return PreTidySnapshot(
                before_memory_bytes=before_memory_bytes,
                before_memory_existed=before_memory_existed,
                before_memory_text=before_memory_text,
                topics_before_manifest=topics_before_manifest,
            )

    def finalize_tidy_snapshot_sync(
        self,
        bot_id: str,
        tidy_run_id: str,
        abs_snapshot_dir: Path,
        snapshot: PreTidySnapshot,
        mutations: TidyMutationResult,
        after_memory_text: str,
        created_at: str,
    ) -> tuple[bool, str]:
        """整理后原子写入新 `MEMORY.md`、持久化 `manifest.json` 并按保留上限裁剪旧快照。"""
        paths = self._layout.bot_paths(bot_id)
        with FileLock(paths.memory_dir / ".lock"):
            after_memory_bytes = after_memory_text.encode("utf-8")
            memory_md_changed = after_memory_bytes != snapshot.before_memory_bytes
            if memory_md_changed or not snapshot.before_memory_existed:
                replace_file_atomic(self._layout.home, paths.memory_index_file, after_memory_bytes)
                replace_file_atomic(self._layout.home, paths.memory_dir / MEMORY_INDEX_FILENAME, after_memory_bytes)

            memory_md_diff = "".join(
                difflib.unified_diff(
                    snapshot.before_memory_text.splitlines(keepends=True),
                    after_memory_text.splitlines(keepends=True),
                    fromfile="MEMORY.md (before)",
                    tofile="MEMORY.md (after)",
                )
            )
            manifest = {
                "tidy_run_id": tidy_run_id,
                "bot_id": bot_id,
                "created_at": created_at,
                "memory_md": {
                    "existed": snapshot.before_memory_existed,
                    "before_etag": compute_etag(snapshot.before_memory_bytes),
                    "after_etag": compute_etag(after_memory_bytes),
                },
                "topics_before": snapshot.topics_before_manifest,
                "mutations": {
                    "added": mutations.manifest_added,
                    "updated": mutations.manifest_updated,
                    "deleted": mutations.manifest_deleted,
                },
            }
            manifest_bytes = json.dumps(manifest, ensure_ascii=False, indent=2).encode("utf-8")
            replace_file_atomic(self._layout.home, abs_snapshot_dir / _MANIFEST_FILENAME, manifest_bytes)
            self._prune_old_snapshots_sync(paths.snapshots_dir, keep_name=abs_snapshot_dir.name)
            return memory_md_changed, memory_md_diff

    def _prune_old_snapshots_sync(self, snapshots_dir: Path, *, keep_name: str) -> None:
        """按时间倒序保留最新 `max_snapshots` 份快照目录，清理其余陈旧快照。"""
        if not snapshots_dir.exists() or snapshots_dir.is_symlink():
            return
        tidy_dirs = sorted(
            (entry for entry in snapshots_dir.iterdir() if entry.is_dir() and entry.name.startswith("tidy-")),
            key=lambda p: p.name,
            reverse=True,
        )
        for stale in tidy_dirs[self._max_snapshots :]:
            if stale.name == keep_name or stale.is_symlink():
                continue
            shutil.rmtree(stale, ignore_errors=True)

    def undo_tidy_files_sync(
        self,
        bot_id: str,
        abs_snapshot_dir: Path,
        scope: UndoScope,
    ) -> UndoExecutionOutcome:
        """根据快照清单原子回滚 `MEMORY.md`（以及 `scope='full'` 下未二次编辑的主题文件）。"""
        paths = self._layout.bot_paths(bot_id)
        paths.memory_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(paths.memory_dir / ".lock"):
            manifest, snap_memory_bytes = self._load_snapshot_artifacts_sync(abs_snapshot_dir)
            restored_topics: list[str] = []
            deleted_topics: list[str] = []
            skipped_modified: list[SkippedModifiedTopic] = []

            if scope == "full":
                mutations = cast(dict[str, Any], manifest.get("mutations", {}))
                self._rollback_added_topics_sync(
                    paths.memory_dir,
                    cast(list[dict[str, Any]], mutations.get("added", [])),
                    deleted_topics,
                    skipped_modified,
                )
                self._rollback_updated_topics_sync(
                    paths.memory_dir,
                    abs_snapshot_dir,
                    cast(list[dict[str, Any]], mutations.get("updated", [])),
                    restored_topics,
                    skipped_modified,
                )
                self._rollback_deleted_topics_sync(
                    paths.memory_dir,
                    abs_snapshot_dir,
                    cast(list[dict[str, Any]], mutations.get("deleted", [])),
                    restored_topics,
                    skipped_modified,
                )

            memory_md_meta = cast(dict[str, Any], manifest.get("memory_md", {}))
            restored_bytes = (
                snap_memory_bytes
                if bool(memory_md_meta.get("existed", True))
                else DEFAULT_MEMORY_INDEX_CONTENT.encode("utf-8")
            )
            replace_file_atomic(self._layout.home, paths.memory_index_file, restored_bytes)
            return UndoExecutionOutcome(
                memory_md_restored=True,
                restored_topics=tuple(restored_topics),
                deleted_topics=tuple(deleted_topics),
                skipped_modified_topics=tuple(skipped_modified),
            )

    def _load_snapshot_artifacts_sync(self, abs_snapshot_dir: Path) -> tuple[dict[str, Any], bytes]:
        """读取并校验快照目录下的 `manifest.json` 与备份 `MEMORY.md`。"""
        manifest_path = abs_snapshot_dir / _MANIFEST_FILENAME
        manifest_loaded = read_regular_file_bytes(self._layout.home, manifest_path)
        if manifest_loaded is None:
            raise SnapshotNotFoundError(
                f"Tidy snapshot manifest not found at {manifest_path}",
                details={"snapshot_dir": str(abs_snapshot_dir)},
            )
        try:
            manifest = cast(dict[str, Any], json.loads(manifest_loaded[0].decode("utf-8")))
        except (ValueError, UnicodeDecodeError) as exc:
            raise SnapshotNotFoundError("Tidy snapshot manifest is corrupted.") from exc

        snap_memory_path = abs_snapshot_dir / MEMORY_INDEX_FILENAME
        snap_memory_loaded = read_regular_file_bytes(self._layout.home, snap_memory_path)
        if snap_memory_loaded is None:
            raise SnapshotNotFoundError(
                f"Tidy snapshot MEMORY.md not found at {snap_memory_path}",
                details={"snapshot_dir": str(abs_snapshot_dir)},
            )
        return manifest, snap_memory_loaded[0]

    def _rollback_added_topics_sync(
        self,
        memory_dir: Path,
        added_entries: Sequence[dict[str, Any]],
        deleted_topics: list[str],
        skipped_modified: list[SkippedModifiedTopic],
    ) -> None:
        """回滚本次整理新增的主题：仅当摘要未被二次修改时删除文件。"""
        for entry in added_entries:
            topic = str(entry["topic"])
            uri = str(entry["uri"])
            after_rev = str(entry["after_rev"])
            target = memory_dir / f"{topic}.md"
            current = read_regular_file_bytes(self._layout.home, target)
            if current is None:
                continue
            if compute_topic_revision(current[0]) == after_rev:
                target.unlink()
                deleted_topics.append(uri)
            else:
                skipped_modified.append(SkippedModifiedTopic(uri=uri, topic=topic, reason_code="modified_after_tidy"))

    def _rollback_updated_topics_sync(
        self,
        memory_dir: Path,
        abs_snapshot_dir: Path,
        updated_entries: Sequence[dict[str, Any]],
        restored_topics: list[str],
        skipped_modified: list[SkippedModifiedTopic],
    ) -> None:
        """回滚本次整理修改的主题：仅当当前摘要与整理后一致时覆盖恢复。"""
        for entry in updated_entries:
            topic = str(entry["topic"])
            uri = str(entry["uri"])
            after_rev = str(entry["after_rev"])
            snap_file = str(entry["snapshot_file"])
            target = memory_dir / f"{topic}.md"
            current = read_regular_file_bytes(self._layout.home, target)
            if current is None or compute_topic_revision(current[0]) != after_rev:
                skipped_modified.append(SkippedModifiedTopic(uri=uri, topic=topic, reason_code="modified_after_tidy"))
                continue
            snap_loaded = read_regular_file_bytes(self._layout.home, abs_snapshot_dir / snap_file)
            if snap_loaded is None:
                raise SnapshotNotFoundError(f"Snapshot topic file missing: {snap_file}")
            replace_file_atomic(self._layout.home, target, snap_loaded[0])
            restored_topics.append(uri)

    def _rollback_deleted_topics_sync(
        self,
        memory_dir: Path,
        abs_snapshot_dir: Path,
        deleted_entries: Sequence[dict[str, Any]],
        restored_topics: list[str],
        skipped_modified: list[SkippedModifiedTopic],
    ) -> None:
        """回滚本次整理删除的主题：若目标路径已被人工重建则跳过。"""
        for entry in deleted_entries:
            topic = str(entry["topic"])
            uri = str(entry["uri"])
            snap_file = str(entry["snapshot_file"])
            target = memory_dir / f"{topic}.md"
            current = read_regular_file_bytes(self._layout.home, target)
            if current is not None:
                skipped_modified.append(SkippedModifiedTopic(uri=uri, topic=topic, reason_code="recreated_after_tidy"))
                continue
            snap_loaded = read_regular_file_bytes(self._layout.home, abs_snapshot_dir / snap_file)
            if snap_loaded is None:
                raise SnapshotNotFoundError(f"Snapshot topic file missing: {snap_file}")
            replace_file_atomic(self._layout.home, target, snap_loaded[0])
            restored_topics.append(uri)


__all__ = [
    "MemorySnapshotStore",
    "PreTidySnapshot",
    "UndoExecutionOutcome",
]
