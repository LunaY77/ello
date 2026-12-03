# pyright: strict
"""统一收件箱核心服务：支持 7 类待办、args_hash 防篡改校验、热路径内联挂起与冷路径持久续跑（D7）。"""

from __future__ import annotations

import asyncio
import inspect
import json
import time
from collections.abc import Awaitable, Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Any, Literal, cast

from loguru import logger
from pydantic import JsonValue
from sqlalchemy import and_, or_, select, update

from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.db.v2_database import V2Database
from ello.db.v2_models import InboxItemRow, RunRow
from ello.db.v2_schema import InboxKind, InboxState
from ello.realtime.hub import RealtimeHub
from ello.realtime.session_bus import BrowserHandoffRequiredPayload, HarnessId, SessionEventType
from ello.repositories.v2.inbox import InboxRepository
from ello.repositories.v2.runs import RunV2Repository

from .errors import InboxAlreadyResolvedError, InboxHashMismatchError
from .hashing import compute_args_hash, verify_args_hash
from .models import (
    DurableResumeEvent,
    FailInboxPayload,
    InboxItemView,
    InboxPage,
    InboxPayload,
    InboxResolution,
    InboxResolutionOutcome,
    InboxResolutionResult,
    ResumeMode,
    validate_and_normalize_resolution,
    validate_inbox_payload,
)
from .ports import ApprovalTraceObserver, DurableResumePort, SlotReleasePort

type _RealtimeHandoffReason = Literal["passkey", "captcha", "login", "payment", "permission", "other"]
type _OnCreatedHook = Callable[[InboxItemView], Awaitable[None] | None]

_HANDOFF_REASON_MAP: dict[str, _RealtimeHandoffReason] = {
    "passkey": "passkey",
    "2fa": "login",
    "captcha": "captcha",
    "login": "login",
    "payment": "payment",
    "permission": "permission",
    "other": "other",
}

_VALID_OUTCOMES: frozenset[str] = frozenset({"approved", "denied", "selected", "dismissed"})


@dataclass(slots=True)
class _PendingWaiter:
    item_id: str
    future: asyncio.Future[InboxResolutionResult]
    bot_id: str
    session_id: str | None
    run_id: str | None
    expires_at: str | None = None


def _parse_json_object(raw: str | None) -> dict[str, JsonValue]:
    if not raw:
        return {}
    loaded = json.loads(raw)
    if isinstance(loaded, dict):
        return cast(dict[str, JsonValue], loaded)
    return {}


def _infer_outcome(state: InboxState, resolution: dict[str, JsonValue] | None) -> InboxResolutionOutcome | None:
    if resolution is not None:
        raw = resolution.get("outcome")
        if isinstance(raw, str) and raw in _VALID_OUTCOMES:
            return cast(InboxResolutionOutcome, raw)
    if state == "resolved":
        return "approved"
    if state == "rejected":
        return "denied"
    if state == "ignored":
        return "dismissed"
    return None


def _row_to_view(row: InboxItemRow) -> InboxItemView:
    kind = cast(InboxKind, row.kind)
    state = cast(InboxState, row.state)
    payload = _parse_json_object(row.payload_json)
    resolution = _parse_json_object(row.resolution_json) if row.resolution_json is not None else None
    outcome = _infer_outcome(state, resolution)
    return InboxItemView(
        id=row.id,
        kind=kind,
        state=state,
        outcome=outcome,
        bot_id=row.bot_id,
        session_id=row.session_id,
        run_id=row.run_id,
        call_id=row.call_id,
        title=row.title,
        summary=row.summary,
        payload=payload,
        args_hash=row.args_hash,
        resolution=resolution,
        decided_via=row.decided_via,
        expires_at=row.expires_at,
        revision=row.revision,
        created_at=row.created_at,
        resolved_at=row.resolved_at,
    )


def _build_scope(bot_id: str, session_id: str | None) -> dict[str, str]:
    scope = {"bot_id": bot_id}
    if session_id:
        scope["session_id"] = session_id
    return scope


def _extract_read_version(payload: Mapping[str, JsonValue]) -> str | None:
    val = payload.get("read_version")
    return val if isinstance(val, str) and val else None


def _extract_approval_tool_name(kind: InboxKind, payload: Mapping[str, JsonValue]) -> str:
    for key in ("tool_name", "tool", "command"):
        val = payload.get(key)
        if isinstance(val, str) and val.strip():
            return val.strip()
    return kind


