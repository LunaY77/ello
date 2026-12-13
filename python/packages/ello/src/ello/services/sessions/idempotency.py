# pyright: strict
"""基于 SQLite `idempotency_keys` 表的写操作幂等去重仓储与并发守卫。"""

from __future__ import annotations

import asyncio
import hashlib
import json
from collections.abc import Awaitable, Callable
from datetime import timedelta
from typing import Any, TypeVar
from weakref import WeakValueDictionary

from pydantic import BaseModel
from sqlalchemy import delete
from sqlalchemy.dialects.sqlite import insert as sqlite_insert

from ello.core.database import Database, utc
from ello.core.errors import IdempotencyConflictError
from ello.models import IdempotencyKeyRow

from .repository import dumps_json, rowcount_of

DEFAULT_IDEMPOTENCY_TTL_SEC = 86_400

ModelT = TypeVar("ModelT", bound=BaseModel)


def compute_request_hash(*, method: str, route: str, payload: Any) -> str:
    """对方法、路由与规范化请求体计算稳定 SHA-256 哈希，用于检测 Idempotency-Key 冲突复用。"""
    canonical = json.dumps(
        {"method": method.upper(), "route": route, "body": payload},
        sort_keys=True,
        ensure_ascii=False,
        separators=(",", ":"),
    )
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


class IdempotencyKeyRepository:
    """封装 `idempotency_keys` 表的幂等键查询、冲突校验、写入与过期清理。"""

    def __init__(self, db: Database) -> None:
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
                return await self._reuse_or_refresh_existing(
                    uow.session,
                    existing,
                    idem_key=idem_key,
                    method=method,
                    route=route,
                    request_hash=request_hash,
                    status_code=status_code,
                    response_json=response_json,
                    now_str=now_str,
                    expires_str=expires_str,
                )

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

    @staticmethod
    async def _reuse_or_refresh_existing(
        session: Any,
        existing: IdempotencyKeyRow,
        *,
        idem_key: str,
        method: str,
        route: str,
        request_hash: str,
        status_code: int,
        response_json: str,
        now_str: str,
        expires_str: str,
    ) -> IdempotencyKeyRow:
        """命中未过期缓存时校验一致性并返回，已过期则原地覆写为新快照。"""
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
        await session.flush()
        return existing

    async def try_reserve(
        self,
        *,
        idem_key: str,
        method: str,
        route: str,
        request_hash: str,
        status_code: int = 200,
        response: Any = None,
        ttl_seconds: int = DEFAULT_IDEMPOTENCY_TTL_SEC,
    ) -> bool:
        """原子抢占幂等键（`ON CONFLICT DO NOTHING`）；首次占位成功返回 `True`，重复请求返回 `False`。"""
        now_dt = self.db.clock()
        now_str = utc(now_dt)
        expires_str = utc(now_dt + timedelta(seconds=ttl_seconds))
        response_json = response if isinstance(response, str) else dumps_json(response if response is not None else {})

        async with self.db.uow() as uow:
            await uow.session.execute(
                delete(IdempotencyKeyRow).where(
                    IdempotencyKeyRow.idem_key == idem_key,
                    IdempotencyKeyRow.expires_at <= now_str,
                )
            )
            stmt = (
                sqlite_insert(IdempotencyKeyRow)
                .values(
                    idem_key=idem_key,
                    method=method,
                    route=route,
                    request_hash=request_hash,
                    status_code=status_code,
                    response_json=response_json,
                    created_at=now_str,
                    expires_at=expires_str,
                )
                .on_conflict_do_nothing(index_elements=[IdempotencyKeyRow.idem_key])
            )
            result = await uow.session.execute(stmt)
            return rowcount_of(result) == 1

    async def purge_expired(self, *, now: str | None = None) -> int:
        """删除已过期的幂等键记录。"""
        cutoff = now or self.db.now()
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(IdempotencyKeyRow).where(IdempotencyKeyRow.expires_at <= cutoff))
            return rowcount_of(result)


class IdempotencyGuard:
    """封装 `Idempotency-Key` 查询、并发同键串行化、响应持久化与安全回放。"""

    def __init__(self, db: Database) -> None:
        self._repo = IdempotencyKeyRepository(db)
        self._key_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    def _lock_for(self, idem_key: str) -> asyncio.Lock:
        """获取指定幂等键对应的进程内串行互斥锁。"""
        lock = self._key_locks.get(idem_key)
        if lock is None:
            lock = asyncio.Lock()
            self._key_locks[idem_key] = lock
        return lock

    async def execute(
        self,
        *,
        idem_key: str | None,
        method: str,
        route: str,
        payload: Any,
        status_code: int,
        response_model: type[ModelT],
        action: Callable[[], Awaitable[ModelT]],
    ) -> tuple[ModelT, bool]:
        """在指定 `idem_key` 下至多执行一次 `action`；命中未过期缓存时返回 `(cached, True)`。"""
        if not idem_key:
            return await action(), False

        normalized_key = idem_key.strip()
        if not normalized_key:
            return await action(), False

        req_hash = compute_request_hash(method=method, route=route, payload=payload)
        async with self._lock_for(normalized_key):
            cached = await self._repo.lookup(
                idem_key=normalized_key,
                method=method.upper(),
                route=route,
                request_hash=req_hash,
            )
            if cached is not None:
                return response_model.model_validate_json(cached.response_json), True

            result = await action()
            await self._repo.insert(
                idem_key=normalized_key,
                method=method.upper(),
                route=route,
                request_hash=req_hash,
                status_code=status_code,
                response=result.model_dump(mode="json"),
            )
            return result, False


__all__ = [
    "DEFAULT_IDEMPOTENCY_TTL_SEC",
    "IdempotencyGuard",
    "IdempotencyKeyRepository",
    "compute_request_hash",
]
