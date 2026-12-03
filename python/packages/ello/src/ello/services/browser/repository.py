# pyright: strict
"""浏览器域数据访问仓储：封装 `browser_profiles`、`browser_tabs` 与 `page_annotations` 表读写。"""

from __future__ import annotations

import json
from collections.abc import Sequence
from enum import Enum
from typing import Any

from sqlalchemy import delete, select, update
from sqlalchemy.ext.asyncio import AsyncSession
from sqlalchemy.orm import InstrumentedAttribute

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models.base import Base
from ello.models.browser import BrowserProfileRow, BrowserTabRow, PageAnnotationRow
from ello.models.enums import (
    ID_PREFIX_BROWSER_PROFILE,
    ID_PREFIX_BROWSER_TAB,
    ID_PREFIX_PAGE_ANNOTATION,
    BrowserHostKind,
    BrowserProfileScope,
    PageAnnotationIntent,
    PageAnnotationPriority,
    PageAnnotationStatus,
    generate_id,
    validate_page_annotation_payload,
)


class UnsetType(Enum):
    """区分字段未传入（保持原值）与显式传入 None（清空）的哨兵枚举。"""

    UNSET = "UNSET"


UNSET = UnsetType.UNSET
type Unset = UnsetType


def _dumps_json(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _rowcount_of(result: Any) -> int:
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


async def _update_with_revision[ModelT: Base](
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
    next_revision = expected_revision + 1
    stmt = (
        update(model)
        .where(pk_attr == entity_id, rev_attr == expected_revision)
        .values(**values, revision=next_revision)
    )
    result = await session.execute(stmt)
    if _rowcount_of(result) == 0:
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


class BrowserProfileRepository:
    """封装 `browser_profiles` 表的隔离分区配置 CRUD。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, profile_id: str) -> BrowserProfileRow | None:
        """按主键查询浏览器 Profile。"""
        async with self.db.read_session() as session:
            return await session.get(BrowserProfileRow, profile_id)

    async def get_by_partition_key(self, partition_key: str) -> BrowserProfileRow | None:
        """按唯一 `partition_key` 查询浏览器 Profile。"""
        async with self.db.read_session() as session:
            stmt = select(BrowserProfileRow).where(BrowserProfileRow.partition_key == partition_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list(self, *, scope_kind: BrowserProfileScope | None = None) -> list[BrowserProfileRow]:
        """列举浏览器 Profile。"""
        async with self.db.read_session() as session:
            stmt = select(BrowserProfileRow)
            if scope_kind is not None:
                stmt = stmt.where(BrowserProfileRow.scope_kind == scope_kind)
            stmt = stmt.order_by(BrowserProfileRow.created_at.asc())
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        name: str,
        scope_kind: BrowserProfileScope,
        partition_key: str | None = None,
        owner_id: str | None = None,
        profile_id: str | None = None,
    ) -> BrowserProfileRow:
        """创建浏览器 Profile 分区。"""
        now = self.db.now()
        pid = profile_id or generate_id(ID_PREFIX_BROWSER_PROFILE)
        pkey = partition_key or f"persist:{pid}"
        async with self.db.uow() as uow:
            row = BrowserProfileRow(
                id=pid,
                name=name,
                scope_kind=scope_kind,
                owner_id=owner_id,
                partition_key=pkey,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("browser", "created", pid, patch={"name": name, "scope_kind": scope_kind})
            return row

    async def delete(self, profile_id: str) -> None:
        """删除浏览器 Profile（级联清理其下 `browser_tabs`）。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(BrowserProfileRow).where(BrowserProfileRow.id == profile_id))
            if _rowcount_of(result) == 0:
                raise ResourceNotFoundError(entity="browser_profile", entity_id=profile_id)
            uow.track("browser", "deleted", profile_id)


class BrowserTabRepository:
    """封装 `browser_tabs` 表（统一 `btab_` ID 前缀）的标签页元数据读写。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, browser_tab_id: str) -> BrowserTabRow | None:
        """按 `browser_tab_id` 主键查询标签页。"""
        async with self.db.read_session() as session:
            return await session.get(BrowserTabRow, browser_tab_id)

    async def list_by_session(self, session_id: str) -> list[BrowserTabRow]:
        """按最近活跃时间倒序查询会话关联的浏览器标签页。"""
        async with self.db.read_session() as session:
            stmt = (
                select(BrowserTabRow)
                .where(BrowserTabRow.session_id == session_id)
                .order_by(BrowserTabRow.last_active_at.desc())
            )
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        profile_id: str,
        session_id: str | None = None,
        project_id: str | None = None,
        url: str = "about:blank",
        title: str = "",
        host_kind: BrowserHostKind = "desktop",
        is_pinned: bool = False,
        browser_tab_id: str | None = None,
    ) -> BrowserTabRow:
        """创建浏览器标签页元数据（强制使用 `btab_` 前缀）。"""
        now = self.db.now()
        tid = browser_tab_id or generate_id(ID_PREFIX_BROWSER_TAB)
        if not tid.startswith(ID_PREFIX_BROWSER_TAB):
            raise ValueError(f"browser_tab_id must start with {ID_PREFIX_BROWSER_TAB!r}, got {tid!r}")
        async with self.db.uow() as uow:
            row = BrowserTabRow(
                id=tid,
                session_id=session_id,
                project_id=project_id,
                profile_id=profile_id,
                url=url,
                title=title,
                host_kind=host_kind,
                is_pinned=int(is_pinned),
                last_active_at=now,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "browser",
                "created",
                tid,
                scope={"session_id": session_id, "project_id": project_id},
                patch={"browser_tab_id": tid, "url": url},
            )
            return row

    async def update(
        self,
        browser_tab_id: str,
        *,
        url: str | Unset = UNSET,
        title: str | Unset = UNSET,
        host_kind: BrowserHostKind | Unset = UNSET,
        is_pinned: bool | Unset = UNSET,
    ) -> BrowserTabRow:
        """更新标签页 URL、标题、宿主类型或固定状态，并刷新活跃时间戳。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(BrowserTabRow, browser_tab_id)
            if row is None:
                raise ResourceNotFoundError(entity="browser_tab", entity_id=browser_tab_id)
            if not isinstance(url, UnsetType):
                row.url = url
            if not isinstance(title, UnsetType):
                row.title = title
            if not isinstance(host_kind, UnsetType):
                row.host_kind = host_kind
            if not isinstance(is_pinned, UnsetType):
                row.is_pinned = int(is_pinned)
            row.last_active_at = now
            await uow.session.flush()
            uow.track(
                "browser",
                "updated",
                browser_tab_id,
                scope={"session_id": row.session_id, "project_id": row.project_id},
                patch={"browser_tab_id": browser_tab_id, "url": row.url, "title": row.title},
            )
            return row

    async def delete(self, browser_tab_id: str) -> None:
        """删除浏览器标签页元数据。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(BrowserTabRow, browser_tab_id)
            if existing is None:
                raise ResourceNotFoundError(entity="browser_tab", entity_id=browser_tab_id)
            session_id = existing.session_id
            await uow.session.execute(delete(BrowserTabRow).where(BrowserTabRow.id == browser_tab_id))
            uow.track("browser", "deleted", browser_tab_id, scope={"session_id": session_id})


class PageAnnotationRepository:
    """封装 `page_annotations` 表的 Design Mode 批注读写与 `anchor` 子键校验。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, annotation_id: str) -> PageAnnotationRow | None:
        """按主键查询页面批注。"""
        async with self.db.read_session() as session:
            return await session.get(PageAnnotationRow, annotation_id)

    async def list_by_session(
        self,
        session_id: str,
        *,
        status: PageAnnotationStatus | None = None,
        limit: int = 100,
    ) -> list[PageAnnotationRow]:
        """查询会话下的页面批注列表。"""
        async with self.db.read_session() as session:
            stmt = select(PageAnnotationRow).where(PageAnnotationRow.session_id == session_id)
            if status is not None:
                stmt = stmt.where(PageAnnotationRow.status == status)
            stmt = stmt.order_by(PageAnnotationRow.created_at.asc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        session_id: str,
        payload: dict[str, Any],
        browser_tab_id: str | None = None,
        intent: PageAnnotationIntent = "change",
        priority: PageAnnotationPriority = "normal",
        annotation_id: str | None = None,
    ) -> PageAnnotationRow:
        """创建页面批注，强制校验 `payload["anchor"]` 统一锚点子结构。"""
        normalized_payload = validate_page_annotation_payload(payload)
        now = self.db.now()
        aid = annotation_id or generate_id(ID_PREFIX_PAGE_ANNOTATION)
        async with self.db.uow() as uow:
            row = PageAnnotationRow(
                id=aid,
                session_id=session_id,
                browser_tab_id=browser_tab_id,
                intent=intent,
                priority=priority,
                payload_json=_dumps_json(normalized_payload),
                status="draft",
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "design",
                "created",
                aid,
                scope={"session_id": session_id},
                revision=1,
                patch={"browser_tab_id": browser_tab_id, "intent": intent, "status": "draft"},
            )
            return row

    async def update(
        self,
        annotation_id: str,
        *,
        expected_revision: int,
        intent: PageAnnotationIntent | Unset = UNSET,
        priority: PageAnnotationPriority | Unset = UNSET,
        payload: dict[str, Any] | Unset = UNSET,
        status: PageAnnotationStatus | Unset = UNSET,
    ) -> PageAnnotationRow:
        """按乐观锁 `expected_revision` 更新页面批注。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        if not isinstance(intent, UnsetType):
            values["intent"] = intent
            patch["intent"] = intent
        if not isinstance(priority, UnsetType):
            values["priority"] = priority
            patch["priority"] = priority
        if not isinstance(payload, UnsetType):
            values["payload_json"] = _dumps_json(validate_page_annotation_payload(payload))
        if not isinstance(status, UnsetType):
            values["status"] = status
            patch["status"] = status

        async with self.db.uow() as uow:
            row = await _update_with_revision(
                uow.session,
                model=PageAnnotationRow,
                pk_attr=PageAnnotationRow.id,
                rev_attr=PageAnnotationRow.revision,
                entity_name="page_annotation",
                entity_id=annotation_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track(
                "design",
                "updated",
                annotation_id,
                scope={"session_id": row.session_id},
                revision=row.revision,
                patch=patch,
            )
            return row

    async def mark_sent_batch(self, annotation_ids: Sequence[str]) -> int:
        """将一批已投递给 Agent 的页面批注原子标记为 `sent`。"""
        ids = list(annotation_ids)
        if not ids:
            return 0
        now = self.db.now()
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                update(PageAnnotationRow)
                .where(PageAnnotationRow.id.in_(ids), PageAnnotationRow.status == "draft")
                .values(status="sent", revision=PageAnnotationRow.revision + 1, updated_at=now)
            )
            return _rowcount_of(result)

    async def delete(self, annotation_id: str) -> None:
        """删除页面批注。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(PageAnnotationRow, annotation_id)
            if existing is None:
                raise ResourceNotFoundError(entity="page_annotation", entity_id=annotation_id)
            session_id = existing.session_id
            await uow.session.execute(delete(PageAnnotationRow).where(PageAnnotationRow.id == annotation_id))
            uow.track("design", "deleted", annotation_id, scope={"session_id": session_id})


__all__ = [
    "UNSET",
    "BrowserProfileRepository",
    "BrowserTabRepository",
    "PageAnnotationRepository",
    "Unset",
    "UnsetType",
]
