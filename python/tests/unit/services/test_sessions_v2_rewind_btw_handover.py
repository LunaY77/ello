# pyright: strict
"""SessionManager D4 双模式 Rewind/Restore、O(k) pread、D3 btw 双出口与零中断 Handover 深度测试。"""

from __future__ import annotations

import asyncio
import os
from datetime import UTC, datetime
from pathlib import Path

import pytest
from pydantic import ValidationError

from ello.core.lifespan import RunTaskRegistry
from ello.db.v2_database import V2Database
from ello.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.realtime.session_bus import HarnessId
from ello.repositories.v2 import BotRepository, ProjectRepository, WorktreeRepository
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
    SessionJournal,
    SessionOperationError,
)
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
    TextSegment,
)
from ello_agent.messages import ItemMeta, Message, ReasoningItem, ReasoningSummaryPart
from ello_agent.session import DagJsonlSessionStore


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
    V2Database,
    SessionJournal,
    RunScheduler,
    SessionManager,
    RunTaskRegistry,
    RealtimeHub,
    _FlexibleRunner,
    _SpyGitCheckpoint,
]:
    db = V2Database(tmp_path, clock=lambda: datetime(2026, 12, 1, 10, 0, tzinfo=UTC))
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
        bot = await BotRepository(db).create(handle="dev", display_name="Dev", default_harness_id="claude")
        project = await ProjectRepository(db).create(name="ello", root_path="/workspace/ello", is_git_repo=True)
        worktree = await WorktreeRepository(db).create(
            project_id=project.id,
            path="/workspace/ello",
            branch="feat/v2",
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

        # 验证 GET /records 使用 O(k) os.pread（绝不整文件读取）并准确暴露 has_file_changes_after
        pread_calls: list[tuple[int, int]] = []
        real_pread = os.pread

        def tracked_pread(fd: int, length: int, offset: int) -> bytes:
            pread_calls.append((offset, length))
            return real_pread(fd, length, offset)

        def forbid_read_text(_self: Path, *_args: object, **_kwargs: object) -> str:
            raise AssertionError("list_records must not read full JSONL file")

        monkeypatch.setattr(os, "pread", tracked_pread)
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
        bot_main = await BotRepository(db).create(handle="lead", display_name="Lead", default_harness_id="native")
        bot_codex = await BotRepository(db).create(
            handle="reviewer", display_name="Reviewer", default_harness_id="codex"
        )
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
        bot_a = await BotRepository(db).create(handle="alice", display_name="Alice", default_harness_id="native")
        bot_b = await BotRepository(db).create(handle="bob", display_name="Bob", default_harness_id="codex")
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
