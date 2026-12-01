"""待发送队列（Outbox / OutboxPart）数据访问仓储。"""

from collections.abc import Sequence
from typing import Any

from sqlalchemy import func, select, update
from sqlalchemy.dialects.sqlite import insert as sqlite_insert

from ello.db import Database, OutboxPart, OutboxRow, Run, Session


class OutboxRepository:
    """封装 outbox 与 outbox_parts 表的读写与状态跃迁。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, oid: int) -> OutboxRow | None:
        """按主键查询发件记录。"""
        async with self.db.read_session() as session:
            return await session.get(OutboxRow, oid)

    async def get_by_idem_key(self, idem_key: str) -> OutboxRow | None:
        """按幂等键查询发件记录。"""
        async with self.db.read_session() as session:
            stmt = select(OutboxRow).where(OutboxRow.idem_key == idem_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def count_sends_for_run(self, run_id: str) -> int:
        """统计单次运行已发出的主动消息或普通消息条数。"""
        async with self.db.read_session() as session:
            stmt = (
                select(func.count())
                .select_from(OutboxRow)
                .where(OutboxRow.run_id == run_id, OutboxRow.kind.in_(("message", "proactive")))
            )
            return int((await session.execute(stmt)).scalar_one())

    async def insert_idempotent(
        self,
        *,
        session_id: str,
        run_id: str | None,
        channel: str,
        kind: str,
        text: str,
        idem_key: str,
        reply_to: str | None,
        not_before: str,
        parts: Sequence[str],
    ) -> int:
        """幂等插入发件记录及分片；首次插入时登记 outbox 变更并返回记录 ID。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            stmt = (
                sqlite_insert(OutboxRow)
                .values(
                    session_id=session_id,
                    run_id=run_id,
                    channel=channel,
                    kind=kind,
                    text=text,
                    idem_key=idem_key,
                    reply_to=reply_to,
                    not_before=not_before,
                    next_attempt_at=not_before,
                    created_at=now,
                )
                .on_conflict_do_nothing(index_elements=["idem_key"])
                .returning(OutboxRow.id)
            )
            oid = (await uow.session.execute(stmt)).scalar_one_or_none()
            if oid is None:
                existing = (
                    await uow.session.execute(select(OutboxRow.id).where(OutboxRow.idem_key == idem_key))
                ).scalar_one()
                return existing
            uow.session.add_all(
                [OutboxPart(outbox_id=oid, part=index, text=part_text) for index, part_text in enumerate(parts)]
            )
            await uow.session.flush()
            uow.track("outbox", oid)
            return oid

    async def list_pending_channels(self) -> list[str]:
        """返回存在 pending 发件的去重渠道列表。"""
        async with self.db.read_session() as session:
            stmt = select(OutboxRow.channel).where(OutboxRow.status == "pending").distinct()
            return list((await session.execute(stmt)).scalars().all())

    async def next_due(self, available_channels: set[str], now_utc: str) -> tuple[OutboxRow, OutboxPart] | None:
        """查询最早一条到期且渠道可用的发件记录及其首个未完成分片。"""
        if not available_channels:
            return None
        async with self.db.read_session() as session:
            stmt = (
                select(OutboxRow)
                .where(
                    OutboxRow.status == "pending",
                    OutboxRow.next_attempt_at <= now_utc,
                    OutboxRow.channel.in_(available_channels),
                )
                .order_by(OutboxRow.id)
                .limit(1)
            )
            row = (await session.execute(stmt)).scalar_one_or_none()
            if row is None:
                return None
            part_stmt = (
                select(OutboxPart)
                .where(OutboxPart.outbox_id == row.id, OutboxPart.status != "sent")
                .order_by(OutboxPart.part)
                .limit(1)
            )
            part = (await session.execute(part_stmt)).scalar_one_or_none()
            if part is None:
                return None
            return row, part

    async def mark_part_sending(self, oid: int, part: int) -> None:
        """将分片标记为 sending 并保留首次尝试时间。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(OutboxPart)
                .where(OutboxPart.outbox_id == oid, OutboxPart.part == part)
                .values(status="sending", sending_at=func.coalesce(OutboxPart.sending_at, now))
            )
            uow.track("outbox", oid)

    async def mark_part_uncertain(self, oid: int, part: int) -> None:
        """将超时未确认的分片与发件主记录标记为 uncertain。"""
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(OutboxPart)
                .where(OutboxPart.outbox_id == oid, OutboxPart.part == part)
                .values(status="uncertain")
            )
            await uow.session.execute(update(OutboxRow).where(OutboxRow.id == oid).values(status="uncertain"))
            uow.track("outbox", oid)

    async def mark_part_failed(
        self,
        oid: int,
        part: int,
        *,
        part_status: str,
        overall_status: str,
        attempts: int,
        next_attempt_at: str,
        error: str,
    ) -> None:
        """记录分片投递失败与主记录退避状态。"""
        async with self.db.uow() as uow:
            values: dict[str, Any] = {"status": part_status}
            if part_status == "pending":
                values["sending_at"] = None
            await uow.session.execute(
                update(OutboxPart).where(OutboxPart.outbox_id == oid, OutboxPart.part == part).values(**values)
            )
            await uow.session.execute(
                update(OutboxRow)
                .where(OutboxRow.id == oid)
                .values(
                    attempts=attempts,
                    next_attempt_at=next_attempt_at,
                    status=overall_status,
                    error=error,
                )
            )
            uow.track("outbox", oid)

    async def mark_part_sent(self, oid: int, part: int, external_id: str | None) -> None:
        """标记单片投递成功；若全部分片完成则同步标记主记录 sent。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(OutboxPart)
                .where(OutboxPart.outbox_id == oid, OutboxPart.part == part)
                .values(status="sent", sent_at=now, external_id=external_id)
            )
            remaining = (
                await uow.session.execute(
                    select(OutboxPart.part).where(OutboxPart.outbox_id == oid, OutboxPart.status != "sent").limit(1)
                )
            ).scalar_one_or_none()
            if remaining is None:
                await uow.session.execute(
                    update(OutboxRow).where(OutboxRow.id == oid).values(status="sent", sent_at=now, error=None)
                )
            else:
                await uow.session.execute(update(OutboxRow).where(OutboxRow.id == oid).values(attempts=0, error=None))
            uow.track("outbox", oid)

    async def resolve_uncertain(self, oid: int, *, mark_sent: bool) -> tuple[bool, bool, str | None]:
        """人工裁决 uncertain 发件记录，返回 (是否变更, 是否仍有待发分片, 渠道名)。"""
        async with self.db.uow() as uow:
            row = await uow.session.get(OutboxRow, oid)
            if row is None:
                raise KeyError(oid)
            if row.status != "uncertain":
                return False, False, row.channel
            now = self.db.now()
            if mark_sent:
                await uow.session.execute(
                    update(OutboxPart)
                    .where(OutboxPart.outbox_id == oid, OutboxPart.status == "uncertain")
                    .values(status="sent", sent_at=now)
                )
            else:
                await uow.session.execute(
                    update(OutboxPart)
                    .where(OutboxPart.outbox_id == oid, OutboxPart.status == "uncertain")
                    .values(status="pending", sending_at=None)
                )
            pending = (
                await uow.session.execute(
                    select(OutboxPart.part).where(OutboxPart.outbox_id == oid, OutboxPart.status != "sent").limit(1)
                )
            ).scalar_one_or_none()
            await uow.session.execute(
                update(OutboxRow)
                .where(OutboxRow.id == oid)
                .values(
                    attempts=0,
                    error=None,
                    next_attempt_at=now,
                    status="pending" if pending is not None else "sent",
                    sent_at=None if pending is not None else now,
                )
            )
            uow.track("outbox", oid)
            return True, (pending is not None), row.channel

    async def _attach_parts(self, rows: Sequence[OutboxRow]) -> list[tuple[OutboxRow, list[OutboxPart]]]:
        if not rows:
            return []
        oids = [row.id for row in rows]
        async with self.db.read_session() as session:
            stmt = (
                select(OutboxPart).where(OutboxPart.outbox_id.in_(oids)).order_by(OutboxPart.outbox_id, OutboxPart.part)
            )
            parts = list((await session.execute(stmt)).scalars().all())
        grouped: dict[int, list[OutboxPart]] = {oid: [] for oid in oids}
        for part in parts:
            grouped[part.outbox_id].append(part)
        return [(row, grouped[row.id]) for row in rows]

    async def list_for_session(self, sid: str) -> list[tuple[OutboxRow, list[OutboxPart]]]:
        """查询会话全部发件记录及其分片。"""
        async with self.db.read_session() as session:
            stmt = select(OutboxRow).where(OutboxRow.session_id == sid).order_by(OutboxRow.id)
            rows = list((await session.execute(stmt)).scalars().all())
        return await self._attach_parts(rows)

    async def get_with_parts(self, oid: int) -> tuple[OutboxRow, list[OutboxPart]] | None:
        """查询单条发件记录及其分片。"""
        row = await self.get(oid)
        if row is None:
            return None
        return (await self._attach_parts([row]))[0]

    async def list_views(
        self,
        *,
        kind: str | None = None,
        status: str | None = None,
        cursor: int | None = None,
        limit: int = 50,
    ) -> list[tuple[OutboxRow, list[OutboxPart]]]:
        """分页查询跨会话待发送队列列表及分片。"""
        async with self.db.read_session() as session:
            stmt = select(OutboxRow)
            if kind is not None:
                stmt = stmt.where(OutboxRow.kind == kind)
            if status is not None:
                stmt = stmt.where(OutboxRow.status == status)
            if cursor is not None:
                stmt = stmt.where(OutboxRow.id < cursor)
            stmt = stmt.order_by(OutboxRow.id.desc()).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())
        return await self._attach_parts(rows)

    async def list_previous_proactive_for_timer(self, timer_id: int, limit: int = 3) -> list[dict[str, Any]]:
        """查询同一日程最近已发送的主动消息摘要。"""
        async with self.db.read_session() as session:
            stmt = (
                select(OutboxRow.sent_at, func.substr(OutboxRow.text, 1, 2000).label("text"))
                .join(Session, Session.id == OutboxRow.session_id)
                .where(Session.timer_id == timer_id, OutboxRow.kind == "proactive", OutboxRow.status == "sent")
                .order_by(OutboxRow.sent_at.desc(), OutboxRow.id.desc())
                .limit(limit)
            )
            return [dict(row) for row in (await session.execute(stmt)).mappings().all()]

    async def claim_carried_proactive(
        self, sid: str, quoted: str | None, *, channel: str = "feishu"
    ) -> list[dict[str, Any]]:
        """在事务中领取需带入当前会话的指定渠道已发送主动消息。"""
        async with self.db.uow() as uow:
            base = select(
                OutboxRow.id.label("outbox_id"),
                OutboxRow.session_id,
                OutboxRow.sent_at,
                OutboxRow.text,
            ).where(
                OutboxRow.kind == "proactive",
                OutboxRow.channel == channel,
                OutboxRow.status == "sent",
            )
            rows: list[dict[str, Any]] = []
            if quoted:
                quoted_ids = select(OutboxPart.outbox_id).where(OutboxPart.external_id == quoted)
                matched = (
                    (await uow.session.execute(base.where(OutboxRow.id.in_(quoted_ids)).limit(1))).mappings().all()
                )
                rows = [dict(r) for r in matched]
            if not rows:
                latest_run_started = func.coalesce(
                    select(func.max(Run.started_at)).where(Run.session_id == sid).scalar_subquery(),
                    "",
                )
                matched = (
                    (
                        await uow.session.execute(
                            base.where(
                                OutboxRow.carried_to.is_(None),
                                OutboxRow.session_id != sid,
                                OutboxRow.sent_at > latest_run_started,
                            )
                            .order_by(OutboxRow.sent_at.desc(), OutboxRow.id.desc())
                            .limit(3)
                        )
                    )
                    .mappings()
                    .all()
                )
                rows = [dict(r) for r in reversed(matched)]
            if rows:
                ids = [r["outbox_id"] for r in rows]
                await uow.session.execute(update(OutboxRow).where(OutboxRow.id.in_(ids)).values(carried_to=sid))
                for oid in ids:
                    uow.track("outbox", oid)
            return rows
