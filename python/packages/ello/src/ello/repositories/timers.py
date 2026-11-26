"""定时器（Timer）数据访问仓储。"""

from collections.abc import Sequence
from typing import Any

from sqlalchemy import func, select, update

from ello.db import Database, Timer


class TimerRepository:
    """封装 timers 表的创建、状态更新与到期查询。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, tid: int) -> Timer | None:
        """按主键查询定时器。"""
        async with self.db.read_session() as session:
            return await session.get(Timer, tid)

    async def get_dream(self) -> Timer | None:
        """查询系统 dream 日程记录。"""
        async with self.db.read_session() as session:
            stmt = select(Timer).where(Timer.created_by == "system", Timer.name == "dream")
            return (await session.execute(stmt)).scalar_one_or_none()

    async def count_active_agent(self) -> int:
        """统计 Agent 创建的活跃或暂停定时器数量。"""
        async with self.db.read_session() as session:
            stmt = (
                select(func.count())
                .select_from(Timer)
                .where(Timer.created_by == "agent", Timer.status.in_(("active", "paused")))
            )
            return int((await session.execute(stmt)).scalar_one())

    async def create(
        self,
        *,
        kind: str,
        name: str | None,
        prompt: str,
        session_id: str | None,
        cron: str | None,
        timezone: str | None,
        next_fire_at: str,
        created_by: str,
    ) -> Timer:
        """创建定时器记录并登记 timer 变更。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            timer = Timer(
                kind=kind,
                name=name,
                prompt=prompt,
                session_id=session_id,
                cron=cron,
                timezone=timezone,
                next_fire_at=next_fire_at,
                created_by=created_by,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(timer)
            await uow.session.flush()
            uow.track("timer", timer.id)
            return timer

    async def update_fields(self, timer_id: int, **fields: Any) -> None:
        """更新定时器字段并登记 timer 变更。"""
        fields["updated_at"] = self.db.now()
        async with self.db.uow() as uow:
            await uow.session.execute(update(Timer).where(Timer.id == timer_id).values(**fields))
            uow.track("timer", timer_id)

    async def increment_skipped(self, timer_id: int, next_fire_at: str) -> None:
        """累加跳过次数并推进下一次触发时刻。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Timer)
                .where(Timer.id == timer_id)
                .values(skipped=Timer.skipped + 1, next_fire_at=next_fire_at, updated_at=self.db.now())
            )
            uow.track("timer", timer_id)

    async def list_active(self) -> list[Timer]:
        """按 ID 升序返回全部活跃或暂停的定时器。"""
        async with self.db.read_session() as session:
            stmt = select(Timer).where(Timer.status.in_(("active", "paused"))).order_by(Timer.id)
            return list((await session.execute(stmt)).scalars().all())

    async def list_due(self, now_utc: str) -> list[Timer]:
        """查询已到期的活跃定时器。"""
        async with self.db.read_session() as session:
            stmt = (
                select(Timer)
                .where(Timer.status == "active", Timer.next_fire_at <= now_utc)
                .order_by(Timer.next_fire_at, Timer.id)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_views(
        self,
        *,
        status: str | None = None,
        statuses: Sequence[str] | None = None,
        kind: str | None = None,
        cursor: int | None = None,
        limit: int = 50,
    ) -> list[Timer]:
        """分页查询定时器列表。"""
        async with self.db.read_session() as session:
            stmt = select(Timer)
            if statuses:
                stmt = stmt.where(Timer.status.in_(statuses))
            elif status is not None:
                stmt = stmt.where(Timer.status == status)
            if kind is not None:
                stmt = stmt.where(Timer.kind == kind)
            if cursor is not None:
                stmt = stmt.where(Timer.id < cursor)
            stmt = stmt.order_by(Timer.id.desc()).limit(limit + 1)
            return list((await session.execute(stmt)).scalars().all())
