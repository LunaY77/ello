# pyright: strict
"""SQLite 持久化 Bot Mailbox 与 `waiting_for_peer` 热/冷双路径唤醒引擎。"""

from __future__ import annotations

import asyncio
import hashlib
import json
import time
from collections import Counter
from collections.abc import Mapping, Sequence

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.logging import log
from ello.models import (
    ID_PREFIX_MAIL_THREAD,
    ID_PREFIX_SWARM,
    BotMessageKind,
    BotMessageRow,
    BotMessageStatus,
    generate_id,
)
from ello.services.realtime.hub import RealtimeHub
from ello.services.runs import RunScheduler

from .errors import SwarmError, SwarmScopeError, SwarmTargetNotFoundError
from .events import publish_message_event, resolve_outbound_trace
from .message_repository import BotMessageRepository, SwarmPeerDirectory
from .models import (
    BotMessageView,
    MailAskResult,
    MailSendResult,
    row_to_message_view,
)
from .routing import ScopedBotRouter
from .task_repository import SwarmTaskRepository
from .wakeup import (
    PeerWaiter,
    await_hot_peer_reply,
    deliver_mailbox_via_scheduler,
    verify_reply_scope,
)

DEFAULT_HOT_WAIT_TIMEOUT_SECONDS = 120.0
DEFAULT_MAX_PENDING_WAITERS = 1024
DEFAULT_MAX_THREAD_HOPS = 6
_NON_REPLYABLE_KINDS: frozenset[str] = frozenset({"status", "reply", "broadcast"})
_AWAITS_ANSWER_KINDS: frozenset[str] = frozenset({"question", "handoff", "task"})


