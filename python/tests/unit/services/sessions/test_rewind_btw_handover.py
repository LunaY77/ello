# pyright: strict
"""SessionManager D4 双模式 Rewind/Restore、O(k) pread、D3 btw 双出口与零中断 Handover 深度测试。"""

from __future__ import annotations

import asyncio
import os
import sys
from collections.abc import Sequence
from datetime import UTC, datetime
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError, RunActiveError
from ello.core.lifespan import RunTaskRegistry
from ello.models import ContextBreakdown, SessionNodeRow
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId, SessionEventType, SessionStreamEvent
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunRepository,
    RunScheduler,
    SessionJournal,
    SessionOperationError,
)
from ello.services.runs import journal as journal_mod
from ello.services.sessions import (
    ForkRequest,
    HandoverRequest,
    MergeSideChatRequest,
    MessageIngressRequest,
    PromoteSessionRequest,
    RestoreRequest,
    RewindRequest,
    SessionCreateRequest,
    SessionManager,
    SessionPatchRequest,
    TextSegment,
)
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello_agent.messages import ItemMeta, Message, ReasoningItem, ReasoningSummaryPart
from ello_agent.session import DagJsonlSessionStore, RunEndedData, SessionRecordV4


class _SpyGitCheckpoint:
    def __init__(self) -> None:
        self.created: list[tuple[str, str, str]] = []
        self.restored: list[tuple[str, str]] = []
        self._counter = 0

    async def create_checkpoint(self, worktree_path: str, *, label: str) -> str | None:
        self._counter += 1
        ref = f"cp_ref_{self._counter}"
        self.created.append((worktree_path, label, ref))
        return ref

    async def restore_checkpoint(self, worktree_path: str, checkpoint_ref: str) -> None:
        self.restored.append((worktree_path, checkpoint_ref))


class _FlexibleHandle:
    def __init__(
        self,
        *,
        run_id: str,
        outcome: HarnessRunOutcome,
        gate: asyncio.Event | None = None,
    ) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._outcome = outcome
        self._gate = gate
        self.steered: list[RunInputItem] = []
        self.cancelled = False

    async def wait(self) -> HarnessRunOutcome:
        if self._gate is not None:
            await self._gate.wait()
        if self.cancelled:
            return HarnessRunOutcome(status="cancelled")
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        self.steered.append(item)
        return True

    async def cancel(self) -> None:
        self.cancelled = True
        if self._gate is not None:
            self._gate.set()

    async def force_kill(self) -> None:
        await self.cancel()


class _FlexibleRunner:
    def __init__(self) -> None:
        self.next_outcomes: list[HarnessRunOutcome] = []
        self.next_gate: asyncio.Event | None = None
        self.started_event: asyncio.Event | None = None
        self.handles: list[_FlexibleHandle] = []
        self.requests: list[HarnessExecutionRequest] = []

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(
            live_steer=True,
            native_rewind_any_node=(harness_id == "native"),
        )

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> _FlexibleHandle:
        del ctx
        self.requests.append(request)
        outcome = (
            self.next_outcomes.pop(0)
            if self.next_outcomes
            else HarnessRunOutcome(
                status="completed",
                assistant_text=f"ans:{request.inputs[0].text if request.inputs else ''}",
            )
        )
        gate = self.next_gate
        self.next_gate = None
        handle = _FlexibleHandle(run_id=request.run_id, outcome=outcome, gate=gate)
        self.handles.append(handle)
        if self.started_event is not None:
            self.started_event.set()
            self.started_event = None
        return handle


async def _wait_idle(registry: RunTaskRegistry) -> None:
    async def _drain() -> None:
        while pending := registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    await asyncio.wait_for(_drain(), timeout=3.0)


async def _build_stack(
    tmp_path: Path,
) -> tuple[
    Database,
    SessionJournal,
    RunScheduler,
    SessionManager,
    RunTaskRegistry,
    RealtimeHub,
    _FlexibleRunner,
    _SpyGitCheckpoint,
]:
    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "sessions")
    journal = SessionJournal(db, store)
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _FlexibleRunner()
    git_cp = _SpyGitCheckpoint()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
        git_checkpoint=git_cp,
    )
    manager = SessionManager(
        db=db,
        journal=journal,
        scheduler=scheduler,
        runner=runner,
        git_checkpoint=git_cp,
    )
    return db, journal, scheduler, manager, registry, realtime, runner, git_cp


