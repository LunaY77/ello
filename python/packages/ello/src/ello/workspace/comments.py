# pyright: strict
"""行级代码审阅批注服务（持久化至 `code_comments`、同构 `anchor` URI 与原子批量标记 `sent`）。"""

from __future__ import annotations

import asyncio
import base64
import os
from collections.abc import Sequence
from pathlib import Path

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue, field_validator, model_validator
from sqlalchemy import or_, select

from ello.core.errors import ResourceNotFoundError
from ello.core.uris import project_file_uri
from ello.db import AnnotationAnchor, CodeCommentRow, V2Database
from ello.db.v2_schema import CodeCommentSide, CodeCommentStatus
from ello.realtime import RealtimeHub
from ello.repositories.v2 import (
    UNSET,
    CodeCommentRepository,
    SessionV2Repository,
    Unset,
    WorktreeRepository,
)
from ello.workspace.files import WorkspaceDomainError, resolve_contained_path

DEFAULT_COMMENTS_LIMIT = 50
MAX_COMMENTS_LIMIT = 200
MAX_BATCH_SEND_IDS = 200


class InvalidCodeCommentError(WorkspaceDomainError):
    """代码批注请求参数或状态校验失败。"""

    error_code = "INVALID_CODE_COMMENT"
    http_status = 400
    retryable = False
    default_message = "Invalid code comment request."

    def __init__(self, *, reason: str, message: str | None = None) -> None:
        super().__init__(message or reason, details={"reason": reason})


class CreateCodeCommentInput(BaseModel):
    """创建行级代码批注输入载荷（纯 `string` 字段，严禁 `LocalizedText`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    session_id: str = Field(min_length=1)
    worktree_id: str = Field(min_length=1)
    project_id: str | None = Field(default=None, min_length=1)
    file_path: str = Field(min_length=1)
    commit_sha: str | None = None
    start_line: int = Field(ge=1)
    end_line: int = Field(ge=1)
    side: CodeCommentSide = "file"
    body: str = Field(min_length=1)

    @field_validator("body")
    @classmethod
    def _validate_non_blank_body(cls, value: str) -> str:
        stripped = value.strip()
        if not stripped:
            raise ValueError("Comment body must not be blank.")
        return value

    @field_validator("commit_sha")
    @classmethod
    def _validate_commit_sha(cls, value: str | None) -> str | None:
        if value is None:
            return None
        stripped = value.strip()
        if not stripped:
            raise ValueError("commit_sha must not be blank when provided.")
        return stripped

    @model_validator(mode="after")
    def _validate_line_range(self) -> CreateCodeCommentInput:
        if self.end_line < self.start_line:
            raise ValueError(f"end_line ({self.end_line}) must be >= start_line ({self.start_line}).")
        return self


class UpdateCodeCommentInput(BaseModel):
    """更新代码批注输入载荷（强制乐观锁 `expected_revision` 与严格 `extra="forbid"`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int = Field(ge=1)
    body: str | None = Field(default=None, min_length=1)
    status: CodeCommentStatus | None = None

    @field_validator("body")
    @classmethod
    def _validate_body_if_present(cls, value: str | None) -> str | None:
        if value is None:
            return None
        if not value.strip():
            raise ValueError("Comment body must not be blank.")
        return value

    @model_validator(mode="after")
    def _require_any_mutation(self) -> UpdateCodeCommentInput:
        if self.body is None and self.status is None:
            raise ValueError("At least one of 'body' or 'status' must be provided.")
        return self


class BatchSendCodeCommentsInput(BaseModel):
    """原子批量标记批注为 `sent` 的输入载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    comment_ids: list[str] = Field(min_length=1, max_length=MAX_BATCH_SEND_IDS)
    session_id: str | None = Field(default=None, min_length=1)

    @field_validator("comment_ids")
    @classmethod
    def _validate_comment_ids(cls, values: list[str]) -> list[str]:
        cleaned: list[str] = []
        for item in values:
            trimmed = item.strip()
            if not trimmed:
                raise ValueError("comment_ids must not contain empty identifiers.")
            cleaned.append(trimmed)
        return cleaned


class CodeComment(BaseModel):
    """对外统一代码批注视图，携带与 `page_annotations` 同构的 `anchor` 子结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    session_id: str
    project_id: str
    worktree_id: str
    file_path: str
    commit_sha: str | None
    start_line: int = Field(ge=1)
    end_line: int = Field(ge=1)
    side: CodeCommentSide
    body: str
    status: CodeCommentStatus
    revision: int = Field(ge=1)
    anchor: AnnotationAnchor
    created_at: str
    updated_at: str


