"""审批（Approval）数据访问仓储。"""

from collections.abc import Sequence
from typing import Any

from sqlalchemy import select, update

from ello.db import Approval, Database, Run, Session


class ApprovalRepository:
    """封装 approvals 表的创建、状态跃迁与分页查询。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, aid: int) -> Approval | None:
        """按主键查询审批记录。"""
        async with self.db.read_session() as session:
            return await session.get(Approval, aid)

    async def get_by_session_call(self, sid: str, call_id: str) -> Approval | None:
        """按会话与工具调用 ID 查询审批记录。"""
        async with self.db.read_session() as session:
            stmt = select(Approval).where(Approval.session_id == sid, Approval.call_id == call_id)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def create(
        self,
        *,
        session_id: str,
        run_id: str,
        call_id: str,
        tool: str,
        arguments: str,
        args_hash: str,
        summary: str,
        read_version: str | None,
    ) -> Approval:
        """创建待审批记录并登记 approval 变更。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = Approval(
                session_id=session_id,
                run_id=run_id,
                call_id=call_id,
                tool=tool,
                arguments=arguments,
                args_hash=args_hash,
                summary=summary,
                read_version=read_version,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("approval", row.id)
            return row

    async def list_pending(self) -> list[Approval]:
        """按 ID 升序返回全部待审批记录。"""
        async with self.db.read_session() as session:
            stmt = select(Approval).where(Approval.status == "pending").order_by(Approval.id)
            return list((await session.execute(stmt)).scalars().all())

    async def list_executing(self) -> list[Approval]:
        """按 ID 升序返回崩溃前处于 executing 的审批记录。"""
        async with self.db.read_session() as session:
            stmt = select(Approval).where(Approval.status == "executing").order_by(Approval.id)
            return list((await session.execute(stmt)).scalars().all())

    async def next_allowed_for_execution(self) -> Approval | None:
        """在事务内领取最早一条 allowed 审批记录并置为 executing。"""
        async with self.db.uow() as uow:
            stmt = select(Approval).where(Approval.status == "allowed").order_by(Approval.id).limit(1)
            row = (await uow.session.execute(stmt)).scalar_one_or_none()
            if row is None:
                return None
            await uow.session.execute(
                update(Approval).where(Approval.id == row.id).values(status="executing", updated_at=self.db.now())
            )
            uow.track("approval", row.id)
            return row

    async def update_fields(self, aid: int, **fields: Any) -> None:
        """更新审批字段并登记 approval 变更。"""
        fields["updated_at"] = self.db.now()
        async with self.db.uow() as uow:
            await uow.session.execute(update(Approval).where(Approval.id == aid).values(**fields))
            uow.track("approval", aid)

    async def can_send_message(self, run_id: str, call_id: str) -> str | None:
        """校验任务是否为活跃主助手任务或正在执行已批准的 send_message 调用，返回 session_id。"""
        async with self.db.read_session() as session:
            executing_approval = (
                select(Approval.id)
                .where(
                    Approval.run_id == Run.id,
                    Approval.session_id == Run.session_id,
                    Approval.call_id == call_id,
                    Approval.tool == "send_message",
                    Approval.status == "executing",
                )
                .exists()
            )
            stmt = select(Run.session_id).where(
                Run.id == run_id,
                Run.agent == "ello",
                (Run.status == "running") | executing_approval,
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    @staticmethod
    def _view_select() -> Any:
        return select(
            Approval.id,
            Approval.session_id,
            Session.title.label("session_title"),
            Approval.call_id,
            Approval.tool,
            Approval.arguments,
            Approval.summary,
            Approval.status,
            Approval.decided_via,
            Approval.result,
            Approval.created_at,
            Approval.updated_at,
        ).join(Session, Session.id == Approval.session_id)

    async def get_view(self, aid: int) -> dict[str, Any] | None:
        """查询单条审批的 API 视图。"""
        async with self.db.read_session() as session:
            stmt = self._view_select().where(Approval.id == aid)
            row = (await session.execute(stmt)).mappings().one_or_none()
            return dict(row) if row is not None else None

    async def list_views(
        self,
        *,
        status: str | None = None,
        exclude_statuses: Sequence[str] | None = None,
        cursor: int | None = None,
        limit: int = 50,
    ) -> list[dict[str, Any]]:
        """分页查询审批列表视图。"""
        async with self.db.read_session() as session:
            stmt = self._view_select()
            if status is not None:
                stmt = stmt.where(Approval.status == status)
            if exclude_statuses:
                stmt = stmt.where(Approval.status.notin_(exclude_statuses))
            if cursor is not None:
                stmt = stmt.where(Approval.id < cursor)
            stmt = stmt.order_by(Approval.id.desc()).limit(limit + 1)
            return [dict(row) for row in (await session.execute(stmt)).mappings().all()]