async def test_records_o_k_pread_and_dual_mode_rewind_restore(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """D4 双模式 Rewind/Restore：O(k) pread、has_file_changes_after、revert_files 真/假与 cli_resume 恢复。"""
    db, journal, _, manager, registry, realtime, runner, git_cp = await _build_stack(tmp_path)
    try:
        bot = await BotRepository(db).create(name="dev", default_harness_id="claude")
        project = await ProjectRepository(db).create(name="ello", root_path="/workspace/ello", is_git_repo=True)
        worktree = await WorktreeRepository(db).create(
            project_id=project.id,
            path="/workspace/ello",
            branch="feat/handover",
            is_primary=True,
        )
        session = await manager.create_session(
            SessionCreateRequest(
                bot_id=bot.id,
                session_kind="project",
                project_id=project.id,
                worktree_id=worktree.id,
                harness_id="claude",
                title="Rewind Test",
            )
        )

        # Turn 1 产生文件变更并返回外部 harness_ref；Turn 2 不产生文件变更
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Edited parser.py",
                harness_ref="claude_ref_001",
                has_file_changes=True,
            )
        )
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Explained logic without edits",
                harness_ref="claude_ref_001",
                has_file_changes=False,
            )
        )

        msg1 = await manager.send_message(
            session.id,
            MessageIngressRequest(
                segments=[TextSegment(text="Patch parser with screenshot")],
                parts=[{"type": "input_image", "image_url": "ello://attachments/shot1.png"}],
            ),
        )
        await _wait_idle(registry)
        msg2 = await manager.send_message(
            session.id,
            MessageIngressRequest(segments=[TextSegment(text="Explain the patch")]),
        )
        await _wait_idle(registry)
        assert msg1.node_id is not None and msg2.node_id is not None

        # 验证 GET /records 使用 O(k) 随机偏移读取（POSIX 走 os.pread，Windows 走独立只读句柄）绝不整文件读取
        pread_calls: list[tuple[int, int]] = []

        def forbid_read_text(_self: Path, *_args: object, **_kwargs: object) -> str:
            raise AssertionError("list_records must not read full JSONL file")

        if sys.platform != "win32":
            real_pread = os.pread

            def tracked_pread(fd: int, length: int, offset: int) -> bytes:
                pread_calls.append((offset, length))
                return real_pread(fd, length, offset)

            monkeypatch.setattr(os, "pread", tracked_pread)
        else:
            real_pread_rows = journal_mod._pread_rows_sync  # pyright: ignore[reportPrivateUsage]

            def tracked_pread_rows(path: Path, rows: Sequence[SessionNodeRow]) -> list[SessionRecordV4]:
                pread_calls.extend((row.byte_offset, row.byte_length) for row in rows)
                return real_pread_rows(path, rows)

            monkeypatch.setattr(journal_mod, "_pread_rows_sync", tracked_pread_rows)

        monkeypatch.setattr(Path, "read_text", forbid_read_text)
        records_page = await manager.list_records(session.id, limit=20)
        assert len(pread_calls) == len(records_page.items)
        by_id = {item.node_id: item for item in records_page.items}
        assert by_id[msg1.node_id].has_file_changes_after is True
        assert by_id[msg2.node_id].has_file_changes_after is False

        # Rewind 模式 A：revert_files=False（保留磁盘改动，回填文本与附件，标记 harness_context_reset_required）
        jsonl_path = journal.store.path(session.id)
        size_before_rewind = jsonl_path.stat().st_size
        rw1 = await manager.rewind_session(
            session.id,
            RewindRequest(before_node_id=msg1.node_id, revert_files=False),
        )
        assert jsonl_path.stat().st_size > size_before_rewind  # 严格追加，零字节删除
        assert rw1.disk_changes_kept is True
        assert rw1.harness_context_reset_required is True
        assert rw1.new_head_node_id is None
        assert rw1.prefill_text == "Patch parser with screenshot"
        assert len(rw1.prefill_attachments) == 1
        assert rw1.prefill_attachments[0]["image_url"] == "ello://attachments/shot1.png"
        assert git_cp.restored == []

        # 外部 harness_ref 失效期间 cli_resume_command 置空
        after_rw1 = await manager.get_session(session.id)
        assert after_rw1.harness_ref_valid is False
        assert after_rw1.cli_resume_command is None

        # RestoreRequest 严格拒绝客户端传入 records 数组
        with pytest.raises(ValidationError):
            RestoreRequest.model_validate({"rewind_id": rw1.rewind_id, "records": []})

        # 服务端原子 Restore 仅传 rewind_id，无损恢复原分支与 cli_resume_command
        restored1 = await manager.restore_session(session.id, RestoreRequest(rewind_id=rw1.rewind_id))
        assert restored1.harness_ref_restored is True
        assert restored1.files_restored is False
        after_restore1 = await manager.get_session(session.id)
        assert after_restore1.harness_ref_valid is True
        assert after_restore1.cli_resume_command == "claude --resume claude_ref_001"
        assert len((await manager.list_records(session.id)).items) == len(records_page.items)

        # 重复 Restore 同一 rewind_id 必须拒绝 (409)
        with pytest.raises(SessionOperationError) as dup_exc:
            await manager.restore_session(session.id, RestoreRequest(rewind_id=rw1.rewind_id))
        assert dup_exc.value.http_status == 409

        # Rewind 模式 B：revert_files=True（先打 pre_rewind 快照再回滚至 git_checkpoint_ref；Restore 可撤回）
        rw2 = await manager.rewind_session(
            session.id,
            RewindRequest(before_node_id=msg1.node_id, revert_files=True),
        )
        assert rw2.disk_changes_kept is False
        assert len(git_cp.restored) == 1
        assert git_cp.restored[0] == ("/workspace/ello", by_id[msg1.node_id].git_checkpoint_ref)

        # 并发双发 Restore 同一 rewind_id：严格仅 1 次成功，另 1 次抛出 409 REWIND_ALREADY_RESTORED
        concurrent_results = await asyncio.gather(
            manager.restore_session(session.id, RestoreRequest(rewind_id=rw2.rewind_id)),
            manager.restore_session(session.id, RestoreRequest(rewind_id=rw2.rewind_id)),
            return_exceptions=True,
        )
        ok_restores = [res for res in concurrent_results if not isinstance(res, BaseException)]
        err_restores = [res for res in concurrent_results if isinstance(res, BaseException)]
        assert len(ok_restores) == 1
        assert len(err_restores) == 1
        assert isinstance(err_restores[0], SessionOperationError)
        assert err_restores[0].http_status == 409
        assert ok_restores[0].files_restored is True
        assert len(git_cp.restored) == 2
        assert git_cp.restored[1][0] == "/workspace/ello"
    finally:
        await realtime.close()
        await db.close()