class CodeCommentListResponse(BaseModel):
    """`GET /v1/code-comments` 游标分页响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[CodeComment]
    next_cursor: str | None
    has_more: bool


class BatchSendCodeCommentsResponse(BaseModel):
    """`POST /v1/code-comments/batch-send` 原子批量发送响应结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    sent_ids: list[str]
    skipped_ids: list[str]
    updated_count: int = Field(ge=0)
    items: list[CodeComment]


def build_code_comment_anchor(
    *,
    project_id: str,
    file_path: str,
    start_line: int,
    end_line: int,
    quote: str | None = None,
) -> AnnotationAnchor:
    """构造与 `page_annotations` 完全同构的 `code_line` 锚点子结构。"""
    uri = project_file_uri(
        project_id,
        file_path,
        start_line=start_line,
        end_line=end_line,
    )
    return AnnotationAnchor(
        kind="code_line",
        uri=uri,
        quote=quote,
        selector=None,
        rect=None,
    )


def _row_to_comment(row: CodeCommentRow) -> CodeComment:
    side_val: CodeCommentSide = "file"
    if row.side == "new":
        side_val = "new"
    elif row.side == "old":
        side_val = "old"

    status_val: CodeCommentStatus = "open"
    if row.status == "sent":
        status_val = "sent"
    elif row.status == "resolved":
        status_val = "resolved"

    anchor = build_code_comment_anchor(
        project_id=row.project_id,
        file_path=row.file_path,
        start_line=row.start_line,
        end_line=row.end_line,
    )
    return CodeComment(
        id=row.id,
        session_id=row.session_id,
        project_id=row.project_id,
        worktree_id=row.worktree_id,
        file_path=row.file_path,
        commit_sha=row.commit_sha,
        start_line=row.start_line,
        end_line=row.end_line,
        side=side_val,
        body=row.body,
        status=status_val,
        revision=row.revision,
        anchor=anchor,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


def _encode_comment_cursor(created_at: str, comment_id: str) -> str:
    raw = f"{created_at}|{comment_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def _decode_comment_cursor(cursor: str | None) -> tuple[str, str] | None:
    if not cursor:
        return None
    try:
        decoded = base64.b64decode(cursor, altchars=b"-_", validate=True).decode("utf-8")
    except ValueError as exc:
        raise InvalidCodeCommentError(reason="Invalid pagination cursor.") from exc
    parts = decoded.split("|")
    if len(parts) != 2 or not parts[0] or not parts[1]:
        raise InvalidCodeCommentError(reason="Invalid pagination cursor.")
    return parts[0], parts[1]


def _validate_comment_path_sync(worktree_path: str, file_path: str) -> None:
    if os.path.isdir(worktree_path):
        resolve_contained_path(Path(worktree_path), file_path, allow_root=False)


def _dedupe_preserving_order(values: Sequence[str]) -> list[str]:
    seen: set[str] = set()
    ordered: list[str] = []
    for item in values:
        if item not in seen:
            seen.add(item)
            ordered.append(item)
    return ordered


class CodeCommentService:
    """代码批注领域服务：封装 CRUD、乐观锁、同构锚点构造、原子批量发送与 Global SSE 广播。"""

    def __init__(
        self,
        db: V2Database,
        *,
        realtime_hub: RealtimeHub | None = None,
        comment_repo: CodeCommentRepository | None = None,
        worktree_repo: WorktreeRepository | None = None,
        session_repo: SessionV2Repository | None = None,
    ) -> None:
        self._db = db
        self._hub = realtime_hub
        self._comment_repo = comment_repo or CodeCommentRepository(db)
        self._worktree_repo = worktree_repo or WorktreeRepository(db)
        self._session_repo = session_repo or SessionV2Repository(db)

    def _publish_comment_event(
        self,
        *,
        comment: CodeComment,
        op: str,
        payload: dict[str, JsonValue] | None = None,
    ) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        scope = {
            "project_id": comment.project_id,
            "worktree_id": comment.worktree_id,
            "session_id": comment.session_id,
        }
        event_payload: dict[str, JsonValue] = (
            dict(payload)
            if payload is not None
            else {
                "file_path": comment.file_path,
                "status": comment.status,
                "anchor": comment.anchor.model_dump(mode="json", exclude_none=True),
            }
        )
        delta_op = "created" if op == "created" else ("deleted" if op == "deleted" else "updated")
        self._hub.publish_global(
            entity="code_comment",
            entity_id=comment.id,
            op=delta_op,
            revision=None if delta_op == "deleted" else comment.revision,
            scope=scope,
            payload=event_payload,
        )

    async def get_comment(self, comment_id: str) -> CodeComment:
        """按主键查询代码批注详情，不存在时抛 `ResourceNotFoundError`。"""
        row = await self._comment_repo.get(comment_id)
        if row is None:
            raise ResourceNotFoundError(entity="code_comment", entity_id=comment_id)
        return _row_to_comment(row)

    async def list_comments(
        self,
        *,
        session_id: str | None = None,
        worktree_id: str | None = None,
        project_id: str | None = None,
        file_path: str | None = None,
        status: CodeCommentStatus | None = None,
        cursor: str | None = None,
        limit: int = DEFAULT_COMMENTS_LIMIT,
    ) -> CodeCommentListResponse:
        """按可选过滤条件执行游标分页查询（`limit` 上限 200）。"""
        if limit < 1 or limit > MAX_COMMENTS_LIMIT:
            raise InvalidCodeCommentError(reason=f"limit must be between 1 and {MAX_COMMENTS_LIMIT}.")
        cursor_pair = _decode_comment_cursor(cursor)

        async with self._db.read_session() as session:
            stmt = select(CodeCommentRow)
            if session_id is not None:
                stmt = stmt.where(CodeCommentRow.session_id == session_id)
            if worktree_id is not None:
                stmt = stmt.where(CodeCommentRow.worktree_id == worktree_id)
            if project_id is not None:
                stmt = stmt.where(CodeCommentRow.project_id == project_id)
            if file_path is not None:
                stmt = stmt.where(CodeCommentRow.file_path == file_path)
            if status is not None:
                stmt = stmt.where(CodeCommentRow.status == status)
            if cursor_pair is not None:
                c_created_at, c_id = cursor_pair
                stmt = stmt.where(
                    or_(
                        CodeCommentRow.created_at > c_created_at,
                        (CodeCommentRow.created_at == c_created_at) & (CodeCommentRow.id > c_id),
                    )
                )
            stmt = stmt.order_by(CodeCommentRow.created_at.asc(), CodeCommentRow.id.asc()).limit(limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > limit
        page_rows = rows[:limit]
        items = [_row_to_comment(row) for row in page_rows]
        next_cursor = _encode_comment_cursor(page_rows[-1].created_at, page_rows[-1].id) if has_more else None
        return CodeCommentListResponse(items=items, next_cursor=next_cursor, has_more=has_more)

    async def create_comment(self, payload: CreateCodeCommentInput) -> CodeComment:
        """校验关联实体与路径锚点合法性后创建行级批注并广播 Global SSE 增量。"""
        session_row = await self._session_repo.get(payload.session_id)
        if session_row is None:
            raise ResourceNotFoundError(entity="session", entity_id=payload.session_id)
        worktree_row = await self._worktree_repo.get(payload.worktree_id)
        if worktree_row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=payload.worktree_id)

        project_id = payload.project_id or worktree_row.project_id
        if project_id != worktree_row.project_id:
            raise InvalidCodeCommentError(
                reason="project_id does not match the specified worktree's project_id.",
            )

        # 校验真实磁盘工作区下的路径边界（防 ../ 与软链逃逸）及 URI 规范。
        await asyncio.to_thread(_validate_comment_path_sync, worktree_row.path, payload.file_path)
        build_code_comment_anchor(
            project_id=project_id,
            file_path=payload.file_path,
            start_line=payload.start_line,
            end_line=payload.end_line,
        )

        row = await self._comment_repo.create(
            session_id=payload.session_id,
            project_id=project_id,
            worktree_id=payload.worktree_id,
            file_path=payload.file_path,
            commit_sha=payload.commit_sha,
            start_line=payload.start_line,
            end_line=payload.end_line,
            side=payload.side,
            body=payload.body,
        )
        comment = _row_to_comment(row)
        self._publish_comment_event(comment=comment, op="created")
        logger.info(
            "创建代码批注 comment_id={} session_id={} worktree_id={} uri={}",
            comment.id,
            comment.session_id,
            comment.worktree_id,
            comment.anchor.uri,
        )
        return comment

    async def update_comment(self, comment_id: str, payload: UpdateCodeCommentInput) -> CodeComment:
        """按乐观锁 `expected_revision` 更新批注内容或状态并广播 Global SSE 增量。"""
        body_arg: str | Unset = UNSET if payload.body is None else payload.body
        status_arg: CodeCommentStatus | Unset = UNSET if payload.status is None else payload.status

        row = await self._comment_repo.update(
            comment_id,
            expected_revision=payload.expected_revision,
            body=body_arg,
            status=status_arg,
        )
        comment = _row_to_comment(row)
        self._publish_comment_event(comment=comment, op="updated")
        logger.info(
            "更新代码批注 comment_id={} revision={} status={}",
            comment.id,
            comment.revision,
            comment.status,
        )
        return comment

    async def delete_comment(self, comment_id: str) -> None:
        """删除代码批注并广播 Global SSE 删除事件。"""
        deleted_snapshot: CodeComment
        async with self._db.uow():
            existing = await self._comment_repo.get(comment_id)
            if existing is None:
                raise ResourceNotFoundError(entity="code_comment", entity_id=comment_id)
            deleted_snapshot = _row_to_comment(existing)
            await self._comment_repo.delete(comment_id)

        self._publish_comment_event(
            comment=deleted_snapshot,
            op="deleted",
            payload={"file_path": deleted_snapshot.file_path},
        )
        logger.info("删除代码批注 comment_id={} session_id={}", comment_id, deleted_snapshot.session_id)

    async def _transition_open_comments_in_uow(
        self,
        open_ids: list[str],
        by_id: dict[str, CodeCommentRow],
    ) -> list[str]:
        if not open_ids:
            return []
        await self._comment_repo.mark_sent_batch(open_ids)
        async with self._db.uow() as uow:
            refreshed_stmt = (
                select(CodeCommentRow).where(CodeCommentRow.id.in_(open_ids)).execution_options(populate_existing=True)
            )
            refreshed_rows = list((await uow.session.execute(refreshed_stmt)).scalars().all())
            for refreshed in refreshed_rows:
                by_id[refreshed.id] = refreshed
                uow.track(
                    "code_comment",
                    "updated",
                    refreshed.id,
                    scope={
                        "project_id": refreshed.project_id,
                        "worktree_id": refreshed.worktree_id,
                        "session_id": refreshed.session_id,
                    },
                    revision=refreshed.revision,
                    patch={"status": "sent", "batch_sent": True},
                )
        return [cid for cid in open_ids if by_id[cid].status == "sent"]

    async def batch_send_comments(self, payload: BatchSendCodeCommentsInput) -> BatchSendCodeCommentsResponse:
        """在单次 `BEGIN IMMEDIATE` 事务内原子标记一批 `open` 批注为 `sent` 并广播 Global SSE 增量。"""
        unique_ids = _dedupe_preserving_order(payload.comment_ids)
        sent_ids: list[str] = []
        skipped_ids: list[str] = []
        ordered_comments: list[CodeComment] = []
        transitioned_comments: list[CodeComment] = []

        async with self._db.uow() as uow:
            stmt = select(CodeCommentRow).where(CodeCommentRow.id.in_(unique_ids))
            rows = list((await uow.session.execute(stmt)).scalars().all())
            by_id = {row.id: row for row in rows}

            for cid in unique_ids:
                if cid not in by_id:
                    raise ResourceNotFoundError(entity="code_comment", entity_id=cid)
                if payload.session_id is not None and by_id[cid].session_id != payload.session_id:
                    raise InvalidCodeCommentError(
                        reason=f"Code comment '{cid}' does not belong to session '{payload.session_id}'.",
                    )

            open_ids = [cid for cid in unique_ids if by_id[cid].status == "open"]
            skipped_ids = [cid for cid in unique_ids if by_id[cid].status != "open"]
            sent_ids = await self._transition_open_comments_in_uow(open_ids, by_id)

            ordered_comments = [_row_to_comment(by_id[cid]) for cid in unique_ids]
            sent_id_set = set(sent_ids)
            transitioned_comments = [item for item in ordered_comments if item.id in sent_id_set]

        for comment in transitioned_comments:
            self._publish_comment_event(
                comment=comment,
                op="updated",
                payload={
                    "file_path": comment.file_path,
                    "status": "sent",
                    "batch_sent": True,
                    "anchor": comment.anchor.model_dump(mode="json", exclude_none=True),
                },
            )

        logger.info(
            "批量标记代码批注为 sent 完成 requested={} updated={} skipped={}",
            len(unique_ids),
            len(sent_ids),
            len(skipped_ids),
        )
        return BatchSendCodeCommentsResponse(
            sent_ids=sent_ids,
            skipped_ids=skipped_ids,
            updated_count=len(sent_ids),
            items=ordered_comments,
        )


__all__ = [
    "DEFAULT_COMMENTS_LIMIT",
    "MAX_BATCH_SEND_IDS",
    "MAX_COMMENTS_LIMIT",
    "BatchSendCodeCommentsInput",
    "BatchSendCodeCommentsResponse",
    "CodeComment",
    "CodeCommentListResponse",
    "CodeCommentService",
    "CreateCodeCommentInput",
    "InvalidCodeCommentError",
    "UpdateCodeCommentInput",
    "build_code_comment_anchor",
]
