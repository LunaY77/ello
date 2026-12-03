# pyright: strict
"""行级代码审阅批注 HTTP 路由（`/v1/code-comments` CRUD 与 `/v1/code-comments/batch-send`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query, Response

from ello.api.deps import CodeCommentServiceDep, require_auth
from ello.models.enums import CodeCommentStatus
from ello.services.workspace.comments import (
    DEFAULT_COMMENTS_LIMIT,
    MAX_COMMENTS_LIMIT,
    BatchSendCodeCommentsInput,
    BatchSendCodeCommentsResponse,
    CodeComment,
    CodeCommentListResponse,
    CreateCodeCommentInput,
    UpdateCodeCommentInput,
)

router = APIRouter(tags=["code-comments"], dependencies=[Depends(require_auth)])


@router.get("/code-comments", response_model=CodeCommentListResponse)
async def list_code_comments(
    service: CodeCommentServiceDep,
    session_id: Annotated[str | None, Query()] = None,
    worktree_id: Annotated[str | None, Query()] = None,
    project_id: Annotated[str | None, Query()] = None,
    file_path: Annotated[str | None, Query()] = None,
    status: Annotated[CodeCommentStatus | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=MAX_COMMENTS_LIMIT)] = DEFAULT_COMMENTS_LIMIT,
) -> CodeCommentListResponse:
    """按可选会话、工作区、文件与状态条件分页列举代码批注。"""
    return await service.list_comments(
        session_id=session_id,
        worktree_id=worktree_id,
        project_id=project_id,
        file_path=file_path,
        status=status,
        cursor=cursor,
        limit=limit,
    )


@router.post("/code-comments", response_model=CodeComment, status_code=201)
async def create_code_comment(
    payload: CreateCodeCommentInput,
    service: CodeCommentServiceDep,
) -> CodeComment:
    """创建行级代码批注并返回带标准 `ello://` 同构 `anchor` 的完整视图。"""
    return await service.create_comment(payload)


@router.post("/code-comments/batch-send", response_model=BatchSendCodeCommentsResponse)
async def batch_send_code_comments(
    payload: BatchSendCodeCommentsInput,
    service: CodeCommentServiceDep,
) -> BatchSendCodeCommentsResponse:
    """原子将一批 `open` 批注标记为 `sent` 并推送 Global SSE 增量。"""
    return await service.batch_send_comments(payload)


@router.get("/code-comments/{comment_id}", response_model=CodeComment)
async def get_code_comment(comment_id: str, service: CodeCommentServiceDep) -> CodeComment:
    """读取单条代码批注详情。"""
    return await service.get_comment(comment_id)


@router.patch("/code-comments/{comment_id}", response_model=CodeComment)
async def update_code_comment(
    comment_id: str,
    payload: UpdateCodeCommentInput,
    service: CodeCommentServiceDep,
) -> CodeComment:
    """按乐观锁 `expected_revision` 更新批注内容或状态（冲突返回 409）。"""
    return await service.update_comment(comment_id, payload)


@router.delete("/code-comments/{comment_id}", status_code=204)
async def delete_code_comment(comment_id: str, service: CodeCommentServiceDep) -> Response:
    """删除单条代码批注并广播 Global SSE 删除事件。"""
    await service.delete_comment(comment_id)
    return Response(status_code=204)


__all__ = ["router"]