async def test_btw_promote_merge_and_cross_harness_handoff(tmp_path: Path) -> None:
    """D3 btw 双出口（无损 Promote + 尾部回并保 KV Cache）与跨 Harness Handoff 剥离加密推理块。"""
    db, journal, _, manager, registry, realtime, runner, _ = await _build_stack(tmp_path)
    try:
        bot_main = await BotRepository(db).create(name="lead", default_harness_id="native")
        bot_codex = await BotRepository(db).create(name="reviewer", default_harness_id="codex")
        main = await manager.create_session(SessionCreateRequest(bot_id=bot_main.id, title="Main Chat"))

        runner.next_outcomes.append(HarnessRunOutcome(status="completed", assistant_text="Main answer 1"))
        await manager.send_message(main.id, MessageIngressRequest(segments=[TextSegment(text="Main question 1")]))
        await _wait_idle(registry)

        # 插入一条含私有 encrypted_content 的 ReasoningItem，检验跨 Harness Handoff 严格剥离
        await journal.append_message(
            main.id,
            Message(
                item=ReasoningItem(
                    id="rs_secret",
                    summary=[ReasoningSummaryPart(text="private chain")],
                    encrypted_content="ENCRYPTED_BLOB_MUST_NOT_LEAK",
                ),
                meta=ItemMeta(run_id="run_x"),
            ),
        )
        main_records_before = await manager.list_records(main.id)

        # 1) Fork mode="btw" -> 真实 ephemeral 会话，默认列表不可见，主会话 side_chats 可见
        btw1_fork = await manager.fork_session(main.id, ForkRequest(mode="btw"))
        btw1 = btw1_fork.session
        assert btw1.session_kind == "btw"
        assert btw1.ephemeral is True
        assert btw1.forked_from_session_id == main.id
        default_list = await manager.list_sessions()
        assert [item.id for item in default_list.items] == [main.id]
        main_view = await manager.get_session(main.id)
        assert [sc.id for sc in main_view.side_chats] == [btw1.id]

        # 在 btw1 中追加真实对话后执行无损 Promote -> 100% 保留原前缀与新增旁路轮次
        runner.next_outcomes.append(HarnessRunOutcome(status="completed", assistant_text="Side exploration answer"))
        await manager.send_message(btw1.id, MessageIngressRequest(segments=[TextSegment(text="Explore option B")]))
        await _wait_idle(registry)
        btw1_count_before = len((await manager.list_records(btw1.id)).items)

        promoted = await manager.promote_session(btw1.id, PromoteSessionRequest(title="Promoted Option B"))
        assert promoted.session_kind == "project"
        assert promoted.ephemeral is False
        assert promoted.title == "Promoted Option B"
        assert len((await manager.list_records(btw1.id)).items) == btw1_count_before
        assert {item.id for item in (await manager.list_sessions()).items} == {main.id, btw1.id}

        # 2) 再 Fork 一个 btw2 探索后执行 `Add to chat` Merge -> 仅追加至主会话尾部，前缀零改动保 KV Cache
        btw2 = (await manager.fork_session(main.id, ForkRequest(mode="btw"))).session
        runner.next_outcomes.append(HarnessRunOutcome(status="completed", assistant_text="Use BEGIN IMMEDIATE"))
        await manager.send_message(btw2.id, MessageIngressRequest(segments=[TextSegment(text="Confirm WAL lock?")]))
        await _wait_idle(registry)

        merged = await manager.merge_side_chat(main.id, btw2.id, MergeSideChatRequest(mode="summary"))
        assert merged.kv_cache_preserved is True
        assert merged.turns_merged == 2
        assert "Use BEGIN IMMEDIATE" in merged.summary
        main_records_after = await manager.list_records(main.id)
        # 原前缀节点 ID 与顺序 100% 原封不动，仅尾部新增 1 条 side_chat.merged 节点
        assert [r.node_id for r in main_records_after.items[:-1]] == [r.node_id for r in main_records_before.items]
        assert main_records_after.items[-1].node_id == merged.merged_node_id
        assert (await manager.get_session(btw2.id)).archived_at is not None

        # 3) 跨 Harness Handoff：创建关联新会话，剥离加密推理块，原会话完全不动
        handoff = await manager.fork_session(
            main.id,
            ForkRequest(
                mode="handoff",
                target_bot_id=bot_codex.id,
                target_harness="codex",
                handoff_strategy="full_transcript",
            ),
        )
        assert handoff.session.harness_id == "codex"
        assert handoff.session.bot_id == bot_codex.id
        assert handoff.handoff_summary is not None
        assert "Main answer 1" in handoff.handoff_summary
        assert "ENCRYPTED_BLOB_MUST_NOT_LEAK" not in handoff.handoff_summary
        assert (await manager.get_session(main.id)).harness_id == "native"
    finally:
        await realtime.close()
        await db.close()


