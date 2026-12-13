# pyright: strict
"""`MemoryCoordinator`、`SoulStore` 与 `MemoryHotReloader` 单元测试。"""

from __future__ import annotations

import asyncio
import json
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest

from ello.core.database import Database
from ello.core.errors import EtagConflictError, ResourceNotFoundError
from ello.core.uris import bot_memory_uri, parse_ello_uri, project_memory_uri
from ello.services.bots import BotRegistry, CreateBotInput
from ello.services.inbox import InboxRepository
from ello.services.memory import (
    InferredMemoryCandidate,
    MemoryCoordinator,
    SnapshotNotFoundError,
    SymlinkNotAllowedError,
    TidyContext,
    TidyPlan,
    TidyRunStateError,
    compute_etag,
)
from ello.services.realtime import GlobalDeltaEvent, RealtimeHub
from ello.services.workspace.repository import ProjectRepository
from ello_agent.memory import MemoryType, TopicDraft
from tests.unit.services.workspace._win_test_helpers import (
    create_dir_link_or_junction,
    try_create_file_symlink,
)


class _Clock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 1, 14, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        ts = self.current
        self.current = ts + timedelta(seconds=1)
        return ts


async def _setup_memory_env(
    tmp_path: Path,
    *,
    max_snapshots: int = 14,
) -> tuple[Database, RealtimeHub, BotRegistry, MemoryCoordinator]:
    db = Database(tmp_path, _Clock())
    await db.init()
    hub = RealtimeHub()
    coord = MemoryCoordinator(db, tmp_path, realtime=hub, max_snapshots=max_snapshots)
    registry = BotRegistry(db, tmp_path, realtime=hub, memory_coordinator=coord)
    return db, hub, registry, coord


async def test_soul_strong_etag_optimistic_lock_concurrency_and_symlink_guard(tmp_path: Path) -> None:
    db, hub, registry, coord = await _setup_memory_env(tmp_path)
    try:
        bot = await registry.create(CreateBotInput(name="soul-bot", initial_soul="# V1\n"))
        sub = hub.subscribe_global()

        doc1 = await coord.read_soul(bot.id)
        assert doc1.content == "# V1\n"
        assert len(doc1.etag) == 16
        assert doc1.etag == compute_etag(b"# V1\n")

        # 并发写入同一 expected_etag：恰好 1 个成功、1 个触发 409 EtagConflictError
        results = await asyncio.gather(
            coord.write_soul(bot.id, content="# Second-A\n", expected_etag=doc1.etag),
            coord.write_soul(bot.id, content="# Second-B\n", expected_etag=doc1.etag),
            return_exceptions=True,
        )
        successes = [r for r in results if not isinstance(r, BaseException)]
        conflicts = [r for r in results if isinstance(r, EtagConflictError)]
        assert len(successes) == 1
        assert len(conflicts) == 1

        winner = successes[0]
        assert (await registry.get(bot.id)).soul_revision == winner.etag

        # 收到 bot.soul_updated 全局 SSE 事件
        event_item = await sub.next_item()
        assert event_item is not None
        assert hasattr(event_item, "event") and event_item.event == "bot.soul_updated"
        sub.close()

        # 拒绝符号链接/Windows NTFS Junction 逃逸
        outside_dir = tmp_path / "outside_dir"
        outside_dir.mkdir()
        outside = outside_dir / "outside.txt"
        outside.write_text("secret", encoding="utf-8")
        soul_path = tmp_path / "bots" / bot.id / "SOUL.md"
        soul_path.unlink()
        if try_create_file_symlink(soul_path, outside):
            with pytest.raises(SymlinkNotAllowedError):
                await coord.read_soul(bot.id)
        else:
            # 无文件软链特权的 Windows 环境下，将 bot 目录替换为指向外部的 NTFS Junction 同样必须拦截
            import shutil

            bot_dir = tmp_path / "bots" / bot.id
            shutil.rmtree(bot_dir)
            create_dir_link_or_junction(bot_dir, outside_dir)
            with pytest.raises(SymlinkNotAllowedError):
                await coord.read_soul(bot.id)
    finally:
        await hub.close()
        await db.close()


