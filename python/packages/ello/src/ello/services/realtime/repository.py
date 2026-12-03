# pyright: strict
"""系统变更流水表 `change_events` 的领域数据访问仓储。"""

from __future__ import annotations

import json
from typing import Any

from sqlalchemy import CursorResult, delete, func, select

from ello.core.database import Database
from ello.models.enums import ChangeAction
from ello.models.system import ChangeEventRow


def _dumps_json(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _rowcount(result: Any) -> int:
    if isinstance(result, CursorResult):
        return int(result.rowcount or 0)
    return 0


class ChangeEventRepository:
    """封装 `change_events` 表的增量事件查询、最新序号读取与窗口裁剪。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def latest_seq(self) -> int:
        """返回当前变更流水表的最大自增序号（无记录时返回 0）。"""
        async with self.db.read_session() as session:
            val = (await session.execute(select(func.coalesce(func.max(ChangeEventRow.seq), 0)))).scalar_one()
            return int(val)

    async def earliest_seq(self) -> int | None:
        """返回当前保留窗口内最早的变更序号（无记录时返回 None）。"""
        async with self.db.read_session() as session:
            val = (await session.execute(select(func.min(ChangeEventRow.seq)))).scalar_one_or_none()
            return int(val) if val is not None else None

    async def list_after(self, after_seq: int, *, limit: int = 200) -> list[ChangeEventRow]:
        """按序号升序读取 `after_seq` 之后的增量变更，供 Global SSE 断线补发。"""
        async with self.db.read_session() as session:
            stmt = (
                select(ChangeEventRow)
                .where(ChangeEventRow.seq > after_seq)
                .order_by(ChangeEventRow.seq.asc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def append(
        self,
        *,
        entity: str,
        action: ChangeAction,
        entity_id: str,
        scope: dict[str, Any] | None = None,
        revision: int | None = None,
        patch: dict[str, Any] | None = None,
    ) -> ChangeEventRow:
        """直接追加一条增量变更记录（支持开放 `entity`，如 `kb`、`canvas`）。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = ChangeEventRow(
                entity=entity,
                action=action,
                entity_id=entity_id,
                scope_json=_dumps_json(scope or {}),
                revision=revision,
                patch_json=_dumps_json(patch) if patch is not None else None,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            return row

    async def prune_before(self, *, before_created_at: str) -> int:
        """清理早于指定时间戳的旧变更流水。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(ChangeEventRow).where(ChangeEventRow.created_at < before_created_at)
            )
            return _rowcount(result)


__all__ = ["ChangeEventRepository"]
