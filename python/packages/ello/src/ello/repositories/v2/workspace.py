"""代码批注 `code_comments` 与记忆整理审计 `memory_tidy_runs` 表 v2 数据访问仓储。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Any

from sqlalchemy import delete, select, update

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import CodeCommentRow, MemoryTidyRunRow
from ello.db.v2_schema import (
    ID_PREFIX_CODE_COMMENT,
    ID_PREFIX_MEMORY_TIDY,
    CodeCommentSide,
    CodeCommentStatus,
    MemoryTidyStatus,
    generate_id,
)

from ._base import UNSET, Unset, UnsetType, dumps_json, rowcount_of, update_with_revision


class CodeCommentRepository:
    """封装 `code_comments` 表的行级批注 CRUD、乐观锁更新与批量投递标记。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, comment_id: str) -> CodeCommentRow | None:
        """按主键查询代码批注。"""
        async with self.db.read_session() as session:
            return await session.get(CodeCommentRow, comment_id)

    async def list_by_session(
        self,
        session_id: str,
        *,
        status: CodeCommentStatus | None = None,
        limit: int = 100,
    ) -> list[CodeCommentRow]:
        """查询会话下的代码批注列表。"""
        async with self.db.read_session() as session:
            stmt = select(CodeCommentRow).where(CodeCommentRow.session_id == session_id)
            if status is not None:
                stmt = stmt.where(CodeCommentRow.status == status)
            stmt = stmt.order_by(CodeCommentRow.created_at.asc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        session_id: str,
        project_id: str,
        worktree_id: str,
        file_path: str,
        start_line: int,
        end_line: int,
        body: str,
        comment_id: str | None = None,
        commit_sha: str | None = None,
        side: CodeCommentSide = "file",
    ) -> CodeCommentRow:
        """创建行级代码批注并登记变更。"""
        now = self.db.now()
        cid = comment_id or generate_id(ID_PREFIX_CODE_COMMENT)
        async with self.db.uow() as uow:
            row = CodeCommentRow(
                id=cid,
                session_id=session_id,
                project_id=project_id,
                worktree_id=worktree_id,
                file_path=file_path,
                commit_sha=commit_sha,
                start_line=start_line,
                end_line=end_line,
                side=side,
                body=body,
                status="open",
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track(
                "code_comment",
                "created",
                cid,
                scope={"project_id": project_id, "worktree_id": worktree_id, "session_id": session_id},
                revision=1,
                patch={"file_path": file_path, "status": "open"},
            )
            return row

    async def update(
        self,
        comment_id: str,
        *,
        expected_revision: int,
        body: str | Unset = UNSET,
        status: CodeCommentStatus | Unset = UNSET,
    ) -> CodeCommentRow:
        """按乐观锁 `expected_revision` 更新批注内容或状态。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        if not isinstance(body, UnsetType):
            values["body"] = body
            patch["body"] = body
        if not isinstance(status, UnsetType):
            values["status"] = status
            patch["status"] = status
        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=CodeCommentRow,
                pk_attr=CodeCommentRow.id,
                rev_attr=CodeCommentRow.revision,
                entity_name="code_comment",
                entity_id=comment_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track(
                "code_comment",
                "updated",
                comment_id,
                scope={"project_id": row.project_id, "worktree_id": row.worktree_id, "session_id": row.session_id},
                revision=row.revision,
                patch=patch,
            )
            return row

    async def mark_sent_batch(self, comment_ids: Sequence[str]) -> int:
        """将一批已编译进 `code_comment_batch` 的批注原子标记为 `sent`。"""
        ids = list(comment_ids)
        if not ids:
            return 0
        now = self.db.now()
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                update(CodeCommentRow)
                .where(CodeCommentRow.id.in_(ids), CodeCommentRow.status == "open")
                .values(status="sent", revision=CodeCommentRow.revision + 1, updated_at=now)
            )
            return rowcount_of(result)

    async def delete(self, comment_id: str) -> None:
        """删除代码批注。"""
        async with self.db.uow() as uow:
            existing = await uow.session.get(CodeCommentRow, comment_id)
            if existing is None:
                raise ResourceNotFoundError(entity="code_comment", entity_id=comment_id)
            session_id = existing.session_id
            await uow.session.execute(delete(CodeCommentRow).where(CodeCommentRow.id == comment_id))
            uow.track("code_comment", "deleted", comment_id, scope={"session_id": session_id})


class MemoryTidyRunRepository:
    """封装 `memory_tidy_runs` 表的记忆整理审计与一键撤回记录。"""

    def __init__(self, db: V2Database) -> None:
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
            row.diff_summary_json = dumps_json(diff_summary)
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


__all__ = ["CodeCommentRepository", "MemoryTidyRunRepository"]