def test_memory_layout_rejects_junctions_in_bot_project_and_atomic_write(tmp_path: Path) -> None:
    """回归 B4：bot/project memory 与 `replace_file_atomic` 目标命中 Junction 必须抛 SymlinkNotAllowedError。"""
    from ello.services.memory.layout import MemoryLayout, replace_file_atomic

    home = tmp_path / "home"
    outside = tmp_path / "outside"
    outside.mkdir(parents=True)
    layout = MemoryLayout(home)

    # 1. bots/<id>/memory/inferred 指向仓外目录 -> ensure_bot_layout_sync 拒绝
    bot_paths = layout.bot_paths("bot_junc_1")
    bot_paths.memory_dir.mkdir(parents=True)
    create_dir_link_or_junction(bot_paths.inferred_dir, outside)
    with pytest.raises(SymlinkNotAllowedError):
        layout.ensure_bot_layout_sync("bot_junc_1", initial_soul="# Init\n")
    assert list(outside.iterdir()) == []

    # 2. projects/<id>/memory 指向仓外目录 -> ensure_project_memory_sync 拒绝
    proj_mem = layout.project_memory_dir("proj_junc_1")
    proj_mem.parent.mkdir(parents=True)
    create_dir_link_or_junction(proj_mem, outside)
    with pytest.raises(SymlinkNotAllowedError):
        layout.ensure_project_memory_sync("proj_junc_1")

    # 3. replace_file_atomic 目标本身为 Junction -> 拒绝
    direct_target = home / "bots" / "bot_junc_2" / "target_junc"
    direct_target.parent.mkdir(parents=True)
    create_dir_link_or_junction(direct_target, outside)
    with pytest.raises(SymlinkNotAllowedError):
        replace_file_atomic(home, direct_target, b"pwned")


async def test_hot_reload_tail_system_update_preserves_prefix_and_escapes_xml(tmp_path: Path) -> None:
    db, hub, registry, coord = await _setup_memory_env(tmp_path)
    try:
        bot = await registry.create(CreateBotInput(name="reload-bot", initial_soul="# Init\n"))
        sub = hub.subscribe_global()
        received: list[str] = []
        coord.hot_reloader.register_listener(lambda payload: received.append(payload.xml_block) or None)

        # 未改字节时幂等返回 None
        assert await coord.hot_reloader.on_files_changed(bot.id, source="external") is None

        # 模拟外部编辑器直接修改 SOUL.md（包含试图关闭标签的文本）与 MEMORY.md
        paths = coord.layout.bot_paths(bot.id)
        paths.soul_file.write_text("# New Persona\nAvoid </system-update> breakouts\n", encoding="utf-8")
        paths.memory_index_file.write_text("# Index\n- custom external note\n", encoding="utf-8")

        ev = await coord.hot_reloader.on_files_changed(
            bot.id,
            [paths.soul_file, paths.memory_index_file],
            source="external",
        )
        assert ev is not None
        assert ev.soul_changed is True
        assert ev.memory_changed is True
        assert ev.system_update.preserves_prompt_prefix is True
        assert "Updated soul applied" in ev.system_update.notice
        assert "&lt;/system-update&gt;" in ev.system_update.xml_block
        assert ev.system_update.xml_block.startswith("<system-update ")
        assert ev.system_update.xml_block.endswith("</system-update>")
        assert len(received) == 1

        # DB soul_revision 自动同步，且各活跃 Session 独立消费尾部更新
        assert (await registry.get(bot.id)).soul_revision == ev.soul_etag
        s1_updates = coord.hot_reloader.consume_pending_updates(bot.id, "sess_1")
        assert len(s1_updates) == 1
        assert coord.hot_reloader.consume_pending_updates(bot.id, "sess_1") == ()
        s2_updates = coord.hot_reloader.consume_pending_updates(bot.id, "sess_2")
        assert len(s2_updates) == 1

        # Global SSE 广播了 bot.soul_updated 与 memory.updated
        seen_events: set[str] = set()
        for _ in range(2):
            item = await sub.next_item()
            assert isinstance(item, GlobalDeltaEvent)
            seen_events.add(item.event)
        assert seen_events == {"bot.soul_updated", "memory.updated"}
        sub.close()
    finally:
        await hub.close()
        await db.close()


