"""运行记录（Run）数据访问仓储。"""

import json
from typing import Any
from uuid import uuid4

from sqlalchemy import func, select, tuple_, update

from ello.db import Database, Run, Session


class RunRepository:
    """封装 runs 表的创建、状态跃迁与分页查询。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def create(self, sid: str, *, attempt: int = 0, previous: str | None = None) -> str:
        """在工作单元中创建运行记录并登记 run 变更。"""
        rid = uuid4().hex
        async with self.db.uow() as uow:
            sess = await uow.session.get(Session, sid)
            if sess is None:
                raise ValueError(f"会话不存在: {sid}")
            uow.session.add(
                Run(
                    id=rid,
                    session_id=sid,
                    agent=sess.agent,
                    harness=sess.harness,
                    started_at=self.db.now(),
                    attempt=attempt,
                    resumed_from=previous,
                )
            )
            await uow.session.flush()
            uow.track("run", rid)
        return rid

    async def get(self, rid: str) -> Run | None:
        """按主键查询运行记录。"""
        async with self.db.read_session() as session:
            return await session.get(Run, rid)

    async def get_running_for_session(self, sid: str) -> Run | None:
        """查询会话当前正在执行的运行。"""
        async with self.db.read_session() as session:
            stmt = select(Run).where(Run.status == "running", Run.session_id == sid).limit(1)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list_running(self) -> list[Run]:
        """按开始时间顺序返回全部 running 状态运行。"""
        async with self.db.read_session() as session:
            stmt = select(Run).where(Run.status == "running").order_by(Run.started_at)
            return list((await session.execute(stmt)).scalars().all())

    async def list_running_external(self) -> list[Run]:
        """返回全部 running 状态的外部 Harness 运行。"""
        async with self.db.read_session() as session:
            stmt = select(Run).where(Run.status == "running", Run.harness != "native")
            return list((await session.execute(stmt)).scalars().all())

    async def has_running_external(self) -> bool:
        """判断是否存在仍在 running 的外部 Harness 运行。"""
        async with self.db.read_session() as session:
            stmt = select(Run.id).where(Run.status == "running", Run.harness != "native").limit(1)
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def is_external(self, rid: str) -> bool:
        """判断指定运行是否属于外部 Harness。"""
        async with self.db.read_session() as session:
            stmt = select(Run.id).where(Run.id == rid, Run.harness != "native").limit(1)
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def count_running_children(self) -> int:
        """统计当前活跃的分派子任务数量。"""
        async with self.db.read_session() as session:
            stmt = select(func.count()).select_from(Run).where(Run.status == "running", Run.agent != "ello")
            return int((await session.execute(stmt)).scalar_one())

    async def count_running_facade(self) -> int:
        """统计当前活跃的主助手任务数量。"""
        async with self.db.read_session() as session:
            stmt = select(func.count()).select_from(Run).where(Run.status == "running", Run.agent == "ello")
            return int((await session.execute(stmt)).scalar_one())

    async def set_attended(self, rid: str) -> None:
        """标记任务有用户消息等待并登记 run 变更。"""
        async with self.db.uow() as uow:
            await uow.session.execute(update(Run).where(Run.id == rid).values(attended=1))
            uow.track("run", rid)

    async def set_harness_pid(self, rid: str, pid: int) -> None:
        """记录外部 Harness 子进程 PID 并登记 run 变更。"""
        async with self.db.uow() as uow:
            await uow.session.execute(update(Run).where(Run.id == rid).values(harness_pid=pid))
            uow.track("run", rid)

    async def mark_ended(
        self,
        rid: str,
        *,
        status: str,
        error_code: str | None,
        error_message: str | None,
        usage: str,
    ) -> None:
        """更新运行终态与用量，并登记 run 变更。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Run)
                .where(Run.id == rid)
                .values(
                    status=status,
                    error_code=error_code,
                    error_message=error_message,
                    usage=usage,
                    ended_at=self.db.now(),
                )
            )
            uow.track("run", rid)

    async def mark_interrupted(self, rid: str) -> None:
        """将崩溃恢复中的运行标为 interrupted 并登记 run 变更。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Run).where(Run.id == rid).values(status="interrupted", ended_at=self.db.now())
            )
            uow.track("run", rid)

    async def list_views(
        self,
        *,
        status: str | None = None,
        session_id: str | None = None,
        cursor: tuple[str, str] | None = None,
        limit: int = 50,
    ) -> list[dict[str, Any]]:
        """分页查询运行记录视图（含会话标题）。"""
        async with self.db.read_session() as session:
            stmt = select(
                Run.id,
                Run.session_id,
                Session.title.label("session_title"),
                Run.agent,
                Run.harness,
                Run.status,
                Run.attempt,
                Run.attended,
                Run.error_code,
                Run.error_message,
                Run.usage,
                Run.started_at,
                Run.ended_at,
            ).join(Session, Session.id == Run.session_id)
            if status is not None:
                stmt = stmt.where(Run.status == status)
            if session_id is not None:
                stmt = stmt.where(Run.session_id == session_id)
            if cursor is not None:
                stmt = stmt.where(tuple_(Run.started_at, Run.id) < cursor)
            stmt = stmt.order_by(Run.started_at.desc(), Run.id.desc()).limit(limit + 1)
            rows = (await session.execute(stmt)).mappings().all()
            items: list[dict[str, Any]] = []
            for row in rows:
                data = dict(row)
                data["attended"] = bool(data["attended"])
                data["usage"] = json.loads(data["usage"]) if data["usage"] else None
                items.append(data)
            return items
