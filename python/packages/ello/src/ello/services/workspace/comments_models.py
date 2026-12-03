# pyright: strict
"""行级代码审阅批注 DTO 模型、同构锚点构造器与分页游标编解码。"""

from __future__ import annotations

import base64
import os
from collections.abc import Sequence
from pathlib import Path

from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

from ello.core.uris import project_file_uri
from ello.models.enums import AnnotationAnchor, CodeCommentSide, CodeCommentStatus
from ello.models.workspace import CodeCommentRow
from ello.services.workspace.errors import InvalidCodeCommentError
from ello.services.workspace.file_io import resolve_contained_path

DEFAULT_COMMENTS_LIMIT = 50
MAX_COMMENTS_LIMIT = 200
MAX_BATCH_SEND_IDS = 200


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
        if not value.strip():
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
    uri = project_file_uri(project_id, file_path, start_line=start_line, end_line=end_line)
    return AnnotationAnchor(kind="code_line", uri=uri, quote=quote, selector=None, rect=None)


def row_to_comment(row: CodeCommentRow) -> CodeComment:
    """将 ORM `CodeCommentRow` 映射为携带 `anchor` 的领域视图模型。"""
    side_val: CodeCommentSide = "new" if row.side == "new" else ("old" if row.side == "old" else "file")
    status_val: CodeCommentStatus = (
        "sent" if row.status == "sent" else ("resolved" if row.status == "resolved" else "open")
    )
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


def encode_comment_cursor(created_at: str, comment_id: str) -> str:
    """编码代码批注分页游标。"""
    raw = f"{created_at}|{comment_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def decode_comment_cursor(cursor: str | None) -> tuple[str, str] | None:
    """解码代码批注分页游标。"""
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


def validate_comment_path_sync(worktree_path: str, file_path: str) -> None:
    """当工作区目录存在时校验批注目标文件路径不越界。"""
    if os.path.isdir(worktree_path):
        resolve_contained_path(Path(worktree_path), file_path, allow_root=False)


def dedupe_preserving_order(values: Sequence[str]) -> list[str]:
    """保持首次出现顺序对字符串序列去重。"""
    seen: set[str] = set()
    ordered: list[str] = []
    for item in values:
        if item not in seen:
            seen.add(item)
            ordered.append(item)
    return ordered


__all__ = [
    "DEFAULT_COMMENTS_LIMIT",
    "MAX_BATCH_SEND_IDS",
    "MAX_COMMENTS_LIMIT",
    "BatchSendCodeCommentsInput",
    "BatchSendCodeCommentsResponse",
    "CodeComment",
    "CodeCommentListResponse",
    "CreateCodeCommentInput",
    "UpdateCodeCommentInput",
    "build_code_comment_anchor",
    "decode_comment_cursor",
    "dedupe_preserving_order",
    "encode_comment_cursor",
    "row_to_comment",
    "validate_comment_path_sync",
]
