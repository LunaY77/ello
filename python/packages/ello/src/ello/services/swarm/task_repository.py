# pyright: strict
"""Swarm 任务与原子 Fencing 写回领域仓储。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from enum import Enum
from typing import Any

from sqlalchemy import func, or_, select

from ello.core.database import Database, UnitOfWork
from ello.core.errors import ResourceNotFoundError
from ello.models import (
    ID_PREFIX_SWARM_DISPATCH,
    ID_PREFIX_SWARM_TASK,
    BotMessageRow,
    BotRow,
    SessionRow,
    SwarmDispatchRow,
    SwarmTaskRow,
    SwarmTaskStatus,
    WorktreeRow,
    generate_id,
)

TERMINAL_SWARM_TASK_STATUSES: frozenset[str] = frozenset({"completed", "failed", "cancelled"})


class UnsetType(Enum):
    """区分可选参数未传入与显式置空 `None` 的哨兵枚举。"""

    UNSET = "UNSET"


UNSET = UnsetType.UNSET
type Unset = UnsetType


def _dumps_json(value: Any) -> str:
    """将 Python 结构序列化为紧凑 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


@dataclass(frozen=True, slots=True)
class TaskHydrationMaps:
    """批量水合 Swarm 任务归属 Bot handle 与 Worktree 分支的只读映射表（零 N+1）。"""

    session_bot_ids: dict[str, str]
    bot_handles: dict[str, str]
    worktree_branches: dict[str, str | None]

    def resolve(self, row: SwarmTaskRow) -> tuple[str | None, str | None, str | None, str | None]:
        """解析单条任务的 `(origin_bot_id, origin_bot_handle, assigned_bot_handle, worktree_branch)`。"""
        origin_bot_id = row.origin_bot_id or self.session_bot_ids.get(row.coordinator_session_id)
        origin_bot_handle = self.bot_handles.get(origin_bot_id) if origin_bot_id is not None else None
        assigned_bot_handle = self.bot_handles.get(row.assigned_bot_id) if row.assigned_bot_id is not None else None
        worktree_branch = self.worktree_branches.get(row.worktree_id) if row.worktree_id is not None else None
        return origin_bot_id, origin_bot_handle, assigned_bot_handle, worktree_branch


@dataclass(frozen=True, slots=True)
class FencedTaskUpdateOutcome:
    """原子 Fencing 写回结果：`applied=False` 表示携带过期 `dispatch_id` 已被拒收并标为 `stale`。"""

    applied: bool
    task: SwarmTaskRow
    dispatch: SwarmDispatchRow | None
    active_dispatch_id: str | None


