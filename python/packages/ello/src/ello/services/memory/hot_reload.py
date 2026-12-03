# pyright: strict
"""`SOUL.md` 与 `MEMORY.md` 热重载钩子（仅尾部追加 `<system-update>`，保护 Prompt Prefix KV Cache）。"""

from __future__ import annotations

import asyncio
from collections.abc import Awaitable, Callable, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path

from ello.core.database import Database, utc
from ello.core.uris import bot_memory_uri
from ello.models import BotRow
from ello.services.realtime import RealtimeHub
from ello_agent.memory import MemoryStore

from .layout import (
    MEMORY_INDEX_FILENAME,
    SOUL_FILENAME,
    MemoryLayout,
    compute_etag,
    read_regular_file_bytes,
)
from .models import HotReloadEvent, HotReloadSource, SystemUpdatePayload

type SystemUpdateListener = Callable[[SystemUpdatePayload], Awaitable[None] | None]

_MAX_PENDING_UPDATES_PER_BOT = 64
_MAX_SESSION_CURSORS = 1024


def _escape_xml_fence(text: str) -> str:
    """防止文件内容中出现闭合标签而逃逸出 `<system-update>` 结构块。"""
    return (
        text.replace("</system-update>", "&lt;/system-update&gt;")
        .replace("</soul_md>", "&lt;/soul_md&gt;")
        .replace("</memory_md>", "&lt;/memory_md&gt;")
        .replace("</memory_topic>", "&lt;/memory_topic&gt;")
    )


def _format_notice(
    *,
    soul_changed: bool,
    memory_changed: bool,
    source: HotReloadSource,
) -> str:
    """按变更维度与来源生成人类可读的增量变更提示语。"""
    if soul_changed and memory_changed:
        if source == "external":
            return "Updated soul applied · Memory edited outside this chat"
        return "Updated soul and memory applied"
    if soul_changed:
        return "Updated soul applied"
    if source == "external":
        return "Memory edited outside this chat"
    if source == "tidy":
        return "Tidied memory index applied"
    return "Updated memory applied"


def compute_tail_system_update(
    *,
    bot_id: str,
    source: HotReloadSource,
    changed_files: Sequence[str],
    soul_content: str | None = None,
    soul_etag: str | None = None,
    memory_content: str | None = None,
    memory_etag: str | None = None,
    changed_topics: Sequence[tuple[str, str]] = (),
    generated_at: str | None = None,
) -> SystemUpdatePayload:
    """构造尾部 `<system-update>` 增量注入块，保证不改写第 0 条 System Message 从而保护 Prompt Cache。"""
    timestamp = generated_at or utc(datetime.now(UTC))
    soul_changed = soul_content is not None
    memory_changed = memory_content is not None or bool(changed_topics)
    notice = _format_notice(soul_changed=soul_changed, memory_changed=memory_changed, source=source)

    sections: list[str] = [
        f'<system-update source="{source}" bot_id="{bot_id}" at="{timestamp}">',
        notice,
    ]
    if soul_content is not None:
        etag_attr = f' etag="{soul_etag}"' if soul_etag is not None else ""
        sections.append(f"<soul_md{etag_attr}>\n{_escape_xml_fence(soul_content.rstrip())}\n</soul_md>")
    if memory_content is not None:
        etag_attr = f' etag="{memory_etag}"' if memory_etag is not None else ""
        sections.append(f"<memory_md{etag_attr}>\n{_escape_xml_fence(memory_content.rstrip())}\n</memory_md>")
    for topic_uri, topic_summary in changed_topics:
        sections.append(f'<memory_topic uri="{topic_uri}">{_escape_xml_fence(topic_summary)}</memory_topic>')
    sections.append("</system-update>")

    return SystemUpdatePayload(
        bot_id=bot_id,
        source=source,
        changed_files=tuple(changed_files),
        soul_etag=soul_etag,
        memory_etag=memory_etag,
        notice=notice,
        xml_block="\n".join(sections),
        preserves_prompt_prefix=True,
        generated_at=timestamp,
    )


