# pyright: strict
"""统一收件箱核心服务：支持 7 类待办、args_hash 防篡改校验、热路径内联挂起与冷路径持久续跑（D7）。"""

from __future__ import annotations

import asyncio
import time
from collections.abc import Mapping, Sequence
from typing import Any, cast

from ello.core.database import Database
from ello.core.logging import log
from ello.models import InboxKind, InboxState
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId

from .broadcaster import InboxBroadcaster
from .errors import InboxAlreadyResolvedError
from .hashing import compute_args_hash
from .models import (
    DurableResumeEvent,
    FailInboxPayload,
    InboxItemView,
    InboxPage,
    InboxPayload,
    InboxResolution,
    InboxResolutionResult,
    ResolveIdempotencySpec,
    ResumeMode,
)
from .ports import ApprovalTraceObserver, DurableResumePort, SlotReleasePort
from .repository import InboxRepository
from .validation import validate_inbox_payload
from .waiters import (
    InboxWaiterCoordinator,
    OnCreatedHook,
    extract_approval_tool_name,
    extract_read_version,
    invoke_on_created,
    row_to_view,
)


class InboxService:
    """统一收件箱服务：覆盖 7 类人工介入、防篡改哈希、在线内联挂起（释放并发槽）与重启冷路径持久续跑。"""

    def __init__(
        self,
        db: Database,
        *,
        hub: RealtimeHub | None = None,
        slot_release: SlotReleasePort | None = None,
        durable_resume: DurableResumePort | None = None,
        trace_observer: ApprovalTraceObserver | None = None,
        repository: InboxRepository | None = None,
    ) -> None:
        self._db = db
        self._repo = repository or InboxRepository(db)
        self._broadcaster = InboxBroadcaster(hub)
        self._durable_resume = durable_resume
        self._coordinator = InboxWaiterCoordinator(slot_release=slot_release, trace_observer=trace_observer)
        self._closed = False

    @property
    def is_closed(self) -> bool:
        """收件箱服务是否已进入停机关闭状态。"""
        return self._closed

    @property
    def db(self) -> Database:
        """底层控制面数据库实例。"""
        return self._db

    @property
    def active_waiter_count(self) -> int:
        """当前内存中处于在线内联挂起状态的等待器数量。"""
        return self._coordinator.active_count

    def has_active_waiter(self, item_id: str) -> bool:
        """判断指定条目是否存在活跃内存挂起 Future（热路径标识）。"""
        return self._coordinator.has_active(item_id)

    async def get_item(self, item_id: str) -> InboxItemView | None:
        """按主键查询单个收件箱条目视图。"""
        row = await self._repo.get(item_id)
        return row_to_view(row) if row is not None else None

    async def count_pending(self, *, bot_id: str | None = None) -> int:
        """统计待处理条目数量。"""
        return await self._repo.count_pending(bot_id=bot_id)

    async def list_items(
        self,
        *,
        state: InboxState | None = None,
        kind: InboxKind | None = None,
        bot_id: str | None = None,
        session_id: str | None = None,
        cursor: tuple[str, str] | None = None,
        limit: int = 50,
    ) -> InboxPage:
        """按状态、类别、Bot、会话与 `(created_at, id)` 键集游标分页查询收件箱条目。"""
        page_rows, has_more = await self._repo.list_page(
            state=state,
            kind=kind,
            bot_id=bot_id,
            session_id=session_id,
            cursor=cursor,
            limit=limit,
        )
        next_cursor = (page_rows[-1].created_at, page_rows[-1].id) if has_more and page_rows else None
        return InboxPage(
            items=tuple(row_to_view(row) for row in page_rows),
            next_cursor=next_cursor,
            has_more=has_more,
        )

    async def create_item(
        self,
        *,
        kind: InboxKind,
        bot_id: str,
        title: str,
        payload: InboxPayload | Mapping[str, Any],
        session_id: str | None = None,
        run_id: str | None = None,
        call_id: str | None = None,
        summary: str = "",
        expires_at: str | None = None,
        item_id: str | None = None,
        harness: HarnessId = "native",
        register_waiter: bool = False,
    ) -> InboxItemView:
        """创建持久化收件箱条目、计算确定性 `args_hash` 并广播 `inbox.item_created` 事件。"""
        normalized_payload = validate_inbox_payload(kind, payload)
        digest = compute_args_hash(kind, normalized_payload)
        row = await self._repo.create(
            kind=kind,
            bot_id=bot_id,
            title=title,
            payload=cast(dict[str, Any], normalized_payload),
            item_id=item_id,
            session_id=session_id,
            run_id=run_id,
            call_id=call_id,
            summary=summary,
            args_hash=digest,
            expires_at=expires_at,
        )
        view = row_to_view(row)
        if register_waiter and not self._closed:
            self._coordinator.register(view)
        self._broadcaster.broadcast_created(view, harness=harness)
        log.info(
            "创建统一收件箱条目",
            event_name="inbox_item_created",
            item_id=view.id,
            kind=view.kind,
            bot_id=bot_id,
            session_id=session_id,
        )
        return view

    def discard_waiter(self, item_id: str) -> None:
        """移除尚未被消费的内存热路径等待器（用于非阻塞创建或放弃等待时防止泄漏）。"""
        self._coordinator.pop(item_id)

    async def await_item_resolution(
        self,
        item_id: str,
        *,
        timeout: float | None = None,
    ) -> InboxResolutionResult | None:
        """等待指定条目的热路径决议；若条目已决议直接返回，超时抛出 `TimeoutError`，停机或不存在返回 `None`。"""
        future = await self._acquire_waiter_future(item_id)
        if isinstance(future, InboxResolutionResult):
            return future
        if future is None:
            return None

        try:
            return await asyncio.wait_for(future, timeout=timeout) if timeout is not None else await future
        except TimeoutError:
            self._coordinator.pop(item_id)
            raise
        except asyncio.CancelledError:
            self._coordinator.pop(item_id)
            current = asyncio.current_task()
            if self._closed or (future.cancelled() and (current is None or current.cancelling() == 0)):
                return None
            raise

    async def _acquire_waiter_future(
        self,
        item_id: str,
    ) -> asyncio.Future[InboxResolutionResult] | InboxResolutionResult | None:
        """获取或按双检模式注册指定条目的热路径 Future。"""
        waiter = self._coordinator.get(item_id)
        if waiter is not None:
            if not waiter.future.done():
                return waiter.future
            self._coordinator.pop(item_id)
            return None if waiter.future.cancelled() else waiter.future.result()

        view = await self.get_item(item_id)
        if view is None:
            return None
        if view.state != "pending":
            return self._completed_inline_result(view)
        if self._closed:
            return None

        future = self._coordinator.register(view)
        # 双检持久化状态，防止注册等待器前后的并发决议丢失唤醒
        rechecked = await self.get_item(item_id)
        if rechecked is None:
            self._coordinator.pop(item_id)
            return None
        if rechecked.state != "pending":
            self._coordinator.pop(item_id)
            return self._completed_inline_result(rechecked)
        return future

    @staticmethod
    def _completed_inline_result(view: InboxItemView) -> InboxResolutionResult:
        """将已终态条目包装为内联决议结果。"""
        return InboxResolutionResult(
            item=view,
            outcome=view.outcome or "dismissed",
            resolution=view.resolution or {},
            resumed_via="inline",
        )

    async def create_tos_violation_alert(
        self,
        *,
        bot_id: str,
        harness_id: str,
        ref_id: str,
        error_message: str,
        session_id: str | None = None,
        run_id: str | None = None,
        title: str | None = None,
        harness: HarnessId = "agy",
    ) -> InboxItemView:
        """创建高优先级 `TOS_VIOLATION` 熔断告警条目并广播给全局与会话订阅者。"""
        payload = FailInboxPayload(
            failure_source="tos_violation",
            ref_id=ref_id,
            harness_id=harness_id,
            error_code="TOS_VIOLATION",
            error_message=error_message,
            retryable=False,
            priority="critical",
            alert_type="tos_violation",
        )
        return await self.create_item(
            kind="fail",
            bot_id=bot_id,
            title=title or f"ToS violation circuit breaker tripped ({harness_id})",
            summary=error_message[:200],
            payload=payload,
            session_id=session_id,
            run_id=run_id,
            harness=harness,
        )

    async def suspend_and_wait(
        self,
        *,
        kind: InboxKind,
        bot_id: str,
        title: str,
        payload: InboxPayload | Mapping[str, Any],
        session_id: str | None = None,
        run_id: str | None = None,
        call_id: str | None = None,
        summary: str = "",
        expires_at: str | None = None,
        item_id: str | None = None,
        harness: HarnessId = "native",
        timeout: float | None = None,
        on_created: OnCreatedHook | None = None,
    ) -> InboxResolutionResult:
        """热路径内联挂起：落库、注册 Future、广播事件、释放 LLM 并发槽并原协程等待决议恢复。"""
        normalized_payload = validate_inbox_payload(kind, payload)
        digest = compute_args_hash(kind, normalized_payload)
        row = await self._repo.create(
            kind=kind,
            bot_id=bot_id,
            title=title,
            payload=cast(dict[str, Any], normalized_payload),
            item_id=item_id,
            session_id=session_id,
            run_id=run_id,
            call_id=call_id,
            summary=summary,
            args_hash=digest,
            expires_at=expires_at,
        )
        view = row_to_view(row)
        future = self._coordinator.register(view)
        slot_released = False
        tool_name = extract_approval_tool_name(kind, view.payload)
        wait_started = time.monotonic()
        self._coordinator.record_approval_trace(
            run_id,
            "requested",
            approval_id=view.id,
            tool_name=tool_name,
            attributes={"ello.inbox.kind": kind},
        )
        try:
            await self._repo.try_transition_run(run_id, expected="running", target="waiting_for_user")
            self._broadcaster.broadcast_created(view, harness=harness)
            slot_released = await self._coordinator.release_slot(
                run_id=run_id, session_id=session_id, bot_id=bot_id, item_id=view.id
            )
            await invoke_on_created(on_created, view)
            result = await asyncio.wait_for(future, timeout=timeout) if timeout is not None else await future
        except TimeoutError:
            self._coordinator.pop(view.id)
            self._coordinator.record_approval_trace(
                run_id,
                "answered",
                approval_id=view.id,
                tool_name=tool_name,
                decision="expired",
                wait_ms=(time.monotonic() - wait_started) * 1000.0,
                attributes={"ello.inbox.kind": kind},
            )
            await self._expire_single_and_wake(view.id)
            await self._coordinator.reacquire_slot(
                slot_released=slot_released, run_id=run_id, session_id=session_id, bot_id=bot_id, item_id=view.id
            )
            await self._repo.try_transition_run(run_id, expected="waiting_for_user", target="running")
            raise
        except asyncio.CancelledError:
            self._coordinator.pop(view.id)
            self._coordinator.record_approval_trace(
                run_id,
                "answered",
                approval_id=view.id,
                tool_name=tool_name,
                decision="cancelled",
                wait_ms=(time.monotonic() - wait_started) * 1000.0,
                attributes={"ello.inbox.kind": kind},
            )
            raise
        except Exception:
            self._coordinator.pop(view.id)
            await self._coordinator.reacquire_slot(
                slot_released=slot_released, run_id=run_id, session_id=session_id, bot_id=bot_id, item_id=view.id
            )
            raise

        self._coordinator.pop(view.id)
        self._coordinator.record_approval_trace(
            run_id,
            "answered",
            approval_id=view.id,
            tool_name=tool_name,
            decision=result.outcome,
            wait_ms=(time.monotonic() - wait_started) * 1000.0,
            attributes={"ello.inbox.kind": kind, "ello.inbox.resumed_via": result.resumed_via},
        )
        await self._coordinator.reacquire_slot(
            slot_released=slot_released, run_id=run_id, session_id=session_id, bot_id=bot_id, item_id=view.id
        )
        await self._repo.try_transition_run(run_id, expected="waiting_for_user", target="running")
        return result

    async def resolve(
        self,
        item_id: str,
        decision: InboxResolution | Mapping[str, Any] | str,
        *,
        expected_args_hash: str | None = None,
        expected_revision: int | None = None,
        decided_via: str = "app",
        note: str | None = None,
        harness: HarnessId = "native",
        require_high_risk_hash: bool = False,
        idempotency: ResolveIdempotencySpec | None = None,
    ) -> InboxResolutionResult:
        """原子提交决议（强校验 `args_hash`、乐观锁与事务内幂等），热路径唤醒 Future，冷路径派发 `approval_resume`。"""
        resumed_via_hint: ResumeMode = (
            "inline"
            if self._coordinator.has_active(item_id)
            else ("durable_resume" if self._durable_resume is not None else "none")
        )
        try:
            committed = await self._repo.commit_verified_resolution(
                item_id=item_id,
                decision=decision,
                expected_args_hash=expected_args_hash,
                expected_revision=expected_revision,
                decided_via=decided_via,
                note=note,
                require_high_risk_hash=require_high_risk_hash,
                idempotency=idempotency,
                resumed_via_hint=resumed_via_hint,
            )
        except InboxAlreadyResolvedError as exc:
            if exc.current_state == "expired":
                await self._expire_single_and_wake(item_id)
            raise

        if committed.replayed_result is not None:
            return committed.replayed_result
        if committed.row is None:
            raise InboxAlreadyResolvedError(item_id=item_id, current_state="resolved")

        row = committed.row
        outcome = committed.outcome
        resolution_dict = committed.resolution
        computed_hash = committed.computed_hash

        view = row_to_view(row)
        self._broadcaster.broadcast_resolved(view, outcome=outcome, harness=harness)

        waiter = self._coordinator.pop(item_id)
        if waiter is not None and not waiter.future.done():
            result = InboxResolutionResult(
                item=view,
                outcome=outcome,
                resolution=resolution_dict,
                resumed_via="inline",
            )
            waiter.future.set_result(result)
            log.info(
                "收件箱热路径决议唤醒",
                event_name="inbox_resolved_inline",
                item_id=item_id,
                state=view.state,
                outcome=outcome,
            )
            return result

        self._coordinator.record_approval_trace(
            view.run_id,
            "answered",
            approval_id=view.id,
            tool_name=extract_approval_tool_name(view.kind, view.payload),
            decision=outcome,
            attributes={"ello.inbox.kind": view.kind, "ello.inbox.decided_via": decided_via},
        )

        resumed_via: ResumeMode = "none"
        if self._durable_resume is not None:
            event = DurableResumeEvent(
                item_id=view.id,
                kind=view.kind,
                state=view.state,
                outcome=outcome,
                bot_id=view.bot_id,
                session_id=view.session_id,
                run_id=view.run_id,
                call_id=view.call_id,
                args_hash=computed_hash,
                payload=view.payload,
                resolution=resolution_dict,
                decided_via=decided_via,
                read_version=extract_read_version(view.payload),
            )
            await self._durable_resume.dispatch_approval_resume(event)
            resumed_via = "durable_resume"
            log.info(
                "收件箱冷路径派发持久续跑事件",
                event_name="inbox_resolved_durable_resume",
                item_id=item_id,
                state=view.state,
                outcome=outcome,
            )

        return InboxResolutionResult(
            item=view,
            outcome=outcome,
            resolution=resolution_dict,
            resumed_via=resumed_via,
        )

    async def expire_due(self, *, now: str | None = None) -> int:
        """将已超时的 pending 条目批量标记为 expired 并唤醒/清理对应内存等待器。"""
        cutoff = now or self._db.now()
        expired_count = await self._repo.expire_due(now=cutoff)
        self._coordinator.wake_expired(cutoff=cutoff)
        return expired_count

    async def ignore_pending_for_session(
        self,
        session_id: str,
        *,
        reason: str,
        run_ids: Sequence[str] | None = None,
        created_at_gte: str | None = None,
        harness: HarnessId = "native",
    ) -> list[InboxItemView]:
        """原子将会话关联的 pending 条目置为 `ignored`，广播状态并释放全部内存等待器。"""
        rows = await self._repo.ignore_pending_for_session(
            session_id,
            reason=reason,
            run_ids=run_ids,
            created_at_gte=created_at_gte,
        )
        views: list[InboxItemView] = []
        for row in rows:
            view = row_to_view(row)
            views.append(view)
            self._broadcaster.broadcast_resolved(view, outcome="dismissed", harness=harness)
            waiter = self._coordinator.pop(view.id)
            if waiter is not None and not waiter.future.done():
                waiter.future.set_result(
                    InboxResolutionResult(
                        item=view,
                        outcome="dismissed",
                        resolution=view.resolution or {"outcome": "dismissed", "reason": reason},
                        resumed_via="inline",
                    )
                )
        if views:
            log.info(
                "已批量忽略会话关联 pending 收件箱条目并释放等待器",
                event_name="inbox_session_pending_ignored",
                session_id=session_id,
                reason=reason,
                ignored_count=len(views),
            )
        return views

    def close(self) -> None:
        """服务停机时取消并清理所有尚未唤醒的内存等待器，确保零游离 Future。"""
        self._closed = True
        self._coordinator.cancel_all()

    async def _expire_single_and_wake(self, item_id: str) -> None:
        """幂等标记单条记录过期并唤醒对应内存等待器。"""
        await self._repo.expire_single_if_pending(item_id)
        self._coordinator.wake_expired(item_ids=(item_id,))


__all__ = ["InboxService"]
