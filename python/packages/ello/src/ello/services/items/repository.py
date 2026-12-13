# pyright: strict
"""工作项域仓储实现：`BEGIN IMMEDIATE` 树深/有界 BFS 环检测、键集游标分页与只读投影水合。"""

from __future__ import annotations

import asyncio
import json
from collections import deque
from collections.abc import Sequence
from pathlib import Path
from typing import Any, Literal, cast

from pydantic import JsonValue
from sqlalchemy import and_, delete, func, or_, select
from sqlalchemy.ext.asyncio import AsyncSession
from sqlalchemy.orm import aliased

from ello.core.database import Database, UnitOfWork
from ello.core.errors import (
    ConflictError,
    InvalidRequestError,
    ResourceNotFoundError,
    RevisionConflictError,
)
from ello.core.logging import log
from ello.core.pagination import decode_pair_cursor, encode_cursor
from ello.models import (
    ID_PREFIX_BOT,
    ID_PREFIX_WORK_ITEM,
    ID_PREFIX_WORK_ITEM_COMMENT,
    ID_PREFIX_WORK_ITEM_LINK,
    BotRow,
    GitHubObjectSnapshotRow,
    InboxItemRow,
    ItemDependencyRow,
    ProjectRow,
    SessionRow,
    SwarmTaskRow,
    VerificationReceiptRow,
    WorkItemCommentRow,
    WorkItemLinkRow,
    WorkItemRow,
    WorktreeRow,
    generate_id,
)
from ello.models.enums import (
    GitHubObjectKind,
    WorkItemCommentAuthorKind,
    WorkItemLinkKind,
    WorkItemPriority,
    WorkItemStatus,
)
from ello.services.github.identity import parse_github_ref
from ello.services.github.models import GitHubLinkSnapshotView
from ello.services.github.snapshot_repository import row_to_snapshot_view
from ello.services.swarm.verifier import VerificationPolicy, read_worktree_git_state

from .errors import (
    ItemDependencyCycleError,
    ItemHierarchyCycleError,
    ItemTreeDepthExceededError,
    WorkItemGateFailedError,
    WorkItemIllegalTransitionError,
)
from .models import (
    DEFAULT_ITEMS_PAGE_LIMIT,
    MAX_DAG_TRAVERSAL_NODES,
    MAX_ITEM_DEPENDENCIES_PER_NODE,
    MAX_ITEM_TREE_DEPTH,
    MAX_ITEMS_PAGE_LIMIT,
    CreateWorkItemCommentInput,
    CreateWorkItemInput,
    CreateWorkItemLinkInput,
    UpdateWorkItemInput,
    WorkItemCommentListResponse,
    WorkItemCommentView,
    WorkItemDependencyView,
    WorkItemDetailView,
    WorkItemLinkView,
    WorkItemListResponse,
    WorkItemProgressSummary,
    WorkItemView,
)

_TERMINAL_STATUSES: frozenset[str] = frozenset({"done", "cancelled"})


def _item_scope(row: WorkItemRow) -> dict[str, Any]:
    scope: dict[str, Any] = {"bot_id": row.owner_bot_id, "item_id": row.id}
    if row.project_id is not None:
        scope["project_id"] = row.project_id
    if row.session_id is not None:
        scope["session_id"] = row.session_id
    return scope


def _parse_attachments(raw: str) -> tuple[str, ...]:
    try:
        parsed = json.loads(raw)
    except ValueError:
        return ()
    if not isinstance(parsed, list):
        return ()
    items = cast(list[object], parsed)
    return tuple(item for item in items if isinstance(item, str))


def _clamp_limit(limit: int) -> int:
    if limit < 1:
        return 1
    if limit > MAX_ITEMS_PAGE_LIMIT:
        return MAX_ITEMS_PAGE_LIMIT
    return limit


