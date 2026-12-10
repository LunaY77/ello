# pyright: strict
"""系统变更流水表 `change_events` 的领域数据访问仓储。"""

from __future__ import annotations

import json
from typing import Any, cast

from pydantic import JsonValue
from sqlalchemy import CursorResult, delete, func, select

from ello.core.database import Database
from ello.models.enums import ChangeAction
from ello.models.system import ChangeEventRow
from ello.schemas.events import ChangeEventItem, ChangeEventsResponse


def _decode_json_dict(raw: str | None) -> dict[str, JsonValue] | None:
    if raw is None:
        return None
    try:
        loaded = json.loads(raw)
    except ValueError:
        return None
    if isinstance(loaded, dict):
        return cast(dict[str, JsonValue], loaded)
    return None


def _row_to_item(row: ChangeEventRow) -> ChangeEventItem:
    return ChangeEventItem(
        seq=row.seq,
        entity=row.entity,
        action=row.action,
        entity_id=row.entity_id,
        scope=_decode_json_dict(row.scope_json) or {},
        revision=row.revision,
        patch=_decode_json_dict(row.patch_json),
        created_at=row.created_at,
    )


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

    async def list_changes_page(self, *, after: int = 0, limit: int = 200) -> ChangeEventsResponse:
        """在单次只读会话内返回增量变更分页响应，避免路由层直接依赖 ORM 行对象。"""
        async with self.db.read_session() as session:
            earliest_raw = (await session.execute(select(func.min(ChangeEventRow.seq)))).scalar_one_or_none()
            earliest = int(earliest_raw) if earliest_raw is not None else None
            latest = int((await session.execute(select(func.coalesce(func.max(ChangeEventRow.seq), 0)))).scalar_one())
            stmt = (
                select(ChangeEventRow)
                .where(ChangeEventRow.seq > after)
                .order_by(ChangeEventRow.seq.asc())
                .limit(limit + 1)
            )
            rows = list((await session.execute(stmt)).scalars().all())

        resync_required = after > 0 and earliest is not None and earliest > after + 1
        has_more = len(rows) > limit
        page = rows[:limit]
        return ChangeEventsResponse(
            items=tuple(_row_to_item(row) for row in page),
            latest_seq=latest,
            has_more=has_more,
            resync_required=resync_required,
        )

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