def _compute_dedupe_key(
    *,
    from_session_id: str,
    to_session_id: str,
    kind: str,
    from_run_id: str | None,
    dispatch_id: str | None,
    thread_id: str | None,
    payload: Mapping[str, JsonValue],
) -> str:
    """计算同轮（绑定 `from_run_id` / `dispatch_id`）防重复投递的稳定 SHA-256 去重键。"""
    canonical = json.dumps(dict(payload), ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    raw = "|".join(
        (
            from_session_id,
            to_session_id,
            kind,
            from_run_id or "",
            dispatch_id or "",
            thread_id or "",
            canonical,
        )
    )
    return hashlib.sha256(raw.encode("utf-8")).hexdigest()[:32]


class MailboxService:
    """持久化 Bot Mailbox 与热/冷双路径唤醒协调器。"""

    def __init__(
        self,
        *,
        db: Database,
        scheduler: RunScheduler,
        realtime: RealtimeHub,
        router: ScopedBotRouter | None = None,
        hot_wait_default_timeout: float = DEFAULT_HOT_WAIT_TIMEOUT_SECONDS,
        max_pending_waiters: int = DEFAULT_MAX_PENDING_WAITERS,
        max_thread_hops: int = DEFAULT_MAX_THREAD_HOPS,
    ) -> None:
        if max_pending_waiters < 1:
            raise ValueError("max_pending_waiters must be >= 1")
        if hot_wait_default_timeout <= 0:
            raise ValueError("hot_wait_default_timeout must be > 0")
        if max_thread_hops < 1:
            raise ValueError("max_thread_hops must be >= 1")
        self._db = db
        self._scheduler = scheduler
        self._realtime = realtime
        self._router = router if router is not None else ScopedBotRouter(db, journal=scheduler.journal)
        self._msg_repo = BotMessageRepository(db)
        self._peers = SwarmPeerDirectory(db)
        self._task_repo = SwarmTaskRepository(db)
        self._hot_wait_default_timeout = hot_wait_default_timeout
        self._max_pending_waiters = max_pending_waiters
        self._max_thread_hops = max_thread_hops
        self._pending_waiters: dict[str, PeerWaiter] = {}
        self._waiting_edges: dict[str, Counter[str]] = {}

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
        caller_run_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        wake_target: bool = True,
    ) -> MailSendResult:
        """持久化发送一条邮箱消息，并落地 4 道防死循环闸门（status 静默、跳数上限与同 turn 去重）。"""
        resolved_swarm = await self._resolve_caller_swarm_id(from_session_id, explicit_swarm_id=swarm_id)
        target = await self._router.resolve(
            swarm_id=resolved_swarm,
            target=to,
            caller_session_id=from_session_id,
            worktree_id=worktree_id,
        )
        hop_count = 0
        if thread_id is not None and kind != "status":
            hop_count = (await self._msg_repo.max_hop_count_in_thread(thread_id)) + 1
            if hop_count > self._max_thread_hops:
                log.warning(
                    "邮箱消息触发线程跳数上限熔断",
                    event_name="mailbox_hop_limit_blocked",
                    thread_id=thread_id,
                    hop_count=hop_count,
                    max_hops=self._max_thread_hops,
                )
                raise SwarmError(
                    "MAILBOX_HOP_LIMIT_EXCEEDED",
                    f"Thread '{thread_id}' exceeded max cross-bot hop limit ({self._max_thread_hops}).",
                    http_status=400,
                    details={"thread_id": thread_id, "hop_count": hop_count, "max_hops": self._max_thread_hops},
                )

        active_run_id = caller_run_id or self._scheduler.active_run_id(from_session_id)
        dedupe_key = _compute_dedupe_key(
            from_session_id=from_session_id,
            to_session_id=target.session_id,
            kind=kind,
            from_run_id=active_run_id,
            dispatch_id=dispatch_id,
            thread_id=thread_id,
            payload=payload,
        )
        # 有明确发送方活跃 run_id 时限定在该 run 内去重；无活跃 run_id 时仅对未消费（pending/delivered）消息去重，
        # 绝不让历史已 consumed 消息永久阻断后续轮次的合法投递。
        duplicate = await self._msg_repo.find_by_dedupe_key(dedupe_key, active_only=(active_run_id is None))
        if duplicate is not None:
            log.info(
                "邮箱消息命中同轮 dedupe_key 去重，跳过重复唤醒",
                event_name="mailbox_message_deduplicated",
                msg_id=duplicate.id,
                dedupe_key=dedupe_key,
                kind=kind,
            )
            return MailSendResult(
                message=row_to_message_view(duplicate, redactor=self._realtime.redactor),
                woke_session_id=None,
                woke_run_id=None,
                delivery_disposition="deduplicated",
            )

        awaits_answer = kind in _AWAITS_ANSWER_KINDS
        resolved_tp, resolved_ts = resolve_outbound_trace(traceparent, tracestate)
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
            hop_count=hop_count,
            dedupe_key=dedupe_key,
            awaits_answer=awaits_answer,
        )
        publish_message_event(self._realtime, row, created=True)

        woke_session_id: str | None = None
        woke_run_id: str | None = None
        disposition: str | None = None
        # 闸门 1：status 消息永远静默落库不唤醒目标会话，根治“状态汇报互相致谢”死循环
        if kind == "status":
            disposition = "silent_persisted"
        elif wake_target:
            woke_session_id, woke_run_id, disposition, row = await self._deliver_via_scheduler(row)

        log.info(
            "Bot Mailbox 已发送消息",
            event_name="mailbox_message_sent",
            msg_id=row.id,
            swarm_id=row.swarm_id,
            kind=row.kind,
            from_bot_id=from_bot_id,
            to_session_id=target.session_id,
            disposition=disposition,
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
        hop_count = 0
        if thread_id is not None:
            hop_count = (await self._msg_repo.max_hop_count_in_thread(thread_id)) + 1
            if hop_count > self._max_thread_hops:
                raise SwarmError(
                    "MAILBOX_HOP_LIMIT_EXCEEDED",
                    f"Thread '{thread_id}' exceeded max cross-bot hop limit ({self._max_thread_hops}).",
                    http_status=400,
                    details={"thread_id": thread_id, "hop_count": hop_count, "max_hops": self._max_thread_hops},
                )
        merged_payload: dict[str, JsonValue] = dict(payload) if payload is not None else {}
        merged_payload["question"] = question

        resolved_tp, resolved_ts = resolve_outbound_trace(traceparent, tracestate)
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
            hop_count=hop_count,
            awaits_answer=True,
        )

        # 防止双向互问死锁（A 等 B 且 B 等 A）：成环时立即打破热等待并降级异步冷唤醒。
        deadlock_broken = False
        waiter: PeerWaiter | None = None
        if wait:
            if self._would_create_wait_cycle(from_session_id, target.session_id):
                deadlock_broken = True
                log.warning(
                    "检测到双向互问死锁环，已打破热等待并降级为异步冷唤醒",
                    event_name="mailbox_mutual_wait_deadlock_broken",
                    from_session_id=from_session_id,
                    target_session_id=target.session_id,
                    question_msg_id=question_row.id,
                    swarm_id=resolved_swarm,
                )
            else:
                waiter = self._register_waiter(
                    question_msg_id=question_row.id,
                    swarm_id=resolved_swarm,
                    caller_session_id=from_session_id,
                    caller_run_id=caller_run_id,
                )
                self._waiting_edges.setdefault(from_session_id, Counter())[target.session_id] += 1

        publish_message_event(self._realtime, question_row, created=True)

        try:
            _woke_sid, _woke_rid, _disp, question_row = await self._deliver_via_scheduler(question_row)
            if deadlock_broken:
                return MailAskResult(
                    message=row_to_message_view(question_row, redactor=self._realtime.redactor),
                    status="pending",
                    reply=None,
                    wake_mode="cold_fallback",
                )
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
            # 无论热路径命中、超时还是投递异常，必须摘除 waiter 与等待边防止槽位泄漏。
            if waiter is not None:
                self._pending_waiters.pop(question_row.id, None)
                self._release_wait_edge(from_session_id, target.session_id)

    def _release_wait_edge(self, from_session_id: str, target_session_id: str) -> None:
        """按引用计数递减活跃等待边，仅在计数归零时移除边。"""
        targets = self._waiting_edges.get(from_session_id)
        if targets is None:
            return
        remaining = targets.get(target_session_id, 0) - 1
        if remaining <= 0:
            targets.pop(target_session_id, None)
        else:
            targets[target_session_id] = remaining
        if not targets:
            self._waiting_edges.pop(from_session_id, None)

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

        # 闸门 2：禁止对 status / reply / broadcast 等不可回复消息调用 reply
        if original.kind in _NON_REPLYABLE_KINDS:
            log.warning(
                "拒绝回复非提问类邮箱消息",
                event_name="mailbox_reply_not_allowed",
                original_msg_id=original.id,
                original_kind=original.kind,
            )
            raise SwarmError(
                "REPLY_NOT_ALLOWED",
                f"Cannot reply to mailbox message '{original.id}' of kind '{original.kind}'.",
                http_status=400,
                details={"message_id": original.id, "kind": original.kind},
            )

        # 闸门 3：限制跨 Bot 往返跳数，防止乒乓或重复回复同一原消息绕过上限
        if original.thread_id is not None:
            current_max_hop = max(
                original.hop_count,
                await self._msg_repo.max_hop_count_in_thread(original.thread_id),
            )
        else:
            current_max_hop = original.hop_count + await self._msg_repo.count_replies_to(original.id)
        next_hop = current_max_hop + 1
        if next_hop > self._max_thread_hops:
            log.warning(
                "邮箱回复触发线程跳数上限熔断",
                event_name="mailbox_hop_limit_blocked",
                original_msg_id=original.id,
                thread_id=original.thread_id,
                hop_count=next_hop,
                max_hops=self._max_thread_hops,
            )
            raise SwarmError(
                "MAILBOX_HOP_LIMIT_EXCEEDED",
                f"Reply to '{original.id}' exceeded max cross-bot hop limit ({self._max_thread_hops}).",
                http_status=400,
                details={"message_id": original.id, "hop_count": next_hop, "max_hops": self._max_thread_hops},
            )

        merged_payload: dict[str, JsonValue] = dict(payload) if payload is not None else {}
        merged_payload["body"] = body

        resolved_tp, resolved_ts = resolve_outbound_trace(traceparent, tracestate)
        reply_row, consumed_original = await self._msg_repo.create_reply_and_consume_original(
            original_message_id=original.id,
            from_bot_id=from_bot_id,
            from_session_id=from_session_id,
            payload=merged_payload,
            dispatch_id=dispatch_id,
            traceparent=resolved_tp,
            tracestate=resolved_ts,
            hop_count=next_hop,
        )
        publish_message_event(self._realtime, consumed_original, created=False)
        publish_message_event(self._realtime, reply_row, created=True)

        # 先落盘回复与消费原消息，再尝试命中内存热路径 waiter：
        # 保证即便热路径唤醒后发生进程崩溃，冷路径仍可从 SQLite 恢复完整问答记录。
        waiter = self._pending_waiters.get(original.id)
        if waiter is not None and not waiter.future.done():
            waiter.future.set_result(reply_row)
            log.info(
                "Bot Mailbox 命中热路径原地唤醒",
                event_name="mailbox_reply_hot_woken",
                reply_msg_id=reply_row.id,
                original_msg_id=original.id,
                caller_run_id=waiter.caller_run_id,
                caller_session_id=waiter.caller_session_id,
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
            log.info(
                "Bot Mailbox 触发冷路径唤醒续跑",
                event_name="mailbox_reply_cold_woken",
                reply_msg_id=reply_row.id,
                original_msg_id=original.id,
                target_session_id=original.from_session_id,
                disposition=cold_disp,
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
                publish_message_event(self._realtime, consumed_row, created=False)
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
        self._waiting_edges.clear()
        for waiter in waiters:
            if not waiter.future.done():
                waiter.future.cancel()
        if waiters:
            log.info(
                "MailboxService 已关闭并取消挂起等待",
                event_name="mailbox_closed",
                cancelled_waiters=len(waiters),
            )

    def _register_waiter(
        self,
        *,
        question_msg_id: str,
        swarm_id: str,
        caller_session_id: str,
        caller_run_id: str | None,
    ) -> PeerWaiter:
        """在容量上限内注册热路径等待器。"""
        if len(self._pending_waiters) >= self._max_pending_waiters:
            raise RuntimeError(f"MailboxService hot waiter capacity reached (max={self._max_pending_waiters}).")
        loop = asyncio.get_running_loop()
        waiter = PeerWaiter(
            question_msg_id=question_msg_id,
            swarm_id=swarm_id,
            caller_session_id=caller_session_id,
            caller_run_id=caller_run_id,
            future=loop.create_future(),
            created_mono=time.monotonic(),
        )
        self._pending_waiters[question_msg_id] = waiter
        return waiter

    def _would_create_wait_cycle(self, caller_session_id: str, target_session_id: str) -> bool:
        """检测 `caller_session_id -> target_session_id` 是否在当前活跃等待图中形成环路。"""
        if caller_session_id == target_session_id:
            return True
        visited: set[str] = set()
        stack: list[str] = [target_session_id]
        while stack:
            current = stack.pop()
            if current == caller_session_id:
                return True
            if current in visited:
                continue
            visited.add(current)
            stack.extend(nxt for nxt in self._waiting_edges.get(current, ()) if nxt not in visited)
        return False

    async def _await_hot_reply(
        self,
        *,
        question_row: BotMessageRow,
        waiter: PeerWaiter,
        timeout_seconds: float | None,
    ) -> MailAskResult:
        """释放 LLM 并发槽并挂起等待热路径回复，超时或取消时安全降级为冷路径。"""
        effective_timeout = self._hot_wait_default_timeout if timeout_seconds is None else timeout_seconds
        return await await_hot_peer_reply(
            scheduler=self._scheduler,
            realtime=self._realtime,
            msg_repo=self._msg_repo,
            question_row=question_row,
            waiter=waiter,
            effective_timeout=effective_timeout,
        )

    async def _deliver_via_scheduler(
        self,
        row: BotMessageRow,
    ) -> tuple[str | None, str | None, str | None, BotMessageRow]:
        """将持久化消息投递到目标会话调度队列并标记为 `delivered`。"""
        return await deliver_mailbox_via_scheduler(
            row,
            peers=self._peers,
            scheduler=self._scheduler,
            msg_repo=self._msg_repo,
        )

    async def _resolve_caller_swarm_id(self, caller_session_id: str, *, explicit_swarm_id: str | None) -> str:
        """校验调用者会话归属并解析有效 `swarm_id`。"""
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
        """校验回复发送者是原消息合法的收件 Bot 与目标会话。"""
        verify_reply_scope(
            original,
            from_bot_id=from_bot_id,
            from_session_id=from_session_id,
            expected_swarm_id=expected_swarm_id,
        )


__all__ = [
    "DEFAULT_HOT_WAIT_TIMEOUT_SECONDS",
    "DEFAULT_MAX_PENDING_WAITERS",
    "MailboxService",
]
