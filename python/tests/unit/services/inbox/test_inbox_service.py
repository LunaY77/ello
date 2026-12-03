# pyright: strict
"""统一收件箱服务单元测试：7 类待办、A2 browser_tab_id 强约束、热路径内联挂起与冷路径持久续跑。"""

from __future__ import annotations

import asyncio
import json
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
from sqlalchemy import update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models import InboxItemRow
from ello.services.bots import BotRepository
from ello.services.inbox import (
    BrowserHandoffInboxPayload,
    BrowserHandoffResolution,
    BrowserWriteInboxPayload,
    BrowserWriteResolution,
    ChoiceInboxPayload,
    ChoiceOption,
    ChoiceResolution,
    CmdInboxPayload,
    CmdResolution,
    ComputerForegroundInboxPayload,
    ComputerForegroundResolution,
    DurableResumeEvent,
    FailInboxPayload,
    FailResolution,
    InboxAlreadyResolvedError,
    InboxHashMismatchError,
    InboxInvalidPayloadError,
    InboxInvalidResolutionError,
    InboxItemView,
    InboxService,
    MemoryCandidateInboxPayload,
    MemoryCandidateResolution,
    compute_args_hash,
)
from ello.services.realtime.global_bus import GlobalDeltaEvent
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import SessionEventType, SessionStreamEvent
from ello.services.runs import RunRepository
from ello.services.sessions import SessionRepository


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 1, 12, 0, tzinfo=UTC)

    def advance(self, seconds: int) -> None:
        self.now += timedelta(seconds=seconds)

    def __call__(self) -> datetime:
        return self.now


class _FakeSlotReleasePort:
    """使用真实 `asyncio.Semaphore(1)` 验证挂起释放 LLM 并发槽、唤醒重新获取。"""

    def __init__(self) -> None:
        self.semaphore = asyncio.Semaphore(1)
        self.released_events: list[str] = []
        self.reacquired_events: list[str] = []

    async def release_slot(self, *, run_id: str, session_id: str, bot_id: str, inbox_item_id: str) -> None:
        self.released_events.append(f"{run_id}:{session_id}:{bot_id}:{inbox_item_id}")
        self.semaphore.release()

    async def reacquire_slot(self, *, run_id: str, session_id: str, bot_id: str, inbox_item_id: str) -> None:
        await self.semaphore.acquire()
        self.reacquired_events.append(f"{run_id}:{session_id}:{bot_id}:{inbox_item_id}")


class _FakeDurableResumePort:
    def __init__(self) -> None:
        self.events: list[DurableResumeEvent] = []

    async def dispatch_approval_resume(self, event: DurableResumeEvent) -> None:
        self.events.append(event)


async def _seed_bot_session_run(db: Database) -> tuple[str, str, str]:
    bot = await BotRepository(db).create(handle="dev-lead", display_name="Dev Lead")
    session = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")
    run = await RunRepository(db).create(
        session_id=session.id,
        bot_id=bot.id,
        harness_id="native",
        trigger_kind="user",
        status="running",
    )
    return bot.id, session.id, run.id