@dataclass(frozen=True, slots=True)
class _BotFileBaseline:
    soul_etag: str
    memory_etag: str
    topic_revisions: dict[str, str]


@dataclass(frozen=True, slots=True)
class _DiskSnapshot:
    soul_content: str
    soul_etag: str
    memory_content: str
    memory_etag: str
    topic_revisions: dict[str, str]
    topic_descriptions: dict[str, str]


@dataclass(frozen=True, slots=True)
class _ChangeDetection:
    soul_changed: bool
    memory_changed: bool
    changed_topics: tuple[str, ...]


class MemoryHotReloader:
    """面向 `FsWatcher` 与 API 写路径的热重载协调器：检测变更、同步 DB/SSE 并产出尾部 `<system-update>`。"""

    def __init__(
        self,
        db: Database,
        layout: MemoryLayout,
        *,
        realtime: RealtimeHub | None = None,
    ) -> None:
        self._db = db
        self._layout = layout
        self._realtime = realtime
        self._baselines: dict[str, _BotFileBaseline] = {}
        self._listeners: list[SystemUpdateListener] = []
        self._pending_updates: dict[str, list[tuple[int, SystemUpdatePayload]]] = {}
        self._session_cursors: dict[tuple[str, str], int] = {}
        self._update_seq = 0

    def register_listener(self, listener: SystemUpdateListener) -> None:
        """注册接收尾部 `<system-update>` 增量载荷的监听器（供活跃 Session 注入）。"""
        self._listeners.append(listener)

    def unregister_listener(self, listener: SystemUpdateListener) -> None:
        """注销已注册的监听器。"""
        if listener in self._listeners:
            self._listeners.remove(listener)

    def consume_pending_updates(self, bot_id: str, session_id: str) -> tuple[SystemUpdatePayload, ...]:
        """为指定活跃会话按序拉取尚未消费的尾部 `<system-update>` 增量列表（幂等推进游标）。"""
        entries = self._pending_updates.get(bot_id, [])
        key = (bot_id, session_id)
        last_seen = self._session_cursors.get(key, 0)
        unseen = [payload for seq, payload in entries if seq > last_seen]
        if entries:
            self._session_cursors.pop(key, None)
            self._session_cursors[key] = entries[-1][0]
            while len(self._session_cursors) > _MAX_SESSION_CURSORS:
                oldest = next(iter(self._session_cursors))
                self._session_cursors.pop(oldest, None)
        return tuple(unseen)

    def forget_session(self, bot_id: str, session_id: str) -> None:
        """移除已关闭会话的热重载消费游标。"""
        self._session_cursors.pop((bot_id, session_id), None)

    def forget_bot(self, bot_id: str) -> None:
        """清理已硬删 Bot 的基线缓存、待发更新缓冲与关联会话游标。"""
        self._baselines.pop(bot_id, None)
        self._pending_updates.pop(bot_id, None)
        stale_keys = [key for key in self._session_cursors if key[0] == bot_id]
        for key in stale_keys:
            self._session_cursors.pop(key, None)

    def _read_top_files_sync(self, bot_id: str) -> tuple[str, str, str, str]:
        """同步读取 `SOUL.md` 与 `MEMORY.md` 的内容与强 ETag。"""
        paths = self._layout.bot_paths(bot_id)
        soul_loaded = read_regular_file_bytes(self._layout.home, paths.soul_file)
        soul_bytes = soul_loaded[0] if soul_loaded is not None else b""
        memory_loaded = read_regular_file_bytes(self._layout.home, paths.memory_index_file)
        memory_bytes = memory_loaded[0] if memory_loaded is not None else b""
        return (
            soul_bytes.decode("utf-8", errors="replace"),
            compute_etag(soul_bytes),
            memory_bytes.decode("utf-8", errors="replace"),
            compute_etag(memory_bytes),
        )

    async def _read_snapshot(self, bot_id: str) -> _DiskSnapshot:
        """异步采集目标 Bot 的完整磁盘人格与记忆主题快照。"""
        soul_content, soul_etag, memory_content, memory_etag = await asyncio.to_thread(
            self._read_top_files_sync, bot_id
        )
        paths = self._layout.bot_paths(bot_id)
        topic_revisions: dict[str, str] = {}
        topic_descriptions: dict[str, str] = {}
        if await asyncio.to_thread(lambda: paths.memory_dir.exists() and not paths.memory_dir.is_symlink()):
            listed = await MemoryStore(paths.memory_dir).list(include_manual=True)
            for topic in listed.topics:
                topic_revisions[topic.name] = topic.revision
                topic_descriptions[topic.name] = f"{topic.name} ({topic.type.value}): {topic.description}"

        return _DiskSnapshot(
            soul_content=soul_content,
            soul_etag=soul_etag,
            memory_content=memory_content,
            memory_etag=memory_etag,
            topic_revisions=topic_revisions,
            topic_descriptions=topic_descriptions,
        )

    async def _detect_changes(
        self,
        bot_id: str,
        snap: _DiskSnapshot,
        changed_paths: Sequence[Path | str] | None,
    ) -> _ChangeDetection:
        """将当前快照与内存基线或数据库已知修订比对，得出实质变更集合。"""
        previous = self._baselines.get(bot_id)
        if previous is not None:
            soul_changed = snap.soul_etag != previous.soul_etag
            changed_topics = tuple(
                sorted(
                    name
                    for name in set(snap.topic_revisions) | set(previous.topic_revisions)
                    if snap.topic_revisions.get(name) != previous.topic_revisions.get(name)
                )
            )
            memory_changed = snap.memory_etag != previous.memory_etag or bool(changed_topics)
            return _ChangeDetection(soul_changed, memory_changed, changed_topics)

        async with self._db.read_session() as session:
            bot_row = await session.get(BotRow, bot_id)
        known_soul_rev = bot_row.soul_revision if bot_row is not None else ""
        path_objs = [Path(item) for item in (changed_paths or ())]
        hint_names = {item.name for item in path_objs}
        soul_changed = (bool(known_soul_rev) and snap.soul_etag != known_soul_rev) or (SOUL_FILENAME in hint_names)
        changed_topics = tuple(
            sorted({item.stem for item in path_objs if item.parent.name == "memory" and item.suffix == ".md"})
        )
        memory_changed = (
            MEMORY_INDEX_FILENAME in hint_names
            or bool(changed_topics)
            or (changed_paths is None and not soul_changed and bool(snap.memory_content.strip()))
        )
        return _ChangeDetection(soul_changed, memory_changed, changed_topics)

    async def _sync_external_soul_revision(self, bot_id: str, soul_etag: str) -> None:
        """将外部编辑器写入的 `SOUL.md` ETag 同步回写到 `bots.soul_revision`。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            row = await uow.session.get(BotRow, bot_id)
            if row is not None and row.soul_revision != soul_etag:
                row.soul_revision = soul_etag
                row.updated_at = now
                await uow.session.flush()
                uow.track(
                    "bot",
                    "updated",
                    bot_id,
                    scope={"bot_id": bot_id},
                    revision=row.revision,
                    patch={"soul_revision": soul_etag},
                )

    def _emit_external_sse(
        self,
        bot_id: str,
        *,
        detection: _ChangeDetection,
        snap: _DiskSnapshot,
        changed_files: Sequence[str],
        source: HotReloadSource,
    ) -> None:
        """向全局实时总线广播外部编辑触发的 `bot.soul_updated` / `memory.updated` 事件。"""
        if self._realtime is None or self._realtime.is_closed or source != "external":
            return
        if detection.soul_changed:
            self._realtime.publish_global(
                "bot",
                bot_id,
                "updated",
                event="bot.soul_updated",
                scope={"bot_id": bot_id},
                payload={"soul_revision": snap.soul_etag, "etag": snap.soul_etag, "source": source},
            )
        if detection.memory_changed:
            self._realtime.publish_global(
                "memory",
                bot_id,
                "updated",
                event="memory.updated",
                scope={"bot_id": bot_id},
                payload={
                    "memory_etag": snap.memory_etag,
                    "changed_files": list(changed_files),
                    "source": source,
                },
            )

    async def prime(self, bot_id: str) -> None:
        """采集当前磁盘基线而不触发变更事件（用于 Bot 初始化或启动期预热）。"""
        snap = await self._read_snapshot(bot_id)
        self._baselines[bot_id] = _BotFileBaseline(
            soul_etag=snap.soul_etag,
            memory_etag=snap.memory_etag,
            topic_revisions=dict(snap.topic_revisions),
        )

    async def on_files_changed(
        self,
        bot_id: str,
        changed_paths: Sequence[Path | str] | None = None,
        *,
        source: HotReloadSource = "external",
    ) -> HotReloadEvent | None:
        """供 `FsWatcher` 或写路径调用的热重载钩子；无实质字节变化时返回 None。"""
        snap = await self._read_snapshot(bot_id)
        detection = await self._detect_changes(bot_id, snap, changed_paths)
        self._baselines[bot_id] = _BotFileBaseline(
            soul_etag=snap.soul_etag,
            memory_etag=snap.memory_etag,
            topic_revisions=dict(snap.topic_revisions),
        )
        if not detection.soul_changed and not detection.memory_changed:
            return None

        changed_files: list[str] = []
        if detection.soul_changed:
            changed_files.append(SOUL_FILENAME)
        if detection.memory_changed:
            changed_files.append(MEMORY_INDEX_FILENAME)
        changed_files.extend(f"memory/{topic_name}.md" for topic_name in detection.changed_topics)

        topic_entries = [
            (bot_memory_uri(bot_id, topic_name), snap.topic_descriptions.get(topic_name, f"{topic_name} (deleted)"))
            for topic_name in detection.changed_topics
        ]
        payload = compute_tail_system_update(
            bot_id=bot_id,
            source=source,
            changed_files=changed_files,
            soul_content=snap.soul_content if detection.soul_changed else None,
            soul_etag=snap.soul_etag if detection.soul_changed else None,
            memory_content=snap.memory_content if detection.memory_changed else None,
            memory_etag=snap.memory_etag if detection.memory_changed else None,
            changed_topics=topic_entries,
            generated_at=self._db.now(),
        )

        if detection.soul_changed and source == "external":
            await self._sync_external_soul_revision(bot_id, snap.soul_etag)
        self._emit_external_sse(bot_id, detection=detection, snap=snap, changed_files=changed_files, source=source)

        self._update_seq += 1
        bucket = self._pending_updates.setdefault(bot_id, [])
        bucket.append((self._update_seq, payload))
        if len(bucket) > _MAX_PENDING_UPDATES_PER_BOT:
            del bucket[: len(bucket) - _MAX_PENDING_UPDATES_PER_BOT]

        for listener in list(self._listeners):
            maybe = listener(payload)
            if maybe is not None:
                await maybe

        return HotReloadEvent(
            bot_id=bot_id,
            source=source,
            soul_changed=detection.soul_changed,
            memory_changed=detection.memory_changed,
            changed_files=tuple(changed_files),
            soul_etag=snap.soul_etag if detection.soul_changed else None,
            memory_etag=snap.memory_etag if detection.memory_changed else None,
            system_update=payload,
        )


__all__ = ["MemoryHotReloader", "SystemUpdateListener", "compute_tail_system_update"]
