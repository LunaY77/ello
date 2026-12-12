# pyright: strict
"""泛化出站 `outbox_items` 领域仓储与连接器域内 Bot/Session 目录查询。"""

from __future__ import annotations

import json
from typing import Any

from sqlalchemy import or_, select

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import (
    ID_PREFIX_OUTBOX,
    ID_PREFIX_SESSION,
    BotRow,
    ConnectorRow,
    OutboxItemRow,
    OutboxKind,
    OutboxStatus,
    SessionPermissionMode,
    SessionRow,
    generate_id,
)


def _dumps_json(value: Any) -> str:
    """将 Python 对象序列化为紧凑 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


class OutboxRepository:
    """封装 `outbox_items` 表的幂等入队、重试扫描、进度落盘与状态迁移。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, outbox_id: str) -> OutboxItemRow | None:
        """按主键查询出站条目。"""
        async with self.db.read_session() as session:
            return await session.get(OutboxItemRow, outbox_id)

    async def get_by_idem_key(self, idem_key: str) -> OutboxItemRow | None:
        """按幂等键查询出站条目。"""
        async with self.db.read_session() as session:
            stmt = select(OutboxItemRow).where(OutboxItemRow.idem_key == idem_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def enqueue(
        self,
        *,
        connector_id: str,
        peer_id: str,
        kind: OutboxKind,
        idem_key: str,
        payload: dict[str, Any],
        outbox_id: str | None = None,
        session_id: str | None = None,
        run_id: str | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        """幂等入队出站投递项；若同 `idem_key` 已存在则直接返回原记录。"""
        now = self.db.now()
        oid = outbox_id or generate_id(ID_PREFIX_OUTBOX)
        async with self.db.uow() as uow:
            existing = (
                await uow.session.execute(select(OutboxItemRow).where(OutboxItemRow.idem_key == idem_key))
            ).scalar_one_or_none()
            if existing is not None:
                return existing
            row = OutboxItemRow(
                id=oid,
                connector_id=connector_id,
                peer_id=peer_id,
                session_id=session_id,
                run_id=run_id,
                kind=kind,
                idem_key=idem_key,
                payload_json=_dumps_json(payload),
                status="pending",
                attempts=0,
                next_retry_at=next_retry_at or now,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("outbox", "created", oid, scope={"session_id": session_id}, patch={"status": "pending"})
            return row

    async def list_due(self, *, now: str | None = None, limit: int = 50) -> list[OutboxItemRow]:
        """扫描待发送且已到重试时间的出站条目。"""
        cutoff = now or self.db.now()
        async with self.db.read_session() as session:
            stmt = (
                select(OutboxItemRow)
                .where(
                    OutboxItemRow.status == "pending",
                    or_(OutboxItemRow.next_retry_at.is_(None), OutboxItemRow.next_retry_at <= cutoff),
                )
                .order_by(OutboxItemRow.next_retry_at.asc(), OutboxItemRow.created_at.asc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def update_status(
        self,
        outbox_id: str,
        *,
        status: OutboxStatus,
        attempts: int | None = None,
        last_error: str | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        """更新出站投递项状态与重试计数。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(OutboxItemRow, outbox_id)
            if row is None:
                raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
            row.status = status
            if attempts is not None:
                row.attempts = attempts
            if last_error is not None:
                row.last_error = last_error
            if next_retry_at is not None:
                row.next_retry_at = next_retry_at
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "outbox",
                "state_changed",
                outbox_id,
                scope={"session_id": row.session_id},
                patch={"status": status},
            )
            return row

    async def persist_progress(
        self,
        outbox_id: str,
        *,
        status: OutboxStatus,
        payload: dict[str, Any],
        attempts: int | None = None,
        last_error: str | None = None,
        next_retry_at: str | None = None,
    ) -> OutboxItemRow:
        """原子更新出站投递分片进度、状态与重试时间。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(OutboxItemRow, outbox_id)
            if row is None:
                raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
            row.status = status
            row.payload_json = _dumps_json(payload)
            if attempts is not None:
                row.attempts = attempts
            if last_error is not None or status == "sent":
                row.last_error = last_error
            if next_retry_at is not None:
                row.next_retry_at = next_retry_at
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                "outbox",
                "state_changed",
                outbox_id,
                scope={"session_id": row.session_id},
                patch={"status": status},
            )
            return row

    async def reset_for_retry(self, outbox_id: str, payload: dict[str, Any]) -> OutboxItemRow:
        """将失败出站条目重置为 `pending` 并归零重试计数。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(OutboxItemRow, outbox_id)
            if row is None:
                raise ResourceNotFoundError(entity="outbox_item", entity_id=outbox_id)
            row.payload_json = _dumps_json(payload)
            row.status = "pending"
            row.attempts = 0
            row.last_error = None
            row.next_retry_at = now
            row.updated_at = now
            await uow.session.flush()
            uow.track("outbox", "state_changed", outbox_id, patch={"status": "pending"})
            return row

    async def resolve_bot_id(self, *, session_id: str | None, connector_id: str) -> str | None:
        """按关联会话或连接器默认 Bot 解析出站条目归属的 `bot_id`。"""
        async with self.db.read_session() as session:
            if session_id:
                sess = await session.get(SessionRow, session_id)
                if sess is not None:
                    return sess.bot_id
            conn = await session.get(ConnectorRow, connector_id)
            if conn is not None and conn.default_bot_id:
                return conn.default_bot_id
        return None


class ConnectorPeerLookup:
    """为连接器管理与路由提供 Bot 查询与常规会话创建的最小内聚访问。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get_bot(self, bot_id: str) -> BotRow | None:
        """按主键查询 Bot。"""
        async with self.db.read_session() as session:
            return await session.get(BotRow, bot_id)

    async def get_bot_by_name(self, name: str) -> BotRow | None:
        """按全 Unicode 大小写不敏感唯一 `name` 查询 Bot。"""
        from ello.services.bots.errors import InvalidBotNameError
        from ello.services.bots.naming import normalize_bot_name_key

        try:
            name_key = normalize_bot_name_key(name)
        except InvalidBotNameError:
            return None
        async with self.db.read_session() as session:
            stmt = select(BotRow).where(BotRow.name_key == name_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list_bots(self, *, include_archived: bool = False) -> list[BotRow]:
        """列出候选 Bot，用于连接器入站消息首部 `@<Bot Name>` 最长前缀匹配。"""
        async with self.db.read_session() as session:
            stmt = select(BotRow)
            if not include_archived:
                stmt = stmt.where(BotRow.archived_at.is_(None))
            stmt = stmt.order_by(BotRow.created_at.asc(), BotRow.id.asc())
            return list((await session.execute(stmt)).scalars().all())

    async def create_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        permission_mode_override: SessionPermissionMode | None = None,
    ) -> SessionRow:
        """为连接器通道创建新的 `project` 类型会话。"""
        now = self.db.now()
        sid = generate_id(ID_PREFIX_SESSION)
        async with self.db.uow() as uow:
            row = SessionRow(
                id=sid,
                session_kind="project",
                bot_id=bot_id,
                harness_id=harness_id,
                ephemeral=0,
                title=title,
                permission_mode_override=permission_mode_override,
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
                scope={"bot_id": bot_id, "session_id": sid},
                revision=1,
                patch={"session_kind": "project", "title": title},
            )
            return row


__all__ = ["ConnectorPeerLookup", "OutboxRepository"]
