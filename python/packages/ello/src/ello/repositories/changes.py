"""变更流水（Change）与健康聚合查询仓储。"""

from typing import Any, cast

from sqlalchemy import delete, func, select, text

from ello.db import Approval, Change, Database, Event, OutboxRow, Run


class ChangeRepository:
    """封装 changes 表的区间查询、长轮询读取、清理以及健康统计聚合查询。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get_bounds(self) -> tuple[int | None, int]:
        """返回 changes 表的最小与最大序列号（空表时回退 sqlite_sequence）。"""
        async with self.db.read_session() as session:
            row = (await session.execute(select(func.min(Change.seq), func.max(Change.seq)))).one()
            lo = cast(int | None, row[0])
            hi = cast(int | None, row[1])
            if hi is None:
                seq_row = (await session.execute(text("SELECT seq FROM sqlite_sequence WHERE name='changes'"))).first()
                hi = int(seq_row[0]) if seq_row is not None else 0
            return lo, int(hi)

    async def list_after(self, after: int, limit: int = 500) -> list[dict[str, Any]]:
        """查询指定序列号之后的变更记录，并关联 run 所属的 session_id。"""
        async with self.db.read_session() as session:
            stmt = (
                select(Change.seq, Change.entity, Change.entity_id, Run.session_id)
                .outerjoin(Run, (Change.entity == "run") & (Change.entity_id == Run.id))
                .where(Change.seq > after)
                .order_by(Change.seq)
                .limit(limit)
            )
            return [dict(row) for row in (await session.execute(stmt)).mappings().all()]

    async def prune_before(self, cutoff_utc: str) -> None:
        """清理早于指定 UTC 时间戳的历史变更流水。"""
        async with self.db.uow() as uow:
            await uow.session.execute(delete(Change).where(Change.at < cutoff_utc))

    async def health_counts(self) -> dict[str, int]:
        """使用单次聚合 SQL 查询全部 6 项运行与队列计数。"""
        async with self.db.read_session() as session:
            stmt = select(
                select(func.count())
                .select_from(Run)
                .where(Run.status == "running")
                .scalar_subquery()
                .label("running_runs"),
                select(func.count())
                .select_from(Event)
                .where(Event.status == "pending")
                .scalar_subquery()
                .label("pending_events"),
                select(func.count())
                .select_from(OutboxRow)
                .where(OutboxRow.status == "pending")
                .scalar_subquery()
                .label("outbox_pending"),
                select(func.count())
                .select_from(OutboxRow)
                .where(OutboxRow.status == "dead")
                .scalar_subquery()
                .label("outbox_dead"),
                select(func.count())
                .select_from(OutboxRow)
                .where(OutboxRow.status == "uncertain")
                .scalar_subquery()
                .label("outbox_uncertain"),
                select(func.count())
                .select_from(Approval)
                .where(Approval.status == "pending")
                .scalar_subquery()
                .label("approvals_pending"),
            )
            row = (await session.execute(stmt)).mappings().one()
            return {k: int(v) for k, v in row.items()}
