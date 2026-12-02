# pyright: strict
"""SQLite 持久化 Bot Mailbox 与 `waiting_for_peer` 热/冷双路径唤醒引擎。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import time
from collections.abc import Mapping, Sequence
from dataclasses import dataclass

from loguru import logger
from pydantic import JsonValue

from ello.core.errors import ServerDrainingError
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotMessageRow
from ello.db.v2_schema import (
    ID_PREFIX_MAIL_THREAD,
    ID_PREFIX_SWARM,
    BotMessageKind,
    BotMessageStatus,
    generate_id,
)
from ello.realtime.global_bus import BotMessageEventPayload
from ello.realtime.hub import RealtimeHub
from ello.repositories.v2 import BotMessageRepository, BotRepository, SwarmTaskRepository
from ello.services.runs import RunInputItem, RunScheduler
from ello.tracing.context import get_current_trace_context, normalize_tracestate, parse_traceparent

from .errors import SwarmScopeError, SwarmTargetNotFoundError
from .models import (
    BotMessageView,
    MailAskResult,
    MailSendResult,
    parse_json_object,
    row_to_message_view,
)
from .routing import ScopedBotRouter

DEFAULT_HOT_WAIT_TIMEOUT_SECONDS = 120.0
DEFAULT_MAX_PENDING_WAITERS = 1024


@dataclass(slots=True)
class _PeerWaiter:
    question_msg_id: str
    swarm_id: str
    caller_session_id: str
    caller_run_id: str | None
    future: asyncio.Future[BotMessageRow]
    created_mono: float


def _resolve_outbound_trace(
    traceparent: str | None,
    tracestate: str | None,
) -> tuple[str | None, str | None]:
    if traceparent and traceparent.strip():
        parsed = parse_traceparent(traceparent, tracestate=tracestate)
        if parsed is not None:
            return parsed.traceparent, parsed.tracestate
        return traceparent.strip(), normalize_tracestate(tracestate)
    active = get_current_trace_context()
    if active is not None:
        return active.traceparent, normalize_tracestate(tracestate) or active.tracestate
    return None, normalize_tracestate(tracestate)


def _format_mailbox_input(
    row: BotMessageRow,
    *,
    from_handle: str,
) -> RunInputItem:
    payload = parse_json_object(row.payload_json)
    body_text = payload.get("body") or payload.get("question") or payload.get("text")
    if isinstance(body_text, str) and body_text.strip():
        rendered_body = body_text.strip()
    else:
        rendered_body = json.dumps(payload, ensure_ascii=False)

    header_parts = [
        f"[mail:{row.kind}]",
        f"from=@{from_handle}",
        f"msg_id={row.id}",
        f"swarm_id={row.swarm_id}",
    ]
    if row.thread_id:
        header_parts.append(f"thread_id={row.thread_id}")
    if row.reply_to_msg_id:
        header_parts.append(f"reply_to={row.reply_to_msg_id}")
    if row.dispatch_id:
        header_parts.append(f"dispatch_id={row.dispatch_id}")

    prompt_lines = [" ".join(header_parts), rendered_body]
    if row.kind == "question":
        prompt_lines.append(f"Reply using: ello mail reply --to-msg {row.id} --body '<answer>' --json")

    return RunInputItem(
        input_id=f"bmsg:{row.id}",
        text="\n".join(prompt_lines),
        source_kind="mailbox",
    )


class MailboxService:
    """持久化 Bot Mailbox 与热/冷双路径唤醒协调器。

    - **热路径**：Worker A 调用 `ask_peer(..., wait=True)`，同事务落库 `bot_messages(status='pending')`，
      唤醒目标 Worker B，自身 Run 切入 `waiting_for_peer` 并释放 LLM 并发槽；收到 `reply_message` 后
      直接唤醒内存 Future、重获并发槽并原地继续执行；
    - **冷路径**：热等待超时或守护进程重启后，消息持久留存于 SQLite；回复到达时若原 Worker 已退出，
      通过 `RunScheduler.submit_message(..., trigger_kind='mailbox_wake')` 复用既有 `harness_ref`/
      `session_harness_threads` 自动拉起续跑。
    """

    def __init__(
        self,
        *,
        db: V2Database,
        scheduler: RunScheduler,
        realtime: RealtimeHub,
        router: ScopedBotRouter | None = None,
        hot_wait_default_timeout: float = DEFAULT_HOT_WAIT_TIMEOUT_SECONDS,
        max_pending_waiters: int = DEFAULT_MAX_PENDING_WAITERS,
    ) -> None:
        if max_pending_waiters < 1:
            raise ValueError("max_pending_waiters must be >= 1")
        if hot_wait_default_timeout <= 0:
            raise ValueError("hot_wait_default_timeout must be > 0")
        self._db = db
        self._scheduler = scheduler
        self._realtime = realtime
        self._router = router if router is not None else ScopedBotRouter(db, journal=scheduler.journal)
        self._msg_repo = BotMessageRepository(db)
        self._bot_repo = BotRepository(db)
        self._task_repo = SwarmTaskRepository(db)
        self._hot_wait_default_timeout = hot_wait_default_timeout
        self._max_pending_waiters = max_pending_waiters
        self._pending_waiters: dict[str, _PeerWaiter] = {}

    @property
    def pending_waiter_count(self) -> int:
        """当前处于热路径内存挂起等待的请求数。"""
        return len(self._pending_waiters)

    async def send_message(
        self,
        *,
        from_bot_id: str,
        from_session_id: str,
        to: str,
        kind: BotMessageKind = "status",
        payload: Mapping[str, JsonValue],
        swarm_id: str | None = None,
        thread_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        wake_target: bool = True,
    ) -> MailSendResult:
        """持久化发送一条点对点或广播邮箱消息，并按需通过 `mailbox_wake` 唤醒目标会话。"""
        resolved_swarm = await self._resolve_caller_swarm_id(from_session_id, explicit_swarm_id=swarm_id)
        target = await self._router.resolve(
            swarm_id=resolved_swarm,
            target=to,
            caller_session_id=from_session_id,
            worktree_id=worktree_id,
        )
        resolved_tp, resolved_ts = _resolve_outbound_trace(traceparent, tracestate)
        row = await self._msg_repo.create(
            swarm_id=resolved_swarm,
            from_session_id=from_session_id,
            from_bot_id=from_bot_id,
            to_session_id=target.session_id,
            to_bot_id=target.bot_id,
            thread_id=thread_id,
            kind=kind,
            payload=dict(payload),
            dispatch_id=dispatch_id,
            status="pending",
            traceparent=resolved_tp,
            tracestate=resolved_ts,
        )
        self._publish_message_event(row, created=True)

        woke_session_id: str | None = None
        woke_run_id: str | None = None
        disposition: str | None = None
        if wake_target:
            woke_session_id, woke_run_id, disposition, row = await self._deliver_via_scheduler(row)

        logger.info(
            "Bot Mailbox 已发送消息 msg_id={} swarm_id={} kind={} from_bot={} to_session={} disposition={}",
            row.id,
            row.swarm_id,
            row.kind,
            from_bot_id,
            target.session_id,
            disposition,
        )
        return MailSendResult(
            message=row_to_message_view(row, redactor=self._realtime.redactor),
            woke_session_id=woke_session_id,
            woke_run_id=woke_run_id,
            delivery_disposition=disposition,
        )

    async def ask_peer(
        self,
        *,
        from_bot_id: str,
        from_session_id: str,
        to: str,
        question: str,
        payload: Mapping[str, JsonValue] | None = None,
        swarm_id: str | None = None,
        thread_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        wait: bool = False,
        timeout_seconds: float | None = None,
        caller_run_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
    ) -> MailAskResult:
        """向对等 Bot 提问；`wait=True` 时走热路径释放 LLM 槽原地挂起，超时或重启后自动降级冷路径。"""
        resolved_swarm = await self._resolve_caller_swarm_id(from_session_id, explicit_swarm_id=swarm_id)
        target = await self._router.resolve(
            swarm_id=resolved_swarm,
            target=to,
            caller_session_id=from_session_id,
            worktree_id=worktree_id,
        )
        effective_thread = thread_id or generate_id(ID_PREFIX_MAIL_THREAD)
        merged_payload: dict[str, JsonValue] = dict(payload) if payload is not None else {}
        merged_payload["question"] = question

        resolved_tp, resolved_ts = _resolve_outbound_trace(traceparent, tracestate)
        question_row = await self._msg_repo.create(
            swarm_id=resolved_swarm,
            from_session_id=from_session_id,
            from_bot_id=from_bot_id,
            to_session_id=target.session_id,
            to_bot_id=target.bot_id,
            thread_id=effective_thread,
            kind="question",
            payload=merged_payload,
            dispatch_id=dispatch_id,
            status="pending",
            traceparent=resolved_tp,
            tracestate=resolved_ts,
        )

        waiter: _PeerWaiter | None = None
        if wait:
            waiter = self._register_waiter(
                question_msg_id=question_row.id,
                swarm_id=resolved_swarm,
                caller_session_id=from_session_id,
                caller_run_id=caller_run_id,
            )

        self._publish_message_event(question_row, created=True)

        try:
            _woke_sid, _woke_rid, _disp, question_row = await self._deliver_via_scheduler(question_row)
            if not wait or waiter is None:
                return MailAskResult(
                    message=row_to_message_view(question_row, redactor=self._realtime.redactor),
                    status="pending",
                    reply=None,
                    wake_mode="none",
                )
            return await self._await_hot_reply(
                question_row=question_row,
                waiter=waiter,
                timeout_seconds=timeout_seconds,
            )
        finally:
            if waiter is not None:
                self._pending_waiters.pop(question_row.id, None)

    async def reply_message(
        self,
        *,
        from_bot_id: str,
        from_session_id: str,
        reply_to_msg_id: str,
        body: str,
        payload: Mapping[str, JsonValue] | None = None,
        expected_swarm_id: str | None = None,
        dispatch_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
    ) -> MailSendResult:
        """回复指定邮箱消息：优先命中热路径原地唤醒挂起 Worker，否则走冷路径 `mailbox_wake` 拉起续跑。"""
        original = await self._msg_repo.get(reply_to_msg_id)
        if original is None:
            raise SwarmTargetNotFoundError(entity="bot_message", target=reply_to_msg_id)

        self._verify_reply_scope(
            original,
            from_bot_id=from_bot_id,
            from_session_id=from_session_id,
            expected_swarm_id=expected_swarm_id,
        )

        merged_payload: dict[str, JsonValue] = dict(payload) if payload is not None else {}
        merged_payload["body"] = body

        resolved_tp, resolved_ts = _resolve_outbound_trace(traceparent, tracestate)
        reply_row, consumed_original = await self._msg_repo.create_reply_and_consume_original(
            original_message_id=original.id,
            from_bot_id=from_bot_id,
            from_session_id=from_session_id,
            payload=merged_payload,
            dispatch_id=dispatch_id,
            traceparent=resolved_tp,
            tracestate=resolved_ts,
        )
        self._publish_message_event(consumed_original, created=False)
        self._publish_message_event(reply_row, created=True)

        waiter = self._pending_waiters.get(original.id)
        if waiter is not None and not waiter.future.done():
            waiter.future.set_result(reply_row)
            logger.info(
                "Bot Mailbox 命中热路径原地唤醒 reply_msg_id={} original_msg_id={} caller_run_id={} caller_session={}",
                reply_row.id,
                original.id,
                waiter.caller_run_id,
                waiter.caller_session_id,
            )
            return MailSendResult(
                message=row_to_message_view(reply_row, redactor=self._realtime.redactor),
                woke_session_id=original.from_session_id,
                woke_run_id=waiter.caller_run_id,
                delivery_disposition="hot_woken",
            )

        if original.from_session_id is not None:
            woke_sid, woke_rid, disp, reply_row = await self._deliver_via_scheduler(reply_row)
            cold_disp = f"cold_{disp}" if disp is not None else "cold_persisted"
            logger.info(
                "Bot Mailbox 触发冷路径唤醒续跑 reply_msg_id={} original_msg_id={} target_session={} disposition={}",
                reply_row.id,
                original.id,
                original.from_session_id,
                cold_disp,
            )
            return MailSendResult(
                message=row_to_message_view(reply_row, redactor=self._realtime.redactor),
                woke_session_id=woke_sid,
                woke_run_id=woke_rid,
                delivery_disposition=cold_disp,
            )

        return MailSendResult(
            message=row_to_message_view(reply_row, redactor=self._realtime.redactor),
            woke_session_id=None,
            woke_run_id=None,
            delivery_disposition="persisted",
        )

    async def read_inbox(
        self,
        *,
        session_id: str,
        bot_id: str,
        swarm_id: str | None = None,
        statuses: Sequence[BotMessageStatus] = ("pending", "delivered"),
        mark_consumed: bool = False,
        limit: int = 50,
    ) -> list[BotMessageView]:
        """读取当前会话/Bot 的待消费邮箱消息，可选原子标记为 `consumed`。"""
        bound_swarm = await self._task_repo.find_swarm_id_for_session(session_id)
        if swarm_id is not None and bound_swarm is not None and bound_swarm != swarm_id:
            raise SwarmScopeError(
                f"Session '{session_id}' belongs to swarm '{bound_swarm}', cannot read inbox for '{swarm_id}'.",
                details={"session_id": session_id, "bound_swarm_id": bound_swarm, "requested_swarm_id": swarm_id},
            )
        effective_swarm = swarm_id if swarm_id is not None else bound_swarm
        rows = await self._msg_repo.list_inbox(
            to_session_id=session_id,
            to_bot_id=bot_id,
            swarm_id=effective_swarm,
            statuses=statuses,
            limit=limit,
        )
        if mark_consumed and rows:
            consumed_rows = await self._msg_repo.mark_consumed([r.id for r in rows])
            by_id = {r.id: r for r in consumed_rows}
            for consumed_row in consumed_rows:
                self._publish_message_event(consumed_row, created=False)
            rows = [by_id.get(r.id, r) for r in rows]
        return [row_to_message_view(row, redactor=self._realtime.redactor) for row in rows]

    async def list_swarm_messages(
        self,
        swarm_id: str,
        *,
        thread_id: str | None = None,
        kind: BotMessageKind | None = None,
        status: BotMessageStatus | None = None,
        limit: int = 100,
        offset: int = 0,
    ) -> list[BotMessageView]:
        """只读分页查询指定 Swarm 的脱敏消息记录。"""
        rows = await self._msg_repo.list_by_swarm(
            swarm_id,
            thread_id=thread_id,
            kind=kind,
            status=status,
            limit=limit,
            offset=offset,
        )
        return [row_to_message_view(row, redactor=self._realtime.redactor) for row in rows]

    def close(self) -> None:
        """幂等清理所有活跃的热路径挂起 Future（停机安全，零悬空协程）。"""
        waiters = list(self._pending_waiters.values())
        self._pending_waiters.clear()
        for waiter in waiters:
            if not waiter.future.done():
                waiter.future.cancel()
        if waiters:
            logger.info("MailboxService 已关闭并取消 {} 个热路径挂起等待", len(waiters))

    def _register_waiter(
        self,
        *,
        question_msg_id: str,
        swarm_id: str,
        caller_session_id: str,
        caller_run_id: str | None,
    ) -> _PeerWaiter:
        if len(self._pending_waiters) >= self._max_pending_waiters:
            raise RuntimeError(f"MailboxService hot waiter capacity reached (max={self._max_pending_waiters}).")
        loop = asyncio.get_running_loop()
        waiter = _PeerWaiter(
            question_msg_id=question_msg_id,
            swarm_id=swarm_id,
            caller_session_id=caller_session_id,
            caller_run_id=caller_run_id,
            future=loop.create_future(),
            created_mono=time.monotonic(),
        )
        self._pending_waiters[question_msg_id] = waiter
        return waiter

    async def _await_hot_reply(
        self,
        *,
        question_row: BotMessageRow,
        waiter: _PeerWaiter,
        timeout_seconds: float | None,
    ) -> MailAskResult:
        effective_timeout = self._hot_wait_default_timeout if timeout_seconds is None else timeout_seconds
        slot_released = False
        run_id = waiter.caller_run_id
        wait_started = time.monotonic()
        should_release_slot = not waiter.future.done() and run_id is not None and self._scheduler.is_run_active(run_id)
        if should_release_slot and run_id is not None:
            self._scheduler.record_mailbox_event(
                run_id,
                "waiting",
                mailbox_id=question_row.id,
                sender=question_row.to_bot_id,
                attributes={"ello.swarm_id": question_row.swarm_id},
            )
            await self._scheduler.release_llm_slot(
                run_id,
                status="waiting_for_peer",
                event_id=question_row.id,
                sender=question_row.to_bot_id,
            )
            slot_released = True

        resumed_sender: str | None = None
        resumed_count = 0
        try:
            reply_row = await asyncio.wait_for(waiter.future, timeout=effective_timeout)
            resumed_sender = reply_row.from_bot_id
            resumed_count = 1
        except TimeoutError:
            logger.info(
                "Bot Mailbox 热路径等待超时，降级冷路径持久化等待 question_msg_id={} caller_run_id={} timeout={}s",
                question_row.id,
                run_id,
                effective_timeout,
            )
            return MailAskResult(
                message=row_to_message_view(question_row, redactor=self._realtime.redactor),
                status="timeout",
                reply=None,
                wake_mode="cold_fallback",
            )
        except asyncio.CancelledError:
            logger.info(
                "Bot Mailbox 热路径等待被取消 question_msg_id={} caller_run_id={}",
                question_row.id,
                run_id,
            )
            return MailAskResult(
                message=row_to_message_view(question_row, redactor=self._realtime.redactor),
                status="cancelled",
                reply=None,
                wake_mode="cold_fallback",
            )
        finally:
            if slot_released and run_id is not None and self._scheduler.is_run_active(run_id):
                self._scheduler.record_mailbox_event(
                    run_id,
                    "resumed",
                    mailbox_id=question_row.id,
                    sender=resumed_sender,
                    message_count=resumed_count,
                    wait_ms=(time.monotonic() - wait_started) * 1000.0,
                    attributes={"ello.swarm_id": question_row.swarm_id},
                )
                with contextlib.suppress(asyncio.CancelledError):
                    await asyncio.shield(
                        self._scheduler.reacquire_llm_slot(
                            run_id,
                            event_id=question_row.id,
                            message_count=resumed_count,
                        )
                    )

        consumed_list = await self._msg_repo.mark_consumed([reply_row.id])
        final_reply = consumed_list[0] if consumed_list else reply_row
        self._publish_message_event(final_reply, created=False)
        return MailAskResult(
            message=row_to_message_view(question_row, redactor=self._realtime.redactor),
            status="replied",
            reply=row_to_message_view(final_reply, redactor=self._realtime.redactor),
            wake_mode="hot",
        )

    async def _deliver_via_scheduler(
        self,
        row: BotMessageRow,
    ) -> tuple[str | None, str | None, str | None, BotMessageRow]:
        target_session_id = row.to_session_id
        if target_session_id is None:
            return None, None, None, row

        from_bot = await self._bot_repo.get(row.from_bot_id)
        from_handle = from_bot.handle if from_bot is not None else row.from_bot_id
        input_item = _format_mailbox_input(row, from_handle=from_handle)

        try:
            submission = await self._scheduler.submit_message(
                target_session_id,
                input_item,
                delivery_mode="auto",
                trigger_kind="mailbox_wake",
                traceparent=row.traceparent,
                tracestate=row.tracestate,
                swarm_id=row.swarm_id,
                dispatch_id=row.dispatch_id,
            )
        except ServerDrainingError:
            logger.warning("服务排水中，邮箱消息暂留 SQLite pending 等待下次恢复 msg_id={}", row.id)
            return None, None, "deferred_draining", row

        delivered_rows = await self._msg_repo.mark_delivered([row.id])
        updated_row = delivered_rows[0] if delivered_rows else row
        return target_session_id, submission.run_id, submission.disposition, updated_row

    async def _resolve_caller_swarm_id(self, caller_session_id: str, *, explicit_swarm_id: str | None) -> str:
        bound = await self._task_repo.find_swarm_id_for_session(caller_session_id)
        if explicit_swarm_id is not None:
            if bound is not None and bound != explicit_swarm_id:
                raise SwarmScopeError(
                    f"Session '{caller_session_id}' belongs to swarm '{bound}', cannot act in '{explicit_swarm_id}'.",
                    details={
                        "session_id": caller_session_id,
                        "bound_swarm_id": bound,
                        "requested_swarm_id": explicit_swarm_id,
                    },
                )
            return explicit_swarm_id
        return bound or generate_id(ID_PREFIX_SWARM)

    @staticmethod
    def _verify_reply_scope(
        original: BotMessageRow,
        *,
        from_bot_id: str,
        from_session_id: str,
        expected_swarm_id: str | None,
    ) -> None:
        if expected_swarm_id is not None and original.swarm_id != expected_swarm_id:
            raise SwarmScopeError(
                f"Message '{original.id}' belongs to swarm '{original.swarm_id}', not '{expected_swarm_id}'.",
                details={"message_id": original.id, "message_swarm_id": original.swarm_id},
            )
        if original.to_bot_id != from_bot_id:
            raise SwarmScopeError(
                f"Bot '{from_bot_id}' is not the recipient of message '{original.id}'.",
                details={"message_id": original.id, "from_bot_id": from_bot_id, "to_bot_id": original.to_bot_id},
            )
        if original.to_session_id is not None and original.to_session_id != from_session_id:
            raise SwarmScopeError(
                f"Session '{from_session_id}' is not the recipient session of message '{original.id}'.",
                details={
                    "message_id": original.id,
                    "from_session_id": from_session_id,
                    "to_session_id": original.to_session_id,
                },
            )

    def _publish_message_event(self, row: BotMessageRow, *, created: bool) -> None:
        if self._realtime.is_closed:
            return
        payload = BotMessageEventPayload(
            message_id=row.id,
            swarm_id=row.swarm_id,
            from_bot_id=row.from_bot_id,
            from_session_id=row.from_session_id,
            to_bot_id=row.to_bot_id,
            to_session_id=row.to_session_id,
            thread_id=row.thread_id,
            reply_to_msg_id=row.reply_to_msg_id,
            kind=row.kind,
            status=row.status,
            dispatch_id=row.dispatch_id,
            payload=parse_json_object(row.payload_json),
        )
        if created:
            self._realtime.publish_bot_message_created(payload)
        else:
            self._realtime.publish_bot_message_consumed(payload)


__all__ = [
    "DEFAULT_HOT_WAIT_TIMEOUT_SECONDS",
    "DEFAULT_MAX_PENDING_WAITERS",
    "MailboxService",
]
