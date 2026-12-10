# pyright: strict
"""ADR-3 包 C 回归测试：双层 session_harness_threads Delta Sync、queued 崩溃恢复与陈旧写回拒绝。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime, timedelta
from pathlib import Path

from sqlalchemy import update

from ello.core.database import Database
from ello.core.lifespan import RunTaskRegistry
from ello.models import SessionNodeRow, SessionRewindRow, SessionRow
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    SETTING_CONTINUE_THREADS_AFTER_RESTART,
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunRepository,
    RunScheduler,
    SessionJournal,
)
from ello.services.runs.scheduler import _ActiveRun  # pyright: ignore[reportPrivateUsage]
from ello.services.sessions import SessionHarnessThreadRepository, SessionRepository, SessionRewindRepository
from ello.services.settings_repository import AppSettingRepository
from ello_agent.messages import ItemMeta, Message, ReasoningItem, ReasoningSummaryPart
from ello_agent.session import DagJsonlSessionStore


class _MutableClock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 2, 10, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        current = self.now
        self.now += timedelta(milliseconds=10)
        return current


class _ProgrammableHandle:
    def __init__(
        self,
        *,
        run_id: str,
        outcome: HarnessRunOutcome,
        finish_gate: asyncio.Event | None = None,
        ignore_cancel_outcome: bool = False,
    ) -> None:
        self.run_id = run_id
        self.pid: int | None = None
        self._outcome = outcome
        self._finish_gate = finish_gate
        self._ignore_cancel_outcome = ignore_cancel_outcome
        self.cancelled = False

    async def wait(self) -> HarnessRunOutcome:
        if self._finish_gate is not None:
            await self._finish_gate.wait()
        if self.cancelled and not self._ignore_cancel_outcome:
            return HarnessRunOutcome(status="cancelled")
        return self._outcome

    async def steer(self, item: RunInputItem) -> bool:
        del item
        return False

    async def cancel(self) -> None:
        self.cancelled = True
        if self._finish_gate is not None:
            self._finish_gate.set()

    async def force_kill(self) -> None:
        await self.cancel()


class _ProgrammableRunner:
    def __init__(self, *, native_rewind_harnesses: set[HarnessId] | None = None) -> None:
        self.native_rewind_harnesses: set[HarnessId] = native_rewind_harnesses or {"native"}
        self.requests: list[HarnessExecutionRequest] = []
        self.handles: list[_ProgrammableHandle] = []
        self.next_outcomes: list[HarnessRunOutcome] = []
        self.next_gate: asyncio.Event | None = None
        self.next_ignore_cancel_outcome: bool = False
        self.started_events: list[asyncio.Event] = []
        self.on_start_hook: dict[int, Message] = {}

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        return HarnessCapabilitiesView(
            live_steer=False,
            native_rewind_any_node=(harness_id in self.native_rewind_harnesses),
        )

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> _ProgrammableHandle:
        del ctx
        self.requests.append(request)
        outcome = (
            self.next_outcomes.pop(0)
            if self.next_outcomes
            else HarnessRunOutcome(status="completed", assistant_text=f"reply:{request.harness_id}:{request.run_id}")
        )
        gate = self.next_gate
        self.next_gate = None
        ignore_cancel = self.next_ignore_cancel_outcome
        self.next_ignore_cancel_outcome = False
        handle = _ProgrammableHandle(
            run_id=request.run_id,
            outcome=outcome,
            finish_gate=gate,
            ignore_cancel_outcome=ignore_cancel,
        )
        self.handles.append(handle)
        if self.started_events:
            self.started_events.pop(0).set()
        return handle


async def _wait_idle(registry: RunTaskRegistry, *, timeout: float = 3.0) -> None:
    async def _drain() -> None:
        while pending := registry.active_tasks():
            await asyncio.gather(*pending, return_exceptions=True)

    await asyncio.wait_for(_drain(), timeout=timeout)


async def _setup_env(
    tmp_path: Path,
    *,
    runner: _ProgrammableRunner | None = None,
) -> tuple[Database, SessionJournal, RunScheduler, RunTaskRegistry, RealtimeHub, _ProgrammableRunner]:
    db = Database(tmp_path, clock=_MutableClock())
    await db.init()
    journal = SessionJournal(db, DagJsonlSessionStore(tmp_path / "sessions"))
    registry = RunTaskRegistry()
    realtime = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    active_runner = runner or _ProgrammableRunner()
    now_monotonic = 100.0

    def _monotonic() -> float:
        return now_monotonic

    async def _sleep(seconds: float) -> None:
        nonlocal now_monotonic
        now_monotonic += seconds
        await asyncio.sleep(0)

    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=active_runner,
        realtime=realtime,
        task_registry=registry,
        monotonic=_monotonic,
        sleep=_sleep,
    )
    return db, journal, scheduler, registry, realtime, active_runner


async def _schedule_harness_switch(db: Database, session_id: str, target_harness: HarnessId) -> None:
    sess_repo = SessionRepository(db)
    current = await sess_repo.get(session_id)
    assert current is not None
    await sess_repo.update(
        session_id,
        expected_revision=current.revision,
        pending_harness_switch=target_harness,
    )


async def _rewind_session_to_before(
    db: Database,
    journal: SessionJournal,
    session_id: str,
    before_node_id: str,
) -> SessionRewindRow:
    """按与 SessionManager 相同的非破坏性 Rewind 语义回退 DAG 与 SQLite 状态。"""
    sess_repo = SessionRepository(db)
    session_row = await sess_repo.get(session_id)
    assert session_row is not None
    rewind_result, control_entry = await journal.rewind_file(
        session_id,
        before_node_id,
        revert_files=False,
        pre_rewind_git_ref=None,
    )
    now = db.now()
    async with db.uow() as uow:
        if rewind_result.discarded_node_ids:
            await uow.session.execute(
                update(SessionNodeRow)
                .where(
                    SessionNodeRow.session_id == session_id,
                    SessionNodeRow.node_id.in_(list(rewind_result.discarded_node_ids)),
                )
                .values(is_on_active_branch=0)
            )
        uow.session.add(
            SessionNodeRow(
                node_id=control_entry.node_id,
                session_id=session_id,
                parent_node_id=control_entry.parent_node_id,
                seq=control_entry.seq,
                kind=control_entry.kind,
                role=control_entry.role,
                byte_offset=control_entry.byte_offset,
                byte_length=control_entry.byte_length,
                is_on_active_branch=0,
                created_at=now,
            )
        )
        rewind_row = SessionRewindRow(
            rewind_id=rewind_result.rewind_id,
            session_id=session_id,
            prev_head_node_id=rewind_result.prev_head_node_id,
            new_head_node_id=rewind_result.new_head_node_id,
            prev_harness_ref=session_row.harness_ref,
            discarded_count=rewind_result.discarded_count,
            prefill_text=rewind_result.prefill_text,
            created_at=now,
        )
        uow.session.add(rewind_row)
        live = await uow.session.get(SessionRow, session_id)
        assert live is not None
        live.active_head_node_id = rewind_result.new_head_node_id
        live.latest_seq = max(live.latest_seq, control_entry.seq)
        live.harness_ref_stale = 1
        live.revision += 1
        live.updated_at = now
        await uow.session.flush()
    created = await SessionRewindRepository(db).get(rewind_result.rewind_id)
    assert created is not None
    return created


async def test_same_session_codex_claude_codex_delta_sync_reuses_ref_and_strips_reasoning(tmp_path: Path) -> None:
    """Codex -> Claude -> Codex -> Claude 往返切换必须复用原 native_ref、仅投影增量轮次且严格剥离 ReasoningItem。"""
    db, journal, scheduler, registry, realtime, runner = await _setup_env(tmp_path)
    sess_repo = SessionRepository(db)
    thread_repo = SessionHarnessThreadRepository(db)
    try:
        bot = await BotRepository(db).create(handle="switcher", display_name="Switcher", default_harness_id="codex")
        sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")
        await journal.init_session(sess.id, cwd="/workspace/demo", agent="switcher", model="default")

        # Turn 1 on codex -> 产出 codex_ref_001，自动同步 upsert 到 session_harness_threads
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Codex Turn 1 answer",
                harness_ref="codex_ref_001",
            )
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="t1", text="Codex Turn 1 prompt"))
        await _wait_idle(registry)

        after_t1 = await sess_repo.get(sess.id)
        assert after_t1 is not None and after_t1.harness_ref == "codex_ref_001"
        codex_thread = await thread_repo.get(sess.id, "codex")
        assert codex_thread is not None
        assert codex_thread.native_ref == "codex_ref_001"
        assert codex_thread.synced_up_to_node_id == after_t1.active_head_node_id

        # 切换至 claude（首次使用，无既有记录）-> 全量交接包，harness_ref 置 None
        await _schedule_harness_switch(db, sess.id, "claude")
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Claude Turn 2 answer",
                harness_ref="claude_ref_001",
            )
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="t2", text="Claude Turn 2 prompt"))
        await _wait_idle(registry)

        req_t2 = runner.requests[1]
        assert req_t2.harness_id == "claude"
        assert req_t2.harness_ref is None
        assert req_t2.handoff_context is not None
        assert "Harness Handoff Context (full)" in req_t2.handoff_context
        assert "Codex Turn 1 prompt" in req_t2.handoff_context
        assert "Codex Turn 1 answer" in req_t2.handoff_context
        assert "Claude Turn 2 prompt" not in req_t2.handoff_context

        # 在 Claude 活跃链中写入带加密思维块的 ReasoningItem，验证回切 Codex 时绝不泄露
        encrypted_blob = "gAAAAA_CLAUDE_ENCRYPTED_REASONING_SECRET"
        await journal.append_message(
            sess.id,
            Message(
                item=ReasoningItem(
                    id="rs_claude_1",
                    summary=[ReasoningSummaryPart(text="private claude chain-of-thought")],
                    encrypted_content=encrypted_blob,
                ),
                meta=ItemMeta(run_id=req_t2.run_id),
            ),
            run_id=req_t2.run_id,
        )

        # 切回 codex -> 命中既有 codex_ref_001，直接复用且仅投影 Turn 2 增量轮次（剥离 ReasoningItem）
        await _schedule_harness_switch(db, sess.id, "codex")
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Codex Turn 3 answer",
                harness_ref="codex_ref_001",
            )
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="t3", text="Codex Turn 3 prompt"))
        await _wait_idle(registry)

        req_t3 = runner.requests[2]
        assert req_t3.harness_id == "codex"
        assert req_t3.harness_ref == "codex_ref_001"
        assert req_t3.handoff_context is not None
        assert "Harness Delta Sync (delta)" in req_t3.handoff_context
        assert "Claude Turn 2 prompt" in req_t3.handoff_context
        assert "Claude Turn 2 answer" in req_t3.handoff_context
        assert "Codex Turn 1 prompt" not in req_t3.handoff_context
        assert "Codex Turn 1 answer" not in req_t3.handoff_context
        assert "Codex Turn 3 prompt" not in req_t3.handoff_context
        assert encrypted_blob not in req_t3.handoff_context
        assert "private claude chain-of-thought" not in req_t3.handoff_context

        # 再次切回 claude -> 复用 claude_ref_001，仅投影 Turn 3 增量轮次
        await _schedule_harness_switch(db, sess.id, "claude")
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Claude Turn 4 answer",
                harness_ref="claude_ref_001",
            )
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="t4", text="Claude Turn 4 prompt"))
        await _wait_idle(registry)

        req_t4 = runner.requests[3]
        assert req_t4.harness_id == "claude"
        assert req_t4.harness_ref == "claude_ref_001"
        assert req_t4.handoff_context is not None
        assert "Harness Delta Sync (delta)" in req_t4.handoff_context
        assert "Codex Turn 3 prompt" in req_t4.handoff_context
        assert "Codex Turn 3 answer" in req_t4.handoff_context
        assert "Codex Turn 1 prompt" not in req_t4.handoff_context
        assert "Claude Turn 2 prompt" not in req_t4.handoff_context
    finally:
        await realtime.close()
        await db.close()


async def test_delta_sync_safe_fallback_after_rewind_truncates_anchor(tmp_path: Path) -> None:
    """Rewind 截断 synced_up_to_node_id 后：外部引擎安全回退全量交接包且不复用脏 ref；支持原生回退引擎回退 LCA 增量。"""
    db, journal, scheduler, registry, realtime, runner = await _setup_env(tmp_path)
    sess_repo = SessionRepository(db)
    try:
        bot = await BotRepository(db).create(handle="rewinder", display_name="Rewinder", default_harness_id="codex")
        sess = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")
        await journal.init_session(sess.id, cwd="/workspace/demo", agent="rewinder", model="default")

        # Turn 1 (保留) 与 Turn 2 (后续将被 Rewind 截断) 均在 codex 上完成
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Kept Turn 1 reply", harness_ref="codex_rw_ref")
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="r1", text="Kept Turn 1 prompt"))
        await _wait_idle(registry)

        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Discarded Turn 2 reply", harness_ref="codex_rw_ref")
        )
        sub_t2 = await scheduler.submit_message(sess.id, RunInputItem(input_id="r2", text="Discarded Turn 2 prompt"))
        await _wait_idle(registry)
        assert sub_t2.node_id is not None

        # 切换到 claude 完成 Turn 3，随后 Rewind 到 Turn 2 之前（截断 codex 的 synced_up_to_node_id）
        await _schedule_harness_switch(db, sess.id, "claude")
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Discarded Turn 3 reply", harness_ref="claude_rw_ref")
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="r3", text="Discarded Turn 3 prompt"))
        await _wait_idle(registry)

        await _rewind_session_to_before(db, journal, sess.id, sub_t2.node_id)

        # 在新分支上用 claude 运行 Turn 4（并附带加密思维块）
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="New Branch Turn 4 reply", harness_ref="claude_rw_new")
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="r4", text="New Branch Turn 4 prompt"))
        await _wait_idle(registry)

        await journal.append_message(
            sess.id,
            Message(
                item=ReasoningItem(
                    id="rs_after_rw",
                    summary=[ReasoningSummaryPart(text="hidden post-rewind thought")],
                    encrypted_content="gAAAAA_POST_REWIND_SECRET",
                ),
                meta=ItemMeta(run_id=runner.requests[-1].run_id),
            ),
            run_id=runner.requests[-1].run_id,
        )

        # 切回 codex（native_rewind_any_node=False）：原 anchor 已被 Rewind 截断，必须回退全量交接且不复用脏 ref
        await _schedule_harness_switch(db, sess.id, "codex")
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Fresh Codex Turn 5 reply", harness_ref="codex_fresh")
        )
        await scheduler.submit_message(sess.id, RunInputItem(input_id="r5", text="Fresh Codex Turn 5 prompt"))
        await _wait_idle(registry)

        req_t5 = runner.requests[-1]
        assert req_t5.harness_id == "codex"
        assert req_t5.harness_ref is None
        assert req_t5.handoff_context is not None
        assert "Harness Handoff Context (full)" in req_t5.handoff_context
        assert "Kept Turn 1 prompt" in req_t5.handoff_context
        assert "New Branch Turn 4 prompt" in req_t5.handoff_context
        assert "Discarded Turn 2 prompt" not in req_t5.handoff_context
        assert "Discarded Turn 3 prompt" not in req_t5.handoff_context
        assert "gAAAAA_POST_REWIND_SECRET" not in req_t5.handoff_context

        # 额外验证支持 native_rewind_any_node 的目标引擎在锚点被 Rewind 截断时自动从最近共同祖先 (LCA) 做增量投影
        sess2 = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")
        await journal.init_session(sess2.id, cwd="/workspace/demo", agent="rewinder", model="default")

        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Native T1 reply", harness_ref="native_ref_1")
        )
        await scheduler.submit_message(sess2.id, RunInputItem(input_id="n1", text="Native T1 prompt"))
        await _wait_idle(registry)

        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Native T2 reply", harness_ref="native_ref_1")
        )
        sub_n2 = await scheduler.submit_message(sess2.id, RunInputItem(input_id="n2", text="Native T2 prompt"))
        await _wait_idle(registry)
        assert sub_n2.node_id is not None

        await _schedule_harness_switch(db, sess2.id, "claude")
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Claude mid reply", harness_ref="claude_mid_ref")
        )
        await scheduler.submit_message(sess2.id, RunInputItem(input_id="n3", text="Claude mid prompt"))
        await _wait_idle(registry)

        await _rewind_session_to_before(db, journal, sess2.id, sub_n2.node_id)

        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Claude post-LCA reply", harness_ref="claude_lca_ref")
        )
        await scheduler.submit_message(sess2.id, RunInputItem(input_id="n4", text="Claude post-LCA prompt"))
        await _wait_idle(registry)

        await _schedule_harness_switch(db, sess2.id, "native")
        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Native resumed reply", harness_ref="native_ref_1")
        )
        await scheduler.submit_message(sess2.id, RunInputItem(input_id="n5", text="Native resumed prompt"))
        await _wait_idle(registry)

        req_lca = runner.requests[-1]
        assert req_lca.harness_id == "native"
        assert req_lca.harness_ref == "native_ref_1"
        assert req_lca.handoff_context is not None
        assert "Harness Delta Sync (delta_lca)" in req_lca.handoff_context
        assert "Claude post-LCA prompt" in req_lca.handoff_context
        assert "Native T1 prompt" not in req_lca.handoff_context
        assert "Native T2 prompt" not in req_lca.handoff_context
    finally:
        await realtime.close()
        await db.close()


async def test_recover_on_startup_interrupts_orphaned_queued_runs_and_unblocks_session(tmp_path: Path) -> None:
    """崩溃遗留 status='queued' Run 必须被 recover_on_startup 确定性纳管清理，绝不残留孤儿行且会话可立即接收新 Run。"""
    db, journal, scheduler, registry, realtime, runner = await _setup_env(tmp_path)
    run_repo = RunRepository(db)
    sess_repo = SessionRepository(db)
    setting_repo = AppSettingRepository(db)
    try:
        bot = await BotRepository(db).create(handle="recover-q", display_name="Recover Q", default_harness_id="native")
        s_queued = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")
        s_running = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")
        s_waiting = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="native")
        for sid in (s_queued.id, s_running.id, s_waiting.id):
            await journal.init_session(sid, cwd="/workspace/demo", agent="recover-q", model="default")

        # 模拟进程崩溃后数据库遗留的 queued / running / waiting_for_user Run
        r_queued = await run_repo.create(
            session_id=s_queued.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="queued",
        )
        r_running = await run_repo.create(
            session_id=s_running.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        r_waiting = await run_repo.create(
            session_id=s_waiting.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="waiting_for_user",
        )

        # 1) 默认关闭自动续跑：queued/running/waiting_for_user 全部标记为 interrupted，清零孤儿排队行
        report = await scheduler.recover_on_startup()
        assert report.continue_threads_after_restart is False
        assert set(report.interrupted_run_ids) == {r_queued.id, r_running.id, r_waiting.id}
        assert set(report.interrupted_session_ids) == {s_queued.id, s_running.id, s_waiting.id}
        assert report.auto_resumed_session_ids == ()

        assert await run_repo.list_queued() == []
        assert await run_repo.get_active_for_session(s_queued.id) is None
        q_row_after = await run_repo.get(r_queued.id)
        assert q_row_after is not None and q_row_after.status == "interrupted" and q_row_after.ended_at is not None

        # 恢复后会话必须可立即接收新 Run 并顺利完成
        fresh = await scheduler.submit_message(s_queued.id, RunInputItem(input_id="after-crash", text="Run fresh task"))
        assert fresh.disposition == "started" and fresh.run_id is not None
        await _wait_idle(registry)
        fresh_row = await run_repo.get(fresh.run_id)
        assert fresh_row is not None and fresh_row.status == "completed"
        assert await run_repo.list_queued() == []

        # 2) 开启 continue_threads_after_restart=True：崩溃遗留的 queued Run 也会被自动续跑且不留孤儿行
        await setting_repo.set(SETTING_CONTINUE_THREADS_AFTER_RESTART, True)
        orphan_q2 = await run_repo.create(
            session_id=s_queued.id,
            bot_id=bot.id,
            harness_id="native",
            trigger_kind="user",
            status="queued",
        )
        auto_report = await scheduler.recover_on_startup()
        await _wait_idle(registry)
        assert auto_report.interrupted_run_ids == (orphan_q2.id,)
        assert auto_report.auto_resumed_session_ids == (s_queued.id,)
        assert await run_repo.list_queued() == []
        assert runner.requests[-1].session_id == s_queued.id
        assert runner.requests[-1].resume_from_interrupted is True
    finally:
        await realtime.close()
        await db.close()


async def test_persist_outcome_and_update_session_reject_stale_writeback_on_cancel_supersede_and_rewind(
    tmp_path: Path,
) -> None:
    """取消、被更新 Run 覆盖或被 Rewind 后，陈旧 _persist_outcome 与 _update_session_after_run 必须拒绝写回。"""
    db, journal, scheduler, registry, realtime, runner = await _setup_env(tmp_path)
    sess_repo = SessionRepository(db)
    run_repo = RunRepository(db)
    thread_repo = SessionHarnessThreadRepository(db)
    try:
        bot = await BotRepository(db).create(handle="guard", display_name="Guard", default_harness_id="codex")

        # ---------- 场景 1：运行中被取消（外部落库 cancelled + 句柄忽略取消返回 stale completed）----------
        s1 = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")
        await journal.init_session(s1.id, cwd="/workspace/demo", agent="guard", model="default")

        gate_1 = asyncio.Event()
        started_1 = asyncio.Event()
        runner.next_gate = gate_1
        runner.next_ignore_cancel_outcome = True
        runner.started_events.append(started_1)
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="STALE CANCELLED REPLY",
                harness_ref="stale_cancelled_ref",
                context_tokens=9999,
            )
        )
        sub_1 = await scheduler.submit_message(s1.id, RunInputItem(input_id="c1", text="Will be cancelled"))
        assert sub_1.run_id is not None
        await asyncio.wait_for(started_1.wait(), timeout=2.0)

        head_before_cancel = await sess_repo.get(s1.id)
        assert head_before_cancel is not None
        # 外部先行将 Run 标为 cancelled（模拟取消/恢复竞争），再放行返回 completed 的陈旧句柄
        await run_repo.update_status(sub_1.run_id, status="cancelled")
        gate_1.set()
        await _wait_idle(registry)

        run1_after = await run_repo.get(sub_1.run_id)
        s1_after = await sess_repo.get(s1.id)
        assert run1_after is not None and run1_after.status == "cancelled"
        assert s1_after is not None
        assert s1_after.active_head_node_id == head_before_cancel.active_head_node_id
        assert s1_after.harness_ref is None
        assert s1_after.context_tokens == 0
        assert await thread_repo.get(s1.id, "codex") is None

        # ---------- 场景 2：旧 Run 被更新的 Run 覆盖后，拒绝旧 Run 的陈旧写回 ----------
        s2 = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")
        await journal.init_session(s2.id, cwd="/workspace/demo", agent="guard", model="default")

        old_run = await run_repo.create(
            session_id=s2.id,
            bot_id=bot.id,
            harness_id="codex",
            trigger_kind="user",
            status="running",
        )
        stale_s2_snapshot = await sess_repo.get(s2.id)
        assert stale_s2_snapshot is not None
        stale_active = _ActiveRun(
            run_id=old_run.id,
            session_id=s2.id,
            bot_id=bot.id,
            harness_id="codex",
            priority=100,
            is_background=False,
            expected_head_node_id=stale_s2_snapshot.active_head_node_id,
            track_consistency=True,
        )

        # 新 Run 正常完成并更新 head_node_id、harness_ref、context_tokens
        await run_repo.update_status(old_run.id, status="interrupted")
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="Latest Run 2 reply",
                harness_ref="fresh_ref_002",
                context_tokens=2048,
                context_window=128_000,
            )
        )
        sub_2 = await scheduler.submit_message(s2.id, RunInputItem(input_id="s2-new", text="Newer run"))
        assert sub_2.run_id is not None
        await _wait_idle(registry)

        latest_s2 = await sess_repo.get(s2.id)
        assert latest_s2 is not None
        latest_head = latest_s2.active_head_node_id

        # 将 old_run 强行拨回 running 以单独检验“被更新 Run 覆盖”护栏
        await run_repo.update_status(old_run.id, status="running")
        stale_outcome = HarnessRunOutcome(
            status="completed",
            assistant_text="STALE SUPERSEDED REPLY",
            harness_ref="stale_ref_001",
            context_tokens=7777,
            context_window=128_000,
        )
        assert await scheduler._persist_outcome(stale_active, stale_s2_snapshot, stale_outcome) is False  # pyright: ignore[reportPrivateUsage]
        assert await scheduler._update_session_after_run(stale_active, stale_s2_snapshot, stale_outcome) is False  # pyright: ignore[reportPrivateUsage]

        s2_verified = await sess_repo.get(s2.id)
        old_run_verified = await run_repo.get(old_run.id)
        thread_s2 = await thread_repo.get(s2.id, "codex")
        assert s2_verified is not None
        assert s2_verified.active_head_node_id == latest_head
        assert s2_verified.harness_ref == "fresh_ref_002"
        assert s2_verified.context_tokens == 2048
        assert old_run_verified is not None and old_run_verified.status == "running"
        assert thread_s2 is not None and thread_s2.native_ref == "fresh_ref_002"

        # ---------- 场景 3：会话被 Rewind 覆盖后，拒绝陈旧写回（不破坏回退后的 head_node_id）----------
        s3 = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")
        await journal.init_session(s3.id, cwd="/workspace/demo", agent="guard", model="default")

        runner.next_outcomes.append(
            HarnessRunOutcome(status="completed", assistant_text="Turn 1 reply", harness_ref="codex_s3_ref")
        )
        await scheduler.submit_message(s3.id, RunInputItem(input_id="s3-t1", text="Turn 1"))
        await _wait_idle(registry)

        gate_3 = asyncio.Event()
        started_3 = asyncio.Event()
        runner.next_gate = gate_3
        runner.started_events.append(started_3)
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="STALE POST-REWIND REPLY",
                harness_ref="stale_post_rewind_ref",
                context_tokens=8888,
            )
        )
        sub_3 = await scheduler.submit_message(s3.id, RunInputItem(input_id="s3-t2", text="Turn 2"))
        assert sub_3.run_id is not None and sub_3.node_id is not None
        await asyncio.wait_for(started_3.wait(), timeout=2.0)

        # 在 Run 3 尚未落库前模拟并发 Rewind 回退到 Turn 2 之前
        await _rewind_session_to_before(db, journal, s3.id, sub_3.node_id)
        rewound_s3 = await sess_repo.get(s3.id)
        assert rewound_s3 is not None
        rewound_head = rewound_s3.active_head_node_id

        gate_3.set()
        await _wait_idle(registry)

        s3_after = await sess_repo.get(s3.id)
        run3_after = await run_repo.get(sub_3.run_id)
        assert s3_after is not None
        assert s3_after.active_head_node_id == rewound_head
        assert s3_after.harness_ref == "codex_s3_ref"
        assert s3_after.harness_ref_stale == 1
        assert s3_after.context_tokens == 0
        assert run3_after is not None and run3_after.status != "completed"

        # ---------- 场景 4：stop_session 后句柄仍返回 completed，必须落库 cancelled 且拒绝脏覆盖 ----------
        s4 = await sess_repo.create(session_kind="project", bot_id=bot.id, harness_id="codex")
        await journal.init_session(s4.id, cwd="/workspace/demo", agent="guard", model="default")

        gate_4 = asyncio.Event()
        started_4 = asyncio.Event()
        runner.next_gate = gate_4
        runner.next_ignore_cancel_outcome = True
        runner.started_events.append(started_4)
        runner.next_outcomes.append(
            HarnessRunOutcome(
                status="completed",
                assistant_text="SHOULD NOT PERSIST AFTER STOP",
                harness_ref="stale_after_stop_ref",
                context_tokens=5555,
            )
        )
        sub_4 = await scheduler.submit_message(s4.id, RunInputItem(input_id="s4-t1", text="Stop me"))
        assert sub_4.run_id is not None
        await asyncio.wait_for(started_4.wait(), timeout=2.0)

        head_before_stop = await sess_repo.get(s4.id)
        assert head_before_stop is not None
        await scheduler.stop_session(s4.id)
        await _wait_idle(registry)

        run4_after = await run_repo.get(sub_4.run_id)
        s4_after = await sess_repo.get(s4.id)
        assert run4_after is not None and run4_after.status == "cancelled"
        assert s4_after is not None
        assert s4_after.active_head_node_id == head_before_stop.active_head_node_id
        assert s4_after.harness_ref is None
        assert s4_after.context_tokens == 0
        assert await thread_repo.get(s4.id, "codex") is None
    finally:
        await realtime.close()
        await db.close()