async def test_project_memory_strict_subdir_hierarchy_and_plural_uris(tmp_path: Path) -> None:
    db, hub, _registry, coord = await _setup_memory_env(tmp_path)
    try:
        proj = await ProjectRepository(db).create(name="ello", root_path=str(tmp_path / "repo"))
        detail = await coord.put_project_topic(
            proj.id,
            "architecture-adr",
            description="Key architecture decisions",
            memory_type=MemoryType.PROJECT,
            body="SQLite WAL with BEGIN IMMEDIATE.",
            expected_revision=None,
            maintenance="manual",
        )
        expected_uri = project_memory_uri(proj.id, "architecture-adr")
        assert detail.uri == expected_uri
        assert parse_ello_uri(detail.uri).to_uri() == expected_uri
        assert (tmp_path / "projects" / proj.id / "memory" / "architecture-adr.md").is_file()
        assert not (tmp_path / "projects" / proj.id / "architecture-adr.md").exists()

        listed = await coord.list_project_memory(proj.id)
        assert [item.name for item in listed.items] == ["architecture-adr"]
        assert listed.items[0].maintenance == "manual"
    finally:
        await hub.close()
        await db.close()


async def test_mem_tidy_skips_manual_creates_snapshot_and_supports_index_only_and_full_undo(tmp_path: Path) -> None:
    db, hub, registry, coord = await _setup_memory_env(tmp_path, max_snapshots=2)
    try:
        bot_a = await registry.create(CreateBotInput(name="tidy-bot"))
        bot_b = await registry.create(CreateBotInput(name="other-bot"))

        # 预置 auto 与 manual 主题
        auto_upd = await coord.put_bot_topic(
            bot_a.id,
            "auto-style",
            description="Auto coding style",
            memory_type=MemoryType.FEEDBACK,
            body="Prefer small functions.",
            expected_revision=None,
            maintenance="auto",
        )
        auto_del = await coord.put_bot_topic(
            bot_a.id,
            "stale-note",
            description="Obsolete note",
            memory_type=MemoryType.REFERENCE,
            body="Old link.",
            expected_revision=None,
            maintenance="auto",
        )
        manual_keep = await coord.put_bot_topic(
            bot_a.id,
            "manual-rules",
            description="Handcrafted immutable rules",
            memory_type=MemoryType.USER,
            body="Never auto-overwrite this file.",
            expected_revision=None,
            maintenance="manual",
        )

        paths = coord.layout.bot_paths(bot_a.id)
        before_index_text = paths.memory_index_file.read_text(encoding="utf-8")

        # 1. 运行 memTidy（故意尝试修改和删除 manual 主题 + 新增/更新/删除 auto 主题 + 生成 inferred 候选）
        plan1 = TidyPlan(
            sessions_scanned=4,
            adds=(
                TopicDraft(
                    name="fresh-topic",
                    description="Newly extracted topic",
                    type=MemoryType.PROJECT,
                    body="Extracted from recent sessions.",
                ),
            ),
            updates=(
                TopicDraft(
                    name="auto-style",
                    description="Refined coding style",
                    type=MemoryType.FEEDBACK,
                    body="Prefer small pure functions with strict typing.",
                ),
                TopicDraft(
                    name="manual-rules",
                    description="Attempted overwrite",
                    type=MemoryType.USER,
                    body="SHOULD BE BLOCKED",
                    maintenance="manual",
                ),
            ),
            deletes=("stale-note", "manual-rules"),
            inferred_candidates=(
                InferredMemoryCandidate(
                    topic_name="user-timezone",
                    description="Inferred user timezone",
                    body="User appears to work in UTC+8.",
                    confidence=0.85,
                ),
            ),
        )
        run1 = await coord.run_tidy(bot_a.id, plan=plan1)

        # 验证审计记录与 diff_summary 结构化契约
        assert run1.status == "completed"
        assert run1.sessions_scanned == 4
        assert run1.changes_count == 3
        assert run1.diff_summary.adds == (bot_memory_uri(bot_a.id, "fresh-topic"),)
        assert len(run1.diff_summary.updates) == 1
        assert run1.diff_summary.updates[0].uri == bot_memory_uri(bot_a.id, "auto-style")
        assert run1.diff_summary.updates[0].before_rev == auto_upd.revision
        assert run1.diff_summary.updates[0].after_rev != auto_upd.revision
        assert run1.diff_summary.deletes == (bot_memory_uri(bot_a.id, "stale-note"),)
        assert any(
            s.uri == bot_memory_uri(bot_a.id, "manual-rules") and s.reason_code == "maintenance_manual"
            for s in run1.diff_summary.skipped
        )
        assert run1.diff_summary.memory_md_diff != ""

        # manual 主题完好无损
        manual_after = await coord.get_bot_topic(bot_a.id, "manual-rules")
        assert manual_after.body == manual_keep.body
        assert manual_after.revision == manual_keep.revision

        # inferred 候选落入 memory/inferred/ 并进入统一 Inbox（未覆盖正式记忆）
        assert (paths.inferred_dir / "user-timezone.md").is_file()
        assert not (paths.memory_dir / "user-timezone.md").exists()
        inbox_items = await InboxRepository(db).list(state="pending", kind="memory_candidate", bot_id=bot_a.id)
        assert len(inbox_items) == 1

        # 快照目录完整落盘
        snap_dir = tmp_path / run1.snapshot_dir
        assert (snap_dir / "MEMORY.md").read_text(encoding="utf-8") == before_index_text
        manifest = json.loads((snap_dir / "manifest.json").read_text(encoding="utf-8"))
        assert manifest["tidy_run_id"] == run1.id
        assert (snap_dir / "topics" / "auto-style.md").is_file()
        assert (snap_dir / "topics" / "stale-note.md").is_file()

        # 跨 Bot 撤回被 404 拒绝
        with pytest.raises(ResourceNotFoundError):
            await coord.undo_tidy_run(bot_b.id, run1.id, scope="index_only")

        # 2. Undo (scope="index_only")：仅恢复 MEMORY.md，保留 topic 文件变更
        sub = hub.subscribe_global()
        undo1 = await coord.undo_tidy_run(bot_a.id, run1.id, scope="index_only")
        assert undo1.status == "undone"
        assert undo1.memory_md_restored is True
        assert undo1.restored_topics == ()
        assert undo1.deleted_topics == ()
        assert paths.memory_index_file.read_text(encoding="utf-8") == before_index_text
        assert (await coord.get_bot_topic(bot_a.id, "fresh-topic")).name == "fresh-topic"

        # 收到 Global SSE memory_tidy.undone 事件
        ev1 = await sub.next_item()
        assert ev1 is not None and hasattr(ev1, "event") and ev1.event == "memory_tidy.undone"
        sub.close()

        # 重复撤回被 409 拦截
        with pytest.raises(TidyRunStateError):
            await coord.undo_tidy_run(bot_a.id, run1.id, scope="full")

        # 3. 再次运行 memTidy 并测试 Undo (scope="full")，验证二次人工编辑保护
        auto_before_r2 = await coord.get_bot_topic(bot_a.id, "auto-style")
        fresh_before_r2 = await coord.get_bot_topic(bot_a.id, "fresh-topic")
        index_before_r2 = paths.memory_index_file.read_text(encoding="utf-8")

        plan2 = TidyPlan(
            sessions_scanned=2,
            adds=(
                TopicDraft(
                    name="temp-topic",
                    description="Temporary tidy topic",
                    type=MemoryType.PROJECT,
                    body="Temp content.",
                ),
            ),
            updates=(
                TopicDraft(
                    name="auto-style",
                    description="V3 style",
                    type=MemoryType.FEEDBACK,
                    body="Tidy V3 body.",
                ),
                TopicDraft(
                    name="fresh-topic",
                    description="Updated fresh topic",
                    type=MemoryType.PROJECT,
                    body="Tidy updated fresh topic.",
                ),
            ),
            deletes=(),
        )
        run2 = await coord.run_tidy(bot_a.id, plan=plan2)
        assert auto_del.name == "stale-note"

        # 在撤回前人工二次编辑 fresh-topic，验证 full undo 会保护它并诚实报告 skipped_modified_topics
        fresh_after_r2 = await coord.get_bot_topic(bot_a.id, "fresh-topic")
        await coord.put_bot_topic(
            bot_a.id,
            "fresh-topic",
            description="Human edited after tidy",
            memory_type=MemoryType.PROJECT,
            body="Human post-tidy edit must survive full undo!",
            expected_revision=fresh_after_r2.revision,
        )

        undo2 = await coord.undo_tidy_run(bot_a.id, run2.id, scope="full")
        assert undo2.memory_md_restored is True
        assert paths.memory_index_file.read_text(encoding="utf-8") == index_before_r2
        assert bot_memory_uri(bot_a.id, "temp-topic") in undo2.deleted_topics
        assert not (paths.memory_dir / "temp-topic.md").exists()
        assert bot_memory_uri(bot_a.id, "auto-style") in undo2.restored_topics
        assert (await coord.get_bot_topic(bot_a.id, "auto-style")).body == auto_before_r2.body
        assert len(undo2.skipped_modified_topics) == 1
        assert undo2.skipped_modified_topics[0].topic == "fresh-topic"
        assert undo2.skipped_modified_topics[0].reason_code == "modified_after_tidy"
        assert (
            await coord.get_bot_topic(bot_a.id, "fresh-topic")
        ).body == "Human post-tidy edit must survive full undo!"
        assert fresh_before_r2.name == "fresh-topic"

        # 4. 验证快照轮转上限 max_snapshots=2
        await coord.run_tidy(bot_a.id, plan=TidyPlan(sessions_scanned=1))
        tidy_snap_dirs = [p for p in paths.snapshots_dir.iterdir() if p.is_dir() and p.name.startswith("tidy-")]
        assert len(tidy_snap_dirs) == 2
    finally:
        await hub.close()
        await db.close()


