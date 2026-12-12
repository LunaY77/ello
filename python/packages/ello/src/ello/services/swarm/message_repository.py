# pyright: strict
"""Swarm 派发记录、Bot Mailbox 持久化与 Swarm 域内对等体目录仓储。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from typing import Any

from sqlalchemy import delete, func, or_, select
from sqlalchemy.exc import IntegrityError

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import (
    ID_PREFIX_BOT_MESSAGE,
    ID_PREFIX_SESSION,
    BotMessageKind,
    BotMessageRow,
    BotMessageStatus,
    BotRow,
    MailboxDeliveryRow,
    SessionRow,
    SwarmDispatchRow,
    SwarmDispatchStatus,
    SwarmTaskRow,
    WorktreeRow,
    generate_id,
)

TERMINAL_DISPATCH_STATUSES: frozenset[str] = frozenset({"completed", "failed", "stale", "cancelled"})


def _dumps_json(value: Any) -> str:
    """将 Python 对象序列化为紧凑 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


class SwarmDispatchRepository:
    """封装 `swarm_dispatches` 表的派发记录查询与 Run 绑定。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, dispatch_id: str) -> SwarmDispatchRow | None:
        """按主键查询派发记录。"""
        async with self.db.read_session() as session:
            return await session.get(SwarmDispatchRow, dispatch_id)

    async def list_by_task(self, task_id: str, *, limit: int = 50) -> list[SwarmDispatchRow]:
        """按任务查询历次派发尝试（最新在前）。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SwarmDispatchRow)
                .where(SwarmDispatchRow.task_id == task_id)
                .order_by(SwarmDispatchRow.attempt.desc(), SwarmDispatchRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_by_swarm(self, swarm_id: str, *, limit: int = 100) -> list[SwarmDispatchRow]:
        """按 `swarm_id` 查询派发记录列表。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SwarmDispatchRow)
                .join(SwarmTaskRow, SwarmTaskRow.id == SwarmDispatchRow.task_id)
                .where(SwarmTaskRow.swarm_id == swarm_id)
                .order_by(SwarmDispatchRow.started_at.desc(), SwarmDispatchRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_by_session(self, session_id: str, *, limit: int = 50) -> list[SwarmDispatchRow]:
        """按会话查询派发记录。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SwarmDispatchRow)
                .where(SwarmDispatchRow.session_id == session_id)
                .order_by(SwarmDispatchRow.started_at.desc(), SwarmDispatchRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def attach_run(self, dispatch_id: str, run_id: str) -> SwarmDispatchRow:
        """将实际调度的 `run_id` 绑定到指定派发记录。"""
        async with self.db.uow() as uow:
            row = await uow.session.get(SwarmDispatchRow, dispatch_id)
            if row is None:
                raise ResourceNotFoundError(entity="swarm_dispatch", entity_id=dispatch_id)
            row.run_id = run_id
            await uow.session.flush()
            return row

    async def mark_status(self, dispatch_id: str, *, status: SwarmDispatchStatus) -> SwarmDispatchRow:
        """更新派发记录状态（终态自动补齐 `ended_at`）。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(SwarmDispatchRow, dispatch_id)
            if row is None:
                raise ResourceNotFoundError(entity="swarm_dispatch", entity_id=dispatch_id)
            row.status = status
            if status in TERMINAL_DISPATCH_STATUSES and row.ended_at is None:
                row.ended_at = now
            await uow.session.flush()
            uow.track(
                "swarm_dispatch",
                "state_changed",
                row.id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                patch={"task_id": row.task_id, "status": status},
            )
            return row


class BotMessageRepository:
    """封装 `bot_messages` 表的持久化收发、按会话/Bot 收件箱查询与状态流转。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, message_id: str) -> BotMessageRow | None:
        """按主键查询 Bot 邮箱消息。"""
        async with self.db.read_session() as session:
            return await session.get(BotMessageRow, message_id)

    async def create(
        self,
        *,
        swarm_id: str,
        from_bot_id: str,
        to_bot_id: str,
        kind: BotMessageKind,
        payload: Mapping[str, Any],
        from_session_id: str | None = None,
        to_session_id: str | None = None,
        thread_id: str | None = None,
        reply_to_msg_id: str | None = None,
        dispatch_id: str | None = None,
        status: BotMessageStatus = "pending",
        traceparent: str | None = None,
        tracestate: str | None = None,
        hop_count: int = 0,
        dedupe_key: str | None = None,
        awaits_answer: bool = False,
        expires_at: str | None = None,
        message_id: str | None = None,
    ) -> BotMessageRow:
        """在写事务内持久化 Bot Mailbox 消息并登记增量变更。"""
        now = self.db.now()
        mid = message_id or generate_id(ID_PREFIX_BOT_MESSAGE)
        async with self.db.uow() as uow:
            row = BotMessageRow(
                id=mid,
                swarm_id=swarm_id,
                from_session_id=from_session_id,
                from_bot_id=from_bot_id,
                to_session_id=to_session_id,
                to_bot_id=to_bot_id,
                thread_id=thread_id,
                reply_to_msg_id=reply_to_msg_id,
                kind=kind,
                payload_json=_dumps_json(dict(payload)),
                status=status,
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
                hop_count=hop_count,
                dedupe_key=dedupe_key,
                awaits_answer=int(awaits_answer),
                expires_at=expires_at,
                created_at=now,
                delivered_at=now if status in ("delivered", "consumed") else None,
                consumed_at=now if status == "consumed" else None,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "bot_message",
                "created",
                mid,
                scope={"swarm_id": swarm_id, "bot_id": to_bot_id, "session_id": to_session_id},
                patch={"kind": kind, "status": status, "thread_id": thread_id},
            )
            return row

    async def create_reply_and_consume_original(
        self,
        *,
        original_message_id: str,
        from_bot_id: str,
        from_session_id: str | None,
        payload: Mapping[str, Any],
        dispatch_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        hop_count: int | None = None,
        dedupe_key: str | None = None,
        reply_message_id: str | None = None,
    ) -> tuple[BotMessageRow, BotMessageRow]:
        """在同一 `BEGIN IMMEDIATE` 事务中写入回复消息并将原问题标为 `consumed`。"""
        now = self.db.now()
        mid = reply_message_id or generate_id(ID_PREFIX_BOT_MESSAGE)
        async with self.db.uow() as uow:
            original = await uow.session.get(BotMessageRow, original_message_id)
            if original is None:
                raise ResourceNotFoundError(entity="bot_message", entity_id=original_message_id)

            if original.status != "consumed":
                original.status = "consumed"
                original.delivered_at = original.delivered_at or now
                original.consumed_at = now
                uow.track(
                    "bot_message",
                    "updated",
                    original.id,
                    scope={
                        "swarm_id": original.swarm_id,
                        "bot_id": original.to_bot_id,
                        "session_id": original.to_session_id,
                    },
                    patch={"status": "consumed"},
                )

            reply = BotMessageRow(
                id=mid,
                swarm_id=original.swarm_id,
                from_session_id=from_session_id,
                from_bot_id=from_bot_id,
                to_session_id=original.from_session_id,
                to_bot_id=original.from_bot_id,
                thread_id=original.thread_id,
                reply_to_msg_id=original.id,
                kind="reply",
                payload_json=_dumps_json(dict(payload)),
                status="pending",
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
                hop_count=hop_count if hop_count is not None else original.hop_count + 1,
                dedupe_key=dedupe_key,
                awaits_answer=0,
                created_at=now,
            )
            uow.session.add(reply)
            await uow.session.flush()
            uow.track(
                "bot_message",
                "created",
                mid,
                scope={"swarm_id": reply.swarm_id, "bot_id": reply.to_bot_id, "session_id": reply.to_session_id},
                patch={
                    "kind": "reply",
                    "status": "pending",
                    "reply_to_msg_id": original.id,
                    "thread_id": reply.thread_id,
                },
            )
            return reply, original

    async def find_by_dedupe_key(self, dedupe_key: str, *, active_only: bool = False) -> BotMessageRow | None:
        """按规范化去重键查找同轮已发出的重复邮箱消息；`active_only=True` 时仅匹配未消费消息。"""
        async with self.db.read_session() as session:
            stmt = select(BotMessageRow).where(BotMessageRow.dedupe_key == dedupe_key)
            if active_only:
                stmt = stmt.where(BotMessageRow.status.in_(("pending", "delivered")))
            stmt = stmt.order_by(BotMessageRow.created_at.desc()).limit(1)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def max_hop_count_in_thread(self, thread_id: str) -> int:
        """查询指定消息线程当前已记录的最大跨 Bot 跳数。"""
        async with self.db.read_session() as session:
            stmt = select(func.coalesce(func.max(BotMessageRow.hop_count), 0)).where(
                BotMessageRow.thread_id == thread_id
            )
            raw = (await session.execute(stmt)).scalar_one()
            return int(raw)

    async def count_replies_to(self, message_id: str) -> int:
        """统计针对指定原消息已落盘的回复数量（用于无 `thread_id` 时的重复回复跳数防绕过）。"""
        async with self.db.read_session() as session:
            stmt = select(func.count(BotMessageRow.id)).where(BotMessageRow.reply_to_msg_id == message_id)
            raw = (await session.execute(stmt)).scalar_one()
            return int(raw)

    async def claim_delivery(self, *, session_id: str, message_id: str, operation_id: str) -> bool:
        """在投递前原子占位 `mailbox_deliveries` 主键；若已投递返回 False，实现真正幂等去重。"""
        return await self.record_delivery(session_id=session_id, message_id=message_id, operation_id=operation_id)

    async def update_delivery_operation(self, *, session_id: str, message_id: str, operation_id: str) -> None:
        """在调度器成功受理后回填真实的 `run_id` / `queue_item_id` 操作标识。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(MailboxDeliveryRow, (session_id, message_id))
            if existing is not None:
                existing.operation_id = operation_id
                await uow.session.flush()

    async def release_delivery(self, *, session_id: str, message_id: str) -> None:
        """当调度器排水或投递异常未真正提交时撤销占位，确保后续可安全重投。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                delete(MailboxDeliveryRow).where(
                    MailboxDeliveryRow.session_id == session_id,
                    MailboxDeliveryRow.message_id == message_id,
                )
            )

    async def record_delivery(self, *, session_id: str, message_id: str, operation_id: str) -> bool:
        """幂等写入 `mailbox_deliveries` 投递账本，已存在返回 False。"""
        now = self.db.now()
        try:
            async with self.db.uow() as uow:
                existing = await uow.session.get(MailboxDeliveryRow, (session_id, message_id))
                if existing is not None:
                    return False
                uow.session.add(
                    MailboxDeliveryRow(
                        session_id=session_id,
                        message_id=message_id,
                        operation_id=operation_id,
                        delivered_at=now,
                    )
                )
                await uow.session.flush()
                return True
        except IntegrityError:
            return False

    async def list_inbox(
        self,
        *,
        to_session_id: str | None = None,
        to_bot_id: str | None = None,
        swarm_id: str | None = None,
        statuses: Sequence[BotMessageStatus] = ("pending", "delivered"),
        limit: int = 50,
    ) -> list[BotMessageRow]:
        """按目标会话/Bot 与 Swarm 作用域读取待处理收件箱消息（按创建时间升序）。"""
        async with self.db.read_session() as session:
            stmt = select(BotMessageRow)
            if statuses:
                stmt = stmt.where(BotMessageRow.status.in_(tuple(statuses)))
            if swarm_id is not None:
                stmt = stmt.where(BotMessageRow.swarm_id == swarm_id)
            if to_session_id is not None and to_bot_id is not None:
                stmt = stmt.where(
                    or_(
                        BotMessageRow.to_session_id == to_session_id,
                        (BotMessageRow.to_session_id.is_(None) & (BotMessageRow.to_bot_id == to_bot_id)),
                    )
                )
            elif to_session_id is not None:
                stmt = stmt.where(BotMessageRow.to_session_id == to_session_id)
            elif to_bot_id is not None:
                stmt = stmt.where(BotMessageRow.to_bot_id == to_bot_id)
            stmt = stmt.order_by(BotMessageRow.created_at.asc(), BotMessageRow.id.asc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def list_by_swarm(
        self,
        swarm_id: str,
        *,
        thread_id: str | None = None,
        kind: BotMessageKind | None = None,
        status: BotMessageStatus | None = None,
        limit: int = 100,
        offset: int = 0,
    ) -> list[BotMessageRow]:
        """按 `swarm_id` 分页查询邮箱消息历史（按创建时间倒序）。"""
        async with self.db.read_session() as session:
            stmt = select(BotMessageRow).where(BotMessageRow.swarm_id == swarm_id)
            if thread_id is not None:
                stmt = stmt.where(BotMessageRow.thread_id == thread_id)
            if kind is not None:
                stmt = stmt.where(BotMessageRow.kind == kind)
            if status is not None:
                stmt = stmt.where(BotMessageRow.status == status)
            stmt = stmt.order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc()).offset(offset).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def find_reply_for_message(self, reply_to_msg_id: str) -> BotMessageRow | None:
        """查询针对指定原消息的最新回复。"""
        async with self.db.read_session() as session:
            stmt = (
                select(BotMessageRow)
                .where(BotMessageRow.reply_to_msg_id == reply_to_msg_id)
                .order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def mark_delivered(self, message_ids: Sequence[str]) -> list[BotMessageRow]:
        """将指定消息批量推进为 `delivered`（幂等，跳过已 `consumed`/`expired` 消息）。"""
        return await self._bulk_transition(message_ids, target_status="delivered")

    async def mark_consumed(self, message_ids: Sequence[str]) -> list[BotMessageRow]:
        """将指定消息批量推进为 `consumed` 并记录 `consumed_at`。"""
        return await self._bulk_transition(message_ids, target_status="consumed")

    async def mark_expired(self, message_ids: Sequence[str]) -> list[BotMessageRow]:
        """将指定未消费消息标记为 `expired`。"""
        return await self._bulk_transition(message_ids, target_status="expired")

    async def _bulk_transition(
        self,
        message_ids: Sequence[str],
        *,
        target_status: BotMessageStatus,
    ) -> list[BotMessageRow]:
        """在单次事务内批量推进邮箱消息状态并登记变更事件。"""
        unique_ids = list(dict.fromkeys(mid for mid in message_ids if mid))
        if not unique_ids:
            return []
        now = self.db.now()
        updated: list[BotMessageRow] = []
        async with self.db.uow() as uow:
            stmt = select(BotMessageRow).where(BotMessageRow.id.in_(unique_ids))
            rows = list((await uow.session.execute(stmt)).scalars().all())
            for row in rows:
                if not self._can_transition(row.status, target_status):
                    continue
                row.status = target_status
                if target_status in ("delivered", "consumed") and row.delivered_at is None:
                    row.delivered_at = now
                if target_status == "consumed":
                    row.consumed_at = now
                uow.track(
                    "bot_message",
                    "updated",
                    row.id,
                    scope={"swarm_id": row.swarm_id, "bot_id": row.to_bot_id, "session_id": row.to_session_id},
                    patch={"status": target_status},
                )
                updated.append(row)
            if updated:
                await uow.session.flush()
        return updated

    @staticmethod
    def _can_transition(current: str, target: BotMessageStatus) -> bool:
        """校验邮箱消息状态转移是否允许推进。"""
        if target == "delivered":
            return current == "pending"
        if target == "consumed":
            return current != "consumed"
        if target == "expired":
            return current not in ("consumed", "expired")
        return False


class SwarmPeerDirectory:
    """为 Swarm 路由与邮箱封装对 Bot、Session 与 Worktree 表的最小内聚访问。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get_bot(self, bot_id: str) -> BotRow | None:
        """按主键查询 Bot。"""
        async with self.db.read_session() as session:
            return await session.get(BotRow, bot_id)

    async def get_bot_by_name(self, name: str) -> BotRow | None:
        """按全 Unicode 大小写不敏感唯一 `name` 查询 Bot。"""
        from ello.services.bots.errors import InvalidBotNameError
        from ello.services.bots.naming import normalize_bot_name_key

        try:
            name_key = normalize_bot_name_key(name)
        except InvalidBotNameError:
            return None
        async with self.db.read_session() as session:
            stmt = select(BotRow).where(BotRow.name_key == name_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def get_session(self, session_id: str) -> SessionRow | None:
        """按主键查询会话。"""
        async with self.db.read_session() as session:
            return await session.get(SessionRow, session_id)

    async def list_worktree_delegation_sessions(
        self,
        *,
        bot_id: str,
        worktree_id: str,
        limit: int = 20,
    ) -> list[SessionRow]:
        """查询同一工作树下指定 Bot 尚未归档的持久化 delegation 会话列表。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SessionRow)
                .where(
                    SessionRow.bot_id == bot_id,
                    SessionRow.worktree_id == worktree_id,
                    SessionRow.session_kind == "delegation",
                    SessionRow.ephemeral == 0,
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SessionRow.pinned.desc(), SessionRow.updated_at.desc(), SessionRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create_delegation_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        project_id: str | None,
        worktree_id: str | None,
        parent_session_id: str | None,
        parent_call_id: str,
        title: str,
    ) -> SessionRow:
        """为 Swarm 自动创建专属 `delegation` 子会话并登记变更事件。"""
        now = self.db.now()
        sid = generate_id(ID_PREFIX_SESSION)
        async with self.db.uow() as uow:
            row = SessionRow(
                id=sid,
                session_kind="delegation",
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                harness_id=harness_id,
                parent_session_id=parent_session_id,
                parent_call_id=parent_call_id,
                ephemeral=0,
                title=title,
                context_window=0,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "session",
                "created",
                sid,
                scope={"bot_id": bot_id, "project_id": project_id, "worktree_id": worktree_id, "session_id": sid},
                revision=1,
                patch={"session_kind": "delegation", "title": title},
            )
            return row

    async def get_worktree(self, worktree_id: str) -> WorktreeRow | None:
        """按主键查询 Worktree 记录。"""
        async with self.db.read_session() as session:
            return await session.get(WorktreeRow, worktree_id)


__all__ = [
    "TERMINAL_DISPATCH_STATUSES",
    "BotMessageRepository",
    "SwarmDispatchRepository",
    "SwarmPeerDirectory",
]
