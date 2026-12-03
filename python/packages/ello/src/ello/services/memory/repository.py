# pyright: strict
"""记忆领域内聚仓储：`memory_tidy_runs` 审计记录、候选记忆收件箱落库与跨表存在性查询。"""

from __future__ import annotations

import json
from typing import Any

from sqlalchemy import and_, or_, select, update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models import BotRow, InboxItemRow, MemoryTidyRunRow, ProjectRow
from ello.models.enums import (
    ID_PREFIX_INBOX,
    ID_PREFIX_MEMORY_TIDY,
    MemoryTidyStatus,
    generate_id,
)

from .errors import TidyRunStateError


def _dumps_json(value: Any) -> str:
    """将结构化对象紧凑序列化为 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy 执行结果的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


class MemoryTidyRunRepository:
    """封装 `memory_tidy_runs` 表的记忆整理审计、游标分页、原子撤回与领域辅助查询。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, tidy_run_id: str) -> MemoryTidyRunRow | None:
        """按主键查询记忆整理运行记录。"""
        async with self.db.read_session() as session:
            return await session.get(MemoryTidyRunRow, tidy_run_id)

    async def list_by_bot(self, bot_id: str, *, limit: int = 20) -> list[MemoryTidyRunRow]:
        """按时间倒序查询指定 Bot 的记忆整理审计历史。"""
        async with self.db.read_session() as session:
            stmt = (
                select(MemoryTidyRunRow)
                .where(MemoryTidyRunRow.bot_id == bot_id)
                .order_by(MemoryTidyRunRow.created_at.desc())
                .limit(limit)
            )
            return list((await session.execute(stmt)).scalars().all())

    async def list_page_by_bot(
        self,
        bot_id: str,
        *,
        cursor: tuple[str, str] | None,
        limit: int,
    ) -> list[MemoryTidyRunRow]:
        """按 `(created_at DESC, id DESC)` 游标分页读取 `limit + 1` 条审计记录。"""
        async with self.db.read_session() as session:
            stmt = select(MemoryTidyRunRow).where(MemoryTidyRunRow.bot_id == bot_id)
            if cursor is not None:
                cursor_created_at, cursor_id = cursor
                stmt = stmt.where(
                    or_(
                        MemoryTidyRunRow.created_at < cursor_created_at,
                        and_(
                            MemoryTidyRunRow.created_at == cursor_created_at,
                            MemoryTidyRunRow.id < cursor_id,
                        ),
                    )
                )
            stmt = stmt.order_by(MemoryTidyRunRow.created_at.desc(), MemoryTidyRunRow.id.desc()).limit(limit + 1)
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        bot_id: str,
        snapshot_dir: str,
        tidy_run_id: str | None = None,
        session_id: str | None = None,
        status: MemoryTidyStatus = "running",
    ) -> MemoryTidyRunRow:
        """创建记忆整理审计条目。"""
        now = self.db.now()
        tid = tidy_run_id or generate_id(ID_PREFIX_MEMORY_TIDY)
        async with self.db.uow() as uow:
            row = MemoryTidyRunRow(
                id=tid,
                bot_id=bot_id,
                session_id=session_id,
                status=status,
                snapshot_dir=snapshot_dir,
                sessions_scanned=0,
                changes_count=0,
                diff_summary_json="{}",
                duration_ms=0,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("memory_tidy", "created", tid, scope={"bot_id": bot_id, "session_id": session_id})
            return row

    async def finish(
        self,
        tidy_run_id: str,
        *,
        status: MemoryTidyStatus,
        sessions_scanned: int,
        changes_count: int,
        diff_summary: dict[str, Any],
        duration_ms: int,
    ) -> MemoryTidyRunRow:
        """回填记忆整理执行结果与结构化 `diff_summary_json`。"""
        async with self.db.uow() as uow:
            row = await uow.session.get(MemoryTidyRunRow, tidy_run_id)
            if row is None:
                raise ResourceNotFoundError(entity="memory_tidy_run", entity_id=tidy_run_id)
            row.status = status
            row.sessions_scanned = sessions_scanned
            row.changes_count = changes_count
            row.diff_summary_json = _dumps_json(diff_summary)
            row.duration_ms = duration_ms
            await uow.session.flush()
            uow.track(
                "memory_tidy",
                "state_changed",
                tidy_run_id,
                scope={"bot_id": row.bot_id, "session_id": row.session_id},
                patch={"status": status, "changes_count": changes_count},
            )
            return row

    async def mark_undone(self, tidy_run_id: str) -> MemoryTidyRunRow:
        """标记该次记忆整理已被一键 `Undo tidy-up` 撤回。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(MemoryTidyRunRow, tidy_run_id)
            if row is None:
                raise ResourceNotFoundError(entity="memory_tidy_run", entity_id=tidy_run_id)
            row.status = "undone"
            row.undone_at = now
            await uow.session.flush()
            uow.track(
                "memory_tidy",
                "state_changed",
                tidy_run_id,
                scope={"bot_id": row.bot_id},
                patch={"status": "undone"},
            )
            return row

    async def mark_undone_atomic(self, bot_id: str, tidy_run_id: str) -> str:
        """按 `status='completed'` 条件原子标记整理记录为 `undone`，防止并发重入。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                update(MemoryTidyRunRow)
                .where(
                    MemoryTidyRunRow.id == tidy_run_id,
                    MemoryTidyRunRow.bot_id == bot_id,
                    MemoryTidyRunRow.status == "completed",
                )
                .values(status="undone", undone_at=now)
            )
            if _rowcount_of(result) == 0:
                current = await uow.session.get(MemoryTidyRunRow, tidy_run_id)
                if current is None or current.bot_id != bot_id:
                    raise ResourceNotFoundError(entity="memory_tidy_run", entity_id=tidy_run_id)
                raise TidyRunStateError(
                    f"Tidy run '{tidy_run_id}' with status '{current.status}' cannot be undone.",
                    details={"tidy_run_id": tidy_run_id, "status": current.status},
                )
            uow.track(
                "memory_tidy",
                "state_changed",
                tidy_run_id,
                scope={"bot_id": bot_id},
                patch={"status": "undone"},
            )
        return now

    async def get_bot(self, bot_id: str) -> BotRow | None:
        """查询目标 Bot 主行，用于存在性校验与 `soul_revision` 读取。"""
        async with self.db.read_session() as session:
            return await session.get(BotRow, bot_id)

    async def project_exists(self, project_id: str) -> bool:
        """判断目标 Project 是否存在于控制面数据库。"""
        async with self.db.read_session() as session:
            return await session.get(ProjectRow, project_id) is not None

    async def update_bot_soul_revision(self, bot_id: str, soul_etag: str) -> int:
        """同步写入 `bots.soul_revision` 并登记 `bot.updated` 增量事件，返回最新版本号。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await uow.session.get(BotRow, bot_id)
            if row is None:
                raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
            row.soul_revision = soul_etag
            row.updated_at = now
            bot_revision = row.revision
            await uow.session.flush()
            uow.track(
                "bot",
                "updated",
                bot_id,
                scope={"bot_id": bot_id},
                revision=bot_revision,
                patch={"soul_revision": soul_etag},
            )
            return bot_revision

    async def create_inferred_inbox_item(
        self,
        *,
        bot_id: str,
        session_id: str | None,
        title: str,
        summary: str,
        payload: dict[str, Any],
    ) -> InboxItemRow:
        """为自我建模推断记忆创建 `memory_candidate` 类型待办条目。"""
        now = self.db.now()
        item_id = generate_id(ID_PREFIX_INBOX)
        async with self.db.uow() as uow:
            row = InboxItemRow(
                id=item_id,
                kind="memory_candidate",
                state="pending",
                bot_id=bot_id,
                session_id=session_id,
                title=title,
                summary=summary,
                payload_json=_dumps_json(payload),
                revision=1,
                created_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "inbox",
                "created",
                item_id,
                scope={"bot_id": bot_id, "session_id": session_id},
                revision=1,
                patch={"kind": "memory_candidate", "state": "pending", "title": title},
            )
            return row


__all__ = ["MemoryTidyRunRepository"]
