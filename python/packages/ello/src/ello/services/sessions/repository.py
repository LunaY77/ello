# pyright: strict
"""`sessions`、`session_rewinds` 与关联上下文表领域内聚数据访问仓储。"""

from __future__ import annotations

import json
from enum import Enum
from typing import Any

from sqlalchemy import delete, select, tuple_, update
from sqlalchemy.ext.asyncio import AsyncSession
from sqlalchemy.orm import InstrumentedAttribute

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models import Base, ProjectRow, SessionRow, WorktreeRow
from ello.models.enums import (
    ID_PREFIX_SESSION,
    ComputerTarget,
    ContextBreakdown,
    SessionKind,
    SessionPermissionMode,
    generate_id,
)

from .node_repository import (
    SessionHarnessThreadRepository,
    SessionNodeRepository,
    SessionRewindRepository,
    node_row_from_entry,
)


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


async def update_with_revision[ModelT: Base](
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


class SessionRepository:
    """封装 `sessions` 表的统一读写、键集分页、乐观锁更新、上下文水位与 btw 归档。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, session_id: str) -> SessionRow | None:
        """按主键查询会话。"""
        async with self.db.read_session() as session:
            return await session.get(SessionRow, session_id)

    async def get_worktree(self, worktree_id: str) -> WorktreeRow | None:
        """按主键查询关联 Worktree。"""
        async with self.db.read_session() as session:
            return await session.get(WorktreeRow, worktree_id)

    async def project_exists(self, project_id: str) -> bool:
        """判断目标 Project 是否存在于控制面数据库。"""
        async with self.db.read_session() as session:
            return await session.get(ProjectRow, project_id) is not None

    async def get_home_for_bot(self, bot_id: str) -> SessionRow | None:
        """查询指定 Bot 当前唯一的活跃 Home Chat 会话。"""
        async with self.db.read_session() as session:
            stmt = select(SessionRow).where(
                SessionRow.bot_id == bot_id,
                SessionRow.session_kind == "home",
                SessionRow.archived_at.is_(None),
            )
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list(
        self,
        *,
        bot_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        session_kind: SessionKind | None = None,
        include_ephemeral: bool = False,
        include_archived: bool = False,
        include_home: bool = True,
        limit: int = 50,
    ) -> list[SessionRow]:
        """按多维过滤条件查询会话列表。"""
        rows = await self.list_page(
            bot_id=bot_id,
            project_id=project_id,
            worktree_id=worktree_id,
            session_kind=session_kind,
            include_ephemeral=include_ephemeral,
            include_archived=include_archived,
            include_home=include_home,
            unread_only=False,
            q=None,
            cursor=None,
            limit=limit,
        )
        return rows[:limit]

    @staticmethod
    def _apply_list_filters(
        stmt: Any,
        *,
        bot_id: str | None,
        project_id: str | None,
        worktree_id: str | None,
        session_kind: SessionKind | None,
        include_ephemeral: bool,
        include_archived: bool,
        include_home: bool,
        unread_only: bool,
        q: str | None,
    ) -> Any:
        """为会话查询语句组合多维筛选条件。"""
        if bot_id is not None:
            stmt = stmt.where(SessionRow.bot_id == bot_id)
        if project_id is not None:
            stmt = stmt.where(SessionRow.project_id == project_id)
        if worktree_id is not None:
            stmt = stmt.where(SessionRow.worktree_id == worktree_id)
        if session_kind is not None:
            stmt = stmt.where(SessionRow.session_kind == session_kind)
        if not include_home:
            stmt = stmt.where(SessionRow.session_kind != "home")
        if not include_ephemeral:
            stmt = stmt.where(SessionRow.ephemeral == 0)
        if not include_archived:
            stmt = stmt.where(SessionRow.archived_at.is_(None))
        if unread_only:
            stmt = stmt.where(SessionRow.latest_seq > SessionRow.last_read_seq)
        if q and q.strip():
            stmt = stmt.where(SessionRow.title.ilike(f"%{q.strip()}%"))
        return stmt

    async def list_page(
        self,
        *,
        bot_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        session_kind: SessionKind | None = None,
        include_ephemeral: bool = False,
        include_archived: bool = False,
        include_home: bool = True,
        unread_only: bool = False,
        q: str | None = None,
        cursor: tuple[int, str, str] | None = None,
        limit: int = 50,
    ) -> list[SessionRow]:
        """按多维过滤与严格键集游标返回最多 `limit + 1` 条会话行。"""
        async with self.db.read_session() as session:
            stmt = self._apply_list_filters(
                select(SessionRow),
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                session_kind=session_kind,
                include_ephemeral=include_ephemeral,
                include_archived=include_archived,
                include_home=include_home,
                unread_only=unread_only,
                q=q,
            )
            if cursor is not None:
                c_pinned, c_updated_at, c_id = cursor
                stmt = stmt.where(
                    tuple_(SessionRow.pinned, SessionRow.updated_at, SessionRow.id) < (c_pinned, c_updated_at, c_id)
                )
            stmt = stmt.order_by(SessionRow.pinned.desc(), SessionRow.updated_at.desc(), SessionRow.id.desc()).limit(
                limit + 1
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_forked_from(
        self,
        source_session_id: str,
        *,
        include_ephemeral: bool = False,
        include_archived: bool = False,
    ) -> list[SessionRow]:
        """利用 `idx_sessions_fork_origin` 索引按创建时间正序列出从指定会话分叉出的全部子分支。"""
        async with self.db.read_session() as session:
            stmt = select(SessionRow).where(
                SessionRow.forked_from_session_id == source_session_id,
                SessionRow.forked_at_node_id.is_not(None),
            )
            if not include_ephemeral:
                stmt = stmt.where(SessionRow.ephemeral == 0)
            if not include_archived:
                stmt = stmt.where(SessionRow.archived_at.is_(None))
            stmt = stmt.order_by(SessionRow.created_at.asc(), SessionRow.id.asc())
            return list((await session.execute(stmt)).scalars().all())

    async def rotate_home_session(
        self,
        old_home_id: str,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        expected_revision: int | None,
        new_session_id: str | None = None,
    ) -> tuple[SessionRow, SessionRow]:
        """在单一 UoW 事务内原子归档旧 Home Chat 并创建新的唯一活跃 `session_kind='home'` 会话。"""
        now = self.db.now()
        new_sid = new_session_id or generate_id(ID_PREFIX_SESSION)
        async with self.db.uow() as uow:
            old_home = await uow.session.get(SessionRow, old_home_id)
            if old_home is None or old_home.bot_id != bot_id or old_home.session_kind != "home":
                raise ResourceNotFoundError(entity="session", entity_id=old_home_id)
            if old_home.archived_at is not None:
                raise RevisionConflictError(
                    entity="session",
                    entity_id=old_home_id,
                    expected_revision=expected_revision or old_home.revision,
                    current_revision=old_home.revision,
                    message=f"Home session '{old_home_id}' has already been archived.",
                )
            if expected_revision is not None and old_home.revision != expected_revision:
                raise RevisionConflictError(
                    entity="session",
                    entity_id=old_home_id,
                    expected_revision=expected_revision,
                    current_revision=old_home.revision,
                )

            old_home.archived_at = now
            old_home.revision += 1
            old_home.updated_at = now
            await uow.session.flush()

            new_home = SessionRow(
                id=new_sid,
                session_kind="home",
                bot_id=bot_id,
                harness_id=harness_id,
                ephemeral=0,
                title=title,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(new_home)
            await uow.session.flush()

            uow.track(
                "session",
                "updated",
                old_home.id,
                scope={"bot_id": bot_id, "session_id": old_home.id},
                revision=old_home.revision,
                patch={"archived_at": now},
            )
            uow.track(
                "session",
                "created",
                new_home.id,
                scope={"bot_id": bot_id, "session_id": new_home.id},
                revision=1,
                patch={"session_kind": "home", "title": title, "archived_session_id": old_home.id},
            )
            return old_home, new_home

    async def create(
        self,
        *,
        session_kind: SessionKind,
        bot_id: str,
        harness_id: str,
        session_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        harness_ref: str | None = None,
        parent_session_id: str | None = None,
        parent_call_id: str | None = None,
        forked_from_session_id: str | None = None,
        forked_at_node_id: str | None = None,
        fork_anchor: dict[str, Any] | None = None,
        ephemeral: bool | None = None,
        title: str = "",
        model_override: str | None = None,
        effort_override: str | None = None,
        fast_override: bool | None = None,
        permission_mode_override: SessionPermissionMode | None = None,
        computer_target_override: ComputerTarget | None = None,
        context_window: int = 0,
    ) -> SessionRow:
        """创建统一会话并登记变更事件。"""
        now = self.db.now()
        sid = session_id or generate_id(ID_PREFIX_SESSION)
        is_ephemeral = (session_kind == "btw") if ephemeral is None else ephemeral
        async with self.db.uow() as uow:
            row = SessionRow(
                id=sid,
                session_kind=session_kind,
                bot_id=bot_id,
                project_id=project_id,
                worktree_id=worktree_id,
                harness_id=harness_id,
                harness_ref=harness_ref,
                parent_session_id=parent_session_id,
                parent_call_id=parent_call_id,
                forked_from_session_id=forked_from_session_id,
                forked_at_node_id=forked_at_node_id,
                fork_anchor_json=dumps_json(fork_anchor) if fork_anchor is not None else None,
                ephemeral=int(is_ephemeral),
                title=title,
                model_override=model_override,
                effort_override=effort_override,
                fast_override=int(fast_override) if fast_override is not None else None,
                permission_mode_override=permission_mode_override,
                computer_target_override=computer_target_override,
                context_window=context_window,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "session",
                "created",
                sid,
                scope={"bot_id": bot_id, "project_id": project_id, "worktree_id": worktree_id, "session_id": sid},
                revision=1,
                patch={"session_kind": session_kind, "title": title},
            )
            return row

    async def update(
        self,
        session_id: str,
        *,
        expected_revision: int,
        bot_id: str | Unset = UNSET,
        project_id: str | Unset | None = UNSET,
        worktree_id: str | Unset | None = UNSET,
        session_kind: SessionKind | Unset = UNSET,
        ephemeral: bool | Unset = UNSET,
        title: str | Unset = UNSET,
        pinned: bool | Unset = UNSET,
        muted: bool | Unset = UNSET,
        archived_at: str | Unset | None = UNSET,
        last_read_seq: int | Unset = UNSET,
        harness_id: str | Unset = UNSET,
        harness_ref: str | Unset | None = UNSET,
        harness_ref_stale: bool | Unset = UNSET,
        pending_harness_switch: str | Unset | None = UNSET,
        model_override: str | Unset | None = UNSET,
        effort_override: str | Unset | None = UNSET,
        fast_override: bool | Unset | None = UNSET,
        permission_mode_override: SessionPermissionMode | Unset | None = UNSET,
        computer_target_override: ComputerTarget | Unset | None = UNSET,
        last_suggestion: str | Unset | None = UNSET,
    ) -> SessionRow:
        """按乐观锁 `expected_revision` 更新会话属性、绑定工作区、覆写配置或执行移交/转正。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        for key, val in (
            ("bot_id", bot_id),
            ("project_id", project_id),
            ("worktree_id", worktree_id),
            ("session_kind", session_kind),
            ("title", title),
            ("archived_at", archived_at),
            ("last_read_seq", last_read_seq),
            ("harness_id", harness_id),
            ("harness_ref", harness_ref),
            ("pending_harness_switch", pending_harness_switch),
            ("model_override", model_override),
            ("effort_override", effort_override),
            ("permission_mode_override", permission_mode_override),
            ("computer_target_override", computer_target_override),
            ("last_suggestion", last_suggestion),
        ):
            if not isinstance(val, UnsetType):
                values[key] = val
                patch[key] = val
        for key, bval in (
            ("ephemeral", ephemeral),
            ("pinned", pinned),
            ("muted", muted),
            ("harness_ref_stale", harness_ref_stale),
        ):
            if not isinstance(bval, UnsetType):
                values[key] = int(bval)
                patch[key] = bval
        if not isinstance(fast_override, UnsetType):
            values["fast_override"] = int(fast_override) if fast_override is not None else None
            patch["fast_override"] = fast_override

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=SessionRow,
                pk_attr=SessionRow.id,
                rev_attr=SessionRow.revision,
                entity_name="session",
                entity_id=session_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track(
                "session",
                "updated",
                session_id,
                scope={
                    "bot_id": row.bot_id,
                    "project_id": row.project_id,
                    "worktree_id": row.worktree_id,
                    "session_id": session_id,
                },
                revision=row.revision,
                patch=patch,
            )
            return row

    async def update_context_stats(
        self,
        session_id: str,
        *,
        context_tokens: int,
        context_prev_tokens: int,
        context_window: int,
        breakdown: ContextBreakdown | None = None,
    ) -> SessionRow:
        """更新精确整型上下文窗口实时水位与 7 行明细。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            existing = await uow.session.get(SessionRow, session_id)
            if existing is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            existing.context_tokens = context_tokens
            existing.context_prev_tokens = context_prev_tokens
            existing.context_window = context_window
            if breakdown is not None:
                existing.context_breakdown_json = breakdown.model_dump_json()
            existing.revision += 1
            existing.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                session_id,
                scope={"bot_id": existing.bot_id, "session_id": session_id},
                revision=existing.revision,
                patch={"context_tokens": context_tokens, "context_window": context_window},
            )
            return existing

    async def archive_side_chat_if_open(self, side_session_id: str) -> None:
        """若 `btw` 旁路会话尚未归档，则原子置位 `archived_at`。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            live_side = await uow.session.get(SessionRow, side_session_id)
            if live_side is None or live_side.archived_at is not None:
                return
            live_side.archived_at = now
            live_side.revision += 1
            live_side.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                live_side.id,
                scope={
                    "bot_id": live_side.bot_id,
                    "project_id": live_side.project_id,
                    "worktree_id": live_side.worktree_id,
                    "session_id": live_side.id,
                },
                revision=live_side.revision,
                patch={"archived_at": now},
            )

    async def update_worktree_owner_in_tx(
        self,
        session: AsyncSession,
        worktree_id: str,
        *,
        expected_revision: int,
        owner_bot_id: str,
    ) -> WorktreeRow:
        """在移交写事务内乐观锁更新 Worktree 的 `owner_bot_id`。"""
        now = self.db.now()
        return await update_with_revision(
            session,
            model=WorktreeRow,
            pk_attr=WorktreeRow.id,
            rev_attr=WorktreeRow.revision,
            entity_name="worktree",
            entity_id=worktree_id,
            expected_revision=expected_revision,
            values={"owner_bot_id": owner_bot_id, "updated_at": now},
        )

    async def delete(self, session_id: str) -> None:
        """物理删除指定会话。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(SessionRow, session_id)
            if existing is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            bot_id = existing.bot_id
            await uow.session.execute(delete(SessionRow).where(SessionRow.id == session_id))
            uow.track("session", "deleted", session_id, scope={"bot_id": bot_id, "session_id": session_id})


__all__ = [
    "UNSET",
    "SessionHarnessThreadRepository",
    "SessionNodeRepository",
    "SessionRepository",
    "SessionRewindRepository",
    "Unset",
    "UnsetType",
    "dumps_json",
    "node_row_from_entry",
    "rowcount_of",
    "update_with_revision",
]
