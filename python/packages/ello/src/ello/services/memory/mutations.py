# pyright: strict
"""记忆整理计划变更应用器：执行增删改并强制跳过 `maintenance: manual` 主题。"""

from __future__ import annotations

from collections.abc import Callable, Sequence
from typing import Any

from ello.core.uris import bot_memory_uri
from ello_agent.errors import MemoryConflictError
from ello_agent.memory import MemoryStore, MemoryTopic, TopicDraft

from .models import TidyPlan, TidySkippedEntry, TidyUpdateEntry
from .store import TidyMutationResult, validate_topic_name

_TOPICS_SNAPSHOT_DIRNAME = "topics"


async def apply_tidy_mutations(
    bot_id: str,
    store: MemoryStore,
    topics_before: Sequence[MemoryTopic],
    plan: TidyPlan,
) -> TidyMutationResult:
    """依次执行整理计划中的新增、更新与删除操作，全程跳过 `maintenance: manual` 主题。"""
    by_name: dict[str, MemoryTopic] = {topic.name: topic for topic in topics_before}
    adds: list[str] = []
    updates: list[TidyUpdateEntry] = []
    deletes: list[str] = []
    skipped: dict[tuple[str, str], TidySkippedEntry] = {}
    manifest_added: list[dict[str, Any]] = []
    manifest_updated: list[dict[str, Any]] = []
    manifest_deleted: list[dict[str, Any]] = []

    def _skip(name: str, reason_code: str) -> None:
        uri = bot_memory_uri(bot_id, name)
        key = (uri, reason_code)
        if key not in skipped:
            skipped[key] = TidySkippedEntry(uri=uri, reason_code=reason_code)

    for topic in topics_before:
        if topic.maintenance == "manual":
            _skip(topic.name, "maintenance_manual")

    await _apply_tidy_adds(bot_id, store, by_name, plan.adds, adds, manifest_added, _skip)
    await _apply_tidy_updates(bot_id, store, by_name, plan.updates, updates, manifest_updated, _skip)
    await _apply_tidy_deletes(bot_id, store, by_name, plan.deletes, deletes, manifest_deleted, _skip)

    return TidyMutationResult(
        adds=tuple(adds),
        updates=tuple(updates),
        deletes=tuple(deletes),
        skipped=tuple(skipped.values()),
        manifest_added=manifest_added,
        manifest_updated=manifest_updated,
        manifest_deleted=manifest_deleted,
    )


async def _apply_tidy_adds(
    bot_id: str,
    store: MemoryStore,
    by_name: dict[str, MemoryTopic],
    drafts: Sequence[TopicDraft],
    adds: list[str],
    manifest_added: list[dict[str, Any]],
    skip: Callable[[str, str], None],
) -> None:
    """应用整理计划中的新增主题列表。"""
    for draft in drafts:
        existing = by_name.get(draft.name)
        if existing is not None:
            skip(draft.name, "maintenance_manual" if existing.maintenance == "manual" else "already_exists")
            continue
        try:
            change = await store.write(draft, expected_revision=None, auto_tidy=True)
        except MemoryConflictError:
            skip(draft.name, "conflict")
            continue
        loaded = await store.read(draft.name)
        uri = bot_memory_uri(bot_id, draft.name)
        adds.append(uri)
        by_name[draft.name] = loaded.topic
        manifest_added.append({"topic": draft.name, "uri": uri, "after_rev": change.revision or ""})


async def _apply_tidy_updates(
    bot_id: str,
    store: MemoryStore,
    by_name: dict[str, MemoryTopic],
    drafts: Sequence[TopicDraft],
    updates: list[TidyUpdateEntry],
    manifest_updated: list[dict[str, Any]],
    skip: Callable[[str, str], None],
) -> None:
    """应用整理计划中的更新主题列表。"""
    for draft in drafts:
        existing = by_name.get(draft.name)
        if existing is None:
            skip(draft.name, "not_found")
            continue
        if existing.maintenance == "manual":
            skip(draft.name, "maintenance_manual")
            continue
        before_rev = existing.revision
        try:
            change = await store.write(draft, expected_revision=before_rev, auto_tidy=True)
        except MemoryConflictError as exc:
            reason = "maintenance_manual" if "maintenance: manual" in str(exc) else "concurrent_modification"
            skip(draft.name, reason)
            continue
        after_rev = change.revision or before_rev
        if after_rev == before_rev:
            skip(draft.name, "unchanged")
            continue
        loaded = await store.read(draft.name)
        uri = bot_memory_uri(bot_id, draft.name)
        updates.append(TidyUpdateEntry(uri=uri, before_rev=before_rev, after_rev=after_rev))
        by_name[draft.name] = loaded.topic
        manifest_updated.append(
            {
                "topic": draft.name,
                "uri": uri,
                "before_rev": before_rev,
                "after_rev": after_rev,
                "snapshot_file": f"{_TOPICS_SNAPSHOT_DIRNAME}/{draft.name}.md",
            }
        )


async def _apply_tidy_deletes(
    bot_id: str,
    store: MemoryStore,
    by_name: dict[str, MemoryTopic],
    topic_names: Sequence[str],
    deletes: list[str],
    manifest_deleted: list[dict[str, Any]],
    skip: Callable[[str, str], None],
) -> None:
    """应用整理计划中的删除主题列表。"""
    for topic_name in topic_names:
        validate_topic_name(topic_name)
        existing = by_name.get(topic_name)
        if existing is None:
            skip(topic_name, "not_found")
            continue
        if existing.maintenance == "manual":
            skip(topic_name, "maintenance_manual")
            continue
        before_rev = existing.revision
        try:
            await store.delete(topic_name, expected_revision=before_rev, auto_tidy=True)
        except MemoryConflictError as exc:
            reason = "maintenance_manual" if "maintenance: manual" in str(exc) else "concurrent_modification"
            skip(topic_name, reason)
            continue
        uri = bot_memory_uri(bot_id, topic_name)
        deletes.append(uri)
        by_name.pop(topic_name, None)
        manifest_deleted.append(
            {
                "topic": topic_name,
                "uri": uri,
                "before_rev": before_rev,
                "snapshot_file": f"{_TOPICS_SNAPSHOT_DIRNAME}/{topic_name}.md",
            }
        )


__all__ = ["apply_tidy_mutations"]