async def test_all_seven_inbox_kinds_and_tos_violation_alert(tmp_path: Path) -> None:
    clock = _Clock()
    db = Database(tmp_path, clock)
    hub = RealtimeHub()
    try:
        await db.init()
        bot_id, session_id, run_id = await _seed_bot_session_run(db)
        service = InboxService(db, hub=hub)

        # 1. cmd
        cmd_item = await service.create_item(
            kind="cmd",
            bot_id=bot_id,
            session_id=session_id,
            run_id=run_id,
            call_id="call_cmd",
            title="Run git push",
            payload=CmdInboxPayload(tool="bash", command_or_args={"command": "git push"}, risk_level="L2"),
        )
        cmd_res = await service.resolve(
            cmd_item.id,
            CmdResolution(decision="allow", remember_scope="session", note="safe"),
            expected_args_hash=cmd_item.args_hash,
        )
        assert cmd_res.item.state == "resolved"
        assert cmd_res.outcome == "approved"
        assert cmd_res.resolution["remember_scope"] == "session"

        # 2. choice (recommended + note + option validation)
        choice_item = await service.create_item(
            kind="choice",
            bot_id=bot_id,
            session_id=session_id,
            title="Select migration mode",
            payload=ChoiceInboxPayload(
                question="Choose approach",
                multi_select=False,
                options=(
                    ChoiceOption(id="opt_a", label="Incremental", recommended=True),
                    ChoiceOption(id="opt_b", label="Rewrite"),
                ),
                allow_note=True,
            ),
        )
        with pytest.raises(InboxInvalidResolutionError):
            await service.resolve(
                choice_item.id,
                ChoiceResolution(selected_option_ids=("opt_missing",)),
            )
        with pytest.raises(InboxInvalidResolutionError):
            await service.resolve(
                choice_item.id,
                ChoiceResolution(selected_option_ids=("opt_a", "opt_b")),
            )
        choice_res = await service.resolve(
            choice_item.id,
            ChoiceResolution(selected_option_ids=("opt_a",), note="keep small"),
        )
        assert choice_res.item.state == "resolved"
        assert choice_res.outcome == "selected"
        assert choice_res.resolution["note"] == "keep small"

        # 3. fail & high-priority tos_violation alert
        fail_item = await service.create_item(
            kind="fail",
            bot_id=bot_id,
            title="Outbox dead letter",
            payload=FailInboxPayload(
                failure_source="outbox",
                ref_id="obx_01",
                error_code="DELIVERY_FAILED",
                error_message="Connection reset",
                retryable=True,
            ),
        )
        fail_res = await service.resolve(fail_item.id, FailResolution(action="ignore"))
        assert fail_res.item.state == "ignored"
        assert fail_res.outcome == "dismissed"

        tos_item = await service.create_tos_violation_alert(
            bot_id=bot_id,
            session_id=session_id,
            run_id=run_id,
            harness_id="agy",
            ref_id="run_01",
            error_message="403 TOS_VIOLATION from upstream",
        )
        assert tos_item.kind == "fail"
        assert tos_item.payload["error_code"] == "TOS_VIOLATION"
        assert tos_item.payload["priority"] == "critical"
        assert tos_item.payload["alert_type"] == "tos_violation"

        # 4. memory_candidate
        mem_item = await service.create_item(
            kind="memory_candidate",
            bot_id=bot_id,
            title="Update style preference",
            payload=MemoryCandidateInboxPayload(
                bot_id=bot_id,
                topic_name="coding-style",
                proposed_diff="+ Prefer concise docstrings",
                source_session_id=session_id,
                confidence=0.92,
            ),
        )
        mem_res = await service.resolve(
            mem_item.id,
            MemoryCandidateResolution(action="edit_accept", edited_body="Prefer Chinese concise docstrings"),
        )
        assert mem_res.item.state == "resolved"
        assert mem_res.outcome == "approved"

        # 5. browser_handoff
        handoff_item = await service.create_item(
            kind="browser_handoff",
            bot_id=bot_id,
            session_id=session_id,
            title="Complete Passkey login",
            payload=BrowserHandoffInboxPayload(
                reason="passkey",
                browser_tab_id="btab_01ABC",
                origin="https://github.com",
                instruction="Touch ID required",
            ),
        )
        handoff_res = await service.resolve(handoff_item.id, BrowserHandoffResolution(action="completed"))
        assert handoff_res.item.state == "resolved"
        assert handoff_res.outcome == "approved"

        # 6. browser_write
        bwrite_item = await service.create_item(
            kind="browser_write",
            bot_id=bot_id,
            session_id=session_id,
            title="Submit external form",
            payload=BrowserWriteInboxPayload(
                browser_tab_id="btab_01ABC",
                origin="https://example.com",
                action_summary="Click Submit PR",
                target_selector="button.submit",
            ),
        )
        bwrite_res = await service.resolve(bwrite_item.id, BrowserWriteResolution(decision="deny"))
        assert bwrite_res.item.state == "rejected"
        assert bwrite_res.outcome == "denied"

        # 7. computer_foreground
        comp_item = await service.create_item(
            kind="computer_foreground",
            bot_id=bot_id,
            session_id=session_id,
            title="Restore Notes window",
            payload=ComputerForegroundInboxPayload(
                app_name="Notes",
                bundle_id="com.apple.Notes",
                action_summary="Bring window to front",
                requires_foreground=True,
            ),
        )
        comp_res = await service.resolve(comp_item.id, ComputerForegroundResolution(decision="allow"))
        assert comp_res.item.state == "resolved"
        assert comp_res.outcome == "approved"
    finally:
        await hub.close()
        await db.close()


