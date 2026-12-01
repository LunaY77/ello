"""Ello v2 仓储层共享辅助原语：哨兵未传标记、JSON 编解码与乐观锁更新辅助。"""

from __future__ import annotations

import json
from enum import Enum
from typing import Any

from sqlalchemy import select, update
from sqlalchemy.ext.asyncio import AsyncSession
from sqlalchemy.orm import InstrumentedAttribute

from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.db.v2_models import V2Base


class UnsetType(Enum):
    """区分字段“未传入（保持原值）”与“显式传入 None（清空）”的哨兵枚举类型。"""

    UNSET = "UNSET"


UNSET = UnsetType.UNSET
type Unset = UnsetType


def dumps_json(value: Any) -> str:
    """将 Python 结构紧凑序列化为 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy 执行结果的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


async def update_with_revision[ModelT: V2Base](
    session: AsyncSession,
    *,
    model: type[ModelT],
    pk_attr: InstrumentedAttribute[str],
    rev_attr: InstrumentedAttribute[int],
    entity_name: str,
    entity_id: str,
    expected_revision: int,
    values: dict[str, Any],
) -> ModelT:
    """按 `expected_revision` 执行乐观锁条件更新并自增 revision，冲突时抛 `RevisionConflictError`。"""
    next_revision = expected_revision + 1
    stmt = (
        update(model)
        .where(pk_attr == entity_id, rev_attr == expected_revision)
        .values(**values, revision=next_revision)
    )
    result = await session.execute(stmt)
    if rowcount_of(result) == 0:
        current_rev = (await session.execute(select(rev_attr).where(pk_attr == entity_id))).scalar_one_or_none()
        if current_rev is None:
            raise ResourceNotFoundError(entity=entity_name, entity_id=entity_id)
        raise RevisionConflictError(
            entity=entity_name,
            entity_id=entity_id,
            expected_revision=expected_revision,
            current_revision=int(current_rev),
        )
    row = await session.get(model, entity_id, populate_existing=True)
    if row is None:
        raise ResourceNotFoundError(entity=entity_name, entity_id=entity_id)
    return row


__all__ = [
    "UNSET",
    "Unset",
    "UnsetType",
    "dumps_json",
    "rowcount_of",
    "update_with_revision",
]