async def test_zero_interrupt_handover_and_next_turn_harness_switch(tmp_path: Path) -> None:
    """D3 零中断 `Hand to bot`：运行中移交归属 Bot 与 Worktree 绝不杀活跃 Run，交接指令平滑 Steer，并支持下轮切引擎。"""
    db, _, scheduler, manager, registry, realtime, runner, _ = await _build_stack(tmp_path)
    try:
        bot_a = await BotRepository(db).create(name="alice", default_harness_id="native")
        bot_b = await BotRepository(db).create(name="bob", default_harness_id="codex")
        project = await ProjectRepository(db).create(name="repo", root_path="/workspace/repo", is_git_repo=True)
        wt = await WorktreeRepository(db).create(
            project_id=project.id,
            path="/workspace/repo",
            branch="feat/handover",
            owner_bot_id=bot_a.id,
        )
        sess = await manager.create_session(
            SessionCreateRequest(
                bot_id=bot_a.id,
                project_id=project.id,
                worktree_id=wt.id,
                harness_id="native",
                title="Live Handover",
            )
        )

        # 启动活跃流式 Run 并阻塞在 streaming 态
        run_gate = asyncio.Event()
        run_started = asyncio.Event()
        runner.next_gate = run_gate
        runner.started_event = run_started
        sub = await manager.send_message(sess.id, MessageIngressRequest(segments=[TextSegment(text="Start migration")]))
        await asyncio.wait_for(run_started.wait(), timeout=2.0)

        # 在活跃 Run 运行期间执行 Hand to bot (switch_on_next_turn + instruction)
        ho = await manager.handover_session(
            sess.id,
            HandoverRequest(
                target_bot_id=bot_b.id,
                instruction="Ship by Friday",
                harness_policy="switch_on_next_turn",
            ),
        )
        assert ho.active_run_interrupted is False
        assert ho.session.bot_id == bot_b.id
        assert ho.worktree_owner_updated is True
        assert ho.pending_harness_switch == "codex"
        assert scheduler.active_run_id(sess.id) == sub.run_id
        assert runner.handles[0].cancelled is False
        assert runner.handles[0].steered[0].text == "Ship by Friday"
        wt_after = await WorktreeRepository(db).get(wt.id)
        assert wt_after is not None and wt_after.owner_bot_id == bot_b.id

        # 放行当前 Run 正常完成（仍在原 native 引擎上）
        run_gate.set()
        await _wait_idle(registry)
        assert runner.requests[0].harness_id == "native"

        # 下一轮发消息自动应用 pending_harness_switch 切换至 codex 并记录 harness.epoch
        await manager.send_message(sess.id, MessageIngressRequest(segments=[TextSegment(text="Next turn on codex")]))
        await _wait_idle(registry)
        assert runner.requests[1].harness_id == "codex"
        assert (await manager.get_session(sess.id)).harness_id == "codex"
    finally:
        await realtime.close()
        await db.close()