async def test_full_undo_restores_deleted_skips_recreated_and_handles_failed_or_missing_snapshot(
    tmp_path: Path,
) -> None:
    db, hub, registry, coord = await _setup_memory_env(tmp_path)
    try:
        bot = await registry.create(CreateBotInput(name="restore-bot"))
        await coord.put_bot_topic(
            bot.id,
            "del-restore",
            description="Deleted and restored",
            memory_type=MemoryType.PROJECT,
            body="Original deleted body.",
            expected_revision=None,
        )
        await coord.put_bot_topic(
            bot.id,
            "del-recreated",
            description="Deleted then recreated by user",
            memory_type=MemoryType.PROJECT,
            body="Original before tidy delete.",
            expected_revision=None,
        )

        run_del = await coord.run_tidy(bot.id, plan=TidyPlan(deletes=("del-restore", "del-recreated")))
        assert len(run_del.diff_summary.deletes) == 2

        # 用户在 tidy 删除后人工重建 del-recreated
        await coord.put_bot_topic(
            bot.id,
            "del-recreated",
            description="User recreated topic",
            memory_type=MemoryType.PROJECT,
            body="Brand new human body.",
            expected_revision=None,
        )

        undo_res = await coord.undo_tidy_run(bot.id, run_del.id, scope="full")
        assert bot_memory_uri(bot.id, "del-restore") in undo_res.restored_topics
        assert (await coord.get_bot_topic(bot.id, "del-restore")).body == "Original deleted body."
        assert len(undo_res.skipped_modified_topics) == 1
        assert undo_res.skipped_modified_topics[0].topic == "del-recreated"
        assert undo_res.skipped_modified_topics[0].reason_code == "recreated_after_tidy"
        assert (await coord.get_bot_topic(bot.id, "del-recreated")).body == "Brand new human body."

        # 缺失快照目录时撤回抛 SnapshotNotFoundError 且不误标 undone
        run_missing = await coord.run_tidy(bot.id, plan=TidyPlan(sessions_scanned=1))
        manifest_path = tmp_path / run_missing.snapshot_dir / "manifest.json"
        manifest_path.unlink()
        with pytest.raises(SnapshotNotFoundError):
            await coord.undo_tidy_run(bot.id, run_missing.id, scope="index_only")
        assert (await coord.get_tidy_run(bot.id, run_missing.id)).status == "completed"

        # Planner 抛异常时记录 status="failed" 且禁止撤回
        class _BoomPlanner:
            async def plan(self, context: TidyContext) -> TidyPlan:
                raise RuntimeError(f"planner boom for {context.bot_id}")

        with pytest.raises(RuntimeError, match="planner boom"):
            await coord.run_tidy(bot.id, planner=_BoomPlanner())
        latest = (await coord.list_tidy_runs(bot.id, limit=1)).items[0]
        assert latest.status == "failed"
        with pytest.raises(TidyRunStateError):
            await coord.undo_tidy_run(bot.id, latest.id, scope="index_only")
    finally:
        await hub.close()
        await db.close()


