"""Workflows 与 workflow_runs 表 v2 数据访问仓储。"""

from __future__ import annotations

from typing import Any

from sqlalchemy import delete, select

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import WorkflowRow, WorkflowRunRow
from ello.db.v2_schema import (
    ID_PREFIX_WORKFLOW,
    ID_PREFIX_WORKFLOW_RUN,
    WorkflowDeliveryPolicy,
    WorkflowDeliveryStatus,
    WorkflowLastStatus,
    WorkflowOverlapPolicy,
    WorkflowRunSource,
    WorkflowRunStatus,
    WorkflowTriggerKind,
    generate_id,
)

from ._base import UNSET, Unset, UnsetType, update_with_revision


class WorkflowRepository:
    """封装 `workflows` 表的 CRUD、调度到期扫描与乐观锁更新。"""

    def __init__(self, db: V2Database) -> None:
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
        async with self.db.read_session() as session:
            stmt = select(WorkflowRow)
            if bot_id is not None:
                stmt = stmt.where(WorkflowRow.bot_id == bot_id)
            if enabled_only:
                stmt = stmt.where(WorkflowRow.enabled == 1)
            stmt = stmt.order_by(WorkflowRow.updated_at.desc(), WorkflowRow.id.desc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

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

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=WorkflowRow,
                pk_attr=WorkflowRow.id,
                rev_attr=WorkflowRow.revision,
                entity_name="workflow",
                entity_id=workflow_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track(
                "workflow", "updated", workflow_id, scope={"bot_id": row.bot_id}, revision=row.revision, patch=patch
            )
            return row

    async def delete(self, workflow_id: str) -> None:
        """删除指定 Workflow。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(WorkflowRow, workflow_id)
            if existing is None:
                raise ResourceNotFoundError(entity="workflow", entity_id=workflow_id)
            bot_id = existing.bot_id
            await uow.session.execute(delete(WorkflowRow).where(WorkflowRow.id == workflow_id))
            uow.track("workflow", "deleted", workflow_id, scope={"bot_id": bot_id})


class WorkflowRunRepository:
    """封装 `workflow_runs` 表的工作流单次执行与 precheck 结果追踪。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, workflow_run_id: str) -> WorkflowRunRow | None:
        """按主键查询 WorkflowRun。"""
        async with self.db.read_session() as session:
            return await session.get(WorkflowRunRow, workflow_run_id)

    async def list_by_workflow(self, workflow_id: str, *, limit: int = 50) -> list[WorkflowRunRow]:
        """按开始时间倒序查询指定 Workflow 的执行历史。"""
        async with self.db.read_session() as session:
            stmt = (
                select(WorkflowRunRow)
                .where(WorkflowRunRow.workflow_id == workflow_id)
                .order_by(WorkflowRunRow.started_at.desc(), WorkflowRunRow.id.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        workflow_id: str,
        trigger_source: WorkflowRunSource,
        status: WorkflowRunStatus = "queued",
        workflow_run_id: str | None = None,
        session_id: str | None = None,
        run_id: str | None = None,
    ) -> WorkflowRunRow:
        """创建工作流执行记录。"""
        now = self.db.now()
        wfr_id = workflow_run_id or generate_id(ID_PREFIX_WORKFLOW_RUN)
        async with self.db.uow() as uow:
            row = WorkflowRunRow(
                id=wfr_id,
                workflow_id=workflow_id,
                session_id=session_id,
                run_id=run_id,
                trigger_source=trigger_source,
                status=status,
                started_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "workflow_run",
                "created",
                wfr_id,
                scope={"session_id": session_id},
                patch={"workflow_id": workflow_id, "status": status},
            )
            return row

    async def update_status(
        self,
        workflow_run_id: str,
        *,
        status: WorkflowRunStatus,
        session_id: str | None = None,
        run_id: str | None = None,
        precheck_exit: int | None = None,
        precheck_output: str | None = None,
        delivery_status: WorkflowDeliveryStatus | None = None,
        duration_ms: int | None = None,
        error_message: str | None = None,
    ) -> WorkflowRunRow:
        """更新工作流执行状态、precheck 退出码与投递状态。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(WorkflowRunRow, workflow_run_id)
            if row is None:
                raise ResourceNotFoundError(entity="workflow_run", entity_id=workflow_run_id)
            row.status = status
            if session_id is not None:
                row.session_id = session_id
            if run_id is not None:
                row.run_id = run_id
            if precheck_exit is not None:
                row.precheck_exit = precheck_exit
            if precheck_output is not None:
                row.precheck_output = precheck_output
            if delivery_status is not None:
                row.delivery_status = delivery_status
            if duration_ms is not None:
                row.duration_ms = duration_ms
            if error_message is not None:
                row.error_message = error_message
            if status in {"skipped_precheck", "completed", "failed"}:
                row.ended_at = now
            await uow.session.flush()
            uow.track(
                "workflow_run",
                "state_changed",
                workflow_run_id,
                scope={"session_id": row.session_id},
                patch={"workflow_id": row.workflow_id, "status": status},
            )
            return row


__all__ = ["WorkflowRepository", "WorkflowRunRepository"]
