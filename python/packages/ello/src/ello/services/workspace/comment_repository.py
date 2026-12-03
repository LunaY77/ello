# pyright: strict
"""代码批注 `code_comments` 表异步数据访问仓储（内聚于 `services/workspace`）。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Any

from sqlalchemy import delete, select, update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models.enums import (
    ID_PREFIX_CODE_COMMENT,
    CodeCommentSide,
    CodeCommentStatus,
    generate_id,
)
from ello.models.workspace import CodeCommentRow
from ello.services.workspace.project_repository import (
    UNSET,
    Unset,
    UnsetType,
    rowcount_of,
    update_with_revision,
)


class CodeCommentRepository:
    """封装 `code_comments` 表的行级批注 CRUD、乐观锁更新与批量投递标记。"""

    def __init__(self, db: Database) -> None:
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


__all__ = ["CodeCommentRepository"]
