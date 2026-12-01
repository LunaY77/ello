"""系统表 `change_events`、`idempotency_keys` 与 `app_settings` v2 数据访问仓储。"""

from __future__ import annotations

from datetime import timedelta
from typing import Any

from sqlalchemy import delete, func, select

from ello.core.errors import IdempotencyConflictError, ResourceNotFoundError
from ello.db.uow import utc
from ello.db.v2_database import V2Database
from ello.db.v2_models import AppSettingRow, ChangeEventRow, IdempotencyKeyRow
from ello.db.v2_schema import ChangeAction

from ._base import dumps_json, rowcount_of, update_with_revision

DEFAULT_IDEMPOTENCY_TTL_SEC = 86_400


class ChangeEventRepository:
    """封装 `change_events` 表的增量事件查询、最新序号读取与窗口裁剪。"""

    def __init__(self, db: V2Database) -> None:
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
                scope_json=dumps_json(scope or {}),
                revision=revision,
                patch_json=dumps_json(patch) if patch is not None else None,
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
            return rowcount_of(result)


class IdempotencyKeyRepository:
    """封装 `idempotency_keys` 表的幂等键查询、冲突校验、写入与过期清理。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def lookup(
        self,
        *,
        idem_key: str,
        method: str,
        route: str,
        request_hash: str,
        now: str | None = None,
    ) -> IdempotencyKeyRow | None:
        """查询未过期的幂等响应缓存；若同 key 被用于不同请求则抛 `IdempotencyConflictError`。"""
        current_time = now or self.db.now()
        async with self.db.read_session() as session:
            row = await session.get(IdempotencyKeyRow, idem_key)
            if row is None or row.expires_at <= current_time:
                return None
            if row.method != method or row.route != route or row.request_hash != request_hash:
                raise IdempotencyConflictError(idem_key=idem_key)
            return row

    async def insert(
        self,
        *,
        idem_key: str,
        method: str,
        route: str,
        request_hash: str,
        status_code: int,
        response: Any,
        ttl_seconds: int = DEFAULT_IDEMPOTENCY_TTL_SEC,
    ) -> IdempotencyKeyRow:
        """写入幂等键响应快照；若已有同参数未过期缓存则直接返回，参数冲突抛 409。"""
        now_dt = self.db.clock()
        now_str = utc(now_dt)
        expires_str = utc(now_dt + timedelta(seconds=ttl_seconds))
        response_json = response if isinstance(response, str) else dumps_json(response)

        async with self.db.uow() as uow:
            existing = await uow.session.get(IdempotencyKeyRow, idem_key)
            if existing is not None:
                if existing.expires_at > now_str:
                    if existing.method != method or existing.route != route or existing.request_hash != request_hash:
                        raise IdempotencyConflictError(idem_key=idem_key)
                    return existing
                existing.method = method
                existing.route = route
                existing.request_hash = request_hash
                existing.status_code = status_code
                existing.response_json = response_json
                existing.created_at = now_str
                existing.expires_at = expires_str
                await uow.session.flush()
                return existing

            row = IdempotencyKeyRow(
                idem_key=idem_key,
                method=method,
                route=route,
                request_hash=request_hash,
                status_code=status_code,
                response_json=response_json,
                created_at=now_str,
                expires_at=expires_str,
            )
            uow.session.add(row)
            await uow.session.flush()
            return row

    async def purge_expired(self, *, now: str | None = None) -> int:
        """删除已过期的幂等键记录。"""
        cutoff = now or self.db.now()
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(IdempotencyKeyRow).where(IdempotencyKeyRow.expires_at <= cutoff))
            return rowcount_of(result)


class AppSettingRepository:
    """封装 `app_settings` 表的全局配置键值读写与乐观锁更新。"""

    def __init__(self, db: V2Database) -> None:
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

    async def set(
        self,
        key: str,
        value: Any,
        *,
        expected_revision: int | None = None,
    ) -> AppSettingRow:
        """写入或按乐观锁 `expected_revision` 更新配置项并广播 `settings` 变更。"""
        now = self.db.now()
        value_json = dumps_json(value)
        async with self.db.uow() as uow:
            if expected_revision is not None:
                row = await update_with_revision(
                    uow.session,
                    model=AppSettingRow,
                    pk_attr=AppSettingRow.key,
                    rev_attr=AppSettingRow.revision,
                    entity_name="app_setting",
                    entity_id=key,
                    expected_revision=expected_revision,
                    values={"value_json": value_json, "updated_at": now},
                )
                uow.track("settings", "updated", key, revision=row.revision, patch={"key": key, "value": value})
                return row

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
            if rowcount_of(result) == 0:
                raise ResourceNotFoundError(entity="app_setting", entity_id=key)
            uow.track("settings", "deleted", key)


__all__ = [
    "DEFAULT_IDEMPOTENCY_TTL_SEC",
    "AppSettingRepository",
    "ChangeEventRepository",
    "IdempotencyKeyRepository",
]
