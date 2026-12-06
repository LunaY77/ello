# pyright: strict
"""统一收件箱 `inbox_items` 表领域仓储：创建、键集游标分页、防篡改决议与状态过期。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from datetime import timedelta
from typing import Any, Literal, cast

from pydantic import JsonValue
from sqlalchemy import and_, func, or_, select, update

from ello.core.database import Database, utc
from ello.core.errors import (
    IdempotencyConflictError,
    InvalidRequestError,
    ResourceNotFoundError,
    RevisionConflictError,
)
from ello.models import ID_PREFIX_INBOX, IdempotencyKeyRow, InboxItemRow, InboxKind, InboxState, RunRow, generate_id

from .errors import InboxAlreadyResolvedError, InboxHashMismatchError
from .hashing import compute_args_hash, verify_args_hash
from .models import (
    HIGH_RISK_INBOX_KINDS,
    InboxItemView,
    InboxResolution,
    InboxResolutionOutcome,
    InboxResolutionResult,
    ResolveIdempotencySpec,
    ResumeMode,
)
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


@dataclass(frozen=True, slots=True)
class CommittedResolution:
    """`commit_verified_resolution` 单事务返回结果（含是否幂等重放标志）。"""

    row: InboxItemRow | None
    outcome: InboxResolutionOutcome
    resolution: dict[str, JsonValue]
    computed_hash: str
    replayed_result: InboxResolutionResult | None = None


def _row_to_view_snapshot(row: InboxItemRow, outcome: InboxResolutionOutcome) -> InboxItemView:
    """在写事务内构造用于持久化幂等响应快照的 `InboxItemView`。"""
    return InboxItemView(
        id=row.id,
        kind=cast(InboxKind, row.kind),
        state=cast(InboxState, row.state),
        outcome=outcome,
        bot_id=row.bot_id,
        session_id=row.session_id,
        run_id=row.run_id,
        call_id=row.call_id,
        title=row.title,
        summary=row.summary,
        payload=parse_json_object(row.payload_json),
        args_hash=row.args_hash,
        resolution=parse_json_object(row.resolution_json) if row.resolution_json is not None else None,
        decided_via=row.decided_via,
        expires_at=row.expires_at,
        revision=row.revision,
        created_at=row.created_at,
        resolved_at=row.resolved_at,
    )


async def _lookup_idem_in_tx(
    session: Any,
    spec: ResolveIdempotencySpec,
    *,
    now: str,
) -> InboxResolutionResult | None:
    """在当前 UoW 事务内查询未过期幂等快照；同键参数冲突时抛出 409 `IdempotencyConflictError`。"""
    existing = await session.get(IdempotencyKeyRow, spec.idem_key)
    if existing is None or existing.expires_at <= now:
        return None
    if existing.method != spec.method or existing.route != spec.route or existing.request_hash != spec.request_hash:
        raise IdempotencyConflictError(idem_key=spec.idem_key)
    return InboxResolutionResult.model_validate_json(existing.response_json)


async def _upsert_idem_in_tx(
    session: Any,
    spec: ResolveIdempotencySpec,
    *,
    response_json: str,
    now_str: str,
    expires_str: str,
) -> None:
    """在当前 UoW 事务内原子写入或刷新幂等响应快照。"""
    existing = await session.get(IdempotencyKeyRow, spec.idem_key)
    if existing is not None:
        existing.method = spec.method
        existing.route = spec.route
        existing.request_hash = spec.request_hash
        existing.status_code = 200
        existing.response_json = response_json
        existing.created_at = now_str
        existing.expires_at = expires_str
        await session.flush()
        return
    session.add(
        IdempotencyKeyRow(
            idem_key=spec.idem_key,
            method=spec.method,
            route=spec.route,
            request_hash=spec.request_hash,
            status_code=200,
            response_json=response_json,
            created_at=now_str,
            expires_at=expires_str,
        )
    )
    await session.flush()


def _verify_pending_item_state(
    row: InboxItemRow | None,
    *,
    item_id: str,
    now: str,
    expected_revision: int | None,
) -> InboxItemRow:
    """校验收件箱条目存在、处于未过期 `pending` 态且满足乐观锁版本号。"""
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
    return row


def _verify_item_hashes_and_resolution(
    row: InboxItemRow,
    *,
    decision: InboxResolution | Mapping[str, Any] | str,
    expected_args_hash: str | None,
    note: str | None,
    require_high_risk_hash: bool,
) -> tuple[InboxState, InboxResolutionOutcome, dict[str, JsonValue], str]:
    """执行 `args_hash` 防篡改校验、高危必传哈希检查与判别联合决议归一化。"""
    kind = cast(InboxKind, row.kind)
    stored_payload = parse_json_object(row.payload_json)
    computed_hash = compute_args_hash(kind, stored_payload)
    if not verify_args_hash(row.args_hash, computed_hash):
        raise InboxHashMismatchError(
            item_id=row.id,
            reason="stored_payload_tampered",
            expected_hash=row.args_hash,
            actual_hash=computed_hash,
        )
    new_state, outcome, resolution_dict = validate_and_normalize_resolution(
        kind,
        stored_payload,
        decision,
        note=note,
    )
    if (
        require_high_risk_hash
        and kind in HIGH_RISK_INBOX_KINDS
        and (not expected_args_hash or not expected_args_hash.strip())
    ):
        raise InvalidRequestError(
            f"expected_args_hash is required when resolving high-risk inbox item of kind '{kind}'.",
            code="EXPECTED_ARGS_HASH_REQUIRED",
            details={"item_id": row.id, "kind": kind},
        )
    if expected_args_hash is not None and not verify_args_hash(row.args_hash, expected_args_hash):
        raise InboxHashMismatchError(
            item_id=row.id,
            reason="expected_args_hash_mismatch",
            expected_hash=expected_args_hash,
            actual_hash=row.args_hash,
        )
    return new_state, outcome, resolution_dict, computed_hash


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
        require_high_risk_hash: bool = False,
        idempotency: ResolveIdempotencySpec | None = None,
        resumed_via_hint: ResumeMode = "none",
    ) -> CommittedResolution:
        """在单次 `BEGIN IMMEDIATE` 事务内执行幂等查重/落库、状态/过期/乐观锁/`args_hash` 校验并提交决议。"""
        now_dt = self.db.clock()
        now = utc(now_dt)
        async with self.db.uow() as uow:
            if idempotency is not None:
                replayed = await _lookup_idem_in_tx(uow.session, idempotency, now=now)
                if replayed is not None:
                    return CommittedResolution(
                        row=None,
                        outcome=replayed.outcome,
                        resolution=replayed.resolution,
                        computed_hash=replayed.item.args_hash or "",
                        replayed_result=replayed,
                    )

            row = _verify_pending_item_state(
                await uow.session.get(InboxItemRow, item_id),
                item_id=item_id,
                now=now,
                expected_revision=expected_revision,
            )
            new_state, outcome, resolution_dict, computed_hash = _verify_item_hashes_and_resolution(
                row,
                decision=decision,
                expected_args_hash=expected_args_hash,
                note=note,
                require_high_risk_hash=require_high_risk_hash,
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
            if idempotency is not None:
                snapshot = InboxResolutionResult(
                    item=_row_to_view_snapshot(updated_row, outcome),
                    outcome=outcome,
                    resolution=resolution_dict,
                    resumed_via=resumed_via_hint,
                )
                expires_str = utc(now_dt + timedelta(seconds=idempotency.ttl_seconds))
                await _upsert_idem_in_tx(
                    uow.session,
                    idempotency,
                    response_json=snapshot.model_dump_json(),
                    now_str=now,
                    expires_str=expires_str,
                )
            return CommittedResolution(
                row=updated_row,
                outcome=outcome,
                resolution=resolution_dict,
                computed_hash=computed_hash,
            )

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

    async def ignore_pending_for_session(
        self,
        session_id: str,
        *,
        reason: str,
        run_ids: Sequence[str] | None = None,
        created_at_gte: str | None = None,
    ) -> list[InboxItemRow]:
        """在单事务内原子将会话关联的 pending 收件箱条目置为 `ignored`。"""
        now = self.db.now()
        resolution_payload: dict[str, Any] = {"outcome": "dismissed", "reason": reason}
        resolution_json = _dumps_json(resolution_payload)
        async with self.db.uow() as uow:
            stmt = select(InboxItemRow).where(
                InboxItemRow.session_id == session_id,
                InboxItemRow.state == "pending",
            )
            if run_ids is not None or created_at_gte is not None:
                clauses: list[Any] = []
                if run_ids:
                    clauses.append(InboxItemRow.run_id.in_(list(run_ids)))
                if created_at_gte is not None:
                    clauses.append(InboxItemRow.created_at >= created_at_gte)
                if clauses:
                    stmt = stmt.where(or_(*clauses))
            rows = list((await uow.session.execute(stmt)).scalars().all())
            for row in rows:
                row.state = "ignored"
                row.resolution_json = resolution_json
                row.decided_via = "system"
                row.resolved_at = now
                row.revision += 1
                uow.track(
                    "inbox",
                    "state_changed",
                    row.id,
                    scope={"bot_id": row.bot_id, "session_id": row.session_id},
                    revision=row.revision,
                    patch={"state": "ignored", "outcome": "dismissed", "decided_via": "system", "reason": reason},
                )
            await uow.session.flush()
            return rows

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