class WorkItemRepository:
    """工作项域 SQLite 持久化与投影查询仓储。"""

    def __init__(self, db: Database) -> None:
        self._db = db

    async def get_row(self, item_id: str) -> WorkItemRow | None:
        """按主键读取原始工作项行。"""
        async with self._db.read_session() as session:
            return await session.get(WorkItemRow, item_id)

    async def resolve_owner_bot_id(self, owner_ref: str) -> str:
        """将 Bot ID、`bot:<id>` 或精确 Bot 名称（大小写不敏感，允许可选 `@` 前缀）解析为活跃 Bot ID。"""
        cleaned = owner_ref.strip()
        if cleaned.casefold().startswith("bot:"):
            cleaned = cleaned[4:].strip()
        normalized = cleaned.lstrip("@").strip()
        if not normalized:
            raise ResourceNotFoundError(entity="bot", entity_id=owner_ref)

        async with self._db.read_session() as session:
            bot: BotRow | None = None
            if normalized.startswith(ID_PREFIX_BOT):
                bot = await session.get(BotRow, normalized)
            if bot is None:
                bot = (
                    await session.execute(
                        select(BotRow)
                        .where(BotRow.name_key == normalized.casefold(), BotRow.archived_at.is_(None))
                        .limit(1)
                    )
                ).scalar_one_or_none()
            if bot is None and not normalized.startswith(ID_PREFIX_BOT):
                bot = await session.get(BotRow, normalized)
            if bot is None or bot.archived_at is not None:
                raise ResourceNotFoundError(entity="bot", entity_id=owner_ref)
            return bot.id

    async def get_parent_owner_and_origin(self, parent_item_id: str) -> tuple[str | None, str | None]:
        """读取父工作项的 `(owner_bot_id, origin_bot_id)` 以便校验父项协调方权限。"""
        async with self._db.read_session() as session:
            parent = await session.get(WorkItemRow, parent_item_id)
            if parent is None:
                return None, None
            return parent.owner_bot_id, parent.origin_bot_id

    async def get_swarm_id_for_item(self, row: WorkItemRow) -> str | None:
        """查询工作项关联的首个 `swarm_id`（优先正向 `swarm_task_id`，其次反向与父项关联）。"""
        swarm_ids = await self.get_swarm_ids_for_item(row)
        return next(iter(swarm_ids), None)

    async def get_swarm_ids_for_item(self, row: WorkItemRow) -> set[str]:
        """收集与工作项关联的全部 `swarm_id`（含自身 `swarm_task_id`、反向 `swarm_tasks.work_item_id` 与父项关联）。"""
        swarm_ids: set[str] = set()
        async with self._db.read_session() as session:
            direct_task_ids: list[str] = []
            target_item_ids: list[str] = [row.id]
            if row.swarm_task_id is not None:
                direct_task_ids.append(row.swarm_task_id)
            if row.parent_item_id is not None:
                target_item_ids.append(row.parent_item_id)
                parent_row = await session.get(WorkItemRow, row.parent_item_id)
                if parent_row is not None and parent_row.swarm_task_id is not None:
                    direct_task_ids.append(parent_row.swarm_task_id)

            if direct_task_ids:
                rows = (
                    (await session.execute(select(SwarmTaskRow.swarm_id).where(SwarmTaskRow.id.in_(direct_task_ids))))
                    .scalars()
                    .all()
                )
                swarm_ids.update(sid for sid in rows if sid)

            reverse_rows = (
                (
                    await session.execute(
                        select(SwarmTaskRow.swarm_id).where(SwarmTaskRow.work_item_id.in_(target_item_ids))
                    )
                )
                .scalars()
                .all()
            )
            swarm_ids.update(sid for sid in reverse_rows if sid)
        return swarm_ids

    async def is_bot_linked_to_item_tasks(self, row: WorkItemRow, actor_bot_id: str) -> bool:
        """判断 `actor_bot_id` 是否是直接绑定到该工作项的 `SwarmTask` 承接者或发起协调方。"""
        async with self._db.read_session() as session:
            task_clauses: list[Any] = [SwarmTaskRow.work_item_id == row.id]
            if row.swarm_task_id is not None:
                task_clauses.append(SwarmTaskRow.id == row.swarm_task_id)
            stmt = (
                select(SwarmTaskRow.id)
                .where(
                    or_(*task_clauses),
                    or_(
                        SwarmTaskRow.assigned_bot_id == actor_bot_id,
                        SwarmTaskRow.origin_bot_id == actor_bot_id,
                    ),
                )
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def is_bot_member_of_swarms(self, swarm_ids: set[str], actor_bot_id: str) -> bool:
        """判断 `actor_bot_id` 是否参与了目标 `swarm_ids` 中的任意 Swarm 任务。"""
        if not swarm_ids:
            return False
        async with self._db.read_session() as session:
            stmt = (
                select(SwarmTaskRow.id)
                .where(
                    SwarmTaskRow.swarm_id.in_(list(swarm_ids)),
                    or_(
                        SwarmTaskRow.assigned_bot_id == actor_bot_id,
                        SwarmTaskRow.origin_bot_id == actor_bot_id,
                    ),
                )
                .limit(1)
            )
            return (await session.execute(stmt)).scalar_one_or_none() is not None

    async def is_child_worker_of_parent(
        self,
        *,
        parent_item_id: str,
        actor_bot_id: str,
        actor_swarm_id: str | None,
    ) -> bool:
        """判断 `actor_bot_id` 是否是 `parent_item_id` 任一子工作项的负责人或承接 SwarmTask 执行者。"""
        async with self._db.read_session() as session:
            direct_child = (
                await session.execute(
                    select(WorkItemRow.id)
                    .where(
                        WorkItemRow.parent_item_id == parent_item_id,
                        or_(
                            WorkItemRow.owner_bot_id == actor_bot_id,
                            WorkItemRow.origin_bot_id == actor_bot_id,
                        ),
                    )
                    .limit(1)
                )
            ).scalar_one_or_none()
            if direct_child is not None:
                return True

            child_rows = (
                await session.execute(
                    select(WorkItemRow.id, WorkItemRow.swarm_task_id).where(
                        WorkItemRow.parent_item_id == parent_item_id
                    )
                )
            ).all()
            if not child_rows:
                return False
            child_ids = [cid for cid, _ in child_rows]
            child_task_ids = [tid for _, tid in child_rows if tid is not None]

            task_match_clauses: list[Any] = [SwarmTaskRow.work_item_id.in_(child_ids)]
            if child_task_ids:
                task_match_clauses.append(SwarmTaskRow.id.in_(child_task_ids))
            actor_clauses: list[Any] = [
                SwarmTaskRow.assigned_bot_id == actor_bot_id,
                SwarmTaskRow.origin_bot_id == actor_bot_id,
            ]
            if actor_swarm_id is not None:
                actor_clauses.append(SwarmTaskRow.swarm_id == actor_swarm_id)
            matched = (
                await session.execute(
                    select(SwarmTaskRow.id).where(or_(*task_match_clauses), or_(*actor_clauses)).limit(1)
                )
            ).scalar_one_or_none()
            return matched is not None

    @staticmethod
    def _build_list_conditions(
        *,
        status: WorkItemStatus | None,
        owner_bot_id: str | None,
        origin_bot_id: str | None,
        project_id: str | None,
        parent_item_id: str | None,
        root_only: bool,
        q: str | None,
        decoded: tuple[str, str] | None,
        scoped_bot_id: str | None,
        scoped_swarm_id: str | None,
    ) -> list[Any]:
        conditions: list[Any] = []
        exact_filters = (
            (WorkItemRow.status, status),
            (WorkItemRow.owner_bot_id, owner_bot_id),
            (WorkItemRow.origin_bot_id, origin_bot_id),
            (WorkItemRow.project_id, project_id),
            (WorkItemRow.parent_item_id, parent_item_id),
        )
        for col, val in exact_filters:
            if val is not None:
                conditions.append(col == val)
        if parent_item_id is None and root_only:
            conditions.append(WorkItemRow.parent_item_id.is_(None))
        if q is not None and q.strip():
            needle = f"%{q.strip()}%"
            conditions.append(
                or_(
                    WorkItemRow.title.ilike(needle),
                    WorkItemRow.description.ilike(needle),
                    WorkItemRow.done_means.ilike(needle),
                )
            )
        if scoped_bot_id is not None:
            parent_alias = aliased(WorkItemRow)
            owned_parent_subq = select(parent_alias.id).where(
                or_(
                    parent_alias.owner_bot_id == scoped_bot_id,
                    parent_alias.origin_bot_id == scoped_bot_id,
                )
            )
            bot_task_ids_subq = select(SwarmTaskRow.id).where(
                or_(
                    SwarmTaskRow.assigned_bot_id == scoped_bot_id,
                    SwarmTaskRow.origin_bot_id == scoped_bot_id,
                )
            )
            bot_reverse_items_subq = select(SwarmTaskRow.work_item_id).where(
                SwarmTaskRow.work_item_id.is_not(None),
                or_(
                    SwarmTaskRow.assigned_bot_id == scoped_bot_id,
                    SwarmTaskRow.origin_bot_id == scoped_bot_id,
                ),
            )
            scope_clauses: list[Any] = [
                WorkItemRow.owner_bot_id == scoped_bot_id,
                WorkItemRow.origin_bot_id == scoped_bot_id,
                WorkItemRow.parent_item_id.in_(owned_parent_subq),
                WorkItemRow.swarm_task_id.in_(bot_task_ids_subq),
                WorkItemRow.id.in_(bot_reverse_items_subq),
            ]
            if scoped_swarm_id is not None:
                swarm_task_subq = select(SwarmTaskRow.id).where(SwarmTaskRow.swarm_id == scoped_swarm_id)
                swarm_reverse_items_subq = select(SwarmTaskRow.work_item_id).where(
                    SwarmTaskRow.work_item_id.is_not(None),
                    SwarmTaskRow.swarm_id == scoped_swarm_id,
                )
                scope_clauses.append(WorkItemRow.swarm_task_id.in_(swarm_task_subq))
                scope_clauses.append(WorkItemRow.id.in_(swarm_reverse_items_subq))
            conditions.append(or_(*scope_clauses))
        if decoded is not None:
            cursor_updated_at, cursor_id = decoded
            conditions.append(
                or_(
                    WorkItemRow.updated_at < cursor_updated_at,
                    and_(WorkItemRow.updated_at == cursor_updated_at, WorkItemRow.id < cursor_id),
                )
            )
        return conditions

    async def list_items(
        self,
        *,
        status: WorkItemStatus | None = None,
        owner_bot_id: str | None = None,
        origin_bot_id: str | None = None,
        project_id: str | None = None,
        parent_item_id: str | None = None,
        root_only: bool = False,
        q: str | None = None,
        cursor: str | None = None,
        limit: int = DEFAULT_ITEMS_PAGE_LIMIT,
        scoped_bot_id: str | None = None,
        scoped_swarm_id: str | None = None,
    ) -> WorkItemListResponse:
        """按 `(updated_at DESC, id DESC)` 键集游标分页列举工作项。"""
        page_limit = _clamp_limit(limit)
        decoded = decode_pair_cursor(cursor)
        conditions = self._build_list_conditions(
            status=status,
            owner_bot_id=owner_bot_id,
            origin_bot_id=origin_bot_id,
            project_id=project_id,
            parent_item_id=parent_item_id,
            root_only=root_only,
            q=q,
            decoded=decoded,
            scoped_bot_id=scoped_bot_id,
            scoped_swarm_id=scoped_swarm_id,
        )
        stmt = select(WorkItemRow)
        if conditions:
            stmt = stmt.where(*conditions)
        stmt = stmt.order_by(WorkItemRow.updated_at.desc(), WorkItemRow.id.desc()).limit(page_limit + 1)

        async with self._db.read_session() as session:
            rows = list((await session.execute(stmt)).scalars().all())
            has_more = len(rows) > page_limit
            page_rows = rows[:page_limit]
            views = await self._hydrate_views(session, page_rows)

        next_cursor: str | None = None
        if has_more and page_rows:
            last = page_rows[-1]
            next_cursor = encode_cursor(last.updated_at, last.id)

        return WorkItemListResponse(
            items=tuple(views),
            next_cursor=next_cursor,
            has_more=has_more,
        )

    async def get_detail(self, item_id: str) -> WorkItemDetailView:
        """读取单个工作项完整详情（含子项摘要、依赖列表、链接与只读审批投影）。"""
        async with self._db.read_session() as session:
            row = await session.get(WorkItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            base_view = (await self._hydrate_views(session, [row]))[0]
            children_rows = list(
                (
                    await session.execute(
                        select(WorkItemRow)
                        .where(WorkItemRow.parent_item_id == item_id)
                        .order_by(WorkItemRow.created_at.asc(), WorkItemRow.id.asc())
                    )
                )
                .scalars()
                .all()
            )
            children_views = await self._hydrate_views(session, children_rows)
            dep_rows = list(
                (
                    await session.execute(
                        select(ItemDependencyRow)
                        .where(ItemDependencyRow.item_id == item_id)
                        .order_by(ItemDependencyRow.created_at.asc(), ItemDependencyRow.depends_on_item_id.asc())
                    )
                )
                .scalars()
                .all()
            )
            link_rows = list(
                (
                    await session.execute(
                        select(WorkItemLinkRow)
                        .where(WorkItemLinkRow.item_id == item_id)
                        .order_by(WorkItemLinkRow.created_at.asc(), WorkItemLinkRow.id.asc())
                    )
                )
                .scalars()
                .all()
            )
            snapshot_by_link_id = await self._load_github_snapshots_for_links(session, link_rows)

        return WorkItemDetailView(
            **base_view.model_dump(),
            children=tuple(children_views),
            dependencies=tuple(
                WorkItemDependencyView(
                    item_id=dep.item_id,
                    depends_on_item_id=dep.depends_on_item_id,
                    created_at=dep.created_at,
                )
                for dep in dep_rows
            ),
            links=tuple(
                WorkItemLinkView(
                    id=link.id,
                    item_id=link.item_id,
                    link_kind=cast(WorkItemLinkKind, link.link_kind),
                    target_ref=link.target_ref,
                    inbox_item_id=link.inbox_item_id,
                    label=link.label,
                    github_snapshot=snapshot_by_link_id.get(link.id),
                    created_at=link.created_at,
                )
                for link in link_rows
            ),
        )

    async def create_item(self, payload: CreateWorkItemInput) -> WorkItemView:
        """在 `BEGIN IMMEDIATE` 事务内创建工作项并校验树深与初始依赖无环。"""
        now = self._db.now()
        item_id = generate_id(ID_PREFIX_WORK_ITEM)
        closed_at = now if payload.status in _TERMINAL_STATUSES else None

        async with self._db.uow() as uow:
            await self._ensure_foreign_refs(
                uow.session,
                owner_bot_id=payload.owner_bot_id,
                origin_bot_id=payload.origin_bot_id,
                project_id=payload.project_id,
                worktree_id=payload.worktree_id,
                session_id=payload.session_id,
                swarm_task_id=payload.swarm_task_id,
            )
            depth = await self._resolve_parent_depth(uow.session, payload.parent_item_id)
            row = WorkItemRow(
                id=item_id,
                parent_item_id=payload.parent_item_id,
                depth=depth,
                owner_bot_id=payload.owner_bot_id,
                origin_bot_id=payload.origin_bot_id,
                project_id=payload.project_id,
                worktree_id=payload.worktree_id,
                session_id=payload.session_id,
                swarm_task_id=payload.swarm_task_id,
                title=payload.title.strip(),
                description=payload.description,
                done_means=payload.done_means,
                status=payload.status,
                waiting_note=payload.waiting_note,
                priority=payload.priority,
                revision=1,
                created_at=now,
                updated_at=now,
                closed_at=closed_at,
            )
            uow.session.add(row)
            await uow.session.flush()

            unique_deps = tuple(dict.fromkeys(payload.depends_on_item_ids))
            for dep_id in unique_deps:
                await self._insert_dependency_in_uow(uow.session, item_id, dep_id, now)

            uow.track(
                entity="work_item",
                action="created",
                entity_id=row.id,
                scope=_item_scope(row),
                revision=row.revision,
                patch={"status": row.status, "title": row.title},
            )
            view = (await self._hydrate_views(uow.session, [row]))[0]

        log.info(
            "工作项创建成功",
            event_name="work_item_created",
            item_id=view.id,
            owner_bot_id=view.owner_bot_id,
            parent_item_id=view.parent_item_id,
            depth=view.depth,
        )
        return view

    async def update_item(
        self,
        item_id: str,
        payload: UpdateWorkItemInput,
        *,
        force: bool = False,
        force_reason: str | None = None,
    ) -> WorkItemView:
        """按乐观锁 `expected_revision` 更新工作项，执行显式状态转移校验与 `done` 5 项硬检。"""
        now = self._db.now()
        fields = payload.model_fields_set

        # 若目标状态为 done 且非强制跳过，提前在事务外按任务维度采样所有关联 Worktree 的 HEAD SHA，避免写事务内子进程 IO
        worktree_head_shas: dict[str, str | None] = {}
        if "status" in fields and payload.status == "done" and not force:
            worktree_head_shas = await self._sample_item_worktree_head_shas(
                item_id,
                override_swarm_task_id=payload.swarm_task_id if "swarm_task_id" in fields else None,
                override_worktree_id=payload.worktree_id if "worktree_id" in fields else None,
                has_swarm_task_override="swarm_task_id" in fields,
                has_worktree_override="worktree_id" in fields,
            )

        async with self._db.uow() as uow:
            row = await uow.session.get(WorkItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            if row.revision != payload.expected_revision:
                raise RevisionConflictError(
                    entity="work_item",
                    entity_id=item_id,
                    expected_revision=payload.expected_revision,
                    current_revision=row.revision,
                )

            effective_swarm_task_id = payload.swarm_task_id if "swarm_task_id" in fields else row.swarm_task_id
            if "status" in fields and payload.status is not None and payload.status != row.status:
                self._assert_legal_transition(row, payload.status, force=force)
                if payload.status == "done":
                    await self._enforce_done_closing_gates(
                        uow.session,
                        row,
                        effective_swarm_task_id=effective_swarm_task_id,
                        force=force,
                        force_reason=force_reason,
                        worktree_head_shas=worktree_head_shas,
                        now=now,
                    )

            await self._ensure_foreign_refs(
                uow.session,
                owner_bot_id=payload.owner_bot_id if "owner_bot_id" in fields and payload.owner_bot_id else None,
                origin_bot_id=None,
                project_id=payload.project_id if "project_id" in fields else None,
                worktree_id=payload.worktree_id if "worktree_id" in fields else None,
                session_id=payload.session_id if "session_id" in fields else None,
                swarm_task_id=payload.swarm_task_id if "swarm_task_id" in fields else None,
            )

            if "parent_item_id" in fields and payload.parent_item_id != row.parent_item_id:
                await self._reparent_in_uow(uow.session, row, payload.parent_item_id, now)

            self._apply_item_field_updates(row, payload, fields, now)

            row.revision += 1
            row.updated_at = now
            await uow.session.flush()
            uow.track(
                entity="work_item",
                action="updated",
                entity_id=row.id,
                scope=_item_scope(row),
                revision=row.revision,
                patch={
                    "status": row.status,
                    "title": row.title,
                    "owner_bot_id": row.owner_bot_id,
                },
            )
            view = (await self._hydrate_views(uow.session, [row]))[0]

        return view

    async def _sample_item_worktree_head_shas(
        self,
        item_id: str,
        *,
        override_swarm_task_id: str | None = None,
        override_worktree_id: str | None = None,
        has_swarm_task_override: bool = False,
        has_worktree_override: bool = False,
    ) -> dict[str, str | None]:
        """在事务外按 `task_id` 异步采样工作项全部正/反向关联 `SwarmTask` 对应 Worktree 的实时 Git HEAD SHA。"""
        task_to_wt_id: dict[str, str | None] = {}
        wt_paths: dict[str, Path] = {}
        async with self._db.read_session() as session:
            row = await session.get(WorkItemRow, item_id)
            if row is None:
                return {}
            fallback_wt_id = override_worktree_id if has_worktree_override else row.worktree_id
            effective_task_id = override_swarm_task_id if has_swarm_task_override else row.swarm_task_id

            linked_tasks: dict[str, SwarmTaskRow] = {}
            reverse_rows = (
                (await session.execute(select(SwarmTaskRow).where(SwarmTaskRow.work_item_id == item_id)))
                .scalars()
                .all()
            )
            for t_row in reverse_rows:
                linked_tasks[t_row.id] = t_row
            if effective_task_id is not None and effective_task_id not in linked_tasks:
                direct_row = await session.get(SwarmTaskRow, effective_task_id)
                if direct_row is not None:
                    linked_tasks[direct_row.id] = direct_row

            needed_wt_ids: set[str] = set()
            for tid, t_row in linked_tasks.items():
                resolved_wt = t_row.worktree_id or fallback_wt_id
                task_to_wt_id[tid] = resolved_wt
                if resolved_wt is not None:
                    needed_wt_ids.add(resolved_wt)

            if needed_wt_ids:
                wt_rows = (
                    (await session.execute(select(WorktreeRow).where(WorktreeRow.id.in_(list(needed_wt_ids)))))
                    .scalars()
                    .all()
                )
                wt_paths = {wt.id: Path(wt.path) for wt in wt_rows}

        sampled_by_wt: dict[str, str | None] = {}
        for wt_id, wt_path in wt_paths.items():
            if not await asyncio.to_thread(wt_path.is_dir):
                sampled_by_wt[wt_id] = None
                continue
            head_sha, _, git_error = await read_worktree_git_state(wt_path)
            sampled_by_wt[wt_id] = None if (git_error is not None or head_sha == "unknown") else head_sha

        return {tid: (sampled_by_wt.get(wt_id) if wt_id is not None else None) for tid, wt_id in task_to_wt_id.items()}

    @staticmethod
    def _assert_legal_transition(row: WorkItemRow, target_status: WorkItemStatus, *, force: bool) -> None:
        if force:
            return
        legal_transitions: dict[str, frozenset[str]] = {
            "planned": frozenset({"in_progress", "needs_you", "waiting", "done", "cancelled"}),
            "in_progress": frozenset({"planned", "needs_you", "waiting", "done", "cancelled"}),
            "needs_you": frozenset({"planned", "in_progress", "waiting", "done", "cancelled"}),
            "waiting": frozenset({"planned", "in_progress", "needs_you", "done", "cancelled"}),
            "done": frozenset(),
            "cancelled": frozenset(),
        }
        allowed = legal_transitions.get(row.status, frozenset())
        if target_status not in allowed:
            raise WorkItemIllegalTransitionError(
                item_id=row.id,
                from_status=row.status,
                to_status=target_status,
            )

    async def _enforce_done_closing_gates(
        self,
        session: AsyncSession,
        row: WorkItemRow,
        *,
        effective_swarm_task_id: str | None,
        force: bool,
        force_reason: str | None,
        worktree_head_shas: dict[str, str | None],
        now: str,
    ) -> None:
        """工作项置 `done` 事务内 5 项硬检；仅显式 `force=True` 且带非空 `force_reason` 可跳过。"""
        if force:
            if not force_reason or not force_reason.strip():
                raise WorkItemGateFailedError(
                    item_id=row.id,
                    failed_checks=("force=true requires a non-empty force_reason",),
                )
            session.add(
                WorkItemCommentRow(
                    id=generate_id(ID_PREFIX_WORK_ITEM_COMMENT),
                    item_id=row.id,
                    author_kind="system",
                    author_bot_id=None,
                    body=f"Force-closed work item (gate override): {force_reason.strip()}",
                    attachments_json="[]",
                    created_at=now,
                )
            )
            return

        failed_checks: list[str] = []
        await self._check_children_and_deps(session, row.id, failed_checks)
        await self._check_pending_inbox_and_task(
            session,
            row,
            effective_swarm_task_id,
            worktree_head_shas,
            failed_checks,
        )
        if failed_checks:
            raise WorkItemGateFailedError(item_id=row.id, failed_checks=failed_checks)

    @staticmethod
    async def _check_children_and_deps(session: AsyncSession, item_id: str, failed_checks: list[str]) -> None:
        open_children = (
            (
                await session.execute(
                    select(WorkItemRow.id).where(
                        WorkItemRow.parent_item_id == item_id,
                        WorkItemRow.status.notin_(("done", "cancelled")),
                    )
                )
            )
            .scalars()
            .all()
        )
        if open_children:
            failed_checks.append(f"open child item(s): {', '.join(str(cid) for cid in open_children[:5])}")

        incomplete_deps = (
            (
                await session.execute(
                    select(WorkItemRow.id)
                    .join(ItemDependencyRow, ItemDependencyRow.depends_on_item_id == WorkItemRow.id)
                    .where(
                        ItemDependencyRow.item_id == item_id,
                        WorkItemRow.status != "done",
                    )
                )
            )
            .scalars()
            .all()
        )
        if incomplete_deps:
            failed_checks.append(f"incomplete dependency item(s): {', '.join(str(did) for did in incomplete_deps[:5])}")

    @staticmethod
    def _parse_verification_policy(raw_json: str | None) -> VerificationPolicy | None:
        if not raw_json:
            return None
        try:
            return VerificationPolicy.model_validate_json(raw_json)
        except ValueError:
            return None

    @staticmethod
    async def _collect_linked_swarm_tasks(
        session: AsyncSession,
        item_id: str,
        effective_swarm_task_id: str | None,
        failed_checks: list[str],
    ) -> tuple[list[SwarmTaskRow], int]:
        """合并收集 `WorkItem.swarm_task_id` 与反向关联 `SwarmTask.work_item_id == item_id` 的去重任务及已取消计数。"""
        tasks_by_id: dict[str, SwarmTaskRow] = {}
        cancelled_ids: set[str] = set()
        reverse_rows = (
            (await session.execute(select(SwarmTaskRow).where(SwarmTaskRow.work_item_id == item_id))).scalars().all()
        )
        for task_row in reverse_rows:
            if task_row.status == "cancelled":
                cancelled_ids.add(task_row.id)
            else:
                tasks_by_id[task_row.id] = task_row
        if effective_swarm_task_id is not None and effective_swarm_task_id not in tasks_by_id:
            direct_task = await session.get(SwarmTaskRow, effective_swarm_task_id)
            if direct_task is None:
                failed_checks.append(f"linked swarm task '{effective_swarm_task_id}' is 'missing', not 'completed'")
            elif direct_task.status == "cancelled":
                cancelled_ids.add(direct_task.id)
            else:
                tasks_by_id[direct_task.id] = direct_task
        return list(tasks_by_id.values()), len(cancelled_ids)

    @staticmethod
    async def _check_pending_inbox_and_task(
        session: AsyncSession,
        row: WorkItemRow,
        effective_swarm_task_id: str | None,
        worktree_head_shas: dict[str, str | None],
        failed_checks: list[str],
    ) -> None:
        pending_inbox_ids = (
            (
                await session.execute(
                    select(InboxItemRow.id)
                    .join(WorkItemLinkRow, WorkItemLinkRow.inbox_item_id == InboxItemRow.id)
                    .where(
                        WorkItemLinkRow.item_id == row.id,
                        InboxItemRow.state == "pending",
                    )
                )
            )
            .scalars()
            .all()
        )
        if pending_inbox_ids:
            failed_checks.append(f"pending inbox item(s): {', '.join(str(iid) for iid in pending_inbox_ids[:5])}")

        item_policy = WorkItemRepository._parse_verification_policy(row.verification_policy_json)
        linked_tasks, cancelled_count = await WorkItemRepository._collect_linked_swarm_tasks(
            session,
            row.id,
            effective_swarm_task_id,
            failed_checks,
        )
        if not linked_tasks:
            if cancelled_count > 0:
                failed_checks.append(
                    f"all {cancelled_count} linked swarm task(s) are cancelled; work item cannot be marked 'done'"
                )
            elif item_policy is not None:
                failed_checks.append("work item has verification_policy configured but no verified swarm task")
            return

        for task in linked_tasks:
            if task.status != "completed":
                failed_checks.append(f"linked swarm task '{task.id}' is '{task.status}', not 'completed'")
                continue
            task_policy = WorkItemRepository._parse_verification_policy(task.verification_policy_json)
            active_policy = task_policy or item_policy
            latest_receipt = (
                await session.execute(
                    select(VerificationReceiptRow)
                    .where(VerificationReceiptRow.task_id == task.id)
                    .order_by(VerificationReceiptRow.verified_at.desc(), VerificationReceiptRow.id.desc())
                    .limit(1)
                )
            ).scalar_one_or_none()
            WorkItemRepository._check_verification_receipt(
                task_id=task.id,
                active_policy=active_policy,
                latest_receipt=latest_receipt,
                worktree_head_sha=worktree_head_shas.get(task.id),
                failed_checks=failed_checks,
            )

    @staticmethod
    def _check_verification_receipt(
        *,
        task_id: str,
        active_policy: VerificationPolicy | None,
        latest_receipt: VerificationReceiptRow | None,
        worktree_head_sha: str | None,
        failed_checks: list[str],
    ) -> None:
        if latest_receipt is None:
            if active_policy is not None:
                failed_checks.append(
                    f"linked swarm task '{task_id}' requires verification, but no verification receipt exists"
                )
            return
        if latest_receipt.exit_code != 0:
            failed_checks.append(f"latest verification receipt '{latest_receipt.id}' failed")
        if active_policy is not None and active_policy.require_independent_review:
            if latest_receipt.review_verdict != "approved":
                failed_checks.append(
                    f"latest verification receipt '{latest_receipt.id}' requires independent review approval "
                    f"(got '{latest_receipt.review_verdict or 'none'}')"
                )
        elif latest_receipt.review_verdict == "changes_requested":
            failed_checks.append(f"latest verification receipt '{latest_receipt.id}' has changes_requested verdict")
        if (
            worktree_head_sha is not None
            and latest_receipt.head_sha not in ("", "unknown", "no-worktree")
            and worktree_head_sha != latest_receipt.head_sha
        ):
            failed_checks.append(
                f"worktree HEAD '{worktree_head_sha[:8]}' does not match "
                f"verified receipt head_sha '{latest_receipt.head_sha[:8]}'"
            )

    @staticmethod
    def _apply_item_field_updates(
        row: WorkItemRow,
        payload: UpdateWorkItemInput,
        fields: set[str],
        now: str,
    ) -> None:
        non_null_fields = ("description", "done_means", "priority", "owner_bot_id")
        for attr in non_null_fields:
            if attr in fields:
                val = getattr(payload, attr)
                if val is not None:
                    setattr(row, attr, val)
        if "title" in fields and payload.title is not None:
            row.title = payload.title.strip()
        nullable_fields = ("waiting_note", "project_id", "worktree_id", "session_id", "swarm_task_id")
        for attr in nullable_fields:
            if attr in fields:
                setattr(row, attr, getattr(payload, attr))
        if "status" in fields and payload.status is not None:
            row.status = payload.status
            row.closed_at = now if payload.status in _TERMINAL_STATUSES else None

    async def delete_item(self, item_id: str, *, force: bool = False) -> None:
        """删除工作项；存在未终态子项或被其他项依赖时需显式 `force=True`，否则返回 409。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            row = await uow.session.get(WorkItemRow, item_id)
            if row is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)

            children = list(
                (await uow.session.execute(select(WorkItemRow).where(WorkItemRow.parent_item_id == item_id)))
                .scalars()
                .all()
            )
            open_children = [c.id for c in children if c.status not in _TERMINAL_STATUSES]
            dependent_ids = list(
                (
                    await uow.session.execute(
                        select(ItemDependencyRow.item_id).where(ItemDependencyRow.depends_on_item_id == item_id)
                    )
                )
                .scalars()
                .all()
            )
            if not force and (open_children or dependent_ids):
                open_json: list[JsonValue] = list(open_children)
                dep_json: list[JsonValue] = list(dependent_ids)
                raise ConflictError(
                    "Work item has open children or blocking dependents; pass force=true to delete.",
                    details={
                        "item_id": item_id,
                        "open_child_ids": open_json,
                        "dependent_item_ids": dep_json,
                    },
                )

            for child in children:
                await self._reparent_in_uow(uow.session, child, None, now)
                child.revision += 1
                child.updated_at = now

            scope = _item_scope(row)
            revision = row.revision
            await uow.session.delete(row)
            await uow.session.flush()
            uow.track(
                entity="work_item",
                action="deleted",
                entity_id=item_id,
                scope=scope,
                revision=revision,
            )

    async def list_comments(
        self,
        item_id: str,
        *,
        cursor: str | None = None,
        limit: int = DEFAULT_ITEMS_PAGE_LIMIT,
    ) -> WorkItemCommentListResponse:
        """按 `(created_at ASC, id ASC)` 键集游标分页读取工作项评论。"""
        page_limit = _clamp_limit(limit)
        decoded = decode_pair_cursor(cursor)

        async with self._db.read_session() as session:
            item = await session.get(WorkItemRow, item_id)
            if item is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)

            stmt = select(WorkItemCommentRow).where(WorkItemCommentRow.item_id == item_id)
            if decoded is not None:
                cursor_created_at, cursor_id = decoded
                stmt = stmt.where(
                    or_(
                        WorkItemCommentRow.created_at > cursor_created_at,
                        and_(
                            WorkItemCommentRow.created_at == cursor_created_at,
                            WorkItemCommentRow.id > cursor_id,
                        ),
                    )
                )
            stmt = stmt.order_by(WorkItemCommentRow.created_at.asc(), WorkItemCommentRow.id.asc()).limit(page_limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > page_limit
        page_rows = rows[:page_limit]
        next_cursor = encode_cursor(page_rows[-1].created_at, page_rows[-1].id) if has_more and page_rows else None
        return WorkItemCommentListResponse(
            items=tuple(
                WorkItemCommentView(
                    id=comment.id,
                    item_id=comment.item_id,
                    author_kind=cast(WorkItemCommentAuthorKind, comment.author_kind),
                    author_bot_id=comment.author_bot_id,
                    body=comment.body,
                    attachments=_parse_attachments(comment.attachments_json),
                    created_at=comment.created_at,
                )
                for comment in page_rows
            ),
            next_cursor=next_cursor,
            has_more=has_more,
        )

    async def add_comment(self, item_id: str, payload: CreateWorkItemCommentInput) -> WorkItemCommentView:
        """追加工作项评论并推进工作项 `updated_at` 与 `revision`。"""
        if payload.author_kind == "bot" and not payload.author_bot_id:
            raise InvalidRequestError("author_bot_id is required when author_kind is 'bot'.")

        now = self._db.now()
        comment_id = generate_id(ID_PREFIX_WORK_ITEM_COMMENT)

        async with self._db.uow() as uow:
            item = await uow.session.get(WorkItemRow, item_id)
            if item is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            if payload.author_bot_id is not None and await uow.session.get(BotRow, payload.author_bot_id) is None:
                raise ResourceNotFoundError(entity="bot", entity_id=payload.author_bot_id)

            comment = WorkItemCommentRow(
                id=comment_id,
                item_id=item_id,
                author_kind=payload.author_kind,
                author_bot_id=payload.author_bot_id,
                body=payload.body,
                attachments_json=json.dumps(list(payload.attachments), ensure_ascii=False),
                created_at=now,
            )
            uow.session.add(comment)
            self._touch_item_in_uow(uow, item, now)
            await uow.session.flush()

        return WorkItemCommentView(
            id=comment_id,
            item_id=item_id,
            author_kind=payload.author_kind,
            author_bot_id=payload.author_bot_id,
            body=payload.body,
            attachments=payload.attachments,
            created_at=now,
        )

    async def add_link(self, item_id: str, payload: CreateWorkItemLinkInput) -> WorkItemLinkView:
        """绑定工作项关联资源；`link_kind='inbox_item'` 时强校验并绑定 `inbox_item_id` 外键。"""
        now = self._db.now()
        link_id = generate_id(ID_PREFIX_WORK_ITEM_LINK)
        inbox_item_id = payload.inbox_item_id
        if payload.link_kind == "inbox_item":
            inbox_item_id = inbox_item_id or payload.target_ref

        async with self._db.uow() as uow:
            item = await uow.session.get(WorkItemRow, item_id)
            if item is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            if inbox_item_id is not None and await uow.session.get(InboxItemRow, inbox_item_id) is None:
                raise ResourceNotFoundError(entity="inbox_item", entity_id=inbox_item_id)

            link = WorkItemLinkRow(
                id=link_id,
                item_id=item_id,
                link_kind=payload.link_kind,
                target_ref=payload.target_ref,
                inbox_item_id=inbox_item_id,
                label=payload.label,
                created_at=now,
            )
            uow.session.add(link)
            self._touch_item_in_uow(uow, item, now)
            await uow.session.flush()

        return WorkItemLinkView(
            id=link_id,
            item_id=item_id,
            link_kind=payload.link_kind,
            target_ref=payload.target_ref,
            inbox_item_id=inbox_item_id,
            label=payload.label,
            created_at=now,
        )

    async def delete_link(self, item_id: str, link_id: str) -> None:
        """解除工作项的单条关联链接。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            item = await uow.session.get(WorkItemRow, item_id)
            if item is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            link = await uow.session.get(WorkItemLinkRow, link_id)
            if link is None or link.item_id != item_id:
                raise ResourceNotFoundError(entity="work_item_link", entity_id=link_id)
            await uow.session.delete(link)
            self._touch_item_in_uow(uow, item, now)
            await uow.session.flush()

    async def add_dependency(self, item_id: str, depends_on_item_id: str) -> WorkItemDependencyView:
        """在 `BEGIN IMMEDIATE` 事务内执行有界 BFS 环检测并写入依赖边。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            item = await uow.session.get(WorkItemRow, item_id)
            if item is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            edge = await self._insert_dependency_in_uow(uow.session, item_id, depends_on_item_id, now)
            self._touch_item_in_uow(uow, item, now)
            await uow.session.flush()
            return WorkItemDependencyView(
                item_id=edge.item_id,
                depends_on_item_id=edge.depends_on_item_id,
                created_at=edge.created_at,
            )

    async def remove_dependency(self, item_id: str, depends_on_item_id: str) -> None:
        """移除指定依赖边。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            item = await uow.session.get(WorkItemRow, item_id)
            if item is None:
                raise ResourceNotFoundError(entity="work_item", entity_id=item_id)
            result = await uow.session.execute(
                delete(ItemDependencyRow).where(
                    ItemDependencyRow.item_id == item_id,
                    ItemDependencyRow.depends_on_item_id == depends_on_item_id,
                )
            )
            if (getattr(result, "rowcount", 0) or 0) == 0:
                raise ResourceNotFoundError(
                    entity="item_dependency",
                    entity_id=f"{item_id}->{depends_on_item_id}",
                )
            self._touch_item_in_uow(uow, item, now)
            await uow.session.flush()

    async def _ensure_foreign_refs(
        self,
        session: AsyncSession,
        *,
        owner_bot_id: str | None,
        origin_bot_id: str | None,
        project_id: str | None,
        worktree_id: str | None,
        session_id: str | None,
        swarm_task_id: str | None,
    ) -> None:
        checks: tuple[tuple[str, type[Any], str | None], ...] = (
            ("bot", BotRow, owner_bot_id),
            ("bot", BotRow, origin_bot_id),
            ("project", ProjectRow, project_id),
            ("worktree", WorktreeRow, worktree_id),
            ("session", SessionRow, session_id),
            ("swarm_task", SwarmTaskRow, swarm_task_id),
        )
        for entity_name, model_cls, ref_id in checks:
            if ref_id is not None and await session.get(model_cls, ref_id) is None:
                raise ResourceNotFoundError(entity=entity_name, entity_id=ref_id)

    async def _resolve_parent_depth(self, session: AsyncSession, parent_item_id: str | None) -> int:
        if parent_item_id is None:
            return 1
        parent = await session.get(WorkItemRow, parent_item_id)
        if parent is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=parent_item_id)

        chain_depth = 1
        cursor: WorkItemRow | None = parent
        visited: set[str] = {parent.id}
        while cursor.parent_item_id is not None:
            if cursor.parent_item_id in visited:
                raise ItemHierarchyCycleError(item_id=parent_item_id, parent_item_id=cursor.parent_item_id)
            ancestor = await session.get(WorkItemRow, cursor.parent_item_id)
            if ancestor is None:
                break
            visited.add(ancestor.id)
            chain_depth += 1
            cursor = ancestor
            if chain_depth >= MAX_ITEM_TREE_DEPTH:
                raise ItemTreeDepthExceededError(max_depth=MAX_ITEM_TREE_DEPTH, actual_depth=chain_depth + 1)

        new_depth = chain_depth + 1
        if new_depth > MAX_ITEM_TREE_DEPTH:
            raise ItemTreeDepthExceededError(max_depth=MAX_ITEM_TREE_DEPTH, actual_depth=new_depth)
        return new_depth

    async def _reparent_in_uow(
        self,
        session: AsyncSession,
        row: WorkItemRow,
        new_parent_id: str | None,
        now: str,
    ) -> None:
        if new_parent_id is not None and new_parent_id == row.id:
            raise ItemHierarchyCycleError(item_id=row.id, parent_item_id=new_parent_id)

        descendants: list[tuple[WorkItemRow, int]] = []
        queue: deque[tuple[str, int]] = deque([(row.id, 0)])
        seen: set[str] = {row.id}
        max_rel_depth = 0
        while queue:
            curr_id, rel = queue.popleft()
            children = list(
                (await session.execute(select(WorkItemRow).where(WorkItemRow.parent_item_id == curr_id)))
                .scalars()
                .all()
            )
            for child in children:
                if child.id in seen:
                    continue
                seen.add(child.id)
                child_rel = rel + 1
                if child_rel > max_rel_depth:
                    max_rel_depth = child_rel
                descendants.append((child, child_rel))
                queue.append((child.id, child_rel))

        if new_parent_id is not None and new_parent_id in seen:
            raise ItemHierarchyCycleError(item_id=row.id, parent_item_id=new_parent_id)

        new_depth = await self._resolve_parent_depth(session, new_parent_id)
        if new_depth + max_rel_depth > MAX_ITEM_TREE_DEPTH:
            raise ItemTreeDepthExceededError(
                max_depth=MAX_ITEM_TREE_DEPTH,
                actual_depth=new_depth + max_rel_depth,
            )

        row.parent_item_id = new_parent_id
        row.depth = new_depth
        for desc_row, rel in descendants:
            desc_row.depth = new_depth + rel
            desc_row.updated_at = now

    async def _insert_dependency_in_uow(
        self,
        session: AsyncSession,
        item_id: str,
        depends_on_item_id: str,
        now: str,
    ) -> ItemDependencyRow:
        if item_id == depends_on_item_id:
            raise ItemDependencyCycleError(cycle_path=[item_id, item_id])

        target = await session.get(WorkItemRow, depends_on_item_id)
        if target is None:
            raise ResourceNotFoundError(entity="work_item", entity_id=depends_on_item_id)

        existing = await session.get(ItemDependencyRow, (item_id, depends_on_item_id))
        if existing is not None:
            return existing

        edge_count = int(
            (
                await session.execute(
                    select(func.count()).select_from(ItemDependencyRow).where(ItemDependencyRow.item_id == item_id)
                )
            ).scalar_one()
        )
        if edge_count >= MAX_ITEM_DEPENDENCIES_PER_NODE:
            raise InvalidRequestError(
                f"Work item '{item_id}' already has the maximum of {MAX_ITEM_DEPENDENCIES_PER_NODE} dependencies.",
                details={"item_id": item_id, "max_dependencies": MAX_ITEM_DEPENDENCIES_PER_NODE},
            )

        await self._assert_no_dependency_cycle(session, item_id=item_id, depends_on_item_id=depends_on_item_id)
        edge = ItemDependencyRow(
            item_id=item_id,
            depends_on_item_id=depends_on_item_id,
            created_at=now,
        )
        session.add(edge)
        return edge

    async def _assert_no_dependency_cycle(
        self,
        session: AsyncSession,
        *,
        item_id: str,
        depends_on_item_id: str,
    ) -> None:
        """在 `BEGIN IMMEDIATE` 事务内执行有界 BFS 环检测（遍历节点上限 `MAX_DAG_TRAVERSAL_NODES = 512`）。"""
        queue: deque[str] = deque([depends_on_item_id])
        parent_map: dict[str, str | None] = {depends_on_item_id: None}
        visited_count = 0

        while queue:
            current = queue.popleft()
            visited_count += 1
            if visited_count > MAX_DAG_TRAVERSAL_NODES:
                raise InvalidRequestError(
                    f"Dependency graph traversal exceeded safety bound ({MAX_DAG_TRAVERSAL_NODES} nodes).",
                    details={
                        "item_id": item_id,
                        "depends_on_item_id": depends_on_item_id,
                        "max_traversal_nodes": MAX_DAG_TRAVERSAL_NODES,
                    },
                )
            neighbors = list(
                (
                    await session.execute(
                        select(ItemDependencyRow.depends_on_item_id).where(ItemDependencyRow.item_id == current)
                    )
                )
                .scalars()
                .all()
            )
            for nxt in neighbors:
                if nxt == item_id:
                    path = self._reconstruct_cycle_path(parent_map, start=item_id, end=current)
                    raise ItemDependencyCycleError(cycle_path=path)
                if nxt not in parent_map:
                    parent_map[nxt] = current
                    queue.append(nxt)

    @staticmethod
    def _reconstruct_cycle_path(parent_map: dict[str, str | None], *, start: str, end: str) -> list[str]:
        chain: list[str] = [end]
        cursor = parent_map.get(end)
        while cursor is not None:
            chain.append(cursor)
            cursor = parent_map.get(cursor)
        chain.reverse()
        return [start, *chain, start]

    @staticmethod
    def _touch_item_in_uow(
        uow: UnitOfWork,
        item: WorkItemRow,
        now: str,
        *,
        action: Literal["created", "updated", "deleted"] = "updated",
    ) -> None:
        item.revision += 1
        item.updated_at = now
        uow.track(
            entity="work_item",
            action=action,
            entity_id=item.id,
            scope=_item_scope(item),
            revision=item.revision,
            patch={"status": item.status, "title": item.title},
        )

    async def _hydrate_views(self, session: AsyncSession, rows: Sequence[WorkItemRow]) -> list[WorkItemView]:
        if not rows:
            return []

        item_ids = [r.id for r in rows]
        bot_ids = {r.owner_bot_id for r in rows} | {r.origin_bot_id for r in rows if r.origin_bot_id is not None}
        wt_ids = {r.worktree_id for r in rows if r.worktree_id is not None}
        sess_ids = {r.session_id for r in rows if r.session_id is not None}

        bot_names = await self._load_bot_names(session, bot_ids)
        wt_branches = await self._load_worktree_branches(session, wt_ids)
        pending_inbox_map = await self._load_pending_inbox_map(session, rows, item_ids, sess_ids)
        blocked_map = await self._load_blocked_by_map(session, item_ids)
        progress_map = await self._load_progress_map(session, item_ids)
        pr_snapshot_map = await self._load_primary_github_pr_snapshots(session, item_ids)

        views: list[WorkItemView] = []
        for row in rows:
            pending_ids = tuple(sorted(pending_inbox_map.get(row.id, set())))
            views.append(
                WorkItemView(
                    id=row.id,
                    parent_item_id=row.parent_item_id,
                    depth=row.depth,
                    owner_bot_id=row.owner_bot_id,
                    owner_bot_name=bot_names.get(row.owner_bot_id, row.owner_bot_id),
                    origin_bot_id=row.origin_bot_id,
                    origin_bot_name=(
                        bot_names.get(row.origin_bot_id, row.origin_bot_id) if row.origin_bot_id is not None else None
                    ),
                    project_id=row.project_id,
                    worktree_id=row.worktree_id,
                    worktree_branch=(wt_branches.get(row.worktree_id) if row.worktree_id is not None else None),
                    session_id=row.session_id,
                    swarm_task_id=row.swarm_task_id,
                    title=row.title,
                    description=row.description,
                    done_means=row.done_means,
                    status=cast(WorkItemStatus, row.status),
                    waiting_note=row.waiting_note,
                    priority=cast(WorkItemPriority, row.priority),
                    pending_inbox_count=len(pending_ids),
                    pending_inbox_ids=pending_ids,
                    blocked_by_item_ids=tuple(blocked_map.get(row.id, ())),
                    progress=progress_map.get(row.id, WorkItemProgressSummary()),
                    github_pr_snapshot=pr_snapshot_map.get(row.id),
                    revision=row.revision,
                    created_at=row.created_at,
                    updated_at=row.updated_at,
                    closed_at=row.closed_at,
                )
            )
        return views

    @staticmethod
    async def _load_github_snapshots_for_links(
        session: AsyncSession,
        link_rows: Sequence[WorkItemLinkRow],
    ) -> dict[str, GitHubLinkSnapshotView]:
        """批量联查 `github_object_snapshots`，按 `link.id` 映射只读 PR/Issue 实时快照。"""
        parsed_links: list[tuple[str, tuple[str, str, str, GitHubObjectKind, int]]] = []
        numbers: set[int] = set()
        for link in link_rows:
            if link.link_kind not in ("github_pr", "github_issue"):
                continue
            default_kind: GitHubObjectKind = "pr" if link.link_kind == "github_pr" else "issue"
            parsed = parse_github_ref(link.target_ref, default_kind=default_kind)
            if parsed is None:
                continue
            key = (parsed[0].lower(), parsed[1].lower(), parsed[2].lower(), parsed[3], parsed[4])
            parsed_links.append((link.id, key))
            numbers.add(parsed[4])
        if not parsed_links:
            return {}
        rows = list(
            (
                await session.execute(
                    select(GitHubObjectSnapshotRow).where(GitHubObjectSnapshotRow.number.in_(sorted(numbers)))
                )
            )
            .scalars()
            .all()
        )
        by_key: dict[tuple[str, str, str, GitHubObjectKind, int], GitHubLinkSnapshotView] = {
            (
                row.host.lower(),
                row.owner.lower(),
                row.repo.lower(),
                cast(GitHubObjectKind, row.kind),
                row.number,
            ): row_to_snapshot_view(row)
            for row in rows
        }
        return {link_id: snap for link_id, key in parsed_links if (snap := by_key.get(key)) is not None}

    @classmethod
    async def _load_primary_github_pr_snapshots(
        cls,
        session: AsyncSession,
        item_ids: Sequence[str],
    ) -> dict[str, GitHubLinkSnapshotView]:
        """为列表页 `WorkItemView` 批量水合首个关联 `github_pr` 的实时快照（零 N+1 查询）。"""
        if not item_ids:
            return {}
        link_rows = list(
            (
                await session.execute(
                    select(WorkItemLinkRow)
                    .where(
                        WorkItemLinkRow.item_id.in_(item_ids),
                        WorkItemLinkRow.link_kind == "github_pr",
                    )
                    .order_by(WorkItemLinkRow.created_at.asc(), WorkItemLinkRow.id.asc())
                )
            )
            .scalars()
            .all()
        )
        if not link_rows:
            return {}
        by_link_id = await cls._load_github_snapshots_for_links(session, link_rows)
        result: dict[str, GitHubLinkSnapshotView] = {}
        for link in link_rows:
            if link.item_id not in result and link.id in by_link_id:
                result[link.item_id] = by_link_id[link.id]
        return result

    @staticmethod
    async def _load_bot_names(session: AsyncSession, bot_ids: set[str]) -> dict[str, str]:
        if not bot_ids:
            return {}
        result = await session.execute(select(BotRow.id, BotRow.name).where(BotRow.id.in_(bot_ids)))
        return {bot_id: name for bot_id, name in result.all()}

    @staticmethod
    async def _load_worktree_branches(session: AsyncSession, wt_ids: set[str]) -> dict[str, str | None]:
        if not wt_ids:
            return {}
        result = await session.execute(select(WorktreeRow.id, WorktreeRow.branch).where(WorktreeRow.id.in_(wt_ids)))
        return {wt_id: branch for wt_id, branch in result.all()}

    @staticmethod
    async def _load_pending_inbox_map(
        session: AsyncSession,
        rows: Sequence[WorkItemRow],
        item_ids: Sequence[str],
        sess_ids: set[str],
    ) -> dict[str, set[str]]:
        pending_map: dict[str, set[str]] = {}
        link_rows = (
            await session.execute(
                select(WorkItemLinkRow.item_id, InboxItemRow.id)
                .join(InboxItemRow, InboxItemRow.id == WorkItemLinkRow.inbox_item_id)
                .where(
                    WorkItemLinkRow.item_id.in_(item_ids),
                    InboxItemRow.state == "pending",
                )
            )
        ).all()
        for item_id, inbox_id in link_rows:
            pending_map.setdefault(item_id, set()).add(inbox_id)

        if sess_ids:
            sess_inbox_rows = (
                await session.execute(
                    select(InboxItemRow.session_id, InboxItemRow.id).where(
                        InboxItemRow.session_id.in_(sess_ids),
                        InboxItemRow.state == "pending",
                    )
                )
            ).all()
            by_session: dict[str, set[str]] = {}
            for sid, inbox_id in sess_inbox_rows:
                if sid is not None:
                    by_session.setdefault(sid, set()).add(inbox_id)
            for row in rows:
                if row.session_id is not None and row.session_id in by_session:
                    pending_map.setdefault(row.id, set()).update(by_session[row.session_id])
        return pending_map

    @staticmethod
    async def _load_blocked_by_map(session: AsyncSession, item_ids: Sequence[str]) -> dict[str, list[str]]:
        dep_rows = (
            await session.execute(
                select(ItemDependencyRow.item_id, ItemDependencyRow.depends_on_item_id)
                .join(WorkItemRow, WorkItemRow.id == ItemDependencyRow.depends_on_item_id)
                .where(
                    ItemDependencyRow.item_id.in_(item_ids),
                    WorkItemRow.status != "done",
                )
                .order_by(ItemDependencyRow.created_at.asc(), ItemDependencyRow.depends_on_item_id.asc())
            )
        ).all()
        blocked: dict[str, list[str]] = {}
        for item_id, dep_id in dep_rows:
            blocked.setdefault(item_id, []).append(dep_id)
        return blocked

    @staticmethod
    async def _load_progress_map(
        session: AsyncSession,
        item_ids: Sequence[str],
    ) -> dict[str, WorkItemProgressSummary]:
        child_rows = (
            await session.execute(
                select(WorkItemRow.parent_item_id, WorkItemRow.status).where(WorkItemRow.parent_item_id.in_(item_ids))
            )
        ).all()
        counts: dict[str, dict[str, int]] = {}
        for parent_id, status in child_rows:
            if parent_id is None:
                continue
            bucket = counts.setdefault(
                parent_id,
                {"total": 0, "done": 0, "in_progress": 0, "needs_you": 0, "waiting": 0, "cancelled": 0},
            )
            bucket["total"] += 1
            if status in bucket:
                bucket[status] += 1
        return {parent_id: WorkItemProgressSummary(**bucket) for parent_id, bucket in counts.items()}


__all__ = ["WorkItemRepository"]
