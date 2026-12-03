# pyright: strict
"""`MemoryCoordinator`：Bot/Project 记忆协调、独立 `SOUL.md`、前置快照 `memTidy` 与一键 `Undo tidy-up` 门面。"""

from __future__ import annotations

import asyncio
from pathlib import Path

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.uris import bot_memory_uri, project_memory_uri
from ello.services.realtime import RealtimeHub
from ello_agent.memory import MemoryMaintenance, MemoryStore, MemoryType, TopicDraft

from .hot_reload import MemoryHotReloader
from .layout import MemoryLayout
from .models import (
    BotMemoryListView,
    BotMemoryStats,
    MemoryProblemItem,
    MemoryTidyRunPage,
    MemoryTidyRunView,
    MemoryTopicDetail,
    ProjectMemoryListView,
    SoulDocument,
    TidyPlan,
    UndoScope,
    UndoTidyResult,
)
from .repository import MemoryTidyRunRepository
from .soul import SoulStore
from .store import (
    MemorySnapshotStore,
    count_inferred_sync,
    loaded_to_detail,
    paginate_topics,
    topic_to_item,
    validate_topic_name,
)
from .tidy import DEFAULT_MAX_SNAPSHOTS, MemoryTidyExecutor, TidyPlanner, row_to_tidy_view