async def test_browser_handoff_and_write_enforce_browser_tab_id_reject_browser_page_id(tmp_path: Path) -> None:
    """A2 裁决：强制使用 `browser_tab_id`，拒绝已废弃的 `browser_page_id`。"""
    db = Database(tmp_path, _Clock())
    try:
        await db.init()
        bot_id, session_id, _ = await _seed_bot_session_run(db)
        service = InboxService(db)

        with pytest.raises(InboxInvalidPayloadError, match="browser_tab_id"):
            await service.create_item(
                kind="browser_handoff",
                bot_id=bot_id,
                session_id=session_id,
                title="Login needed",
                payload={
                    "reason": "login",
                    "browser_page_id": "page_legacy_1",
                    "origin": "https://example.com",
                    "instruction": "Sign in",
                },
            )

        with pytest.raises(InboxInvalidPayloadError, match="browser_tab_id"):
            await service.create_item(
                kind="browser_write",
                bot_id=bot_id,
                session_id=session_id,
                title="Post form",
                payload={
                    "browser_page_id": "page_legacy_1",
                    "origin": "https://example.com",
                    "action_summary": "Submit",
                },
            )
    finally:
        await db.close()


async def test_canonical_args_hash_and_tamper_rejection(tmp_path: Path) -> None:
    h1 = compute_args_hash("cmd", {"tool": "bash", "command_or_args": {"b": 2, "a": 1}})
    h2 = compute_args_hash("cmd", {"command_or_args": {"a": 1, "b": 2}, "tool": "bash"})
    assert h1 == h2

    db = Database(tmp_path, _Clock())
    try:
        await db.init()
        bot_id, session_id, _ = await _seed_bot_session_run(db)
        service = InboxService(db)

        item = await service.create_item(
            kind="cmd",
            bot_id=bot_id,
            session_id=session_id,
            title="Run command",
            payload=CmdInboxPayload(tool="bash", command_or_args="rm -rf build"),
        )
        assert item.args_hash is not None

        # 1. 客户端传错 expected_args_hash -> 409 InboxHashMismatchError
        with pytest.raises(InboxHashMismatchError) as exc_client:
            await service.resolve(
                item.id,
                CmdResolution(decision="allow"),
                expected_args_hash="0" * 64,
            )
        assert exc_client.value.http_status == 409
        assert exc_client.value.reason == "expected_args_hash_mismatch"

        # 2. 模拟数据库载荷被恶意篡改 -> 校验 stored payload 哈希失败拒绝执行
        tampered = dict(item.payload)
        tampered["command_or_args"] = "rm -rf /"
        async with db.uow() as uow:
            await uow.session.execute(
                update(InboxItemRow)
                .where(InboxItemRow.id == item.id)
                .values(payload_json=json.dumps(tampered, separators=(",", ":")))
            )

        with pytest.raises(InboxHashMismatchError) as exc_db:
            await service.resolve(
                item.id,
                CmdResolution(decision="allow"),
                expected_args_hash=item.args_hash,
            )
        assert exc_db.value.http_status == 409
        assert exc_db.value.reason == "stored_payload_tampered"
    finally:
        await db.close()


