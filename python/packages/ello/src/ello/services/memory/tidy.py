# pyright: strict
"""记忆整理执行器：前置快照 `memTidy`、自动跳过 `maintenance: manual` 与一键 `Undo tidy-up`。"""

from __future__ import annotations

import asyncio
import json
import time
from collections.abc import Callable, Sequence
from typing import Any, Protocol, cast

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.core.uris import bot_memory_uri
from ello.models import MemoryTidyRunRow
from ello.models.enums import ID_PREFIX_MEMORY_TIDY, MemoryTidyStatus, generate_id
from ello.services.realtime import RealtimeHub
from ello_agent.memory import MemoryStore

from .errors import TidyRunStateError
from .hot_reload import MemoryHotReloader
from .layout import MemoryLayout, read_regular_file_bytes
from .models import (
    InferredMemoryCandidate,
    MemoryTidyRunPage,
    MemoryTidyRunView,
    TidyContext,
    TidyDiffSummary,
    TidyPlan,
    UndoScope,
    UndoTidyResult,
)
from .mutations import apply_tidy_mutations
from .repository import MemoryTidyRunRepository
from .store import (
    MemorySnapshotStore,
    decode_cursor,
    encode_cursor,
    render_memory_index,
    topic_to_item,
)

DEFAULT_MAX_SNAPSHOTS = 14


class TidyPlanner(Protocol):
    """可插拔记忆整理规划器端口：基于当前记忆快照产出结构化 `TidyPlan`。"""

    async def plan(self, context: TidyContext) -> TidyPlan:
        """分析上下文并返回待执行的记忆整理计划。"""
        ...


def row_to_tidy_view(row: MemoryTidyRunRow) -> MemoryTidyRunView:
    """将 `MemoryTidyRunRow` ORM 对象映射为只读审计视图。"""
    raw_diff: dict[str, Any]
    try:
        parsed: Any = json.loads(row.diff_summary_json)
        raw_diff = cast(dict[str, Any], parsed) if isinstance(parsed, dict) else {}
    except ValueError:
        raw_diff = {}
    diff_summary = TidyDiffSummary.model_validate(raw_diff) if raw_diff else TidyDiffSummary()
    status_val = cast(MemoryTidyStatus, row.status)
    return MemoryTidyRunView(
        id=row.id,
        bot_id=row.bot_id,
        session_id=row.session_id,
        status=status_val,
        snapshot_dir=row.snapshot_dir,
        sessions_scanned=row.sessions_scanned,
        changes_count=row.changes_count,
        diff_summary=diff_summary,
        duration_ms=row.duration_ms,
        created_at=row.created_at,
        undone_at=row.undone_at,
    )


