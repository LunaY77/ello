# pyright: strict
"""WorkflowRun 领域仓储：`workflow_runs` 表的创建、键集分页历史与状态推进。"""

from __future__ import annotations

from sqlalchemy import and_, or_, select

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import (
    ID_PREFIX_WORKFLOW_RUN,
    WorkflowDeliveryStatus,
    WorkflowRunRow,
    WorkflowRunSource,
    WorkflowRunStatus,
    generate_id,
)


class WorkflowRunRepository:
    """封装 `workflow_runs` 表的工作流单次执行、分页历史与 precheck 结果追踪。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, workflow_run_id: str) -> WorkflowRunRow | None:
        """按主键查询 WorkflowRun。"""
        async with self.db.read_session() as session:
            return await session.get(WorkflowRunRow, workflow_run_id)

    async def list_by_workflow(self, workflow_id: str, *, limit: int = 50) -> list[WorkflowRunRow]:
        """按开始时间倒序查询指定 Workflow 的执行历史。"""
        rows, _ = await self.list_page(workflow_id, limit=limit)
        return rows

    async def list_page(
        self,
        workflow_id: str,
        *,
        cursor: tuple[str, str] | None = None,
        limit: int = 50,
    ) -> tuple[list[WorkflowRunRow], bool]:
        """按 `(started_at DESC, id DESC)` 键集游标分页查询执行历史。"""
        clamped = max(1, min(limit, 200))
        async with self.db.read_session() as session:
            stmt = select(WorkflowRunRow).where(WorkflowRunRow.workflow_id == workflow_id)
            if cursor is not None:
                cur_ts, cur_id = cursor
                stmt = stmt.where(
                    or_(
                        WorkflowRunRow.started_at < cur_ts,
                        and_(WorkflowRunRow.started_at == cur_ts, WorkflowRunRow.id < cur_id),
                    )
                )
            stmt = stmt.order_by(WorkflowRunRow.started_at.desc(), WorkflowRunRow.id.desc()).limit(clamped + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        return rows[:clamped], len(rows) > clamped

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


__all__ = ["WorkflowRunRepository"]