async def test_hot_path_inline_suspend_releases_slot_broadcasts_and_resumes_same_coroutine(tmp_path: Path) -> None:
    """热路径 D7：挂起释放并发槽供其他会话使用、广播 Global+Session SSE，并在同一协程内恢复。"""
    db = Database(tmp_path, _Clock())
    hub = RealtimeHub()
    slot_port = _FakeSlotReleasePort()
    durable_port = _FakeDurableResumePort()
    try:
        await db.init()
        bot_id, session_id, run_id = await _seed_bot_session_run(db)
        service = InboxService(db, hub=hub, slot_release=slot_port, durable_resume=durable_port)

        # 模拟当前 Run 已持有全局并发槽（容量 1）
        await slot_port.semaphore.acquire()
        created_signal = asyncio.Event()
        created_items: list[InboxItemView] = []

        def _on_created(view: InboxItemView) -> None:
            created_items.append(view)
            created_signal.set()

        async with hub.subscribe_global() as global_sub, hub.subscribe_session(session_id) as session_sub:
            waiting_task = asyncio.create_task(
                service.suspend_and_wait(
                    kind="browser_handoff",
                    bot_id=bot_id,
                    session_id=session_id,
                    run_id=run_id,
                    call_id="call_passkey",
                    title="Passkey handoff",
                    payload=BrowserHandoffInboxPayload(
                        reason="passkey",
                        browser_tab_id="btab_hot_01",
                        origin="https://auth.example.com",
                        instruction="Approve WebAuthn prompt",
                    ),
                    on_created=_on_created,
                )
            )

            await asyncio.wait_for(created_signal.wait(), timeout=2.0)
            item = created_items[0]
            assert service.has_active_waiter(item.id) is True
            assert len(slot_port.released_events) == 1

            # 验证并发槽已被释放：并发兄弟任务可以立即抢占并归还该槽位
            await asyncio.wait_for(slot_port.semaphore.acquire(), timeout=1.0)
            slot_port.semaphore.release()

            # 验证 Run 状态已切为 waiting_for_user
            run_row = await RunRepository(db).get(run_id)
            assert run_row is not None and run_row.status == "waiting_for_user"

            # 验证 Global SSE 收到 inbox.item_created，Session SSE 收到 approval.requested 与 browser.handoff_required
            g_created = await asyncio.wait_for(global_sub.next_item(), timeout=1.0)
            assert isinstance(g_created, GlobalDeltaEvent)
            assert g_created.event == "inbox.item_created"
            assert g_created.entity_id == item.id

            s_ev1 = await asyncio.wait_for(session_sub.next_item(), timeout=1.0)
            second_session_ev = await asyncio.wait_for(session_sub.next_item(), timeout=1.0)
            assert isinstance(s_ev1, SessionStreamEvent)
            assert isinstance(second_session_ev, SessionStreamEvent)
            assert s_ev1.event == SessionEventType.APPROVAL_REQUESTED
            assert second_session_ev.event == SessionEventType.BROWSER_HANDOFF_REQUIRED
            assert second_session_ev.payload["browser_tab_id"] == "btab_hot_01"

            # 提交决议唤醒同一协程
            resolve_out = await service.resolve(
                item.id,
                BrowserHandoffResolution(action="completed", note="signed in"),
                expected_args_hash=item.args_hash,
            )
            resumed = await asyncio.wait_for(waiting_task, timeout=2.0)

            assert resolve_out.resumed_via == "inline"
            assert resumed.resumed_via == "inline"
            assert resumed.item.id == item.id
            assert resumed.outcome == "approved"
            assert len(slot_port.reacquired_events) == 1
            assert durable_port.events == []
            assert service.active_waiter_count == 0

            # 验证 Run 状态恢复为 running
            run_after = await RunRepository(db).get(run_id)
            assert run_after is not None and run_after.status == "running"

            # 验证广播了 inbox.item_resolved 与 approval.resolved
            g_resolved = await asyncio.wait_for(global_sub.next_item(), timeout=1.0)
            assert isinstance(g_resolved, GlobalDeltaEvent)
            assert g_resolved.event == "inbox.item_resolved"
            s_resolved = await asyncio.wait_for(session_sub.next_item(), timeout=1.0)
            assert isinstance(s_resolved, SessionStreamEvent)
            assert s_resolved.event == SessionEventType.APPROVAL_RESOLVED
    finally:
        await hub.close()
        await db.close()