class MemoryTidyExecutor:
    """协调单个 Bot 的 `memTidy` 规划、快照落盘、增量应用、审计查询与一键撤回。"""

    def __init__(
        self,
        db: Database,
        layout: MemoryLayout,
        repo: MemoryTidyRunRepository,
        snapshots: MemorySnapshotStore,
        hot_reloader: MemoryHotReloader,
        get_bot_lock: Callable[[str], asyncio.Lock],
        *,
        realtime: RealtimeHub | None = None,
        planner: TidyPlanner | None = None,
    ) -> None:
        self._db = db
        self._layout = layout
        self._repo = repo
        self._snapshots = snapshots
        self._hot_reloader = hot_reloader
        self._get_bot_lock = get_bot_lock
        self._realtime = realtime
        self._planner = planner

    async def _require_bot(self, bot_id: str) -> None:
        """确认目标 Bot 存在，否则抛出 `ResourceNotFoundError`。"""
        if await self._repo.get_bot(bot_id) is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)

    def _bot_memory_store(self, bot_id: str) -> MemoryStore:
        """返回绑定到 `$ELLO_HOME/bots/<bot_id>/memory/` 的内核 `MemoryStore`。"""
        return MemoryStore(self._layout.bot_paths(bot_id).memory_dir)

    async def prepare_tidy(
        self,
        bot_id: str,
        *,
        session_id: str | None = None,
    ) -> MemoryTidyRunView:
        """预创建 `memory_tidy_runs(status='running')` 审计记录，供异步 `202 Accepted` 触发使用。"""
        await self._require_bot(bot_id)
        await self._layout.ensure_bot_layout(bot_id)
        tidy_run_id = generate_id(ID_PREFIX_MEMORY_TIDY)
        snapshot_rel, _ = self._layout.tidy_snapshot_dir(bot_id, tidy_run_id)
        row = await self._repo.create(
            bot_id=bot_id,
            snapshot_dir=snapshot_rel,
            tidy_run_id=tidy_run_id,
            session_id=session_id,
            status="running",
        )
        if self._realtime is not None and not self._realtime.is_closed:
            scope: dict[str, str] = {"bot_id": bot_id}
            if session_id is not None:
                scope["session_id"] = session_id
            self._realtime.publish_global(
                "memory_tidy",
                tidy_run_id,
                "created",
                scope=scope,
                payload={"status": "running", "snapshot_dir": snapshot_rel},
            )
        return row_to_tidy_view(row)

    async def execute_prepared_tidy(
        self,
        tidy_run_id: str,
        *,
        plan: TidyPlan | None = None,
        planner: TidyPlanner | None = None,
    ) -> MemoryTidyRunView:
        """执行已预创建的整理任务：前置快照 -> 跳过 `maintenance: manual` -> 应用变更 -> 写审计与 SSE。"""
        started = time.monotonic()
        row = await self._repo.get(tidy_run_id)
        if row is None:
            raise ResourceNotFoundError(entity="memory_tidy_run", entity_id=tidy_run_id)
        bot_id = row.bot_id
        session_id = row.session_id

        try:
            active_plan = await self._resolve_tidy_plan(bot_id, plan=plan, planner=planner)
            diff_summary, changes_count, memory_md_changed = await self._run_tidy_locked(
                bot_id,
                tidy_run_id,
                active_plan,
            )
            await self._publish_inferred_candidates(bot_id, session_id, active_plan.inferred_candidates)

            duration_ms = max(0, int((time.monotonic() - started) * 1000))
            finished = await self._repo.finish(
                tidy_run_id,
                status="completed",
                sessions_scanned=active_plan.sessions_scanned,
                changes_count=changes_count,
                diff_summary=diff_summary.model_dump(mode="json"),
                duration_ms=duration_ms,
            )
            self._emit_tidy_finished_sse(
                bot_id,
                tidy_run_id,
                session_id=session_id,
                sessions_scanned=active_plan.sessions_scanned,
                changes_count=changes_count,
                memory_md_changed=memory_md_changed,
            )
            if changes_count > 0 or memory_md_changed:
                paths = self._layout.bot_paths(bot_id)
                await self._hot_reloader.on_files_changed(bot_id, [paths.memory_index_file], source="tidy")
            log.info(
                "记忆整理执行完成",
                event_name="memory_tidy_completed",
                bot_id=bot_id,
                tidy_run_id=tidy_run_id,
                changes_count=changes_count,
                duration_ms=duration_ms,
            )
            return row_to_tidy_view(finished)
        except Exception:
            duration_ms = max(0, int((time.monotonic() - started) * 1000))
            await self._repo.finish(
                tidy_run_id,
                status="failed",
                sessions_scanned=0,
                changes_count=0,
                diff_summary=TidyDiffSummary().model_dump(mode="json"),
                duration_ms=duration_ms,
            )
            if self._realtime is not None and not self._realtime.is_closed:
                self._realtime.publish_global(
                    "memory_tidy",
                    tidy_run_id,
                    "updated",
                    scope={"bot_id": bot_id},
                    payload={"status": "failed"},
                )
            log.warning(
                "记忆整理执行失败",
                event_name="memory_tidy_failed",
                bot_id=bot_id,
                tidy_run_id=tidy_run_id,
                duration_ms=duration_ms,
            )
            raise

    async def get_tidy_run(self, bot_id: str, tidy_run_id: str) -> MemoryTidyRunView:
        """查询指定 Bot 下的单次记忆整理审计详情。"""
        await self._require_bot(bot_id)
        row = await self._repo.get(tidy_run_id)
        if row is None or row.bot_id != bot_id:
            raise ResourceNotFoundError(entity="memory_tidy_run", entity_id=tidy_run_id)
        return row_to_tidy_view(row)

    async def list_tidy_runs(
        self,
        bot_id: str,
        *,
        cursor: str | None = None,
        limit: int = 20,
    ) -> MemoryTidyRunPage:
        """按创建时间倒序游标分页查询指定 Bot 的记忆整理审计历史。"""
        await self._require_bot(bot_id)
        clamped_limit = max(1, min(limit, 200))
        decoded = decode_cursor(cursor, 2)
        cursor_pair = (decoded[0], decoded[1]) if decoded is not None else None
        rows = await self._repo.list_page_by_bot(bot_id, cursor=cursor_pair, limit=clamped_limit)
        has_more = len(rows) > clamped_limit
        page_rows = rows[:clamped_limit]
        next_cursor = encode_cursor(page_rows[-1].created_at, page_rows[-1].id) if has_more and page_rows else None
        return MemoryTidyRunPage(
            items=tuple(row_to_tidy_view(row) for row in page_rows),
            next_cursor=next_cursor,
            has_more=has_more,
        )

    async def undo_tidy_run(
        self,
        bot_id: str,
        tidy_run_id: str,
        *,
        scope: UndoScope = "index_only",
    ) -> UndoTidyResult:
        """一键撤回记忆整理：`index_only` 仅还原 `MEMORY.md`，`full` 同时回滚未二次人工编辑的主题文件。"""
        await self._require_bot(bot_id)
        _, abs_snapshot_dir = self._layout.tidy_snapshot_dir(bot_id, tidy_run_id)

        async with self._get_bot_lock(bot_id):
            row = await self._repo.get(tidy_run_id)
            if row is None or row.bot_id != bot_id:
                raise ResourceNotFoundError(entity="memory_tidy_run", entity_id=tidy_run_id)
            if row.status == "undone":
                raise TidyRunStateError(
                    f"Tidy run '{tidy_run_id}' has already been undone.",
                    details={"tidy_run_id": tidy_run_id, "status": row.status},
                )
            if row.status != "completed":
                raise TidyRunStateError(
                    f"Tidy run '{tidy_run_id}' with status '{row.status}' cannot be undone.",
                    details={"tidy_run_id": tidy_run_id, "status": row.status},
                )

            outcome = await asyncio.to_thread(self._snapshots.undo_tidy_files_sync, bot_id, abs_snapshot_dir, scope)
            if scope == "full":
                await self._sync_internal_memory_index(bot_id)
            undone_at = await self._repo.mark_undone_atomic(bot_id, tidy_run_id)

        if self._realtime is not None and not self._realtime.is_closed:
            self._realtime.publish_global(
                "memory_tidy",
                tidy_run_id,
                "updated",
                event="memory_tidy.undone",
                scope={"bot_id": bot_id},
                payload={
                    "status": "undone",
                    "scope": scope,
                    "undone_at": undone_at,
                    "memory_md_restored": outcome.memory_md_restored,
                    "restored_topics": list(outcome.restored_topics),
                    "deleted_topics": list(outcome.deleted_topics),
                    "skipped_modified_topics": [
                        item.model_dump(mode="json") for item in outcome.skipped_modified_topics
                    ],
                },
            )
            self._realtime.publish_global(
                "memory",
                bot_id,
                "updated",
                scope={"bot_id": bot_id},
                payload={"undone_tidy_run_id": tidy_run_id, "scope": scope},
            )

        paths = self._layout.bot_paths(bot_id)
        await self._hot_reloader.on_files_changed(bot_id, [paths.memory_index_file], source="tidy")
        return UndoTidyResult(
            tidy_run_id=tidy_run_id,
            bot_id=bot_id,
            scope=scope,
            status="undone",
            undone_at=undone_at,
            memory_md_restored=outcome.memory_md_restored,
            restored_topics=outcome.restored_topics,
            deleted_topics=outcome.deleted_topics,
            skipped_modified_topics=outcome.skipped_modified_topics,
        )

    async def _resolve_tidy_plan(
        self,
        bot_id: str,
        *,
        plan: TidyPlan | None,
        planner: TidyPlanner | None,
    ) -> TidyPlan:
        """确定本次整理的执行计划：显式 `plan` 优先，其次调用注入的 `TidyPlanner`。"""
        if plan is not None:
            return plan
        effective_planner = planner or self._planner
        if effective_planner is None:
            return TidyPlan()
        context = await self._build_tidy_context(bot_id)
        return await effective_planner.plan(context)

    async def _run_tidy_locked(
        self,
        bot_id: str,
        tidy_run_id: str,
        plan: TidyPlan,
    ) -> tuple[TidyDiffSummary, int, bool]:
        """在 Bot 级异步锁内完成前置快照、主题变更应用、候选落盘与最终索引刷新。"""
        _, abs_snapshot_dir = self._layout.tidy_snapshot_dir(bot_id, tidy_run_id)
        store = self._bot_memory_store(bot_id)
        async with self._get_bot_lock(bot_id):
            listed_before = await store.list(include_manual=True)
            snapshot = await asyncio.to_thread(
                self._snapshots.capture_pre_tidy_snapshot_sync,
                bot_id,
                abs_snapshot_dir,
                listed_before.topics,
            )
            mutations = await apply_tidy_mutations(bot_id, store, listed_before.topics, plan)
            await asyncio.to_thread(self._snapshots.write_inferred_files_sync, bot_id, plan.inferred_candidates)

            listed_after = await store.list(include_manual=True)
            after_memory_text = (
                plan.memory_md_override
                if plan.memory_md_override is not None
                else render_memory_index(listed_after.topics)
            )
            memory_md_changed, memory_md_diff = await asyncio.to_thread(
                self._snapshots.finalize_tidy_snapshot_sync,
                bot_id,
                tidy_run_id,
                abs_snapshot_dir,
                snapshot,
                mutations,
                after_memory_text,
                self._db.now(),
            )

        diff_summary = TidyDiffSummary(
            adds=mutations.adds,
            updates=mutations.updates,
            deletes=mutations.deletes,
            skipped=mutations.skipped,
            memory_md_diff=memory_md_diff,
        )
        topic_changes = len(mutations.adds) + len(mutations.updates) + len(mutations.deletes)
        changes_count = topic_changes + (1 if memory_md_changed and topic_changes == 0 else 0)
        return diff_summary, changes_count, memory_md_changed

    async def _publish_inferred_candidates(
        self,
        bot_id: str,
        session_id: str | None,
        candidates: Sequence[InferredMemoryCandidate],
    ) -> None:
        """为自我建模候选记忆生成待审收件箱条目。"""
        for candidate in candidates:
            await self._repo.create_inferred_inbox_item(
                bot_id=bot_id,
                session_id=candidate.source_session_id or session_id,
                title=f"Review inferred memory: {candidate.topic_name}",
                summary=candidate.description,
                payload={
                    "bot_id": bot_id,
                    "topic_name": candidate.topic_name,
                    "proposed_diff": candidate.body,
                    "source_session_id": candidate.source_session_id,
                    "confidence": candidate.confidence,
                },
            )

    def _emit_tidy_finished_sse(
        self,
        bot_id: str,
        tidy_run_id: str,
        *,
        session_id: str | None,
        sessions_scanned: int,
        changes_count: int,
        memory_md_changed: bool,
    ) -> None:
        """广播整理完成与记忆变更事件到全局实时总线。"""
        if self._realtime is None or self._realtime.is_closed:
            return
        scope: dict[str, str] = {"bot_id": bot_id}
        if session_id is not None:
            scope["session_id"] = session_id
        self._realtime.publish_global(
            "memory_tidy",
            tidy_run_id,
            "updated",
            scope=scope,
            payload={
                "status": "completed",
                "changes_count": changes_count,
                "sessions_scanned": sessions_scanned,
            },
        )
        if changes_count > 0 or memory_md_changed:
            self._realtime.publish_global(
                "memory",
                bot_id,
                "updated",
                scope={"bot_id": bot_id},
                payload={"tidy_run_id": tidy_run_id, "changes_count": changes_count},
            )

    async def _sync_internal_memory_index(self, bot_id: str) -> None:
        """全量回滚后根据剩余主题重建 `memory/MEMORY.md`。"""
        listed = await self._bot_memory_store(bot_id).list(include_manual=True)
        rendered = render_memory_index(listed.topics).encode("utf-8")
        paths = self._layout.bot_paths(bot_id)
        await asyncio.to_thread(self._snapshots.write_internal_index_locked_sync, paths.memory_dir, rendered)

    async def _build_tidy_context(self, bot_id: str) -> TidyContext:
        """为可插拔 `TidyPlanner` 构造只读当前记忆快照上下文。"""
        paths = self._layout.bot_paths(bot_id)
        listed = await self._bot_memory_store(bot_id).list(include_manual=True)
        index_loaded = await asyncio.to_thread(read_regular_file_bytes, self._layout.home, paths.memory_index_file)
        memory_md = index_loaded[0].decode("utf-8", errors="replace") if index_loaded is not None else ""
        auto_topics = tuple(
            topic_to_item(t, bot_memory_uri(bot_id, t.name)) for t in listed.topics if t.maintenance != "manual"
        )
        manual_topics = tuple(
            topic_to_item(t, bot_memory_uri(bot_id, t.name)) for t in listed.topics if t.maintenance == "manual"
        )
        return TidyContext(
            bot_id=bot_id,
            auto_topics=auto_topics,
            manual_topics=manual_topics,
            memory_md=memory_md,
        )


__all__ = [
    "DEFAULT_MAX_SNAPSHOTS",
    "MemoryTidyExecutor",
    "TidyPlanner",
    "row_to_tidy_view",
]
