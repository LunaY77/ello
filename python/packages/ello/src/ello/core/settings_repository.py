# pyright: strict
"""系统全局配置表 `app_settings` 的数据访问仓储。"""

from __future__ import annotations

import json
from typing import Any

from sqlalchemy import CursorResult, delete, select, update

from ello.core.database import Database, UnitOfWork
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models.system import AppSettingRow


def _dumps_json(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _rowcount(result: Any) -> int:
    if isinstance(result, CursorResult):
        return int(result.rowcount or 0)
    return 0


class AppSettingRepository:
    """封装 `app_settings` 表的全局配置键值读写与乐观锁更新。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, key: str) -> AppSettingRow | None:
        """按配置键查询单条设置。"""
        async with self.db.read_session() as session:
            return await session.get(AppSettingRow, key)

    async def list_all(self) -> list[AppSettingRow]:
        """按 key 升序读取全部全局动态设置。"""
        async with self.db.read_session() as session:
            stmt = select(AppSettingRow).order_by(AppSettingRow.key.asc())
            return list((await session.execute(stmt)).scalars().all())

    async def _update_with_optimistic_lock(
        self,
        uow: UnitOfWork,
        *,
        key: str,
        value: Any,
        value_json: str,
        now: str,
        expected_revision: int,
    ) -> AppSettingRow:
        stmt = (
            update(AppSettingRow)
            .where(AppSettingRow.key == key, AppSettingRow.revision == expected_revision)
            .values(value_json=value_json, updated_at=now, revision=AppSettingRow.revision + 1)
        )
        result = await uow.session.execute(stmt)
        if _rowcount(result) == 0:
            existing_rev = await uow.session.get(AppSettingRow, key)
            if existing_rev is None:
                raise ResourceNotFoundError(entity="app_setting", entity_id=key)
            raise RevisionConflictError(
                entity="app_setting",
                entity_id=key,
                expected_revision=expected_revision,
                current_revision=existing_rev.revision,
            )
        updated = await uow.session.get(AppSettingRow, key)
        if updated is None:
            raise ResourceNotFoundError(entity="app_setting", entity_id=key)
        await uow.session.refresh(updated)
        uow.track("settings", "updated", key, revision=updated.revision, patch={"key": key, "value": value})
        return updated

    async def set(
        self,
        key: str,
        value: Any,
        *,
        expected_revision: int | None = None,
    ) -> AppSettingRow:
        """写入或按乐观锁 `expected_revision` 更新配置项并广播 `settings` 变更。"""
        now = self.db.now()
        value_json = _dumps_json(value)
        async with self.db.uow() as uow:
            if expected_revision is not None:
                return await self._update_with_optimistic_lock(
                    uow,
                    key=key,
                    value=value,
                    value_json=value_json,
                    now=now,
                    expected_revision=expected_revision,
                )

            existing = await uow.session.get(AppSettingRow, key)
            if existing is not None:
                existing.value_json = value_json
                existing.revision += 1
                existing.updated_at = now
                await uow.session.flush()
                uow.track("settings", "updated", key, revision=existing.revision, patch={"key": key, "value": value})
                return existing

            row = AppSettingRow(key=key, value_json=value_json, revision=1, updated_at=now)
            uow.session.add(row)
            await uow.session.flush()
            uow.track("settings", "created", key, revision=1, patch={"key": key, "value": value})
            return row

    async def delete(self, key: str) -> None:
        """删除指定配置项。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(AppSettingRow).where(AppSettingRow.key == key))
            if _rowcount(result) == 0:
                raise ResourceNotFoundError(entity="app_setting", entity_id=key)
            uow.track("settings", "deleted", key)


__all__ = ["AppSettingRepository"]