async def _collect_session_events(realtime: RealtimeHub, session_id: str) -> list[SessionStreamEvent]:
    latest_seq = realtime.session_bus.latest_seq(session_id)
    if latest_seq <= 0:
        return []
    events: list[SessionStreamEvent] = []
    async with realtime.subscribe_session(session_id, last_event_id=0) as rt_sub:
        while len(events) < latest_seq:
            item = await asyncio.wait_for(rt_sub.next_item(), timeout=1.0)
            if item is None:
                break
            if isinstance(item, SessionStreamEvent):
                events.append(item)
                if item.seq >= latest_seq:
                    break
    return events


async def _patch_with_optimistic_retry(manager: SessionManager, session_id: str, **kwargs: object) -> None:
    for _ in range(5):
        latest = await manager.get_session(session_id)
        req = SessionPatchRequest.model_validate({"expected_revision": latest.revision, **kwargs})
        try:
            await manager.patch_session(session_id, req)
        except RevisionConflictError:
            continue
        return
    raise AssertionError("External optimistic PATCH did not converge")


async def _patch_during_run_finalization(
    db: Database,
    manager: SessionManager,
    session_id: str,
    run_id: str,
) -> int:
    patch_count = 0
    patched_on_run = False
    patched_on_session = False
    with db.event_bus.subscribe() as change_queue:
        while not (patched_on_run and patched_on_session):
            event = await change_queue.get()
            if (
                not patched_on_run
                and event.entity == "run"
                and event.entity_id == run_id
                and event.patch is not None
                and event.patch.get("status") == "completed"
            ):
                await _patch_with_optimistic_retry(manager, session_id, muted=True)
                patched_on_run = True
                patch_count += 1
            elif (
                not patched_on_session
                and event.entity == "session"
                and event.entity_id == session_id
                and event.action == "updated"
                and event.patch is not None
                and "context_tokens" in event.patch
            ):
                await _patch_with_optimistic_retry(
                    manager,
                    session_id,
                    title="Renamed Mid-Finish",
                    pinned=True,
                    mark_read_seq=2,
                )
                patched_on_session = True
                patch_count += 1
    return patch_count