async def test_cold_path_post_restart_durable_resume_preserves_read_version(tmp_path: Path) -> None:
    """冷路径 D7：守护进程重启后全新 InboxService 实例校验哈希并派发高优 approval_resume（保留 read_version）。"""
    db = Database(tmp_path, _Clock())
    hub = RealtimeHub()
    try:
        await db.init()
        bot_id, session_id, run_id = await _seed_bot_session_run(db)

        # 重启前实例创建 pending 文件编辑审批（携带 read_version）
        service_before = InboxService(db, hub=hub)
        created = await service_before.create_item(
            kind="cmd",
            bot_id=bot_id,
            session_id=session_id,
            run_id=run_id,
            call_id="call_edit_1",
            title="Edit .env.local",
            payload=CmdInboxPayload(
                tool="edit",
                command_or_args={"file_path": ".env.local", "old": "A", "new": "B"},
                cwd=str(tmp_path / "worktree"),
                risk_level="L2",
                read_version="sha256:etag-v42",
                target_paths=(".env.local",),
            ),
        )
        service_before.close()

        # 模拟守护进程重启后的全新 InboxService 实例（内存中零 Future）
        durable_port = _FakeDurableResumePort()
        service_after = InboxService(db, hub=hub, durable_resume=durable_port)
        assert service_after.has_active_waiter(created.id) is False

        result = await service_after.resolve(
            created.id,
            CmdResolution(decision="allow", remember_scope="once"),
            expected_args_hash=created.args_hash,
            decided_via="connector:feishu",
        )
        assert result.resumed_via == "durable_resume"
        assert result.item.state == "resolved"
        assert result.outcome == "approved"
        assert len(durable_port.events) == 1

        event = durable_port.events[0]
        assert event.trigger_kind == "approval_resume"
        assert event.priority == 90
        assert event.item_id == created.id
        assert event.session_id == session_id
        assert event.call_id == "call_edit_1"
        assert event.read_version == "sha256:etag-v42"
        assert event.args_hash == created.args_hash
        assert event.decided_via == "connector:feishu"
    finally:
        await hub.close()
        await db.close()


async def test_concurrent_double_resolve_is_atomic_and_single_winner(tmp_path: Path) -> None:
    """并发重复决议同一条目仅允许 1 个成功，其余返回 409 InboxAlreadyResolvedError 且仅派发一次。"""
    db = Database(tmp_path, _Clock())
    durable_port = _FakeDurableResumePort()
    try:
        await db.init()
        bot_id, session_id, _ = await _seed_bot_session_run(db)
        service = InboxService(db, durable_resume=durable_port)
        item = await service.create_item(
            kind="cmd",
            bot_id=bot_id,
            session_id=session_id,
            title="Concurrent resolve test",
            payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
        )

        outcomes = await asyncio.gather(
            service.resolve(item.id, CmdResolution(decision="allow")),
            service.resolve(item.id, CmdResolution(decision="deny")),
            service.resolve(item.id, CmdResolution(decision="allow")),
            return_exceptions=True,
        )
        successes = [out for out in outcomes if not isinstance(out, BaseException)]
        conflicts = [out for out in outcomes if isinstance(out, InboxAlreadyResolvedError)]
        assert len(successes) == 1
        assert len(conflicts) == 2
        assert len(durable_port.events) == 1

        # 校验不存在 ID 与过期 revision 边界
        with pytest.raises(ResourceNotFoundError):
            await service.resolve("inb_missing", CmdResolution(decision="allow"))

        item2 = await service.create_item(
            kind="cmd",
            bot_id=bot_id,
            title="Revision check",
            payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
        )
        with pytest.raises(RevisionConflictError):
            await service.resolve(item2.id, CmdResolution(decision="allow"), expected_revision=99)
    finally:
        await db.close()


