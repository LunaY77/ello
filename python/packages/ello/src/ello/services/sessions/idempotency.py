# pyright: strict
"""基于 SQLite `idempotency_keys` 表的写操作幂等去重守卫（含同键并发串行保护）。"""

from __future__ import annotations

import asyncio
import hashlib
import json
from collections.abc import Awaitable, Callable
from typing import Any, TypeVar
from weakref import WeakValueDictionary

from pydantic import BaseModel

from ello.db.v2_database import V2Database
from ello.repositories.v2 import IdempotencyKeyRepository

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


class IdempotencyGuard:
    """封装 `Idempotency-Key` 查询、并发同键串行化、响应持久化与安全回放。"""

    def __init__(self, db: V2Database) -> None:
        self._repo = IdempotencyKeyRepository(db)
        self._key_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    def _lock_for(self, idem_key: str) -> asyncio.Lock:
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


__all__ = ["IdempotencyGuard", "compute_request_hash"]
