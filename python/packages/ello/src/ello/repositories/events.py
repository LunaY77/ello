"""事件队列（Event）数据访问仓储。"""

from typing import Any

from sqlalchemy import case, func, select, update
from sqlalchemy.dialects.sqlite import insert as sqlite_insert

from ello.db import Approval, Database, Event, OutboxRow, Run, Session


class EventRepository:
    """封装 events 表的幂等入库、领取、对账与查询操作。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def write_idempotent(
        self,
        *,
        source: str,
        external_id: str,
        kind: str,
        session_id: str,
        payload: str,
    ) -> int | None:
        """幂等写入入站事件；首次插入时登记 session 变更并返回新事件 ID。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            stmt = (
                sqlite_insert(Event)
                .values(
                    source=source,
                    external_id=external_id,
                    kind=kind,
                    session_id=session_id,
                    payload=payload,
                    created_at=now,
                    updated_at=now,
                )
                .on_conflict_do_nothing(index_elements=["source", "external_id"])
                .returning(Event.id)
            )
            eid = (await uow.session.execute(stmt)).scalar_one_or_none()
            if eid is not None:
                uow.track("session", session_id)
            return eid

    async def get_by_source_external(self, source: str, external_id: str) -> Event | None:
        """按来源与外部幂等键查询事件。"""
        async with self.db.read_session() as session:
            stmt = select(Event).where(Event.source == source, Event.external_id == external_id)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def get_app_event(self, eid: int) -> dict[str, Any] | None:
        """查询 App 来源事件详情。"""
        async with self.db.read_session() as session:
            stmt = select(
                Event.id.label("event_id"),
                Event.external_id.label("client_id"),
                Event.session_id,
                Event.kind,
                Event.status,
                Event.run_id,
                Event.error,
            ).where(Event.id == eid, Event.source == "app")
            row = (await session.execute(stmt)).mappings().one_or_none()
            return dict(row) if row is not None else None

    async def get_origin_event(self, eid: int, sid: str) -> Event | None:
        """按事件 ID 与会话 ID 查询原始事件记录。"""
        async with self.db.read_session() as session:
            stmt = select(Event).where(Event.id == eid, Event.session_id == sid)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list_pending_for_session(self, sid: str) -> list[Event]:
        """查询指定会话的待处理事件。"""
        async with self.db.read_session() as session:
            stmt = select(Event).where(Event.session_id == sid, Event.status == "pending").order_by(Event.id)
            return list((await session.execute(stmt)).scalars().all())

    async def has_pending_for_session(self, sid: str) -> bool:
        """判断指定会话是否存在待处理事件。"""
        async with self.db.read_session() as session:
            stmt = select(Event.id).where(Event.session_id == sid, Event.status == "pending").limit(1)
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def claim_pending(self, sid: str, rid: str) -> list[Event]:
        """在事务内领取会话全部 pending 事件并标记所属运行。"""
        async with self.db.uow() as uow:
            stmt = select(Event).where(Event.session_id == sid, Event.status == "pending").order_by(Event.id)
            rows = list((await uow.session.execute(stmt)).scalars().all())
            if not rows:
                return []
            now = self.db.now()
            await uow.session.execute(
                update(Event)
                .where(Event.session_id == sid, Event.status == "pending")
                .values(status="claimed", run_id=rid, updated_at=now)
            )
            if any(row.kind == "owner.message" for row in rows):
                await uow.session.execute(update(Run).where(Run.id == rid).values(attended=1))
                uow.track("run", rid)
            uow.track("session", sid)
            return rows

    async def list_claimed_for_run(self, rid: str) -> list[Event]:
        """查询指定运行已领取的事件列表。"""
        async with self.db.read_session() as session:
            stmt = select(Event).where(Event.run_id == rid, Event.status == "claimed").order_by(Event.id)
            return list((await session.execute(stmt)).scalars().all())

    async def mark_done(self, eid: int) -> None:
        """将单个事件标记为 done。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Event).where(Event.id == eid).values(status="done", updated_at=self.db.now())
            )

    async def update_status(
        self,
        eid: int,
        *,
        status: str,
        run_id: str | None,
        error: str | None = None,
        attempts: int | None = None,
    ) -> None:
        """更新事件状态、关联运行与失败信息。"""
        values: dict[str, Any] = {
            "status": status,
            "run_id": run_id,
            "error": error,
            "updated_at": self.db.now(),
        }
        if attempts is not None:
            values["attempts"] = attempts
        async with self.db.uow() as uow:
            await uow.session.execute(update(Event).where(Event.id == eid).values(**values))

    async def reassign_run(self, eid: int, run_id: str) -> None:
        """将已领取事件改挂到续跑运行。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Event).where(Event.id == eid).values(run_id=run_id, updated_at=self.db.now())
            )

    async def requeue_orphaned(self, maximum: int) -> None:
        """将所属运行已不再 running 的孤儿 claimed 事件退回 pending 或标为 failed。"""
        active_run = select(Run.id).where(Run.id == Event.run_id, Run.status == "running").exists()
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(Event)
                .where(Event.status == "claimed", ~active_run)
                .values(
                    status=case((Event.attempts >= maximum, "failed"), else_="pending"),
                    attempts=Event.attempts + 1,
                    run_id=None,
                    updated_at=self.db.now(),
                )
            )

    async def first_owner_message_text(self, sid: str) -> str | None:
        """查询会话最早一条 owner.message 的 payload JSON。"""
        async with self.db.read_session() as session:
            stmt = (
                select(Event.payload)
                .where(Event.session_id == sid, Event.kind == "owner.message")
                .order_by(Event.id)
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def last_owner_message(self, run_id: str) -> Event | None:
        """查询指定运行最近一条 owner.message 事件。"""
        async with self.db.read_session() as session:
            stmt = (
                select(Event)
                .where(Event.run_id == run_id, Event.kind == "owner.message")
                .order_by(Event.id.desc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def last_owner_message_for_session(self, session_id: str) -> Event | None:
        """查询指定会话最近一条 owner.message 事件。"""
        async with self.db.read_session() as session:
            stmt = (
                select(Event)
                .where(Event.session_id == session_id, Event.kind == "owner.message")
                .order_by(Event.id.desc())
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def first_delegation_event_id(self, run_id: str) -> int | None:
        """查询指定运行最早一条 delegation.task 事件 ID。"""
        async with self.db.read_session() as session:
            stmt = select(func.min(Event.id)).where(Event.kind == "delegation.task", Event.run_id == run_id)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list_pending_delegation_sessions(self) -> list[str]:
        """按入队顺序返回当前有待执行分派任务且未运行的子会话 ID 列表。"""
        running_sessions = select(Run.session_id).where(Run.status == "running")
        async with self.db.read_session() as session:
            stmt = (
                select(Event.session_id)
                .where(
                    Event.status == "pending",
                    Event.kind == "delegation.task",
                    Event.session_id.not_in(running_sessions),
                )
                .group_by(Event.session_id)
                .order_by(func.min(Event.id))
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_first_pending_with_parent(self) -> list[tuple[Event, str | None]]:
        """查询每个空闲会话最早一条 pending 事件及其父会话 ID。"""
        min_ids = select(func.min(Event.id)).where(Event.status == "pending").group_by(Event.session_id)
        running_exists = select(Run.id).where(Run.session_id == Session.id, Run.status == "running").exists()
        async with self.db.read_session() as session:
            stmt = (
                select(Event, Session.parent_id)
                .join(Session, Session.id == Event.session_id)
                .where(Event.id.in_(min_ids), ~running_exists)
                .order_by(Event.id)
            )
            return [(row[0], row[1]) for row in (await session.execute(stmt)).all()]

    async def has_owner_event(self, eid: int) -> bool:
        """判断事件是否为 owner.command 或 owner.message。"""
        async with self.db.read_session() as session:
            stmt = select(Event.id).where(Event.id == eid, Event.kind.in_(("owner.command", "owner.message"))).limit(1)
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def list_kinds_for_run(self, rid: str) -> list[str]:
        """按首次出现顺序返回某次运行触发的事件种类列表。"""
        async with self.db.read_session() as session:
            stmt = select(Event.kind).where(Event.run_id == rid).group_by(Event.kind).order_by(func.min(Event.id))
            return list((await session.execute(stmt)).scalars().all())

    async def is_active_event(self, eid: int) -> bool:
        """判断事件是否仍处于 pending 或 claimed 状态。"""
        async with self.db.read_session() as session:
            stmt = select(Event.id).where(Event.id == eid, Event.status.in_(("pending", "claimed"))).limit(1)
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def has_connector_duplicate(
        self,
        source: str,
        external_id: str,
        notice_key: str,
        *,
        answer_mid: str | None = None,
    ) -> bool:
        """检查指定连接器消息是否已被事件、审批或通知去重记录处理过。"""
        mid = answer_mid if answer_mid is not None else external_id
        async with self.db.read_session() as session:
            e_hit = (
                await session.execute(
                    select(Event.id).where(Event.source == source, Event.external_id == external_id).limit(1)
                )
            ).scalar_one_or_none()
            if e_hit is not None:
                return True
            a_hit = (
                await session.execute(select(Approval.id).where(Approval.answer_mid == mid).limit(1))
            ).scalar_one_or_none()
            if a_hit is not None:
                return True
            o_hit = (
                await session.execute(select(OutboxRow.id).where(OutboxRow.idem_key == notice_key).limit(1))
            ).scalar_one_or_none()
            return o_hit is not None