class InboxService:
    """统一收件箱服务：覆盖 7 类人工介入、防篡改哈希、在线内联挂起（释放并发槽）与重启冷路径持久续跑。"""

    def __init__(
        self,
        db: V2Database,
        *,
        hub: RealtimeHub | None = None,
        slot_release: SlotReleasePort | None = None,
        durable_resume: DurableResumePort | None = None,
        trace_observer: ApprovalTraceObserver | None = None,
    ) -> None:
        self._db = db
        self._repo = InboxRepository(db)
        self._runs = RunV2Repository(db)
        self._hub = hub
        self._slot_release = slot_release
        self._durable_resume = durable_resume
        self._trace_observer = trace_observer
        self._waiters: dict[str, _PendingWaiter] = {}
        self._closed = False

    @property
    def is_closed(self) -> bool:
        """收件箱服务是否已进入停机关闭状态。"""
        return self._closed

    @property
    def db(self) -> V2Database:
        """底层控制面 v2 数据库实例。"""
        return self._db

    @property
    def active_waiter_count(self) -> int:
        """当前内存中处于在线内联挂起状态的等待器数量。"""
        return len(self._waiters)

    def has_active_waiter(self, item_id: str) -> bool:
        """判断指定条目是否存在活跃内存挂起 Future（热路径标识）。"""
        waiter = self._waiters.get(item_id)
        return waiter is not None and not waiter.future.done()

    async def get_item(self, item_id: str) -> InboxItemView | None:
        """按主键查询单个收件箱条目视图。"""
        row = await self._repo.get(item_id)
        return _row_to_view(row) if row is not None else None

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
        clamped_limit = max(1, min(limit, 200))
        async with self._db.read_session() as session:
            stmt = select(InboxItemRow)
            if state is not None:
                stmt = stmt.where(InboxItemRow.state == state)
            if kind is not None:
                stmt = stmt.where(InboxItemRow.kind == kind)
            if bot_id is not None:
                stmt = stmt.where(InboxItemRow.bot_id == bot_id)
            if session_id is not None:
                stmt = stmt.where(InboxItemRow.session_id == session_id)
            if cursor is not None:
                cursor_created_at, cursor_id = cursor
                stmt = stmt.where(
                    or_(
                        InboxItemRow.created_at < cursor_created_at,
                        and_(InboxItemRow.created_at == cursor_created_at, InboxItemRow.id < cursor_id),
                    )
                )
            stmt = stmt.order_by(InboxItemRow.created_at.desc(), InboxItemRow.id.desc()).limit(clamped_limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > clamped_limit
        page_rows = rows[:clamped_limit]
        next_cursor = (page_rows[-1].created_at, page_rows[-1].id) if has_more and page_rows else None
        return InboxPage(
            items=tuple(_row_to_view(row) for row in page_rows),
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
        view = _row_to_view(row)
        if register_waiter and not self._closed:
            self._register_waiter_for_view(view)
        self._broadcast_created(view, harness=harness)
        logger.info("创建统一收件箱条目 id={} kind={} bot_id={} session_id={}", view.id, view.kind, bot_id, session_id)
        return view

    def _register_waiter_for_view(self, view: InboxItemView) -> asyncio.Future[InboxResolutionResult]:
        existing = self._waiters.get(view.id)
        if existing is not None and not existing.future.done():
            return existing.future
        loop = asyncio.get_running_loop()
        future: asyncio.Future[InboxResolutionResult] = loop.create_future()
        self._waiters[view.id] = _PendingWaiter(
            item_id=view.id,
            future=future,
            bot_id=view.bot_id,
            session_id=view.session_id,
            run_id=view.run_id,
            expires_at=view.expires_at,
        )
        return future

    def discard_waiter(self, item_id: str) -> None:
        """移除尚未被消费的内存热路径等待器（用于非阻塞创建或放弃等待时防止泄漏）。"""
        self._waiters.pop(item_id, None)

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
            self._waiters.pop(item_id, None)
            raise
        except asyncio.CancelledError:
            self._waiters.pop(item_id, None)
            current = asyncio.current_task()
            if self._closed or (future.cancelled() and (current is None or current.cancelling() == 0)):
                return None
            raise

    async def _acquire_waiter_future(
        self,
        item_id: str,
    ) -> asyncio.Future[InboxResolutionResult] | InboxResolutionResult | None:
        waiter = self._waiters.get(item_id)
        if waiter is not None:
            if waiter.future.done():
                self._waiters.pop(item_id, None)
                if waiter.future.cancelled():
                    return None
                return waiter.future.result()
            return waiter.future

        view = await self.get_item(item_id)
        if view is None:
            return None
        if view.state != "pending":
            return InboxResolutionResult(
                item=view,
                outcome=view.outcome or "dismissed",
                resolution=view.resolution or {},
                resumed_via="inline",
            )
        if self._closed:
            return None

        future = self._register_waiter_for_view(view)
        # Double-check：防止注册等待器前后的并发决议丢失唤醒
        rechecked = await self.get_item(item_id)
        if rechecked is None:
            self._waiters.pop(item_id, None)
            return None
        if rechecked.state != "pending":
            self._waiters.pop(item_id, None)
            return InboxResolutionResult(
                item=rechecked,
                outcome=rechecked.outcome or "dismissed",
                resolution=rechecked.resolution or {},
                resumed_via="inline",
            )
        return future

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
        on_created: _OnCreatedHook | None = None,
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
        view = _row_to_view(row)

        # 在广播 SSE 前先注册内存等待器，避免客户端秒级回调时竞态丢失唤醒
        loop = asyncio.get_running_loop()
        future: asyncio.Future[InboxResolutionResult] = loop.create_future()
        self._waiters[view.id] = _PendingWaiter(
            item_id=view.id,
            future=future,
            bot_id=bot_id,
            session_id=session_id,
            run_id=run_id,
            expires_at=view.expires_at,
        )

        slot_released = False
        tool_name = _extract_approval_tool_name(kind, view.payload)
        wait_started = time.monotonic()
        self._record_approval_trace(
            run_id,
            "requested",
            approval_id=view.id,
            tool_name=tool_name,
            attributes={"ello.inbox.kind": kind},
        )
        try:
            await self._try_transition_run(run_id, expected="running", target="waiting_for_user")
            self._broadcast_created(view, harness=harness)

            if self._slot_release is not None:
                await self._slot_release.release_slot(
                    run_id=run_id or "",
                    session_id=session_id or "",
                    bot_id=bot_id,
                    inbox_item_id=view.id,
                )
                slot_released = True

            if on_created is not None:
                hook_result = on_created(view)
                if inspect.isawaitable(hook_result):
                    await hook_result

            result = await asyncio.wait_for(future, timeout=timeout) if timeout is not None else await future
        except TimeoutError:
            self._waiters.pop(view.id, None)
            self._record_approval_trace(
                run_id,
                "answered",
                approval_id=view.id,
                tool_name=tool_name,
                decision="expired",
                wait_ms=(time.monotonic() - wait_started) * 1000.0,
                attributes={"ello.inbox.kind": kind},
            )
            await self._expire_single_if_pending(view.id)
            if slot_released and self._slot_release is not None:
                await self._slot_release.reacquire_slot(
                    run_id=run_id or "",
                    session_id=session_id or "",
                    bot_id=bot_id,
                    inbox_item_id=view.id,
                )
            await self._try_transition_run(run_id, expected="waiting_for_user", target="running")
            raise
        except asyncio.CancelledError:
            self._waiters.pop(view.id, None)
            self._record_approval_trace(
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
            self._waiters.pop(view.id, None)
            if slot_released and self._slot_release is not None:
                await self._slot_release.reacquire_slot(
                    run_id=run_id or "",
                    session_id=session_id or "",
                    bot_id=bot_id,
                    inbox_item_id=view.id,
                )
            raise

        self._waiters.pop(view.id, None)
        self._record_approval_trace(
            run_id,
            "answered",
            approval_id=view.id,
            tool_name=tool_name,
            decision=result.outcome,
            wait_ms=(time.monotonic() - wait_started) * 1000.0,
            attributes={"ello.inbox.kind": kind, "ello.inbox.resumed_via": result.resumed_via},
        )
        if slot_released and self._slot_release is not None:
            await self._slot_release.reacquire_slot(
                run_id=run_id or "",
                session_id=session_id or "",
                bot_id=bot_id,
                inbox_item_id=view.id,
            )
        await self._try_transition_run(run_id, expected="waiting_for_user", target="running")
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
    ) -> InboxResolutionResult:
        """原子提交决议（强校验 `args_hash` 与乐观锁），热路径唤醒 Future，冷路径派发 `approval_resume`。"""
        try:
            view, outcome, resolution_dict, computed_hash = await self._commit_resolution(
                item_id=item_id,
                decision=decision,
                expected_args_hash=expected_args_hash,
                expected_revision=expected_revision,
                decided_via=decided_via,
                note=note,
            )
        except InboxAlreadyResolvedError as exc:
            if exc.current_state == "expired":
                await self._expire_single_if_pending(item_id)
            raise

        self._broadcast_resolved(view, outcome=outcome, harness=harness)

        waiter = self._waiters.pop(item_id, None)
        if waiter is not None and not waiter.future.done():
            result = InboxResolutionResult(
                item=view,
                outcome=outcome,
                resolution=resolution_dict,
                resumed_via="inline",
            )
            waiter.future.set_result(result)
            logger.info("收件箱热路径决议唤醒 id={} state={} outcome={}", item_id, view.state, outcome)
            return result

        self._record_approval_trace(
            view.run_id,
            "answered",
            approval_id=view.id,
            tool_name=_extract_approval_tool_name(view.kind, view.payload),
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
                read_version=_extract_read_version(view.payload),
            )
            await self._durable_resume.dispatch_approval_resume(event)
            resumed_via = "durable_resume"
            logger.info("收件箱冷路径派发 approval_resume id={} state={} outcome={}", item_id, view.state, outcome)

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
        self._wake_expired_waiters(cutoff=cutoff)
        return expired_count

    def _wake_expired_waiters(
        self,
        *,
        item_ids: Sequence[str] | None = None,
        cutoff: str | None = None,
    ) -> None:
        """唤醒并移除已过期的内存挂起等待器，驱动挂起协程释放并归还并发槽。"""
        targets: list[_PendingWaiter] = []
        if item_ids is not None:
            for item_id in item_ids:
                waiter = self._waiters.pop(item_id, None)
                if waiter is not None:
                    targets.append(waiter)
        if cutoff is not None:
            due_ids = [
                wid
                for wid, waiter in self._waiters.items()
                if waiter.expires_at is not None and waiter.expires_at <= cutoff
            ]
            for wid in due_ids:
                waiter = self._waiters.pop(wid, None)
                if waiter is not None:
                    targets.append(waiter)
        for waiter in targets:
            if not waiter.future.done():
                waiter.future.set_exception(TimeoutError(f"Inbox item '{waiter.item_id}' expired."))

    def close(self) -> None:
        """服务停机时取消并清理所有尚未唤醒的内存等待器，确保零游离 Future。"""
        self._closed = True
        pending = list(self._waiters.values())
        self._waiters.clear()
        for waiter in pending:
            if not waiter.future.done():
                waiter.future.cancel()

    async def _commit_resolution(
        self,
        *,
        item_id: str,
        decision: InboxResolution | Mapping[str, Any] | str,
        expected_args_hash: str | None,
        expected_revision: int | None,
        decided_via: str,
        note: str | None,
    ) -> tuple[InboxItemView, InboxResolutionOutcome, dict[str, JsonValue], str]:
        now = self._db.now()
        async with self._db.uow() as uow:
            row = await uow.session.get(InboxItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
            if row.state != "pending":
                raise InboxAlreadyResolvedError(item_id=item_id, current_state=row.state)
            if row.expires_at is not None and row.expires_at <= now:
                raise InboxAlreadyResolvedError(
                    item_id=item_id,
                    current_state="expired",
                    message=f"Inbox item '{item_id}' has expired.",
                )
            if expected_revision is not None and row.revision != expected_revision:
                raise RevisionConflictError(
                    entity="inbox_item",
                    entity_id=item_id,
                    expected_revision=expected_revision,
                    current_revision=row.revision,
                )

            kind = cast(InboxKind, row.kind)
            stored_payload = _parse_json_object(row.payload_json)
            computed_hash = compute_args_hash(kind, stored_payload)
            if not verify_args_hash(row.args_hash, computed_hash):
                raise InboxHashMismatchError(
                    item_id=item_id,
                    reason="stored_payload_tampered",
                    expected_hash=row.args_hash,
                    actual_hash=computed_hash,
                )
            if expected_args_hash is not None and not verify_args_hash(row.args_hash, expected_args_hash):
                raise InboxHashMismatchError(
                    item_id=item_id,
                    reason="expected_args_hash_mismatch",
                    expected_hash=expected_args_hash,
                    actual_hash=row.args_hash,
                )

            new_state, outcome, resolution_dict = validate_and_normalize_resolution(
                kind,
                stored_payload,
                decision,
                note=note,
            )
            resolution_json = json.dumps(resolution_dict, ensure_ascii=False, separators=(",", ":"))
            next_revision = row.revision + 1
            res = await uow.session.execute(
                update(InboxItemRow)
                .where(
                    InboxItemRow.id == item_id,
                    InboxItemRow.revision == row.revision,
                    InboxItemRow.state == "pending",
                )
                .values(
                    state=new_state,
                    resolution_json=resolution_json,
                    decided_via=decided_via,
                    resolved_at=now,
                    revision=next_revision,
                )
            )
            if int(getattr(res, "rowcount", 0) or 0) == 0:
                raise InboxAlreadyResolvedError(item_id=item_id, current_state="resolved")

            updated_row = await uow.session.get(InboxItemRow, item_id, populate_existing=True)
            if updated_row is None:
                raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
            uow.track(
                "inbox",
                "state_changed",
                item_id,
                scope={"bot_id": updated_row.bot_id, "session_id": updated_row.session_id},
                revision=updated_row.revision,
                patch={"state": new_state, "outcome": outcome, "decided_via": decided_via},
            )
            return _row_to_view(updated_row), outcome, resolution_dict, computed_hash

    async def _expire_single_if_pending(self, item_id: str) -> None:
        now = self._db.now()
        async with self._db.uow() as uow:
            await uow.session.execute(
                update(InboxItemRow)
                .where(InboxItemRow.id == item_id, InboxItemRow.state == "pending")
                .values(state="expired", resolved_at=now, revision=InboxItemRow.revision + 1)
            )
        self._wake_expired_waiters(item_ids=(item_id,))

    def _record_approval_trace(
        self,
        run_id: str | None,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> None:
        if self._trace_observer is None or not run_id:
            return
        self._trace_observer.record_approval_event(
            run_id,
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
        )

    async def _try_transition_run(
        self,
        run_id: str | None,
        *,
        expected: str,
        target: Literal["running", "waiting_for_user"],
    ) -> None:
        if not run_id:
            return
        async with self._db.uow() as uow:
            row = await uow.session.get(RunRow, run_id)
            if row is None or row.status != expected:
                return
            row.status = target
            await uow.session.flush()
            uow.track(
                "run",
                "state_changed",
                run_id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                patch={"status": target},
            )

    def _broadcast_created(self, view: InboxItemView, *, harness: HarnessId) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        event_payload: dict[str, JsonValue] = {
            "event_name": "inbox.item_created",
            "item_id": view.id,
            "kind": view.kind,
            "state": view.state,
            "bot_id": view.bot_id,
            "session_id": view.session_id,
            "run_id": view.run_id,
            "call_id": view.call_id,
            "title": view.title,
            "summary": view.summary,
            "args_hash": view.args_hash,
            "payload": view.payload,
        }
        self._hub.publish_global(
            "inbox",
            view.id,
            "created",
            revision=view.revision,
            payload=event_payload,
            event="inbox.item_created",
            scope=_build_scope(view.bot_id, view.session_id),
        )
        if view.session_id:
            self._hub.publish_session(
                view.session_id,
                SessionEventType.APPROVAL_REQUESTED,
                harness=harness,
                run_id=view.run_id,
                payload=event_payload,
            )
            if view.kind == "browser_handoff":
                self._broadcast_browser_handoff(view, harness=harness)

    def _broadcast_browser_handoff(self, view: InboxItemView, *, harness: HarnessId) -> None:
        if self._hub is None or not view.session_id:
            return
        tab_id = view.payload.get("browser_tab_id")
        origin = view.payload.get("origin")
        raw_reason = view.payload.get("reason")
        instruction = view.payload.get("instruction")
        if not isinstance(tab_id, str) or not isinstance(origin, str):
            return
        mapped_reason = _HANDOFF_REASON_MAP.get(str(raw_reason), "other")
        handoff_payload = BrowserHandoffRequiredPayload(
            browser_tab_id=tab_id,
            reason=mapped_reason,
            origin=origin,
            inbox_item_id=view.id,
            message=instruction if isinstance(instruction, str) else None,
        )
        self._hub.publish_browser_handoff_required(
            view.session_id,
            handoff_payload,
            harness=harness,
            run_id=view.run_id,
        )

    def _broadcast_resolved(
        self,
        view: InboxItemView,
        *,
        outcome: InboxResolutionOutcome,
        harness: HarnessId,
    ) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        event_payload: dict[str, JsonValue] = {
            "event_name": "inbox.item_resolved",
            "item_id": view.id,
            "kind": view.kind,
            "state": view.state,
            "outcome": outcome,
            "bot_id": view.bot_id,
            "session_id": view.session_id,
            "run_id": view.run_id,
            "decided_via": view.decided_via,
            "resolution": view.resolution,
        }
        self._hub.publish_global(
            "inbox",
            view.id,
            "updated",
            revision=view.revision,
            payload=event_payload,
            event="inbox.item_resolved",
            scope=_build_scope(view.bot_id, view.session_id),
        )
        if view.session_id:
            self._hub.publish_session(
                view.session_id,
                SessionEventType.APPROVAL_RESOLVED,
                harness=harness,
                run_id=view.run_id,
                payload=event_payload,
            )


__all__ = ["InboxService"]