class MemoryCoordinator:
    """统一管理 Bot/Project 记忆、独立 `SOUL.md`、前置快照 `memTidy` 与一键 `Undo tidy-up`。"""

    def __init__(
        self,
        db: Database,
        home: Path,
        *,
        realtime: RealtimeHub | None = None,
        planner: TidyPlanner | None = None,
        max_snapshots: int = DEFAULT_MAX_SNAPSHOTS,
        hot_reloader: MemoryHotReloader | None = None,
    ) -> None:
        if max_snapshots < 1:
            raise ValueError("max_snapshots must be >= 1")
        self._db = db
        self._layout = MemoryLayout(home)
        self._repo = MemoryTidyRunRepository(db)
        self._realtime = realtime
        self._bot_locks: dict[str, asyncio.Lock] = {}
        self._hot_reloader = hot_reloader or MemoryHotReloader(db, self._layout, realtime=realtime)
        self._soul_store = SoulStore(
            db,
            self._layout,
            realtime=realtime,
            on_soul_updated=self._on_soul_api_updated,
        )
        self._snapshots = MemorySnapshotStore(self._layout, max_snapshots=max_snapshots)
        self._tidy = MemoryTidyExecutor(
            db,
            self._layout,
            self._repo,
            self._snapshots,
            self._hot_reloader,
            self._bot_lock,
            realtime=realtime,
            planner=planner,
        )

    @property
    def layout(self) -> MemoryLayout:
        """底层 `$ELLO_HOME` 标准化目录布局管理器。"""
        return self._layout

    @property
    def soul(self) -> SoulStore:
        """独立 `SOUL.md` 强 ETag 原子存储实例。"""
        return self._soul_store

    @property
    def hot_reloader(self) -> MemoryHotReloader:
        """`SOUL.md` / `MEMORY.md` 尾部 `<system-update>` 热重载协调器。"""
        return self._hot_reloader

    def _bot_lock(self, bot_id: str) -> asyncio.Lock:
        """获取或惰性创建指定 Bot 的进程内写互斥锁。"""
        lock = self._bot_locks.get(bot_id)
        if lock is None:
            lock = asyncio.Lock()
            self._bot_locks[bot_id] = lock
        return lock

    def forget_bot(self, bot_id: str) -> None:
        """清理已硬删 Bot 的进程内并发锁与热重载缓存状态。"""
        self._bot_locks.pop(bot_id, None)
        self._hot_reloader.forget_bot(bot_id)

    async def _on_soul_api_updated(self, bot_id: str, _content: str, _etag: str) -> None:
        """在 `SOUL.md` 经 API 写入后通知热重载器生成尾部 `<system-update>`。"""
        paths = self._layout.bot_paths(bot_id)
        await self._hot_reloader.on_files_changed(bot_id, [paths.soul_file], source="api")

    async def _require_bot(self, bot_id: str) -> None:
        """校验目标 Bot 存在，否则抛出 `ResourceNotFoundError`。"""
        if await self._repo.get_bot(bot_id) is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)

    async def _require_project(self, project_id: str) -> None:
        """校验目标 Project 存在，否则抛出 `ResourceNotFoundError`。"""
        if not await self._repo.project_exists(project_id):
            raise ResourceNotFoundError(entity="project", entity_id=project_id)

    def bot_memory_store(self, bot_id: str) -> MemoryStore:
        """返回绑定到 `$ELLO_HOME/bots/<bot_id>/memory/` 的独立 `MemoryStore`。"""
        return MemoryStore(self._layout.bot_paths(bot_id).memory_dir)

    def project_memory_store(self, project_id: str) -> MemoryStore:
        """返回绑定到 `$ELLO_HOME/projects/<project_id>/memory/` 的独立 `MemoryStore`。"""
        return MemoryStore(self._layout.project_memory_dir(project_id))

    # ==================== SOUL.md ====================

    async def read_soul(self, bot_id: str) -> SoulDocument:
        """读取指定 Bot 的 `SOUL.md` 正文与强 ETag。"""
        return await self._soul_store.read(bot_id)

    async def write_soul(self, bot_id: str, *, content: str, expected_etag: str) -> SoulDocument:
        """按强 ETag 乐观锁原子写入指定 Bot 的 `SOUL.md`。"""
        return await self._soul_store.write(bot_id, content=content, expected_etag=expected_etag)

    # ==================== Bot Memory CRUD ====================

    async def get_bot_memory_stats(self, bot_id: str) -> BotMemoryStats:
        """采集 Bot 记忆轻统计（供 `GET /v1/bots/{id}` 展示，不含正文）。"""
        await self._require_bot(bot_id)
        paths = self._layout.bot_paths(bot_id)
        listed = await MemoryStore(paths.memory_dir).list(include_manual=True)
        inferred_count = await asyncio.to_thread(count_inferred_sync, paths.inferred_dir)
        recent = await self._repo.list_by_bot(bot_id, limit=1)
        return BotMemoryStats(
            topic_count=len(listed.topics),
            manual_topic_count=sum(1 for t in listed.topics if t.maintenance == "manual"),
            problem_count=len(listed.problems),
            inferred_count=inferred_count,
            last_tidy_run=row_to_tidy_view(recent[0]) if recent else None,
        )

    async def list_bot_memory(
        self,
        bot_id: str,
        *,
        cursor: str | None = None,
        limit: int = 50,
        include_manual: bool = True,
    ) -> BotMemoryListView:
        """游标分页列出 Bot 记忆主题，附带损坏条目、待审 `inferred` 数量与最近整理摘要。"""
        await self._require_bot(bot_id)
        paths = self._layout.bot_paths(bot_id)
        listed = await MemoryStore(paths.memory_dir).list(include_manual=include_manual)
        all_items = [topic_to_item(t, bot_memory_uri(bot_id, t.name)) for t in listed.topics]
        page_items, next_cursor, has_more = paginate_topics(all_items, cursor=cursor, limit=limit)
        problems = tuple(
            MemoryProblemItem(file=p.file, message=p.message, revision=p.revision) for p in listed.problems
        )
        inferred_count = await asyncio.to_thread(count_inferred_sync, paths.inferred_dir)
        recent = await self._repo.list_by_bot(bot_id, limit=1)
        return BotMemoryListView(
            bot_id=bot_id,
            items=page_items,
            next_cursor=next_cursor,
            has_more=has_more,
            problems=problems,
            inferred_count=inferred_count,
            latest_tidy_run=row_to_tidy_view(recent[0]) if recent else None,
        )

    async def get_bot_topic(self, bot_id: str, topic: str) -> MemoryTopicDetail:
        """读取指定 Bot 的单个记忆主题完整详情。"""
        await self._require_bot(bot_id)
        validate_topic_name(topic)
        loaded = await self.bot_memory_store(bot_id).read(topic)
        return loaded_to_detail(loaded, bot_memory_uri(bot_id, loaded.topic.name))

    async def put_bot_topic(
        self,
        bot_id: str,
        topic: str,
        *,
        description: str,
        memory_type: MemoryType,
        body: str,
        expected_revision: str | None,
        maintenance: MemoryMaintenance = "auto",
    ) -> MemoryTopicDetail:
        """创建或更新 Bot 单个记忆主题（受 `expected_revision` 乐观锁与 `FileLock` 保护），同步顶层 `MEMORY.md`。"""
        await self._require_bot(bot_id)
        validate_topic_name(topic)
        await self._layout.ensure_bot_layout(bot_id)
        draft = TopicDraft(
            name=topic,
            description=description,
            type=memory_type,
            body=body,
            maintenance=maintenance,
        )
        store = self.bot_memory_store(bot_id)
        async with self._bot_lock(bot_id):
            change = await store.write(draft, expected_revision=expected_revision, auto_tidy=False)
            loaded = await store.read(topic)
            await asyncio.to_thread(self._snapshots.sync_bot_top_index_locked_sync, bot_id)

        uri = bot_memory_uri(bot_id, topic)
        if self._realtime is not None and not self._realtime.is_closed:
            op = "created" if change.operation == "created" else "updated"
            self._realtime.publish_global(
                "memory",
                uri,
                op,
                scope={"bot_id": bot_id},
                payload={"uri": uri, "topic": topic, "revision": change.revision, "maintenance": maintenance},
            )
        paths = self._layout.bot_paths(bot_id)
        await self._hot_reloader.on_files_changed(
            bot_id,
            [paths.memory_index_file, paths.memory_dir / f"{topic}.md"],
            source="api",
        )
        return loaded_to_detail(loaded, uri)

    async def delete_bot_topic(
        self,
        bot_id: str,
        topic: str,
        *,
        expected_revision: str,
    ) -> None:
        """按 `expected_revision` 删除 Bot 单个记忆主题并同步顶层 `MEMORY.md`。"""
        await self._require_bot(bot_id)
        validate_topic_name(topic)
        store = self.bot_memory_store(bot_id)
        async with self._bot_lock(bot_id):
            await store.delete(topic, expected_revision=expected_revision, auto_tidy=False)
            await asyncio.to_thread(self._snapshots.sync_bot_top_index_locked_sync, bot_id)

        uri = bot_memory_uri(bot_id, topic)
        if self._realtime is not None and not self._realtime.is_closed:
            self._realtime.publish_global(
                "memory",
                uri,
                "deleted",
                scope={"bot_id": bot_id},
                payload={"uri": uri, "topic": topic},
            )
        paths = self._layout.bot_paths(bot_id)
        await self._hot_reloader.on_files_changed(
            bot_id,
            [paths.memory_index_file, paths.memory_dir / f"{topic}.md"],
            source="api",
        )

    # ==================== Project Shared Memory ====================

    async def list_project_memory(
        self,
        project_id: str,
        *,
        cursor: str | None = None,
        limit: int = 50,
        include_manual: bool = True,
    ) -> ProjectMemoryListView:
        """游标分页列出项目共享记忆（严格位于 `$ELLO_HOME/projects/<pid>/memory/`）。"""
        await self._require_project(project_id)
        listed = await self.project_memory_store(project_id).list(include_manual=include_manual)
        all_items = [topic_to_item(t, project_memory_uri(project_id, t.name)) for t in listed.topics]
        page_items, next_cursor, has_more = paginate_topics(all_items, cursor=cursor, limit=limit)
        problems = tuple(
            MemoryProblemItem(file=p.file, message=p.message, revision=p.revision) for p in listed.problems
        )
        return ProjectMemoryListView(
            project_id=project_id,
            items=page_items,
            next_cursor=next_cursor,
            has_more=has_more,
            problems=problems,
        )

    async def get_project_topic(self, project_id: str, topic: str) -> MemoryTopicDetail:
        """读取项目共享记忆单个主题详情。"""
        await self._require_project(project_id)
        validate_topic_name(topic)
        loaded = await self.project_memory_store(project_id).read(topic)
        return loaded_to_detail(loaded, project_memory_uri(project_id, loaded.topic.name))

    async def put_project_topic(
        self,
        project_id: str,
        topic: str,
        *,
        description: str,
        memory_type: MemoryType,
        body: str,
        expected_revision: str | None,
        maintenance: MemoryMaintenance = "auto",
    ) -> MemoryTopicDetail:
        """创建或更新 `$ELLO_HOME/projects/<pid>/memory/<topic>.md` 项目共享记忆主题。"""
        await self._require_project(project_id)
        validate_topic_name(topic)
        await self._layout.ensure_project_memory(project_id)
        draft = TopicDraft(
            name=topic,
            description=description,
            type=memory_type,
            body=body,
            maintenance=maintenance,
        )
        store = self.project_memory_store(project_id)
        change = await store.write(draft, expected_revision=expected_revision, auto_tidy=False)
        loaded = await store.read(topic)
        uri = project_memory_uri(project_id, topic)
        if self._realtime is not None and not self._realtime.is_closed:
            op = "created" if change.operation == "created" else "updated"
            self._realtime.publish_global(
                "memory",
                uri,
                op,
                scope={"project_id": project_id},
                payload={"uri": uri, "topic": topic, "revision": change.revision, "maintenance": maintenance},
            )
        return loaded_to_detail(loaded, uri)

    async def delete_project_topic(
        self,
        project_id: str,
        topic: str,
        *,
        expected_revision: str,
    ) -> None:
        """删除 `$ELLO_HOME/projects/<pid>/memory/<topic>.md` 项目共享记忆主题。"""
        await self._require_project(project_id)
        validate_topic_name(topic)
        await self.project_memory_store(project_id).delete(topic, expected_revision=expected_revision, auto_tidy=False)
        uri = project_memory_uri(project_id, topic)
        if self._realtime is not None and not self._realtime.is_closed:
            self._realtime.publish_global(
                "memory",
                uri,
                "deleted",
                scope={"project_id": project_id},
                payload={"uri": uri, "topic": topic},
            )

    # ==================== memTidy + Undo tidy-up ====================

    async def prepare_tidy(
        self,
        bot_id: str,
        *,
        session_id: str | None = None,
    ) -> MemoryTidyRunView:
        """预创建 `memory_tidy_runs(status='running')` 审计记录，供异步 `202 Accepted` 触发使用。"""
        return await self._tidy.prepare_tidy(bot_id, session_id=session_id)

    async def execute_prepared_tidy(
        self,
        tidy_run_id: str,
        *,
        plan: TidyPlan | None = None,
        planner: TidyPlanner | None = None,
    ) -> MemoryTidyRunView:
        """执行已预创建的整理任务：前置快照 -> 跳过 `maintenance: manual` -> 应用变更 -> 写审计与 SSE。"""
        return await self._tidy.execute_prepared_tidy(tidy_run_id, plan=plan, planner=planner)

    async def run_tidy(
        self,
        bot_id: str,
        *,
        plan: TidyPlan | None = None,
        planner: TidyPlanner | None = None,
        session_id: str | None = None,
    ) -> MemoryTidyRunView:
        """端到端执行一次完整记忆整理并返回审计视图。"""
        prepared = await self._tidy.prepare_tidy(bot_id, session_id=session_id)
        return await self._tidy.execute_prepared_tidy(prepared.id, plan=plan, planner=planner)

    async def get_tidy_run(self, bot_id: str, tidy_run_id: str) -> MemoryTidyRunView:
        """查询指定 Bot 下的单次记忆整理审计详情。"""
        return await self._tidy.get_tidy_run(bot_id, tidy_run_id)

    async def list_tidy_runs(
        self,
        bot_id: str,
        *,
        cursor: str | None = None,
        limit: int = 20,
    ) -> MemoryTidyRunPage:
        """按创建时间倒序游标分页查询指定 Bot 的记忆整理审计历史。"""
        return await self._tidy.list_tidy_runs(bot_id, cursor=cursor, limit=limit)

    async def undo_tidy_run(
        self,
        bot_id: str,
        tidy_run_id: str,
        *,
        scope: UndoScope = "index_only",
    ) -> UndoTidyResult:
        """一键撤回记忆整理：`index_only` 仅还原 `MEMORY.md`，`full` 同时回滚未二次人工编辑的主题文件。"""
        return await self._tidy.undo_tidy_run(bot_id, tidy_run_id, scope=scope)


__all__ = [
    "DEFAULT_MAX_SNAPSHOTS",
    "MemoryCoordinator",
    "TidyPlanner",
]