async def test_inline_suspend_timeout_and_cancel_cleanup(tmp_path: Path) -> None:
    """验证内联挂起超时自动标记 expired 并归还并发槽，取消时零残留 Future。"""
    db = Database(tmp_path, _Clock())
    slot_port = _FakeSlotReleasePort()
    try:
        await db.init()
        bot_id, session_id, run_id = await _seed_bot_session_run(db)
        service = InboxService(db, slot_release=slot_port)

        await slot_port.semaphore.acquire()
        with pytest.raises(TimeoutError):
            await service.suspend_and_wait(
                kind="cmd",
                bot_id=bot_id,
                session_id=session_id,
                run_id=run_id,
                title="Will timeout",
                payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
                timeout=0.05,
            )
        assert service.active_waiter_count == 0
        assert len(slot_port.released_events) == 1
        assert len(slot_port.reacquired_events) == 1
        expired_items = await service.list_items(state="expired")
        assert len(expired_items.items) == 1

        # 取消路径清理
        ready = asyncio.Event()
        task = asyncio.create_task(
            service.suspend_and_wait(
                kind="cmd",
                bot_id=bot_id,
                session_id=session_id,
                title="Will cancel",
                payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
                on_created=lambda _v: ready.set(),
            )
        )
        await asyncio.wait_for(ready.wait(), timeout=1.0)
        assert service.active_waiter_count == 1
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        assert service.active_waiter_count == 0

        # 超过 expires_at 的条目在尝试决议时返回 409 并落库为 expired
        clock = _Clock()
        db2 = Database(tmp_path / "exp_db", clock)
        try:
            await db2.init()
            bot2, sess2, _ = await _seed_bot_session_run(db2)
            svc2 = InboxService(db2)
            expired_item = await svc2.create_item(
                kind="cmd",
                bot_id=bot2,
                session_id=sess2,
                title="Expiring item",
                payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
                expires_at="2026-12-01T11:59:00.000Z",
            )
            with pytest.raises(InboxAlreadyResolvedError) as exc_exp:
                await svc2.resolve(expired_item.id, CmdResolution(decision="allow"))
            assert exc_exp.value.current_state == "expired"
            after = await svc2.get_item(expired_item.id)
            assert after is not None and after.state == "expired"

            # 挂起协程（timeout=None, expires_at 非空）在后台 expire_due() 后必须立刻解挂、归还并发槽且零残留 waiter
            slot2 = _FakeSlotReleasePort()
            svc3 = InboxService(db2, slot_release=slot2)
            await slot2.semaphore.acquire()
            started = asyncio.Event()
            suspended = asyncio.create_task(
                svc3.suspend_and_wait(
                    kind="cmd",
                    bot_id=bot2,
                    session_id=sess2,
                    title="Expire via expire_due",
                    payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
                    expires_at="2026-12-01T12:05:00.000Z",
                    timeout=None,
                    on_created=lambda _v: started.set(),
                )
            )
            await asyncio.wait_for(started.wait(), timeout=1.0)
            assert svc3.active_waiter_count == 1
            assert len(slot2.released_events) == 1

            clock.advance(600)
            expired_count = await svc3.expire_due()
            assert expired_count == 1
            with pytest.raises(TimeoutError):
                await asyncio.wait_for(suspended, timeout=1.0)
            assert svc3.active_waiter_count == 0
            assert len(slot2.reacquired_events) == 1
            slot2.semaphore.release()  # Run 1 结束归还已重新申请的并发槽

            # 外部在条目过期后调用 resolve() 触发 _expire_single_if_pending 时也必须解挂等待协程
            await slot2.semaphore.acquire()
            started2 = asyncio.Event()
            holder2: list[InboxItemView] = []

            def _capture2(v: InboxItemView) -> None:
                holder2.append(v)
                started2.set()

            suspended2 = asyncio.create_task(
                svc3.suspend_and_wait(
                    kind="cmd",
                    bot_id=bot2,
                    session_id=sess2,
                    title="Expire via late resolve",
                    payload=CmdInboxPayload(tool="bash", command_or_args="git push"),
                    expires_at="2026-12-01T12:15:00.000Z",
                    timeout=None,
                    on_created=_capture2,
                )
            )
            await asyncio.wait_for(started2.wait(), timeout=1.0)
            clock.advance(600)
            with pytest.raises(InboxAlreadyResolvedError) as exc_late:
                await svc3.resolve(holder2[0].id, CmdResolution(decision="allow"))
            assert exc_late.value.current_state == "expired"
            with pytest.raises(TimeoutError):
                await asyncio.wait_for(suspended2, timeout=1.0)
            assert svc3.active_waiter_count == 0
            assert len(slot2.reacquired_events) == 2
            slot2.semaphore.release()
        finally:
            await db2.close()
    finally:
        await db.close()