class SwarmTaskRepository:
    """封装 `swarm_tasks` 与 `swarm_dispatches` 的原子创建、改派与 Fencing 校验写回。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def load_hydration_maps(self, rows: Sequence[SwarmTaskRow]) -> TaskHydrationMaps:
        """批量查询任务关联的 `origin_bot_id`、Bot `handle` 与 Worktree `branch`（零 N+1）。"""
        if not rows:
            return TaskHydrationMaps(session_bot_ids={}, bot_handles={}, worktree_branches={})

        missing_origin_sids = {r.coordinator_session_id for r in rows if r.origin_bot_id is None}
        bot_ids: set[str] = set()
        worktree_ids: set[str] = set()
        for row in rows:
            if row.origin_bot_id is not None:
                bot_ids.add(row.origin_bot_id)
            if row.assigned_bot_id is not None:
                bot_ids.add(row.assigned_bot_id)
            if row.worktree_id is not None:
                worktree_ids.add(row.worktree_id)

        session_bot_ids: dict[str, str] = {}
        bot_handles: dict[str, str] = {}
        worktree_branches: dict[str, str | None] = {}
        async with self.db.read_session() as session:
            if missing_origin_sids:
                sess_res = await session.execute(
                    select(SessionRow.id, SessionRow.bot_id).where(SessionRow.id.in_(missing_origin_sids))
                )
                for sid, bid in sess_res.all():
                    session_bot_ids[str(sid)] = str(bid)
                    bot_ids.add(str(bid))
            if bot_ids:
                bot_res = await session.execute(select(BotRow.id, BotRow.handle).where(BotRow.id.in_(bot_ids)))
                bot_handles = {str(bid): str(handle) for bid, handle in bot_res.all()}
            if worktree_ids:
                wt_res = await session.execute(
                    select(WorktreeRow.id, WorktreeRow.branch).where(WorktreeRow.id.in_(worktree_ids))
                )
                worktree_branches = {str(wid): str(br) for wid, br in wt_res.all()}
        return TaskHydrationMaps(
            session_bot_ids=session_bot_ids,
            bot_handles=bot_handles,
            worktree_branches=worktree_branches,
        )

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
        """解析某会话当前所属的 `swarm_id`（依次检查任务、派发记录、邮箱消息与会话关联）。"""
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
            if sess_row is None or not sess_row.parent_call_id or not sess_row.parent_call_id.startswith("swarm:"):
                return None
            parts = sess_row.parent_call_id.split(":", 2)
            return parts[1] if len(parts) >= 2 and parts[1] else None

    async def find_session_for_bot_in_swarm(self, swarm_id: str, bot_id: str) -> str | None:
        """在指定 `swarm_id` 作用域内查找目标 Bot 的活跃子会话 ID（绝不跨 Swarm 返回）。"""
        async with self.db.read_session() as session:
            queries = (
                select(SwarmTaskRow.assigned_session_id)
                .join(SessionRow, SessionRow.id == SwarmTaskRow.assigned_session_id)
                .where(
                    SwarmTaskRow.swarm_id == swarm_id,
                    SwarmTaskRow.assigned_bot_id == bot_id,
                    SwarmTaskRow.assigned_session_id.is_not(None),
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SwarmTaskRow.updated_at.desc(), SwarmTaskRow.id.desc())
                .limit(1),
                select(SwarmDispatchRow.session_id)
                .join(SwarmTaskRow, SwarmTaskRow.id == SwarmDispatchRow.task_id)
                .join(SessionRow, SessionRow.id == SwarmDispatchRow.session_id)
                .where(
                    SwarmTaskRow.swarm_id == swarm_id,
                    SwarmDispatchRow.bot_id == bot_id,
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SwarmDispatchRow.started_at.desc(), SwarmDispatchRow.id.desc())
                .limit(1),
                select(BotMessageRow.to_session_id)
                .join(SessionRow, SessionRow.id == BotMessageRow.to_session_id)
                .where(
                    BotMessageRow.swarm_id == swarm_id,
                    BotMessageRow.to_bot_id == bot_id,
                    BotMessageRow.to_session_id.is_not(None),
                    SessionRow.archived_at.is_(None),
                )
                .order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc())
                .limit(1),
                select(BotMessageRow.from_session_id)
                .join(SessionRow, SessionRow.id == BotMessageRow.from_session_id)
                .where(
                    BotMessageRow.swarm_id == swarm_id,
                    BotMessageRow.from_bot_id == bot_id,
                    BotMessageRow.from_session_id.is_not(None),
                    SessionRow.archived_at.is_(None),
                )
                .order_by(BotMessageRow.created_at.desc(), BotMessageRow.id.desc())
                .limit(1),
                select(SessionRow.id)
                .where(
                    SessionRow.bot_id == bot_id,
                    SessionRow.parent_call_id == f"swarm:{swarm_id}:{bot_id}",
                    SessionRow.archived_at.is_(None),
                )
                .order_by(SessionRow.updated_at.desc(), SessionRow.id.desc())
                .limit(1),
            )
            for stmt in queries:
                found = (await session.execute(stmt)).scalar_one_or_none()
                if found is not None:
                    return found
            return None

    async def create_task_with_dispatch(
        self,
        *,
        swarm_id: str,
        coordinator_session_id: str,
        title: str,
        assigned_bot_id: str,
        assigned_session_id: str,
        origin_bot_id: str | None = None,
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
                origin_bot_id=origin_bot_id,
                title=title,
                spec_json=_dumps_json(dict(spec) if spec is not None else {}),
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

            scope = {"swarm_id": swarm_id, "bot_id": assigned_bot_id, "session_id": assigned_session_id}
            uow.track(
                "swarm_task",
                "created",
                tid,
                scope=scope,
                revision=1,
                patch={"status": "running", "active_dispatch_id": did, "title": title},
            )
            uow.track(
                "swarm_dispatch",
                "created",
                did,
                scope=scope,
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
        # Fencing 原子性不变量：旧派发标 stale、attempt 递增与 active_dispatch_id 切换
        # 必须在同一个 BEGIN IMMEDIATE 写事务内完成；若拆分事务，旧 Worker 可能在切换间隙
        # 完成结果写回并覆盖新派发，造成脑裂。
        async with self.db.uow() as uow:
            task = await uow.session.get(SwarmTaskRow, task_id)
            if task is None:
                raise ResourceNotFoundError(entity="swarm_task", entity_id=task_id)

            previous_dispatch = await self._mark_previous_dispatch_stale(uow, task, now)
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

            scope = {"swarm_id": task.swarm_id, "bot_id": new_bot_id, "session_id": new_session_id}
            uow.track(
                "swarm_task",
                "updated",
                task.id,
                scope=scope,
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
                scope=scope,
                patch={"task_id": task.id, "attempt": next_attempt, "status": "running"},
            )
            return task, dispatch, previous_dispatch

    @staticmethod
    async def _mark_previous_dispatch_stale(
        uow: UnitOfWork,
        task: SwarmTaskRow,
        now: str,
    ) -> SwarmDispatchRow | None:
        """若任务存在运行中的上一代派发，将其标记为 `stale` 并记录变更。"""
        if task.active_dispatch_id is None:
            return None
        prev = await uow.session.get(SwarmDispatchRow, task.active_dispatch_id)
        if prev is None or prev.status != "running":
            return prev
        prev.status = "stale"
        prev.ended_at = now
        uow.track(
            "swarm_dispatch",
            "state_changed",
            prev.id,
            scope={"swarm_id": task.swarm_id, "bot_id": prev.bot_id, "session_id": prev.session_id},
            patch={"task_id": task.id, "status": "stale"},
        )
        return prev

    async def fenced_update_task(
        self,
        task_id: str,
        *,
        dispatch_id: str,
        new_status: SwarmTaskStatus,
        result: Mapping[str, Any] | None = None,
    ) -> FencedTaskUpdateOutcome:
        """在单个 `BEGIN IMMEDIATE` 事务内原子校验 `dispatch_id == active_dispatch_id`。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            task = await uow.session.get(SwarmTaskRow, task_id)
            if task is None:
                raise ResourceNotFoundError(entity="swarm_task", entity_id=task_id)

            # 唯一写回判据：dispatch_id 必须等于任务当前权威 active_dispatch_id 且派发仍在 running；
            # 在 BEGIN IMMEDIATE 写锁内执行，彻底序列化 Worker 回报与协调者改派，杜绝 TOCTOU 脏写。
            dispatch = await uow.session.get(SwarmDispatchRow, dispatch_id)
            belongs_to_task = dispatch is not None and dispatch.task_id == task_id
            is_active = task.active_dispatch_id == dispatch_id and belongs_to_task and dispatch is not None

            if not is_active or dispatch is None or dispatch.status != "running":
                # 拒收分支严禁修改 task 主行（包括 status/result_json/revision），
                # 仅把过期 dispatch 记为 stale 留痕，保护现任活跃派发与既有终态结果。
                await self._reject_stale_dispatch(uow, task, dispatch, belongs_to_task=belongs_to_task, now=now)
                return FencedTaskUpdateOutcome(
                    applied=False,
                    task=task,
                    dispatch=dispatch if belongs_to_task else None,
                    active_dispatch_id=task.active_dispatch_id,
                )

            task.status = new_status
            if result is not None:
                task.result_json = _dumps_json(dict(result))
            task.revision += 1
            task.updated_at = now

            if new_status in TERMINAL_SWARM_TASK_STATUSES:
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
            if new_status in TERMINAL_SWARM_TASK_STATUSES:
                uow.track(
                    "swarm_dispatch",
                    "state_changed",
                    dispatch.id,
                    scope={"swarm_id": task.swarm_id, "bot_id": dispatch.bot_id, "session_id": dispatch.session_id},
                    patch={"task_id": task.id, "status": dispatch.status},
                )
            return FencedTaskUpdateOutcome(
                applied=True,
                task=task,
                dispatch=dispatch,
                active_dispatch_id=task.active_dispatch_id,
            )

    @staticmethod
    async def _reject_stale_dispatch(
        uow: UnitOfWork,
        task: SwarmTaskRow,
        dispatch: SwarmDispatchRow | None,
        *,
        belongs_to_task: bool,
        now: str,
    ) -> None:
        """拒收过期 dispatch 时仅将原 dispatch 标记为 `stale`，不触碰任务主记录。"""
        if dispatch is None or not belongs_to_task or dispatch.status == "stale":
            return
        dispatch.status = "stale"
        if dispatch.ended_at is None:
            dispatch.ended_at = now
        await uow.session.flush()
        uow.track(
            "swarm_dispatch",
            "state_changed",
            dispatch.id,
            scope={"swarm_id": task.swarm_id, "bot_id": dispatch.bot_id, "session_id": dispatch.session_id},
            patch={"task_id": task.id, "status": "stale"},
        )


__all__ = [
    "TERMINAL_SWARM_TASK_STATUSES",
    "UNSET",
    "FencedTaskUpdateOutcome",
    "SwarmTaskRepository",
    "Unset",
    "UnsetType",
]
