"""统一收件箱 `inbox_items` 表 v2 数据访问仓储。"""

from __future__ import annotations

from typing import Any

from sqlalchemy import func, select, update

from ello.db.v2_database import V2Database
from ello.db.v2_models import InboxItemRow
from ello.db.v2_schema import ID_PREFIX_INBOX, InboxKind, InboxState, generate_id

from ._base import dumps_json, rowcount_of, update_with_revision


class InboxRepository:
    """封装 `inbox_items` 表的创建、多维过滤、乐观锁决议与超时过期处理。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, item_id: str) -> InboxItemRow | None:
        """按主键查询收件箱条目。"""
        async with self.db.read_session() as session:
            return await session.get(InboxItemRow, item_id)

    async def count_pending(self, *, bot_id: str | None = None) -> int:
        """统计当前未处理的 pending 条目数。"""
        async with self.db.read_session() as session:
            stmt = select(func.count()).select_from(InboxItemRow).where(InboxItemRow.state == "pending")
            if bot_id is not None:
                stmt = stmt.where(InboxItemRow.bot_id == bot_id)
            return int((await session.execute(stmt)).scalar_one())

    async def list(
        self,
        *,
        state: InboxState | None = "pending",
        kind: InboxKind | None = None,
        bot_id: str | None = None,
        session_id: str | None = None,
        limit: int = 50,
    ) -> list[InboxItemRow]:
        """按状态、类别、Bot 与会话分页查询收件箱条目。"""
        async with self.db.read_session() as session:
            stmt = select(InboxItemRow)
            if state is not None:
                stmt = stmt.where(InboxItemRow.state == state)
            if kind is not None:
                stmt = stmt.where(InboxItemRow.kind == kind)
            if bot_id is not None:
                stmt = stmt.where(InboxItemRow.bot_id == bot_id)
            if session_id is not None:
                stmt = stmt.where(InboxItemRow.session_id == session_id)
            stmt = stmt.order_by(InboxItemRow.created_at.desc(), InboxItemRow.id.desc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        kind: InboxKind,
        bot_id: str,
        title: str,
        payload: dict[str, Any],
        item_id: str | None = None,
        session_id: str | None = None,
        run_id: str | None = None,
        call_id: str | None = None,
        summary: str = "",
        args_hash: str | None = None,
        expires_at: str | None = None,
    ) -> InboxItemRow:
        """创建统一待办条目并登记 `inbox.created` 增量变更。"""
        now = self.db.now()
        iid = item_id or generate_id(ID_PREFIX_INBOX)
        async with self.db.uow() as uow:
            row = InboxItemRow(
                id=iid,
                kind=kind,
                state="pending",
                bot_id=bot_id,
                session_id=session_id,
                run_id=run_id,
                call_id=call_id,
                title=title,
                summary=summary,
                payload_json=dumps_json(payload),
                args_hash=args_hash,
                expires_at=expires_at,
                revision=1,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "inbox",
                "created",
                iid,
                scope={"bot_id": bot_id, "session_id": session_id},
                revision=1,
                patch={"kind": kind, "state": "pending", "title": title},
            )
            return row

    async def resolve(
        self,
        item_id: str,
        *,
        expected_revision: int,
        state: InboxState,
        resolution: dict[str, Any],
        decided_via: str,
    ) -> InboxItemRow:
        """按乐观锁 `expected_revision` 提交人工决议并更新收件箱状态。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=InboxItemRow,
                pk_attr=InboxItemRow.id,
                rev_attr=InboxItemRow.revision,
                entity_name="inbox_item",
                entity_id=item_id,
                expected_revision=expected_revision,
                values={
                    "state": state,
                    "resolution_json": dumps_json(resolution),
                    "decided_via": decided_via,
                    "resolved_at": now,
                },
            )
            uow.track(
                "inbox",
                "state_changed",
                item_id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                revision=row.revision,
                patch={"state": state, "decided_via": decided_via},
            )
            return row

    async def expire_due(self, *, now: str | None = None) -> int:
        """将已超过 `expires_at` 的 pending 条目批量标记为 `expired`。"""
        cutoff = now or self.db.now()
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                update(InboxItemRow)
                .where(
                    InboxItemRow.state == "pending",
                    InboxItemRow.expires_at.is_not(None),
                    InboxItemRow.expires_at <= cutoff,
                )
                .values(state="expired", resolved_at=cutoff)
            )
            return rowcount_of(result)


__all__ = ["InboxRepository"]
