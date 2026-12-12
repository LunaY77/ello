# pyright: strict
"""Swarm 任务与原子 Fencing 写回领域仓储。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from enum import Enum
from typing import Any, cast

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
    SwarmDispatchStatus,
    SwarmTaskLifecycleStatus,
    SwarmTaskRow,
    WorkItemRow,
    WorktreeRow,
    generate_id,
)

from .errors import SwarmError, SwarmInvalidStateError

TERMINAL_SWARM_TASK_STATUSES: frozenset[str] = frozenset({"completed", "failed", "cancelled"})
NESTED_WORKER_MAX_DEPTH = 4
LEGAL_SWARM_TASK_TRANSITIONS: Mapping[SwarmTaskLifecycleStatus, frozenset[SwarmTaskLifecycleStatus]] = {
    "pending": frozenset({"ready", "running", "cancelled"}),
    "ready": frozenset({"running", "blocked", "cancelled"}),
    "running": frozenset({"awaiting_verification", "ready", "blocked", "completed", "failed", "cancelled"}),
    "awaiting_verification": frozenset({"completed", "ready", "failed", "cancelled"}),
    "blocked": frozenset({"ready", "running", "failed", "cancelled"}),
    "completed": frozenset(),
    "failed": frozenset(),
    "cancelled": frozenset(),
}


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
    """批量水合 Swarm 任务归属 Bot `name` 与 Worktree 分支的只读映射表（零 N+1）。"""

    session_bot_ids: dict[str, str]
    bot_names: dict[str, str]
    worktree_branches: dict[str, str | None]

    def resolve(self, row: SwarmTaskRow) -> tuple[str | None, str | None, str | None, str | None]:
        """解析单条任务的 `(origin_bot_id, origin_bot_name, assigned_bot_name, worktree_branch)`。"""
        origin_bot_id = row.origin_bot_id or self.session_bot_ids.get(row.coordinator_session_id)
        origin_bot_name = self.bot_names.get(origin_bot_id) if origin_bot_id is not None else None
        assigned_bot_name = self.bot_names.get(row.assigned_bot_id) if row.assigned_bot_id is not None else None
        worktree_branch = self.worktree_branches.get(row.worktree_id) if row.worktree_id is not None else None
        return origin_bot_id, origin_bot_name, assigned_bot_name, worktree_branch


@dataclass(frozen=True, slots=True)
class DagConvergenceReport:
    """Swarm DAG 收敛与卡死检测报告。"""

    swarm_id: str
    counts_by_status: dict[str, int]
    stalled: bool
    stalled_reason: str | None = None


@dataclass(frozen=True, slots=True)
class FencedTaskUpdateOutcome:
    """原子 Fencing 写回结果：`applied=False` 表示携带过期 `dispatch_id` 已被拒收并标为 `stale`。"""

    applied: bool
    task: SwarmTaskRow
    dispatch: SwarmDispatchRow | None
    active_dispatch_id: str | None
    promoted_task_ids: tuple[str, ...] = ()


class SwarmTaskRepository:
    """封装 `swarm_tasks` 与 `swarm_dispatches` 的原子创建、改派与 Fencing 校验写回。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def load_hydration_maps(self, rows: Sequence[SwarmTaskRow]) -> TaskHydrationMaps:
        """批量查询任务关联的 `origin_bot_id`、Bot `name` 与 Worktree `branch`（零 N+1）。"""
        if not rows:
            return TaskHydrationMaps(session_bot_ids={}, bot_names={}, worktree_branches={})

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
        bot_names: dict[str, str] = {}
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
                bot_res = await session.execute(select(BotRow.id, BotRow.name).where(BotRow.id.in_(bot_ids)))
                bot_names = {str(bid): str(name) for bid, name in bot_res.all()}
            if worktree_ids:
                wt_res = await session.execute(
                    select(WorktreeRow.id, WorktreeRow.branch).where(WorktreeRow.id.in_(worktree_ids))
                )
                worktree_branches = {str(wid): str(br) for wid, br in wt_res.all()}
        return TaskHydrationMaps(
            session_bot_ids=session_bot_ids,
            bot_names=bot_names,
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
        status: SwarmTaskLifecycleStatus | None = None,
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

    async def get_parent_depth_for_session(self, session_id: str) -> int:
        """反查指定会话作为子任务执行者时的最新 `SwarmTaskRow.depth`（顶层主控返回 0）。"""
        async with self.db.read_session() as session:
            row = (
                await session.execute(
                    select(SwarmTaskRow.depth)
                    .where(SwarmTaskRow.assigned_session_id == session_id)
                    .order_by(SwarmTaskRow.created_at.desc(), SwarmTaskRow.id.desc())
                    .limit(1)
                )
            ).scalar_one_or_none()
            return int(row) if row is not None else 0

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

    @staticmethod
    async def _coordinator_can_access_work_item(
        session: Any,
        *,
        item: WorkItemRow,
        coordinator_bot_id: str,
        swarm_id: str,
    ) -> bool:
        """在指定数据库会话内校验协调方是否具备该 `WorkItem` 的委派/写权限。"""
        if item.owner_bot_id == coordinator_bot_id or item.origin_bot_id == coordinator_bot_id:
            return True
        if item.parent_item_id is not None:
            parent = await session.get(WorkItemRow, item.parent_item_id)
            if parent is not None and (
                parent.owner_bot_id == coordinator_bot_id or parent.origin_bot_id == coordinator_bot_id
            ):
                return True
        if item.swarm_task_id is not None:
            linked_task = await session.get(SwarmTaskRow, item.swarm_task_id)
            if linked_task is not None and linked_task.swarm_id == swarm_id:
                return True
        reverse_match = (
            await session.execute(
                select(SwarmTaskRow.id)
                .where(SwarmTaskRow.work_item_id == item.id, SwarmTaskRow.swarm_id == swarm_id)
                .limit(1)
            )
        ).scalar_one_or_none()
        return reverse_match is not None

    async def check_work_item_access_for_coordinator(
        self,
        *,
        work_item_id: str,
        coordinator_bot_id: str,
        swarm_id: str,
    ) -> str:
        """检查目标 `WorkItem` 存在性与协调方写权限，返回 `'ok'` / `'not_found'` / `'forbidden'`。"""
        async with self.db.read_session() as session:
            item = await session.get(WorkItemRow, work_item_id)
            if item is None:
                return "not_found"
            allowed = await self._coordinator_can_access_work_item(
                session,
                item=item,
                coordinator_bot_id=coordinator_bot_id,
                swarm_id=swarm_id,
            )
            return "ok" if allowed else "forbidden"

    async def is_work_item_accessible_to_coordinator(
        self,
        *,
        work_item_id: str,
        coordinator_bot_id: str,
        swarm_id: str,
    ) -> bool:
        """校验目标 `WorkItem` 存在且协调方具备写作用域（本人负责/发起、父项负责/发起或同 Swarm）。"""
        return (
            await self.check_work_item_access_for_coordinator(
                work_item_id=work_item_id,
                coordinator_bot_id=coordinator_bot_id,
                swarm_id=swarm_id,
            )
            == "ok"
        )

    async def _assert_work_item_writable_in_uow(
        self,
        uow: UnitOfWork,
        *,
        swarm_id: str,
        work_item_id: str,
        origin_bot_id: str | None,
    ) -> WorkItemRow:
        """在写事务内校验工作项存在且协调方拥有委派/写权限。"""
        linked_item = await uow.session.get(WorkItemRow, work_item_id)
        if linked_item is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=work_item_id)
        if origin_bot_id is not None:
            allowed = await self._coordinator_can_access_work_item(
                uow.session,
                item=linked_item,
                coordinator_bot_id=origin_bot_id,
                swarm_id=swarm_id,
            )
            if not allowed:
                raise SwarmError(
                    "WORK_ITEM_SCOPE_FORBIDDEN",
                    f"Bot '{origin_bot_id}' is not authorized to bind work item '{work_item_id}'.",
                    http_status=403,
                    details={"item_id": work_item_id, "caller_bot_id": origin_bot_id},
                )
        return linked_item

    async def _sync_linked_work_item_in_uow(
        self,
        uow: UnitOfWork,
        *,
        swarm_id: str,
        work_item_id: str,
        task_id: str,
        assigned_bot_id: str,
        origin_bot_id: str | None,
        transfer_work_item_owner: bool,
        now: str,
    ) -> None:
        """在任务派发事务内二次校验写权限后，绑定 `swarm_task_id` 并对无子项工作项自动移交 `owner_bot_id`。"""
        linked_item = await self._assert_work_item_writable_in_uow(
            uow,
            swarm_id=swarm_id,
            work_item_id=work_item_id,
            origin_bot_id=origin_bot_id,
        )
        item_patch: dict[str, Any] = {}
        if linked_item.swarm_task_id is None:
            linked_item.swarm_task_id = task_id
            item_patch["swarm_task_id"] = task_id
        if (
            transfer_work_item_owner
            and assigned_bot_id != linked_item.owner_bot_id
            and await self._can_auto_transfer_work_item(
                uow,
                linked_item=linked_item,
                task_id=task_id,
                assigned_bot_id=assigned_bot_id,
            )
        ):
            if linked_item.origin_bot_id is None:
                linked_item.origin_bot_id = origin_bot_id or linked_item.owner_bot_id
            linked_item.owner_bot_id = assigned_bot_id
            item_patch["owner_bot_id"] = assigned_bot_id
        if not item_patch:
            return
        linked_item.updated_at = now
        item_scope: dict[str, Any] = {"bot_id": linked_item.owner_bot_id, "item_id": linked_item.id}
        if linked_item.project_id is not None:
            item_scope["project_id"] = linked_item.project_id
        if linked_item.session_id is not None:
            item_scope["session_id"] = linked_item.session_id
        uow.track(
            "work_item",
            "updated",
            linked_item.id,
            scope=item_scope,
            revision=linked_item.revision,
            patch={"status": linked_item.status, "title": linked_item.title, **item_patch},
        )

    async def _can_auto_transfer_work_item(
        self,
        uow: UnitOfWork,
        *,
        linked_item: WorkItemRow,
        task_id: str,
        assigned_bot_id: str,
    ) -> bool:
        """仅当工作项无下挂子项且未被其他 Bot 的 SwarmTask 独占绑定时允许自动移交归属。"""
        child_count = (
            await uow.session.execute(
                select(func.count()).select_from(WorkItemRow).where(WorkItemRow.parent_item_id == linked_item.id)
            )
        ).scalar_one()
        if int(child_count) > 0:
            return False
        other_bot_clauses: list[Any] = [SwarmTaskRow.work_item_id == linked_item.id]
        if linked_item.swarm_task_id is not None and linked_item.swarm_task_id != task_id:
            other_bot_clauses.append(SwarmTaskRow.id == linked_item.swarm_task_id)
        other_bot_task = (
            await uow.session.execute(
                select(SwarmTaskRow.id)
                .where(
                    or_(*other_bot_clauses),
                    SwarmTaskRow.id != task_id,
                    SwarmTaskRow.assigned_bot_id.is_not(None),
                    SwarmTaskRow.assigned_bot_id != assigned_bot_id,
                    SwarmTaskRow.status != "cancelled",
                )
                .limit(1)
            )
        ).scalar_one_or_none()
        return other_bot_task is None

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
        work_item_id: str | None = None,
        transfer_work_item_owner: bool = True,
        depends_on_task_ids: Sequence[str] = (),
        verification_policy_json: str | None = None,
        max_attempts: int = 3,
        depth: int = 1,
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
        dep_ids = [dep.strip() for dep in depends_on_task_ids if dep.strip()]
        async with self.db.uow() as uow:
            initial_status: SwarmTaskLifecycleStatus = "running"
            if dep_ids:
                dep_rows = (
                    await uow.session.execute(
                        select(SwarmTaskRow.id, SwarmTaskRow.status).where(SwarmTaskRow.id.in_(dep_ids))
                    )
                ).all()
                completed_deps = {str(rid) for rid, st in dep_rows if st == "completed"}
                if any(dep not in completed_deps for dep in dep_ids):
                    initial_status = "pending"

            task = SwarmTaskRow(
                id=tid,
                swarm_id=swarm_id,
                coordinator_session_id=coordinator_session_id,
                origin_bot_id=origin_bot_id,
                title=title,
                spec_json=_dumps_json(dict(spec) if spec is not None else {}),
                status=initial_status,
                active_dispatch_id=did,
                assigned_bot_id=assigned_bot_id,
                assigned_session_id=assigned_session_id,
                worktree_id=worktree_id,
                work_item_id=work_item_id,
                depends_on_task_ids_json=_dumps_json(dep_ids),
                verification_policy_json=verification_policy_json,
                failure_count=0,
                max_attempts=max(1, max_attempts),
                depth=max(1, depth),
                revision=1,
                created_at=now,
                updated_at=now,
            )
            if work_item_id is not None:
                # 事务内二次权限校验须在写入前执行，越权立即回滚整笔 UOW
                await self._assert_work_item_writable_in_uow(
                    uow,
                    swarm_id=swarm_id,
                    work_item_id=work_item_id,
                    origin_bot_id=origin_bot_id,
                )
            uow.session.add(task)
            await uow.session.flush()
            if work_item_id is not None:
                await self._sync_linked_work_item_in_uow(
                    uow,
                    swarm_id=swarm_id,
                    work_item_id=work_item_id,
                    task_id=tid,
                    assigned_bot_id=assigned_bot_id,
                    origin_bot_id=origin_bot_id,
                    transfer_work_item_owner=transfer_work_item_owner,
                    now=now,
                )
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
                patch={"status": initial_status, "active_dispatch_id": did, "title": title},
            )
            uow.track(
                "swarm_dispatch",
                "created",
                did,
                scope=scope,
                patch={"task_id": tid, "attempt": 1, "status": "running"},
            )
            return task, dispatch

    @staticmethod
    async def _sync_reassigned_work_item_in_uow(
        uow: UnitOfWork,
        *,
        task: SwarmTaskRow,
        old_assigned_bot_id: str | None,
        new_bot_id: str,
        now: str,
    ) -> None:
        """任务改派时，若一对一绑定了旧承接者的专属子工作项，同步移交 `owner_bot_id` 并广播。"""
        if task.work_item_id is None or old_assigned_bot_id is None or old_assigned_bot_id == new_bot_id:
            return
        linked_item = await uow.session.get(WorkItemRow, task.work_item_id)
        if (
            linked_item is None
            or linked_item.swarm_task_id != task.id
            or linked_item.owner_bot_id != old_assigned_bot_id
        ):
            return
        linked_item.owner_bot_id = new_bot_id
        linked_item.updated_at = now
        item_scope: dict[str, Any] = {"bot_id": new_bot_id, "item_id": linked_item.id}
        if linked_item.project_id is not None:
            item_scope["project_id"] = linked_item.project_id
        if linked_item.session_id is not None:
            item_scope["session_id"] = linked_item.session_id
        uow.track(
            "work_item",
            "updated",
            linked_item.id,
            scope=item_scope,
            revision=linked_item.revision,
            patch={
                "status": linked_item.status,
                "title": linked_item.title,
                "owner_bot_id": new_bot_id,
            },
        )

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

            old_assigned_bot_id = task.assigned_bot_id
            task.active_dispatch_id = did
            task.assigned_bot_id = new_bot_id
            task.assigned_session_id = new_session_id
            if not isinstance(worktree_id, UnsetType):
                task.worktree_id = worktree_id
            task.status = "running"
            task.revision += 1
            task.updated_at = now

            await self._sync_reassigned_work_item_in_uow(
                uow,
                task=task,
                old_assigned_bot_id=old_assigned_bot_id,
                new_bot_id=new_bot_id,
                now=now,
            )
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
        new_status: SwarmTaskLifecycleStatus,
        result: Mapping[str, Any] | None = None,
        handoff_payload_json: str | None = None,
        increment_failure_count: bool = False,
        dispatch_status_override: SwarmDispatchStatus | None = None,
        latest_receipt_id: str | None = None,
    ) -> FencedTaskUpdateOutcome:
        """在单个 `BEGIN IMMEDIATE` 事务内原子校验 `dispatch_id == active_dispatch_id` 与合法状态转移。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            task = await uow.session.get(SwarmTaskRow, task_id)
            if task is None:
                raise ResourceNotFoundError(entity="swarm_task", entity_id=task_id)

            dispatch = await uow.session.get(SwarmDispatchRow, dispatch_id)
            belongs_to_task = dispatch is not None and dispatch.task_id == task_id
            is_active = task.active_dispatch_id == dispatch_id and belongs_to_task and dispatch is not None

            if not is_active or dispatch is None or dispatch.status != "running":
                await self._reject_stale_dispatch(uow, task, dispatch, belongs_to_task=belongs_to_task, now=now)
                return FencedTaskUpdateOutcome(
                    applied=False,
                    task=task,
                    dispatch=dispatch if belongs_to_task else None,
                    active_dispatch_id=task.active_dispatch_id,
                )

            self._validate_and_apply_fenced_fields(
                task,
                dispatch,
                new_status=new_status,
                result=result,
                handoff_payload_json=handoff_payload_json,
                increment_failure_count=increment_failure_count,
                dispatch_status_override=dispatch_status_override,
                now=now,
            )

            if latest_receipt_id is not None and task.work_item_id is not None:
                work_item = await uow.session.get(WorkItemRow, task.work_item_id)
                if work_item is not None:
                    work_item.latest_receipt_id = latest_receipt_id
                    work_item.updated_at = now

            await uow.session.flush()

            promoted_ids: list[str] = []
            if new_status == "completed":
                promoted_ids = await self._promote_ready_tasks_in_uow(uow, task.swarm_id, now)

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
            if dispatch.status != "running":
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
                promoted_task_ids=tuple(promoted_ids),
            )

    @staticmethod
    def _validate_and_apply_fenced_fields(
        task: SwarmTaskRow,
        dispatch: SwarmDispatchRow,
        *,
        new_status: SwarmTaskLifecycleStatus,
        result: Mapping[str, Any] | None,
        handoff_payload_json: str | None,
        increment_failure_count: bool,
        dispatch_status_override: SwarmDispatchStatus | None,
        now: str,
    ) -> None:
        current_status = task.status
        if new_status != current_status:
            allowed = LEGAL_SWARM_TASK_TRANSITIONS.get(cast(SwarmTaskLifecycleStatus, current_status), frozenset())
            if new_status not in allowed:
                raise SwarmInvalidStateError(
                    f"Illegal SwarmTask transition '{current_status}' -> '{new_status}'.",
                    details={"task_id": task.id, "from_status": current_status, "to_status": new_status},
                )
        task.status = new_status
        if result is not None:
            task.result_json = _dumps_json(dict(result))
        if handoff_payload_json is not None:
            task.handoff_payload_json = handoff_payload_json
        if increment_failure_count:
            task.failure_count += 1
        task.revision += 1
        task.updated_at = now

        if dispatch_status_override is not None:
            dispatch.status = dispatch_status_override
            if dispatch_status_override != "running":
                dispatch.ended_at = now
        elif new_status in TERMINAL_SWARM_TASK_STATUSES:
            dispatch.status = new_status
            dispatch.ended_at = now

    @staticmethod
    async def _promote_ready_tasks_in_uow(uow: UnitOfWork, swarm_id: str, now: str) -> list[str]:
        """在同一事务内扫描同 Swarm 下 `pending` 任务，前置依赖全部 `completed` 时原子推进为 `ready`。"""
        all_rows = list(
            (await uow.session.execute(select(SwarmTaskRow).where(SwarmTaskRow.swarm_id == swarm_id))).scalars().all()
        )
        completed_ids = {r.id for r in all_rows if r.status == "completed"}
        promoted: list[str] = []
        for candidate in all_rows:
            if candidate.status != "pending":
                continue
            try:
                raw_deps: object = json.loads(candidate.depends_on_task_ids_json or "[]")
            except ValueError:
                raw_deps = []
            dep_ids = [str(d) for d in cast(list[object], raw_deps)] if isinstance(raw_deps, list) else []
            if all(dep in completed_ids for dep in dep_ids):
                candidate.status = "ready"
                candidate.revision += 1
                candidate.updated_at = now
                promoted.append(candidate.id)
                uow.track(
                    "swarm_task",
                    "updated",
                    candidate.id,
                    scope={
                        "swarm_id": swarm_id,
                        "bot_id": candidate.assigned_bot_id,
                        "session_id": candidate.assigned_session_id,
                    },
                    revision=candidate.revision,
                    patch={"status": "ready", "promoted_by_dag": True},
                )
        if promoted:
            await uow.session.flush()
        return promoted

    async def evaluate_dag_convergence(self, swarm_id: str) -> DagConvergenceReport:
        """评估 Swarm DAG 收敛状态；若无就绪/运行中任务但仍有挂起/阻塞任务则判定 `stalled`。"""
        rows = await self.list_by_swarm(swarm_id, limit=500)
        counts: dict[str, int] = {}
        for row in rows:
            counts[row.status] = counts.get(row.status, 0) + 1
        active_count = counts.get("ready", 0) + counts.get("running", 0) + counts.get("awaiting_verification", 0)
        waiting_count = counts.get("pending", 0) + counts.get("blocked", 0)
        stalled = active_count == 0 and waiting_count > 0
        reason: str | None = None
        if stalled:
            reason = (
                f"DAG stalled: ready=0, running=0, awaiting_verification=0, "
                f"but pending={counts.get('pending', 0)}, blocked={counts.get('blocked', 0)}."
            )
        return DagConvergenceReport(
            swarm_id=swarm_id,
            counts_by_status=counts,
            stalled=stalled,
            stalled_reason=reason,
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
    "LEGAL_SWARM_TASK_TRANSITIONS",
    "NESTED_WORKER_MAX_DEPTH",
    "TERMINAL_SWARM_TASK_STATUSES",
    "UNSET",
    "DagConvergenceReport",
    "FencedTaskUpdateOutcome",
    "SwarmTaskRepository",
    "Unset",
    "UnsetType",
]
