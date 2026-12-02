# pyright: strict
"""Swarm 任务、派发 Fencing 账本与 SQLite 持久化 Bot Mailbox v2 数据访问仓储。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any

from sqlalchemy import func, or_, select

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotMessageRow, SessionRow, SwarmDispatchRow, SwarmTaskRow
from ello.db.v2_schema import (
    ID_PREFIX_BOT_MESSAGE,
    ID_PREFIX_SWARM_DISPATCH,
    ID_PREFIX_SWARM_TASK,
    BotMessageKind,
    BotMessageStatus,
    SwarmDispatchStatus,
    SwarmTaskStatus,
    generate_id,
)

from ._base import UNSET, Unset, UnsetType, dumps_json

TERMINAL_SWARM_TASK_STATUSES: frozenset[str] = frozenset({"completed", "failed", "cancelled"})
TERMINAL_DISPATCH_STATUSES: frozenset[str] = frozenset({"completed", "failed", "stale", "cancelled"})


@dataclass(frozen=True, slots=True)
class FencedTaskUpdateOutcome:
    """原子 Fencing 写回结果：`applied=False` 表示携带过期 `dispatch_id` 已被拒收并标为 `stale`。"""

    applied: bool
    task: SwarmTaskRow
    dispatch: SwarmDispatchRow | None
    active_dispatch_id: str | None


class SwarmTaskRepository:
    """封装 `swarm_tasks` 与 `swarm_dispatches` 的原子创建、改派与 Fencing 校验写回。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, task_id: str) -> SwarmTaskRow | None:
        """按主键查询 Swarm 任务。"""
        async with self.db.read_session() as session:
            return await session.get(SwarmTaskRow, task_id)

    async def list_by_swarm(
        self,
        swarm_id: str,
        *,
        status: SwarmTaskStatus | None = None,
        assigned_session_id: str | None = None,
        limit: int = 50,
        offset: int = 0,
    ) -> list[SwarmTaskRow]:
        """按 `swarm_id` 分页查询任务列表。"""
        async with self.db.read_session() as session:
            stmt = select(SwarmTaskRow).where(SwarmTaskRow.swarm_id == swarm_id)
            if status is not None:
                stmt = stmt.where(SwarmTaskRow.status == status)
            if assigned_session_id is not None:
                stmt = stmt.where(SwarmTaskRow.assigned_session_id == assigned_session_id)
            stmt = stmt.order_by(SwarmTaskRow.updated_at.desc(), SwarmTaskRow.id.desc()).offset(offset).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def list_by_coordinator(self, coordinator_session_id: str, *, limit: int = 50) -> list[SwarmTaskRow]:
        """按协调者会话查询其派发的任务列表。"""
        async with self.db.read_session() as session:
            stmt = (
                select(SwarmTaskRow)
                .where(SwarmTaskRow.coordinator_session_id == coordinator_session_id)
                .order_by(SwarmTaskRow.created_at.desc(), SwarmTaskRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def find_swarm_id_for_session(self, session_id: str) -> str | None:
        """解析某会话当前所属的 `swarm_id`（依次检查任务、派发记录、会话关联与邮箱消息）。"""
        async with self.db.read_session() as session:
            task_stmt = (
                select(SwarmTaskRow.swarm_id)
                .where(
                    or_(
                        SwarmTaskRow.coordinator_session_id == session_id,
                        SwarmTaskRow.assigned_session_id == session_id,
                    )
                )
                .order_by(SwarmTaskRow.updated_at.desc(), SwarmTaskRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(task_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            disp_stmt = (
                select(SwarmTaskRow.swarm_id)
                .join(SwarmDispatchRow, SwarmDispatchRow.task_id == SwarmTaskRow.id)
                .where(SwarmDispatchRow.session_id == session_id)
                .order_by(SwarmDispatchRow.started_at.desc(), SwarmDispatchRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(disp_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            msg_stmt = (
                select(BotMessageRow.swarm_id)
                .where(
                    or_(
                        BotMessageRow.from_session_id == session_id,
                        BotMessageRow.to_session_id == session_id,
                    )
                )
                .order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(msg_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            sess_row = await session.get(SessionRow, session_id)
            if sess_row is not None and sess_row.parent_call_id and sess_row.parent_call_id.startswith("swarm:"):
                parts = sess_row.parent_call_id.split(":", 2)
                if len(parts) >= 2 and parts[1]:
                    return parts[1]
            return None

    async def find_session_for_bot_in_swarm(self, swarm_id: str, bot_id: str) -> str | None:
        """在指定 `swarm_id` 作用域内查找目标 Bot 的活跃子会话 ID（绝不跨 Swarm 返回）。"""
        async with self.db.read_session() as session:
            task_stmt = (
                select(SwarmTaskRow.assigned_session_id)
                .join(SessionRow, SessionRow.id == SwarmTaskRow.assigned_session_id)
                .where(
                    SwarmTaskRow.swarm_id == swarm_id,
                    SwarmTaskRow.assigned_bot_id == bot_id,
                    SwarmTaskRow.assigned_session_id.is_not(None),
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SwarmTaskRow.updated_at.desc(), SwarmTaskRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(task_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            disp_stmt = (
                select(SwarmDispatchRow.session_id)
                .join(SwarmTaskRow, SwarmTaskRow.id == SwarmDispatchRow.task_id)
                .join(SessionRow, SessionRow.id == SwarmDispatchRow.session_id)
                .where(
                    SwarmTaskRow.swarm_id == swarm_id,
                    SwarmDispatchRow.bot_id == bot_id,
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SwarmDispatchRow.started_at.desc(), SwarmDispatchRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(disp_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            msg_to_stmt = (
                select(BotMessageRow.to_session_id)
                .join(SessionRow, SessionRow.id == BotMessageRow.to_session_id)
                .where(
                    BotMessageRow.swarm_id == swarm_id,
                    BotMessageRow.to_bot_id == bot_id,
                    BotMessageRow.to_session_id.is_not(None),
                    SessionRow.archived_at.is_(None),
                )
                .order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(msg_to_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            msg_from_stmt = (
                select(BotMessageRow.from_session_id)
                .join(SessionRow, SessionRow.id == BotMessageRow.from_session_id)
                .where(
                    BotMessageRow.swarm_id == swarm_id,
                    BotMessageRow.from_bot_id == bot_id,
                    BotMessageRow.from_session_id.is_not(None),
                    SessionRow.archived_at.is_(None),
                )
                .order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc())
                .limit(1)
            )
            found = (await session.execute(msg_from_stmt)).scalar_one_or_none()
            if found is not None:
                return found

            tagged_stmt = (
                select(SessionRow.id)
                .where(
                    SessionRow.bot_id == bot_id,
                    SessionRow.parent_call_id == f"swarm:{swarm_id}:{bot_id}",
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SessionRow.updated_at.desc(), SessionRow.id.desc())
                .limit(1)
            )
            return (await session.execute(tagged_stmt)).scalar_one_or_none()

    async def create_task_with_dispatch(
        self,
        *,
        swarm_id: str,
        coordinator_session_id: str,
        title: str,
        assigned_bot_id: str,
        assigned_session_id: str,
        spec: Mapping[str, Any] | None = None,
        worktree_id: str | None = None,
        run_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        task_id: str | None = None,
        dispatch_id: str | None = None,
    ) -> tuple[SwarmTaskRow, SwarmDispatchRow]:
        """在单个 `BEGIN IMMEDIATE` 事务中原子创建任务与首条 `attempt=1` 派发记录。"""
        now = self.db.now()
        tid = task_id or generate_id(ID_PREFIX_SWARM_TASK)
        did = dispatch_id or generate_id(ID_PREFIX_SWARM_DISPATCH)
        async with self.db.uow() as uow:
            task = SwarmTaskRow(
                id=tid,
                swarm_id=swarm_id,
                coordinator_session_id=coordinator_session_id,
                title=title,
                spec_json=dumps_json(dict(spec) if spec is not None else {}),
                status="running",
                active_dispatch_id=did,
                assigned_bot_id=assigned_bot_id,
                assigned_session_id=assigned_session_id,
                worktree_id=worktree_id,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(task)
            await uow.session.flush()

            dispatch = SwarmDispatchRow(
                id=did,
                task_id=tid,
                run_id=run_id,
                session_id=assigned_session_id,
                bot_id=assigned_bot_id,
                attempt=1,
                status="running",
                traceparent=traceparent,
                tracestate=tracestate,
                started_at=now,
            )
            uow.session.add(dispatch)
            await uow.session.flush()

            uow.track(
                "swarm_task",
                "created",
                tid,
                scope={
                    "swarm_id": swarm_id,
                    "bot_id": assigned_bot_id,
                    "session_id": assigned_session_id,
                },
                revision=1,
                patch={"status": "running", "active_dispatch_id": did, "title": title},
            )
            uow.track(
                "swarm_dispatch",
                "created",
                did,
                scope={
                    "swarm_id": swarm_id,
                    "bot_id": assigned_bot_id,
                    "session_id": assigned_session_id,
                },
                patch={"task_id": tid, "attempt": 1, "status": "running"},
            )
            return task, dispatch

    async def reassign_task(
        self,
        task_id: str,
        *,
        new_bot_id: str,
        new_session_id: str,
        worktree_id: str | Unset | None = UNSET,
        run_id: str | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        new_dispatch_id: str | None = None,
    ) -> tuple[SwarmTaskRow, SwarmDispatchRow, SwarmDispatchRow | None]:
        """在单个 `BEGIN IMMEDIATE` 事务中使旧 dispatch 失效、递增 attempt 并切换权威 `active_dispatch_id`。"""
        now = self.db.now()
        did = new_dispatch_id or generate_id(ID_PREFIX_SWARM_DISPATCH)
        async with self.db.uow() as uow:
            task = await uow.session.get(SwarmTaskRow, task_id)
            if task is None:
                raise ResourceNotFoundError(entity="swarm_task", entity_id=task_id)

            previous_dispatch: SwarmDispatchRow | None = None
            if task.active_dispatch_id is not None:
                previous_dispatch = await uow.session.get(SwarmDispatchRow, task.active_dispatch_id)
                if previous_dispatch is not None and previous_dispatch.status == "running":
                    previous_dispatch.status = "stale"
                    previous_dispatch.ended_at = now
                    uow.track(
                        "swarm_dispatch",
                        "state_changed",
                        previous_dispatch.id,
                        scope={
                            "swarm_id": task.swarm_id,
                            "bot_id": previous_dispatch.bot_id,
                            "session_id": previous_dispatch.session_id,
                        },
                        patch={"task_id": task.id, "status": "stale"},
                    )

            max_attempt = (
                await uow.session.execute(
                    select(func.coalesce(func.max(SwarmDispatchRow.attempt), 0)).where(
                        SwarmDispatchRow.task_id == task_id
                    )
                )
            ).scalar_one()
            next_attempt = int(max_attempt) + 1

            dispatch = SwarmDispatchRow(
                id=did,
                task_id=task_id,
                run_id=run_id,
                session_id=new_session_id,
                bot_id=new_bot_id,
                attempt=next_attempt,
                status="running",
                traceparent=traceparent,
                tracestate=tracestate,
                started_at=now,
            )
            uow.session.add(dispatch)

            task.active_dispatch_id = did
            task.assigned_bot_id = new_bot_id
            task.assigned_session_id = new_session_id
            if not isinstance(worktree_id, UnsetType):
                task.worktree_id = worktree_id
            task.status = "running"
            task.revision += 1
            task.updated_at = now
            await uow.session.flush()

            uow.track(
                "swarm_task",
                "updated",
                task.id,
                scope={
                    "swarm_id": task.swarm_id,
                    "bot_id": new_bot_id,
                    "session_id": new_session_id,
                },
                revision=task.revision,
                patch={
                    "status": "running",
                    "active_dispatch_id": did,
                    "assigned_bot_id": new_bot_id,
                    "assigned_session_id": new_session_id,
                },
            )
            uow.track(
                "swarm_dispatch",
                "created",
                did,
                scope={
                    "swarm_id": task.swarm_id,
                    "bot_id": new_bot_id,
                    "session_id": new_session_id,
                },
                patch={"task_id": task.id, "attempt": next_attempt, "status": "running"},
            )
            return task, dispatch, previous_dispatch

    async def fenced_update_task(
        self,
        task_id: str,
        *,
        dispatch_id: str,
        new_status: SwarmTaskStatus,
        result: Mapping[str, Any] | None = None,
    ) -> FencedTaskUpdateOutcome:
        """在单个 `BEGIN IMMEDIATE` 事务内原子校验 `dispatch_id == active_dispatch_id`。

        - 校验通过：原子更新 `swarm_tasks` 与对应 `swarm_dispatches` 状态；
        - 校验失败（过期或已失效 dispatch）：仅将原 `dispatch` 标为 `stale`，**绝不修改 `swarm_tasks`**，
          并返回 `applied=False` 由领域服务抛出 `StaleDispatchError`（HTTP 409 `STALE_DISPATCH`）。
        """
        now = self.db.now()
        async with self.db.uow() as uow:
            task = await uow.session.get(SwarmTaskRow, task_id)
            if task is None:
                raise ResourceNotFoundError(entity="swarm_task", entity_id=task_id)

            dispatch = await uow.session.get(SwarmDispatchRow, dispatch_id)
            belongs_to_task = dispatch is not None and dispatch.task_id == task_id
            is_active = task.active_dispatch_id == dispatch_id and belongs_to_task and dispatch is not None

            if not is_active or dispatch is None or dispatch.status != "running":
                if dispatch is not None and belongs_to_task and dispatch.status != "stale":
                    dispatch.status = "stale"
                    if dispatch.ended_at is None:
                        dispatch.ended_at = now
                    await uow.session.flush()
                    uow.track(
                        "swarm_dispatch",
                        "state_changed",
                        dispatch.id,
                        scope={
                            "swarm_id": task.swarm_id,
                            "bot_id": dispatch.bot_id,
                            "session_id": dispatch.session_id,
                        },
                        patch={"task_id": task.id, "status": "stale"},
                    )
                return FencedTaskUpdateOutcome(
                    applied=False,
                    task=task,
                    dispatch=dispatch if belongs_to_task else None,
                    active_dispatch_id=task.active_dispatch_id,
                )

            task.status = new_status
            if result is not None:
                task.result_json = dumps_json(dict(result))
            task.revision += 1
            task.updated_at = now

            if new_status in ("completed", "failed", "cancelled"):
                dispatch.status = new_status
                dispatch.ended_at = now

            await uow.session.flush()
            uow.track(
                "swarm_task",
                "updated",
                task.id,
                scope={
                    "swarm_id": task.swarm_id,
                    "bot_id": task.assigned_bot_id,
                    "session_id": task.assigned_session_id,
                },
                revision=task.revision,
                patch={"status": new_status, "active_dispatch_id": task.active_dispatch_id},
            )
            if new_status in ("completed", "failed", "cancelled"):
                uow.track(
                    "swarm_dispatch",
                    "state_changed",
                    dispatch.id,
                    scope={
                        "swarm_id": task.swarm_id,
                        "bot_id": dispatch.bot_id,
                        "session_id": dispatch.session_id,
                    },
                    patch={"task_id": task.id, "status": dispatch.status},
                )
            return FencedTaskUpdateOutcome(
                applied=True,
                task=task,
                dispatch=dispatch,
                active_dispatch_id=task.active_dispatch_id,
            )


class SwarmDispatchRepository:
    """封装 `swarm_dispatches` 表的派发记录查询与 Run 绑定。"""

    def __init__(self, db: V2Database) -> None:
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

    def __init__(self, db: V2Database) -> None:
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
                payload_json=dumps_json(dict(payload)),
                status=status,
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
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
                scope={
                    "swarm_id": swarm_id,
                    "bot_id": to_bot_id,
                    "session_id": to_session_id,
                },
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
                payload_json=dumps_json(dict(payload)),
                status="pending",
                dispatch_id=dispatch_id,
                traceparent=traceparent,
                tracestate=tracestate,
                created_at=now,
            )
            uow.session.add(reply)
            await uow.session.flush()
            uow.track(
                "bot_message",
                "created",
                mid,
                scope={
                    "swarm_id": reply.swarm_id,
                    "bot_id": reply.to_bot_id,
                    "session_id": reply.to_session_id,
                },
                patch={
                    "kind": "reply",
                    "status": "pending",
                    "reply_to_msg_id": original.id,
                    "thread_id": reply.thread_id,
                },
            )
            return reply, original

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
        unique_ids = list(dict.fromkeys(mid for mid in message_ids if mid))
        if not unique_ids:
            return []
        now = self.db.now()
        updated: list[BotMessageRow] = []
        async with self.db.uow() as uow:
            stmt = select(BotMessageRow).where(BotMessageRow.id.in_(unique_ids))
            rows = list((await uow.session.execute(stmt)).scalars().all())
            for row in rows:
                if target_status == "delivered" and row.status != "pending":
                    continue
                if target_status == "consumed" and row.status == "consumed":
                    continue
                if target_status == "expired" and row.status in ("consumed", "expired"):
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
                    scope={
                        "swarm_id": row.swarm_id,
                        "bot_id": row.to_bot_id,
                        "session_id": row.to_session_id,
                    },
                    patch={"status": target_status},
                )
                updated.append(row)
            if updated:
                await uow.session.flush()
        return updated


__all__ = [
    "TERMINAL_DISPATCH_STATUSES",
    "TERMINAL_SWARM_TASK_STATUSES",
    "BotMessageRepository",
    "FencedTaskUpdateOutcome",
    "SwarmDispatchRepository",
    "SwarmTaskRepository",
]
