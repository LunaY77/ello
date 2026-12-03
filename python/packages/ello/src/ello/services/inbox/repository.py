# pyright: strict
"""统一收件箱 `inbox_items` 表领域仓储：创建、键集游标分页、防篡改决议与状态过期。"""

from __future__ import annotations

import json
from collections.abc import Mapping
from typing import Any, Literal, cast

from pydantic import JsonValue
from sqlalchemy import and_, func, or_, select, update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models import ID_PREFIX_INBOX, InboxItemRow, InboxKind, InboxState, RunRow, generate_id

from .errors import InboxAlreadyResolvedError, InboxHashMismatchError
from .hashing import compute_args_hash, verify_args_hash
from .models import InboxResolution, InboxResolutionOutcome
from .validation import validate_and_normalize_resolution


def _dumps_json(value: Any) -> str:
    """将 Python 对象序列化为紧凑 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy 执行结果的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


def parse_json_object(raw: str | None) -> dict[str, JsonValue]:
    """将可空 JSON 文本解析为字典，非法或空值返回空字典。"""
    if not raw:
        return {}
    loaded = json.loads(raw)
    if isinstance(loaded, dict):
        return cast(dict[str, JsonValue], loaded)
    return {}


class InboxRepository:
    """封装 `inbox_items` 表的创建、多维分页查询、乐观锁决议与超时过期处理。"""

    def __init__(self, db: Database) -> None:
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
        """按状态、类别、Bot 与会话查询收件箱条目。"""
        rows, _ = await self.list_page(
            state=state,
            kind=kind,
            bot_id=bot_id,
            session_id=session_id,
            cursor=None,
            limit=limit,
        )
        return rows

    async def list_page(
        self,
        *,
        state: InboxState | None = None,
        kind: InboxKind | None = None,
        bot_id: str | None = None,
        session_id: str | None = None,
        cursor: tuple[str, str] | None = None,
        limit: int = 50,
    ) -> tuple[list[InboxItemRow], bool]:
        """按 `(created_at, id)` 键集游标分页查询条目，返回 `(page_rows, has_more)`。"""
        clamped_limit = max(1, min(limit, 200))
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
            if cursor is not None:
                cursor_created_at, cursor_id = cursor
                stmt = stmt.where(
                    or_(
                        InboxItemRow.created_at < cursor_created_at,
                        and_(InboxItemRow.created_at == cursor_created_at, InboxItemRow.id < cursor_id),
                    )
                )
            stmt = stmt.order_by(InboxItemRow.created_at.desc(), InboxItemRow.id.desc()).limit(clamped_limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > clamped_limit
        return rows[:clamped_limit], has_more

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
                payload_json=_dumps_json(payload),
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
        """按乐观锁 `expected_revision` 直接提交决议并更新收件箱状态。"""
        now = self.db.now()
        next_revision = expected_revision + 1
        async with self.db.uow() as uow:
            res = await uow.session.execute(
                update(InboxItemRow)
                .where(InboxItemRow.id == item_id, InboxItemRow.revision == expected_revision)
                .values(
                    state=state,
                    resolution_json=_dumps_json(resolution),
                    decided_via=decided_via,
                    resolved_at=now,
                    revision=next_revision,
                )
            )
            if _rowcount_of(res) == 0:
                current_rev = (
                    await uow.session.execute(select(InboxItemRow.revision).where(InboxItemRow.id == item_id))
                ).scalar_one_or_none()
                if current_rev is None:
                    raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
                raise RevisionConflictError(
                    entity="inbox_item",
                    entity_id=item_id,
                    expected_revision=expected_revision,
                    current_revision=int(current_rev),
                )
            row = await uow.session.get(InboxItemRow, item_id, populate_existing=True)
            if row is None:
                raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
            uow.track(
                "inbox",
                "state_changed",
                item_id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                revision=row.revision,
                patch={"state": state, "decided_via": decided_via},
            )
            return row

    async def commit_verified_resolution(
        self,
        *,
        item_id: str,
        decision: InboxResolution | Mapping[str, Any] | str,
        expected_args_hash: str | None,
        expected_revision: int | None,
        decided_via: str,
        note: str | None,
    ) -> tuple[InboxItemRow, InboxResolutionOutcome, dict[str, JsonValue], str]:
        """在单次写事务内执行状态/过期/乐观锁/`args_hash` 全量防篡改校验并提交决议。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(InboxItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
            if row.state != "pending":
                raise InboxAlreadyResolvedError(item_id=item_id, current_state=row.state)
            if row.expires_at is not None and row.expires_at <= now:
                raise InboxAlreadyResolvedError(
                    item_id=item_id,
                    current_state="expired",
                    message=f"Inbox item '{item_id}' has expired.",
                )
            if expected_revision is not None and row.revision != expected_revision:
                raise RevisionConflictError(
                    entity="inbox_item",
                    entity_id=item_id,
                    expected_revision=expected_revision,
                    current_revision=row.revision,
                )

            kind = cast(InboxKind, row.kind)
            stored_payload = parse_json_object(row.payload_json)
            computed_hash = compute_args_hash(kind, stored_payload)
            if not verify_args_hash(row.args_hash, computed_hash):
                raise InboxHashMismatchError(
                    item_id=item_id,
                    reason="stored_payload_tampered",
                    expected_hash=row.args_hash,
                    actual_hash=computed_hash,
                )
            if expected_args_hash is not None and not verify_args_hash(row.args_hash, expected_args_hash):
                raise InboxHashMismatchError(
                    item_id=item_id,
                    reason="expected_args_hash_mismatch",
                    expected_hash=expected_args_hash,
                    actual_hash=row.args_hash,
                )

            new_state, outcome, resolution_dict = validate_and_normalize_resolution(
                kind,
                stored_payload,
                decision,
                note=note,
            )
            res = await uow.session.execute(
                update(InboxItemRow)
                .where(
                    InboxItemRow.id == item_id,
                    InboxItemRow.revision == row.revision,
                    InboxItemRow.state == "pending",
                )
                .values(
                    state=new_state,
                    resolution_json=_dumps_json(resolution_dict),
                    decided_via=decided_via,
                    resolved_at=now,
                    revision=row.revision + 1,
                )
            )
            if _rowcount_of(res) == 0:
                raise InboxAlreadyResolvedError(item_id=item_id, current_state="resolved")

            updated_row = await uow.session.get(InboxItemRow, item_id, populate_existing=True)
            if updated_row is None:
                raise ResourceNotFoundError(entity="inbox_item", entity_id=item_id)
            uow.track(
                "inbox",
                "state_changed",
                item_id,
                scope={"bot_id": updated_row.bot_id, "session_id": updated_row.session_id},
                revision=updated_row.revision,
                patch={"state": new_state, "outcome": outcome, "decided_via": decided_via},
            )
            return updated_row, outcome, resolution_dict, computed_hash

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
            return _rowcount_of(result)

    async def expire_single_if_pending(self, item_id: str) -> None:
        """将单个处于 pending 的条目幂等标记为 expired。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            await uow.session.execute(
                update(InboxItemRow)
                .where(InboxItemRow.id == item_id, InboxItemRow.state == "pending")
                .values(state="expired", resolved_at=now, revision=InboxItemRow.revision + 1)
            )

    async def try_transition_run(
        self,
        run_id: str | None,
        *,
        expected: str,
        target: Literal["running", "waiting_for_user"],
    ) -> None:
        """在审批挂起/恢复边界按预期状态条件推进关联 Run 状态。"""
        if not run_id:
            return
        async with self.db.uow() as uow:
            row = await uow.session.get(RunRow, run_id)
            if row is None or row.status != expected:
                return
            row.status = target
            await uow.session.flush()
            uow.track(
                "run",
                "state_changed",
                run_id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                patch={"status": target},
            )


__all__ = ["InboxRepository", "parse_json_object"]