async def test_concurrent_patch_during_run_finalization_never_fails_completed_run(tmp_path: Path) -> None:
    """回归：Run 收尾期间并发 PATCH 推进 revision 时，Run 绝不被误标为 failed，且用户改动与收尾统计双保留。"""
    db, journal, _, manager, registry, realtime, runner, _ = await _build_stack(tmp_path)
    run_repo = RunRepository(db)
    run_gate = asyncio.Event()
    try:
        bot = await BotRepository(db).create(name="finisher", default_harness_id="claude")
        sess = await manager.create_session(
            SessionCreateRequest(bot_id=bot.id, harness_id="claude", title="Initial Title")
        )

        # 令 Run 在收尾阶段同时更新 context_tokens、context_breakdown、harness_ref 与 last_suggestion
        run_started = asyncio.Event()
        runner.next_gate = run_gate
        runner.started_event = run_started
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="All checks passed",
                harness_ref="claude_ref_concurrent",
                context_tokens=4200,
                context_window=200_000,
                context_breakdown=ContextBreakdown(
                    precision="exact",
                    system_prompt=500,
                    system_tools=700,
                    skills=200,
                    memory_files=100,
                    messages=2700,
                    autocompact_buffer=20_000,
                    free_space=175_800,
                ),
                last_suggestion="Ship the PR",
            )
        )

        sub = await manager.send_message(sess.id, MessageIngressRequest(segments=[TextSegment(text="Verify build")]))
        assert sub.run_id is not None
        await asyncio.wait_for(run_started.wait(), timeout=2.0)

        # 模拟 Run 收尾瞬间并发 PATCH 推进 revision（旧双事务实现必撞上 REVISION_CONFLICT）
        watcher = asyncio.create_task(_patch_during_run_finalization(db, manager, sess.id, sub.run_id))
        await asyncio.sleep(0)
        run_gate.set()
        await _wait_idle(registry)
        patch_count = await asyncio.wait_for(watcher, timeout=2.0)
        assert patch_count == 2

        rt_events = await _collect_session_events(realtime, sess.id)

        # SQLite runs 表与 .v4.jsonl 均必须保持 completed，绝无 REVISION_CONFLICT 或 ERROR 广播
        run_row = await run_repo.get(sub.run_id)
        assert run_row is not None
        assert run_row.status == "completed"
        assert run_row.error_code is None
        assert not any(ev.event == SessionEventType.ERROR for ev in rt_events)

        records = await journal.read_active_records(sess.id)
        ended_records = [rec.data for rec in records if isinstance(rec.data, RunEndedData)]
        assert len(ended_records) == 1
        assert ended_records[0].status == "completed"

        # 并发 PATCH 改动与 Run 收尾回写字段必须全部完整保留
        final_sess = await manager.get_session(sess.id)
        assert final_sess.title == "Renamed Mid-Finish"
        assert final_sess.pinned is True
        assert final_sess.muted is True
        assert final_sess.last_read_seq == 2
        assert final_sess.context.tokens == 4200
        assert final_sess.context.window == 200_000
        assert final_sess.harness_ref_valid is True
        assert final_sess.cli_resume_command == "claude --resume claude_ref_concurrent"
        assert final_sess.last_suggestion == "Ship the PR"
    finally:
        run_gate.set()
        await _wait_idle(registry)
        await realtime.close()
        await db.close()


