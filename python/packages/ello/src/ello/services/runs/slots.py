# pyright: strict
"""LLM 并发槽挂起/恢复协调器与活跃 Run Tracing 事件打点模块。"""

from __future__ import annotations

import asyncio
from collections.abc import Callable, Mapping
from typing import Literal

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.realtime.session_bus import HarnessId

from .gate import ConcurrencyGate, SlotPermit
from .ports import PRIORITY_APPROVAL_RESUME, PRIORITY_MAILBOX_WAKE, RunLifecycleState, WaitSlotStatus
from .repository import RunRepository
from .state import ActiveRun


class RunSlotController:
    """管理 `waiting_for_user`/`waiting_for_peer` 期间的并发槽释放/重获与 Span 事件记录。"""

    def __init__(
        self,
        *,
        gate: ConcurrencyGate,
        run_repo: RunRepository,
        active_by_run: dict[str, ActiveRun],
        publish_run_state: Callable[[str, HarnessId, str, str], None],
        monotonic: Callable[[], float],
    ) -> None:
        self._gate = gate
        self._run_repo = run_repo
        self._active_by_run = active_by_run
        self._publish_run_state = publish_run_state
        self._monotonic = monotonic

    def record_approval_event(
        self,
        run_id: str,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        """在指定活跃 Run 的 `harness.run` Span 上记录 `approval.requested` / `approval.answered` 事件。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            return False
        if status == "requested":
            active.wait_event_id = approval_id
            active.wait_started_mono = self._monotonic()
        else:
            if wait_ms is None and active.wait_started_mono is not None:
                wait_ms = max(0.0, (self._monotonic() - active.wait_started_mono) * 1000.0)
            active.wait_event_id = None
            active.wait_started_mono = None
        if active.run_span is None:
            return False
        active.run_span.record_approval_event(
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
        )
        return True

    def record_mailbox_event(
        self,
        run_id: str,
        status: Literal["waiting", "resumed"],
        *,
        mailbox_id: str | None = None,
        sender: str | None = None,
        message_count: int | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        """在指定活跃 Run 的 `harness.run` Span 上记录 `mailbox.waiting` / `mailbox.resumed` 事件。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            return False
        if status == "waiting":
            active.wait_event_id = mailbox_id or run_id
            active.wait_started_mono = self._monotonic()
        else:
            if wait_ms is None and active.wait_started_mono is not None:
                wait_ms = max(0.0, (self._monotonic() - active.wait_started_mono) * 1000.0)
            active.wait_event_id = None
            active.wait_started_mono = None
        if active.run_span is None:
            return False
        active.run_span.record_mailbox_event(
            status,
            mailbox_id=mailbox_id,
            sender=sender,
            message_count=message_count,
            wait_ms=wait_ms,
            attributes=attributes,
        )
        return True

    def record_prompt_cache_break(
        self,
        run_id: str,
        *,
        reason: str,
        expected_prefix_hash: str | None = None,
        actual_prefix_hash: str | None = None,
        cached_tokens_before: int | None = None,
        cached_tokens_after: int | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        """在指定活跃 Run 的 `harness.run` Span 上记录 `PromptCacheBreak` 结构化事件。"""
        active = self._active_by_run.get(run_id)
        if active is None or active.run_span is None:
            return False
        active.run_span.record_prompt_cache_break(
            reason=reason,
            expected_prefix_hash=expected_prefix_hash,
            actual_prefix_hash=actual_prefix_hash,
            cached_tokens_before=cached_tokens_before,
            cached_tokens_after=cached_tokens_after,
            attributes=attributes,
        )
        return True

    async def release_llm_slot(
        self,
        run_id: str,
        *,
        status: WaitSlotStatus = "waiting_for_user",
        event_id: str | None = None,
        tool_name: str | None = None,
        sender: str | None = None,
    ) -> None:
        """挂起等待用户决策或对等 Bot 回复：保持单 Session 互斥锁，释放全局/Harness/Bot LLM 并发槽。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        # 挂起不变量：先在 active.lock 内原子摘除 permit 并标记 wait_status，
        # 保持 _active_by_session 占用（禁止同会话并发插入新 Run），但立刻释放全局/Harness LLM 槽，
        # 防止长时等待审批或对等回复占死并发额度导致系统级联饥饿。
        permit_to_release: SlotPermit | None = None
        async with active.lock:
            if active.wait_status is not None or active.permit is None:
                return
            active.wait_status = status
            permit_to_release = active.permit
            active.permit = None
        if active.wait_event_id is None:
            if status == "waiting_for_peer":
                self.record_mailbox_event(run_id, "waiting", mailbox_id=event_id, sender=sender)
            else:
                self.record_approval_event(run_id, "requested", approval_id=event_id or run_id, tool_name=tool_name)
        await self._run_repo.update_status(run_id, status=status)
        self._publish_run_state(active.session_id, active.harness_id, run_id, status)
        await self._gate.release(permit_to_release)
        log.info(
            "挂起等待释放 LLM 并发槽",
            event_name="run_slot_suspended",
            run_id=run_id,
            session_id=active.session_id,
            status=status,
        )

    async def reacquire_llm_slot(
        self,
        run_id: str,
        *,
        event_id: str | None = None,
        tool_name: str | None = None,
        decision: str | None = None,
        message_count: int | None = None,
    ) -> None:
        """结束挂起等待：重新获取 LLM 并发槽并将 Run 状态切回 `running`。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        previous_wait_status: WaitSlotStatus | None = None
        async with active.lock:
            if active.wait_status is None and active.permit is not None:
                return
            if active.cancel_requested or active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                raise asyncio.CancelledError(f"Run {run_id} was cancelled while waiting ({active.wait_status})")
            previous_wait_status = active.wait_status
        resume_priority = (
            PRIORITY_MAILBOX_WAKE if previous_wait_status == "waiting_for_peer" else PRIORITY_APPROVAL_RESUME
        )
        permit = await self._gate.acquire(
            run_id=active.run_id,
            bot_id=active.bot_id,
            harness_id=active.harness_id,
            priority=max(active.priority, resume_priority),
            is_background=active.is_background,
        )
        # 竞态防泄漏不变量：gate.acquire() 等待槽位期间 Run 可能已被并发取消/关闭，
        # 必须在重获 permit 后二次检查状态并立即归还，否则该 SlotPermit 会永久脱离托管造成槽位泄漏。
        should_release = False
        async with active.lock:
            if active.cancel_requested or active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                should_release = True
            else:
                active.permit = permit
                active.wait_status = None
        if should_release:
            await self._gate.release(permit)
            raise asyncio.CancelledError(f"Run {run_id} was cancelled during slot reacquire")
        if active.wait_event_id is not None:
            if previous_wait_status == "waiting_for_peer":
                self.record_mailbox_event(
                    run_id, "resumed", mailbox_id=event_id or active.wait_event_id, message_count=message_count
                )
            else:
                self.record_approval_event(
                    run_id,
                    "answered",
                    approval_id=event_id or active.wait_event_id,
                    tool_name=tool_name,
                    decision=decision,
                )
        await self._run_repo.update_status(run_id, status="running")
        self._publish_run_state(active.session_id, active.harness_id, run_id, "running")
        log.info(
            "挂起恢复重获 LLM 并发槽",
            event_name="run_slot_resumed",
            run_id=run_id,
            session_id=active.session_id,
            previous_status=previous_wait_status,
        )


__all__ = ["RunSlotController"]
