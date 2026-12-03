# pyright: strict
"""Workflows 与 `workflow_runs` 领域仓储：CRUD、游标分页、调度扫描与关联引用查询。"""

from __future__ import annotations

from enum import Enum
from typing import Any, Literal

from pydantic import JsonValue
from sqlalchemy import and_, delete, or_, select, update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models import (
    ID_PREFIX_SESSION,
    ID_PREFIX_WORKFLOW,
    BotRow,
    ConnectorRow,
    ProjectRow,
    RunRow,
    SessionRow,
    WorkflowDeliveryPolicy,
    WorkflowLastStatus,
    WorkflowOverlapPolicy,
    WorkflowRow,
    WorkflowTriggerKind,
    WorktreeRow,
    generate_id,
)

from .run_repository import WorkflowRunRepository


class UnsetType(Enum):
    """区分字段未传入与显式置空 `None` 的哨兵枚举。"""

    UNSET = "UNSET"


UNSET = UnsetType.UNSET
type Unset = UnsetType


def _rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy 执行结果的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


class WorkflowRepository:
    """封装 `workflows` 表的 CRUD、分页、到期扫描、运行态字段更新与关联引用读取。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, workflow_id: str) -> WorkflowRow | None:
        """按主键查询 Workflow。"""
        async with self.db.read_session() as session:
            return await session.get(WorkflowRow, workflow_id)

    async def list(
        self,
        *,
        bot_id: str | None = None,
        enabled_only: bool = False,
        limit: int = 50,
    ) -> list[WorkflowRow]:
        """列举 Workflow 定义。"""
        rows, _ = await self.list_page(bot_id=bot_id, enabled_only=enabled_only, limit=limit)
        return rows

    async def list_page(
        self,
        *,
        bot_id: str | None = None,
        enabled_only: bool = False,
        trigger_kind: WorkflowTriggerKind | None = None,
        cursor: tuple[str, str] | None = None,
        limit: int = 50,
    ) -> tuple[list[WorkflowRow], bool]:
        """按 `(updated_at DESC, id DESC)` 键集游标分页列举 Workflow，返回 `(page_rows, has_more)`。"""
        clamped = max(1, min(limit, 200))
        async with self.db.read_session() as session:
            stmt = select(WorkflowRow)
            if bot_id is not None:
                stmt = stmt.where(WorkflowRow.bot_id == bot_id)
            if enabled_only:
                stmt = stmt.where(WorkflowRow.enabled == 1)
            if trigger_kind is not None:
                stmt = stmt.where(WorkflowRow.trigger_kind == trigger_kind)
            if cursor is not None:
                cur_ts, cur_id = cursor
                stmt = stmt.where(
                    or_(
                        WorkflowRow.updated_at < cur_ts,
                        and_(WorkflowRow.updated_at == cur_ts, WorkflowRow.id < cur_id),
                    )
                )
            stmt = stmt.order_by(WorkflowRow.updated_at.desc(), WorkflowRow.id.desc()).limit(clamped + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        return rows[:clamped], len(rows) > clamped

    async def list_due(self, *, now: str | None = None, limit: int = 50) -> list[WorkflowRow]:
        """查询已到触发时刻且处于启用状态的 Workflow。"""
        cutoff = now or self.db.now()
        async with self.db.read_session() as session:
            stmt = (
                select(WorkflowRow)
                .where(
                    WorkflowRow.enabled == 1,
                    WorkflowRow.next_fire_at.is_not(None),
                    WorkflowRow.next_fire_at <= cutoff,
                )
                .order_by(WorkflowRow.next_fire_at.asc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_enabled_event_workflows(self) -> list[WorkflowRow]:
        """查询所有已启用的事件触发型工作流（按创建时间升序）。"""
        async with self.db.read_session() as session:
            stmt = (
                select(WorkflowRow)
                .where(WorkflowRow.enabled == 1, WorkflowRow.trigger_kind == "event")
                .order_by(WorkflowRow.created_at.asc(), WorkflowRow.id.asc())
            )
            return list((await session.execute(stmt)).scalars().all())

    async def earliest_next_fire_at(self) -> str | None:
        """查询当前最早的下一次触发时间戳。"""
        async with self.db.read_session() as session:
            stmt = (
                select(WorkflowRow.next_fire_at)
                .where(WorkflowRow.enabled == 1, WorkflowRow.next_fire_at.is_not(None))
                .order_by(WorkflowRow.next_fire_at.asc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def create(
        self,
        *,
        name: str,
        bot_id: str,
        trigger_kind: WorkflowTriggerKind,
        prompt: str,
        workflow_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        schedule_expr: str | None = None,
        timezone: str = "UTC",
        overlap_policy: WorkflowOverlapPolicy = "skip",
        precheck_cmd: str | None = None,
        precheck_timeout_s: int = 15,
        delivery_policy: WorkflowDeliveryPolicy = "on_non_empty",
        target_connector_id: str | None = None,
        target_peer_id: str | None = None,
        enabled: bool = True,
        next_fire_at: str | None = None,
    ) -> WorkflowRow:
        """创建 Workflow 并登记增量变更。"""
        now = self.db.now()
        wid = workflow_id or generate_id(ID_PREFIX_WORKFLOW)
        async with self.db.uow() as uow:
            row = WorkflowRow(
                id=wid,
                name=name,
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                trigger_kind=trigger_kind,
                schedule_expr=schedule_expr,
                timezone=timezone,
                overlap_policy=overlap_policy,
                precheck_cmd=precheck_cmd,
                precheck_timeout_s=precheck_timeout_s,
                prompt=prompt,
                delivery_policy=delivery_policy,
                target_connector_id=target_connector_id,
                target_peer_id=target_peer_id,
                enabled=int(enabled),
                next_fire_at=next_fire_at,
                last_status="idle",
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("workflow", "created", wid, scope={"bot_id": bot_id}, revision=1, patch={"name": name})
            return row

    async def update(
        self,
        workflow_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        project_id: str | Unset | None = UNSET,
        worktree_id: str | Unset | None = UNSET,
        trigger_kind: WorkflowTriggerKind | Unset = UNSET,
        schedule_expr: str | Unset | None = UNSET,
        timezone: str | Unset = UNSET,
        overlap_policy: WorkflowOverlapPolicy | Unset = UNSET,
        precheck_cmd: str | Unset | None = UNSET,
        precheck_timeout_s: int | Unset = UNSET,
        prompt: str | Unset = UNSET,
        delivery_policy: WorkflowDeliveryPolicy | Unset = UNSET,
        target_connector_id: str | Unset | None = UNSET,
        target_peer_id: str | Unset | None = UNSET,
        enabled: bool | Unset = UNSET,
        next_fire_at: str | Unset | None = UNSET,
        last_run_id: str | Unset | None = UNSET,
        last_status: WorkflowLastStatus | Unset = UNSET,
    ) -> WorkflowRow:
        """按乐观锁 `expected_revision` 更新 Workflow 配置或触发状态。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        for key, val in (
            ("name", name),
            ("project_id", project_id),
            ("worktree_id", worktree_id),
            ("trigger_kind", trigger_kind),
            ("schedule_expr", schedule_expr),
            ("timezone", timezone),
            ("overlap_policy", overlap_policy),
            ("precheck_cmd", precheck_cmd),
            ("precheck_timeout_s", precheck_timeout_s),
            ("prompt", prompt),
            ("delivery_policy", delivery_policy),
            ("target_connector_id", target_connector_id),
            ("target_peer_id", target_peer_id),
            ("next_fire_at", next_fire_at),
            ("last_run_id", last_run_id),
            ("last_status", last_status),
        ):
            if not isinstance(val, UnsetType):
                values[key] = val
                patch[key] = val
        if not isinstance(enabled, UnsetType):
            values["enabled"] = int(enabled)
            patch["enabled"] = enabled

        next_revision = expected_revision + 1
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                update(WorkflowRow)
                .where(WorkflowRow.id == workflow_id, WorkflowRow.revision == expected_revision)
                .values(**values, revision=next_revision)
            )
            if _rowcount_of(result) == 0:
                current_rev = (
                    await uow.session.execute(select(WorkflowRow.revision).where(WorkflowRow.id == workflow_id))
                ).scalar_one_or_none()
                if current_rev is None:
                    raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
                raise RevisionConflictError(
                    entity="workflow",
                    entity_id=workflow_id,
                    expected_revision=expected_revision,
                    current_revision=int(current_rev),
                )
            row = await uow.session.get(WorkflowRow, workflow_id, populate_existing=True)
            if row is None:
                raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
            uow.track(
                "workflow", "updated", workflow_id, scope={"bot_id": row.bot_id}, revision=row.revision, patch=patch
            )
            return row

    async def update_runtime_fields(
        self,
        workflow_id: str,
        *,
        bot_id: str,
        last_run_id: str | None = None,
        last_status: WorkflowLastStatus | None = None,
        next_fire_at: str | Literal["__UNSET__"] | None = "__UNSET__",
    ) -> dict[str, JsonValue]:
        """更新运行态衍生字段（不推进配置乐观锁版本号）并返回变更 patch。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, JsonValue] = {}
        if last_run_id is not None:
            values["last_run_id"] = last_run_id
            patch["last_run_id"] = last_run_id
        if last_status is not None:
            values["last_status"] = last_status
            patch["last_status"] = last_status
        if next_fire_at != "__UNSET__":
            values["next_fire_at"] = next_fire_at
            patch["next_fire_at"] = next_fire_at
        async with self.db.uow() as uow:
            await uow.session.execute(update(WorkflowRow).where(WorkflowRow.id == workflow_id).values(**values))
            uow.track("workflow", "state_changed", workflow_id, scope={"bot_id": bot_id}, patch=patch)
        return patch

    async def delete(self, workflow_id: str) -> None:
        """删除指定 Workflow。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(WorkflowRow, workflow_id)
            if existing is None:
                raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
            bot_id = existing.bot_id
            await uow.session.execute(delete(WorkflowRow).where(WorkflowRow.id == workflow_id))
            uow.track("workflow", "deleted", workflow_id, scope={"bot_id": bot_id})

    async def get_bot(self, bot_id: str) -> BotRow | None:
        """按主键读取目标 Bot。"""
        async with self.db.read_session() as session:
            return await session.get(BotRow, bot_id)

    async def get_project(self, project_id: str) -> ProjectRow | None:
        """按主键读取关联 Project。"""
        async with self.db.read_session() as session:
            return await session.get(ProjectRow, project_id)

    async def get_worktree(self, worktree_id: str) -> WorktreeRow | None:
        """按主键读取关联 Worktree。"""
        async with self.db.read_session() as session:
            return await session.get(WorktreeRow, worktree_id)

    async def get_connector(self, connector_id: str) -> ConnectorRow | None:
        """按主键读取投递目标 Connector。"""
        async with self.db.read_session() as session:
            return await session.get(ConnectorRow, connector_id)

    async def get_run(self, run_id: str) -> RunRow | None:
        """按主键读取关联调度 Run 记录。"""
        async with self.db.read_session() as session:
            return await session.get(RunRow, run_id)

    async def create_workflow_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        project_id: str | None,
        worktree_id: str | None,
        title: str,
    ) -> SessionRow:
        """为工作流单次执行创建 `session_kind='workflow'` 会话并登记变更事件。"""
        now = self.db.now()
        sid = generate_id(ID_PREFIX_SESSION)
        async with self.db.uow() as uow:
            row = SessionRow(
                id=sid,
                session_kind="workflow",
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                harness_id=harness_id,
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
                patch={"session_kind": "workflow", "title": title},
            )
            return row


__all__ = [
    "UNSET",
    "Unset",
    "UnsetType",
    "WorkflowRepository",
    "WorkflowRunRepository",
]