async def test_rewind_delete_and_send_message_share_unified_session_lock_no_toctou(tmp_path: Path) -> None:
    """回归：SessionManager.{rewind,restore,delete} 与 RunScheduler 共用同一 per-session 锁消除 TOCTOU 竞态。"""

    class _BarrierGitCheckpoint(_SpyGitCheckpoint):
        def __init__(self) -> None:
            super().__init__()
            self.block_restore = False
            self.restore_entered = asyncio.Event()
            self.release_restore = asyncio.Event()

        async def restore_checkpoint(self, worktree_path: str, checkpoint_ref: str) -> None:
            if self.block_restore:
                self.restore_entered.set()
                await self.release_restore.wait()
            await super().restore_checkpoint(worktree_path, checkpoint_ref)

    db = Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    runner = _FlexibleRunner()
    git_cp = _BarrierGitCheckpoint()
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=runner,
        realtime=realtime,
        task_registry=registry,
        git_checkpoint=git_cp,
    )
    manager = SessionManager(
        db=db,
        journal=journal,
        scheduler=scheduler,
        runner=runner,
        git_checkpoint=git_cp,
    )
    try:
        bot = await BotRepository(db).create(name="guard", default_harness_id="native")
        project = await ProjectRepository(db).create(name="lock-repo", root_path="/workspace/lock", is_git_repo=True)
        wt = await WorktreeRepository(db).create(
            project_id=project.id,
            path="/workspace/lock",
            branch="feat/lock",
            is_primary=True,
        )
        sess = await manager.create_session(
            SessionCreateRequest(
                bot_id=bot.id,
                project_id=project.id,
                worktree_id=wt.id,
                harness_id="native",
                title="Lock Test",
            )
        )

        # 确认对外暴露统一锁实例
        shared_lock = scheduler.session_lock(sess.id)
        assert scheduler.session_lock(sess.id) is shared_lock

        msg1 = await manager.send_message(sess.id, MessageIngressRequest(segments=[TextSegment(text="Turn 1")]))
        await _wait_idle(registry)
        assert msg1.node_id is not None

        # 1) Rewind 持锁进入异步 Git restore 窗口期间，并发 send_message 必须阻塞排队不得抢入启动 Run
        git_cp.block_restore = True
        rewind_task = asyncio.create_task(
            manager.rewind_session(
                sess.id,
                RewindRequest(before_node_id=msg1.node_id, revert_files=True),
            )
        )
        await asyncio.wait_for(git_cp.restore_entered.wait(), timeout=2.0)

        send_task = asyncio.create_task(
            manager.send_message(
                sess.id,
                MessageIngressRequest(segments=[TextSegment(text="Turn after rewind")]),
            )
        )
        for _ in range(5):
            await asyncio.sleep(0)
        assert not send_task.done()
        assert scheduler.active_run_id(sess.id) is None

        # 放行 Git restore 后，Rewind 先提交完成，随后 send_message 严格基于回滚后的头节点落盘执行
        git_cp.release_restore.set()
        rewind_res, send_res = await asyncio.gather(rewind_task, send_task)
        await _wait_idle(registry)
        assert rewind_res.new_head_node_id is None
        assert send_res.disposition == "started"
        assert send_res.node_id is not None

        active_items = (await manager.list_records(sess.id)).items
        new_user_node = next(item for item in active_items if item.node_id == send_res.node_id)
        assert new_user_node.parent_node_id is None
        assert not any(item.node_id == msg1.node_id for item in active_items)

        # 2) 运行中期间 delete_session 与 rewind_session 均被拒绝 (RunActiveError)
        hold_gate = asyncio.Event()
        hold_started = asyncio.Event()
        runner.next_gate = hold_gate
        runner.started_event = hold_started
        await manager.send_message(sess.id, MessageIngressRequest(segments=[TextSegment(text="Hold active")]))
        await asyncio.wait_for(hold_started.wait(), timeout=2.0)

        with pytest.raises(RunActiveError):
            await manager.delete_session(sess.id)
        with pytest.raises(RunActiveError):
            await manager.rewind_session(sess.id, RewindRequest(before_node_id=send_res.node_id, revert_files=False))

        hold_gate.set()
        await _wait_idle(registry)

        # 3) delete_session 持统一会话锁期间，并发 send_message 串行化后发现会话已删除并抛 ResourceNotFoundError
        async with scheduler.session_lock(sess.id):
            del_task = asyncio.create_task(manager.delete_session(sess.id))
            await asyncio.sleep(0)
            late_send_task = asyncio.create_task(
                manager.send_message(sess.id, MessageIngressRequest(segments=[TextSegment(text="Too late")]))
            )
            await asyncio.sleep(0)
            assert not del_task.done()
            assert not late_send_task.done()
        await del_task
        with pytest.raises(ResourceNotFoundError):
            await late_send_task
    finally:
        await realtime.close()
        await db.close()