async def test_concurrent_undo_strictly_once_and_concurrent_topic_writes_preserve_index(tmp_path: Path) -> None:
    db, hub, registry, coord = await _setup_memory_env(tmp_path)
    try:
        bot = await registry.create(CreateBotInput(name="race-bot"))

        # 1. 并发写入 6 个独立主题，验证顶层 MEMORY.md 零丢失更新
        await asyncio.gather(
            *(
                coord.put_bot_topic(
                    bot.id,
                    f"topic-{idx}",
                    description=f"Concurrent topic {idx}",
                    memory_type=MemoryType.PROJECT,
                    body=f"Body for topic {idx}.",
                    expected_revision=None,
                )
                for idx in range(6)
            )
        )
        top_index = coord.layout.bot_paths(bot.id).memory_index_file.read_text(encoding="utf-8")
        for idx in range(6):
            assert f"- topic-{idx} (project): Concurrent topic {idx}" in top_index

        # 2. 并发双发 undo_tidy_run(scope="full")：严格 1 次成功（无误报 skipped）、1 次 409、且只发 1 条 undone SSE
        run = await coord.run_tidy(
            bot.id,
            plan=TidyPlan(
                adds=(
                    TopicDraft(
                        name="tidy-temp",
                        description="Temporary",
                        type=MemoryType.PROJECT,
                        body="Temp body.",
                    ),
                ),
                updates=(
                    TopicDraft(
                        name="topic-0",
                        description="Updated topic 0",
                        type=MemoryType.PROJECT,
                        body="Tidied body 0.",
                    ),
                ),
                deletes=("topic-1",),
            ),
        )
        sub = hub.subscribe_global()
        results = await asyncio.gather(
            coord.undo_tidy_run(bot.id, run.id, scope="full"),
            coord.undo_tidy_run(bot.id, run.id, scope="full"),
            return_exceptions=True,
        )
        winners = [r for r in results if not isinstance(r, BaseException)]
        conflicts = [r for r in results if isinstance(r, TidyRunStateError)]
        assert len(winners) == 1
        assert len(conflicts) == 1
        assert winners[0].skipped_modified_topics == ()
        assert (await coord.get_bot_topic(bot.id, "topic-0")).body == "Body for topic 0."
        assert (await coord.get_bot_topic(bot.id, "topic-1")).body == "Body for topic 1."
        assert not (coord.layout.bot_paths(bot.id).memory_dir / "tidy-temp.md").exists()

        # 验证仅广播了 1 条 memory_tidy.undone 事件
        undone_events = 0
        for _ in range(2):
            ev = await sub.next_item()
            if isinstance(ev, GlobalDeltaEvent) and ev.event == "memory_tidy.undone":
                undone_events += 1
        assert undone_events == 1
        sub.close()

        # 3. 验证 forget_session / forget_bot 清理内存状态
        coord.hot_reloader.consume_pending_updates(bot.id, "sess_temp")
        coord.hot_reloader.forget_session(bot.id, "sess_temp")
        coord.forget_bot(bot.id)
        assert coord.hot_reloader.consume_pending_updates(bot.id, "sess_temp") == ()
    finally:
        await hub.close()
        await db.close()
