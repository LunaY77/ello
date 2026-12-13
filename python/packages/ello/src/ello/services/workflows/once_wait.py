# pyright: strict
"""一次性异步事件挂起原语（`OnceWait`：事件到达与截止时间到期在单行事务 `WHERE state='armed'` 竞争消费）。"""

from __future__ import annotations

import fnmatch
import json
from collections.abc import Awaitable, Callable, Mapping
from typing import Literal, cast

from pydantic import BaseModel, ConfigDict, JsonValue
from sqlalchemy import CursorResult, select, update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import ID_PREFIX_ONCE_WAIT, OnceWaitRow, OnceWaitState, generate_id

type OnceWaitWakeCallback = Callable[[OnceWaitRow, Literal["fired", "expired"], dict[str, JsonValue]], Awaitable[None]]


class OnceWaitView(BaseModel):
    """`once_waits` 只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    owner_bot_id: str
    owner_session_id: str | None = None
    work_item_id: str | None = None
    event_type: str
    event_filter: dict[str, JsonValue]
    prompt: str
    deadline_at: str
    state: OnceWaitState
    outcome: dict[str, JsonValue] | None = None
    created_at: str
    consumed_at: str | None = None


def _parse_json_dict(raw: str | None) -> dict[str, JsonValue]:
    if not raw:
        return {}
    try:
        loaded: object = json.loads(raw)
        if isinstance(loaded, dict):
            return cast(dict[str, JsonValue], loaded)
    except ValueError:
        return {}
    return {}


def row_to_once_wait_view(row: OnceWaitRow) -> OnceWaitView:
    """将 ORM `OnceWaitRow` 转换为不可变 `OnceWaitView`。"""
    state: OnceWaitState
    if row.state == "fired":
        state = "fired"
    elif row.state == "expired":
        state = "expired"
    elif row.state == "cancelled":
        state = "cancelled"
    else:
        state = "armed"
    return OnceWaitView(
        id=row.id,
        owner_bot_id=row.owner_bot_id,
        owner_session_id=row.owner_session_id,
        work_item_id=row.work_item_id,
        event_type=row.event_type,
        event_filter=_parse_json_dict(row.event_filter_json),
        prompt=row.prompt,
        deadline_at=row.deadline_at,
        state=state,
        outcome=_parse_json_dict(row.outcome_json) if row.outcome_json is not None else None,
        created_at=row.created_at,
        consumed_at=row.consumed_at,
    )


def matches_event_filter(
    event_filter: Mapping[str, JsonValue],
    payload: Mapping[str, JsonValue],
    *,
    event_type: str | None = None,
) -> bool:
    """校验入站事件载荷是否精确匹配 `event_filter`（支持扁平键值相等、`events` 集合与 `contains` 子串过滤）。"""
    for key, expected in event_filter.items():
        if key == "contains":
            haystack = json.dumps(dict(payload), ensure_ascii=False)
            if str(expected) not in haystack:
                return False
            continue
        if key == "events" and isinstance(expected, list):
            if event_type is None or event_type not in expected:
                return False
            continue
        actual = payload.get(key)
        if actual != expected:
            return False
    return True


def _matches_wait_event_type(pattern: str, event_type: str) -> bool:
    cleaned = pattern.strip()
    if cleaned == event_type:
        return True
    if "*" in cleaned or "?" in cleaned:
        return fnmatch.fnmatchcase(event_type, cleaned)
    if "," in cleaned:
        return event_type in {part.strip() for part in cleaned.split(",") if part.strip()}
    return False


class OnceWaitService:
    """管理 `--once --by` 一次性事件等待的注册、原子单行竞争消费、到期扫描与取消。"""

    def __init__(self, db: Database, *, on_wake: OnceWaitWakeCallback | None = None) -> None:
        self._db = db
        self._on_wake = on_wake

    async def create_wait(
        self,
        *,
        owner_bot_id: str,
        event_type: str,
        deadline_at: str,
        owner_session_id: str | None = None,
        work_item_id: str | None = None,
        event_filter: Mapping[str, JsonValue] | None = None,
        prompt: str = "",
    ) -> OnceWaitView:
        """创建处于 `armed` 状态的一次性事件等待记录。"""
        now = self._db.now()
        row = OnceWaitRow(
            id=generate_id(ID_PREFIX_ONCE_WAIT),
            owner_bot_id=owner_bot_id,
            owner_session_id=owner_session_id,
            work_item_id=work_item_id,
            event_type=event_type.strip(),
            event_filter_json=json.dumps(dict(event_filter or {}), ensure_ascii=False, separators=(",", ":")),
            prompt=prompt,
            deadline_at=deadline_at,
            state="armed",
            created_at=now,
        )
        async with self._db.uow() as uow:
            uow.session.add(row)
            await uow.session.flush()
        log.info(
            "已注册一次性异步事件挂起 OnceWait",
            event_name="once_wait_armed",
            wait_id=row.id,
            owner_bot_id=owner_bot_id,
            event_type=row.event_type,
            deadline_at=deadline_at,
        )
        return row_to_once_wait_view(row)

    async def list_armed(self, *, event_type_prefix: str | None = None) -> list[OnceWaitView]:
        """列举当前处于 `armed` 状态的一次性事件等待项（可选按事件前缀过滤）。"""
        async with self._db.read_session() as session:
            stmt = select(OnceWaitRow).where(OnceWaitRow.state == "armed").order_by(OnceWaitRow.created_at.asc())
            if event_type_prefix:
                stmt = stmt.where(OnceWaitRow.event_type.like(f"{event_type_prefix}%"))
            rows = list((await session.execute(stmt)).scalars().all())
        return [row_to_once_wait_view(row) for row in rows]

    async def dispatch_event(
        self,
        event_type: str,
        payload: Mapping[str, JsonValue],
    ) -> list[OnceWaitView]:
        """匹配同 `event_type`（或通配模式）的 `armed` 等待项，通过单行事务 `WHERE state = 'armed'` 原子竞争消费。"""
        async with self._db.read_session() as session:
            candidates = list(
                (
                    await session.execute(
                        select(OnceWaitRow).where(
                            OnceWaitRow.state == "armed",
                        )
                    )
                )
                .scalars()
                .all()
            )
        fired_views: list[OnceWaitView] = []
        payload_dict: dict[str, JsonValue] = dict(payload)
        for cand in candidates:
            if not _matches_wait_event_type(cand.event_type, event_type):
                continue
            event_filter = _parse_json_dict(cand.event_filter_json)
            if not matches_event_filter(event_filter, payload_dict, event_type=event_type):
                continue
            claimed = await self._claim_wait(
                cand.id, new_state="fired", outcome={"event_type": event_type, "payload": payload_dict}
            )
            if claimed is None:
                continue
            fired_views.append(row_to_once_wait_view(claimed))
            if self._on_wake is not None:
                await self._on_wake(claimed, "fired", payload_dict)
        return fired_views

    async def sweep_expired(self, *, now_iso: str | None = None) -> list[OnceWaitView]:
        """扫描已超过 `deadline_at` 的 `armed` 等待项，在单行事务内原子竞争标记为 `expired`。"""
        cutoff = now_iso or self._db.now()
        async with self._db.read_session() as session:
            candidates = list(
                (
                    await session.execute(
                        select(OnceWaitRow).where(
                            OnceWaitRow.state == "armed",
                            OnceWaitRow.deadline_at <= cutoff,
                        )
                    )
                )
                .scalars()
                .all()
            )
        expired_views: list[OnceWaitView] = []
        for cand in candidates:
            outcome: dict[str, JsonValue] = {"reason": "deadline_expired", "deadline_at": cand.deadline_at}
            claimed = await self._claim_wait(cand.id, new_state="expired", outcome=outcome)
            if claimed is None:
                continue
            expired_views.append(row_to_once_wait_view(claimed))
            if self._on_wake is not None:
                await self._on_wake(claimed, "expired", outcome)
        return expired_views

    async def cancel_wait(self, wait_id: str) -> OnceWaitView:
        """取消处于 `armed` 状态的一次性事件等待；不存在时抛 `ResourceNotFoundError`。"""
        claimed = await self._claim_wait(wait_id, new_state="cancelled", outcome={"reason": "cancelled"})
        if claimed is not None:
            return row_to_once_wait_view(claimed)
        async with self._db.read_session() as session:
            existing = await session.get(OnceWaitRow, wait_id)
            if existing is None:
                raise ResourceNotFoundError(entity="once_wait", entity_id=wait_id)
            return row_to_once_wait_view(existing)

    async def _claim_wait(
        self,
        wait_id: str,
        *,
        new_state: Literal["fired", "expired", "cancelled"],
        outcome: Mapping[str, JsonValue],
    ) -> OnceWaitRow | None:
        """核心单行 CAS 竞争消费：`WHERE id = :id AND state = 'armed'`，先到者胜出，绝不重复唤醒。"""
        now = self._db.now()
        outcome_json = json.dumps(dict(outcome), ensure_ascii=False, separators=(",", ":"))
        async with self._db.uow() as uow:
            stmt = (
                update(OnceWaitRow)
                .where(OnceWaitRow.id == wait_id, OnceWaitRow.state == "armed")
                .values(state=new_state, outcome_json=outcome_json, consumed_at=now)
            )
            res = cast(CursorResult[object], await uow.session.execute(stmt))
            if int(res.rowcount or 0) == 0:
                return None
            row = await uow.session.get(OnceWaitRow, wait_id)
            if row is not None:
                log.info(
                    "OnceWait 原子消费结束",
                    event_name="wait_ended",
                    wait_id=wait_id,
                    state=new_state,
                    owner_bot_id=row.owner_bot_id,
                )
            return row


__all__ = [
    "OnceWaitService",
    "OnceWaitView",
    "OnceWaitWakeCallback",
    "matches_event_filter",
    "row_to_once_wait_view",
]