async def test_cross_harness_btw_merge_side_chat_preserves_all_exploration_turns(tmp_path: Path) -> None:
    """回归：主会话多轮后分叉跨 Harness btw 探索并回并，绝不按主链长度误切片导致 turns_merged=0。"""
    db, _, _, manager, registry, realtime, runner, _ = await _build_stack(tmp_path)
    try:
        bot_main = await BotRepository(db).create(name="main-bot", default_harness_id="native")
        main = await manager.create_session(SessionCreateRequest(bot_id=bot_main.id, title="Multi-Turn Main"))

        # 主会话先累积 3 轮对话（活跃链远长于旁路新增轮次）
        for turn_idx in range(1, 4):
            runner.next_outcomes.append(HarnessRunOutcome(status="completed", assistant_text=f"Main answer {turn_idx}"))
            await manager.send_message(
                main.id,
                MessageIngressRequest(segments=[TextSegment(text=f"Main question {turn_idx}")]),
            )
            await _wait_idle(registry)
        main_before = await manager.list_records(main.id)
        assert len(main_before.items) >= 12

        # 1) 分叉跨引擎 codex btw（走 _init_handoff_session，仅写入 1 条 handoff.pack），未对话时回并应为 0 轮
        empty_btw = (await manager.fork_session(main.id, ForkRequest(mode="btw", target_harness="codex"))).session
        assert empty_btw.session_kind == "btw"
        assert empty_btw.harness_id == "codex"
        empty_merge = await manager.merge_side_chat(main.id, empty_btw.id, MergeSideChatRequest(mode="summary"))
        assert empty_merge.turns_merged == 0

        # 2) 再分叉跨引擎 codex btw 并进行 1 轮探索后回并（summary 模式）
        btw_codex = (await manager.fork_session(main.id, ForkRequest(mode="btw", target_harness="codex"))).session
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Use BEGIN IMMEDIATE with single UoW")
        )
        await manager.send_message(
            btw_codex.id,
            MessageIngressRequest(segments=[TextSegment(text="How should post-run session writeback work?")]),
        )
        await _wait_idle(registry)

        merged = await manager.merge_side_chat(main.id, btw_codex.id, MergeSideChatRequest(mode="summary"))
        assert merged.kv_cache_preserved is True
        assert merged.turns_merged == 2
        assert "No additional exploration turns recorded." not in merged.summary
        assert "How should post-run session writeback work?" in merged.summary
        assert "Use BEGIN IMMEDIATE with single UoW" in merged.summary
        assert (await manager.get_session(btw_codex.id)).archived_at is not None

        # 3) 验证 verbatim_tail 模式同样完整保留多轮探索记录且主会话前缀零修改
        btw_verbatim = (await manager.fork_session(main.id, ForkRequest(mode="btw", target_harness="claude"))).session
        runner.next_outcomes.append(HarnessRunOutcome(status="completed", assistant_text="Option A is safer"))
        await manager.send_message(
            btw_verbatim.id,
            MessageIngressRequest(segments=[TextSegment(text="Compare Option A vs B")]),
        )
        await _wait_idle(registry)

        merged_verbatim = await manager.merge_side_chat(
            main.id,
            btw_verbatim.id,
            MergeSideChatRequest(mode="verbatim_tail"),
        )
        assert merged_verbatim.turns_merged == 2
        assert "Compare Option A vs B" in merged_verbatim.summary
        assert "Option A is safer" in merged_verbatim.summary

        main_after = await manager.list_records(main.id)
        assert [rec.node_id for rec in main_after.items[: len(main_before.items)]] == [
            rec.node_id for rec in main_before.items
        ]
    finally:
        await realtime.close()
        await db.close()
