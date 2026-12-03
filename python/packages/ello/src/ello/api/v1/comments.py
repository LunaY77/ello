# pyright: strict
"""行级代码审阅批注 v1 HTTP 路由（`/v1/code-comments` CRUD 与 `/v1/code-comments/batch-send`）。"""

from collections.abc import Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Depends, Query, Request, Response

from ello.api.errors import Fault, JSONResponse
from ello.core.database import Database
from ello.core.errors import DomainError
from ello.models.enums import CodeCommentStatus
from ello.services.realtime import RealtimeHub
from ello.services.workspace.comments import (
    DEFAULT_COMMENTS_LIMIT,
    MAX_COMMENTS_LIMIT,
    BatchSendCodeCommentsInput,
    BatchSendCodeCommentsResponse,
    CodeComment,
    CodeCommentListResponse,
    CodeCommentService,
    CreateCodeCommentInput,
    UpdateCodeCommentInput,
)

from .workspace_files import domain_error_response, register_v2_exception_handlers, require_auth


def get_comment_service(request: Request) -> CodeCommentService:
    """从 `app.state` 解析或按 `v2_db` 构造 `CodeCommentService`。"""
    service = getattr(request.app.state, "code_comment_service", None)
    if isinstance(service, CodeCommentService):
        return service
    v2_db = getattr(request.app.state, "v2_db", None)
    if isinstance(v2_db, Database):
        hub = getattr(request.app.state, "realtime_hub", None)
        resolved_hub = hub if isinstance(hub, RealtimeHub) else None
        created = CodeCommentService(v2_db, realtime_hub=resolved_hub)
        request.app.state.code_comment_service = created
        return created
    raise Fault(503, "SERVICE_UNAVAILABLE", "CodeCommentService is not configured")


def _register_collection_routes(target_router: APIRouter, *, comment_service_dep: Any) -> None:
    @target_router.get("/code-comments", response_model=CodeCommentListResponse)
    async def list_code_comments(
        service: Annotated[CodeCommentService, Depends(comment_service_dep)],
        session_id: Annotated[str | None, Query()] = None,
        worktree_id: Annotated[str | None, Query()] = None,
        project_id: Annotated[str | None, Query()] = None,
        file_path: Annotated[str | None, Query()] = None,
        status: Annotated[CodeCommentStatus | None, Query()] = None,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=MAX_COMMENTS_LIMIT)] = DEFAULT_COMMENTS_LIMIT,
    ) -> CodeCommentListResponse | JSONResponse:
        """按可选会话、工作区、文件与状态条件分页列举代码批注。"""
        try:
            return await service.list_comments(
                session_id=session_id,
                worktree_id=worktree_id,
                project_id=project_id,
                file_path=file_path,
                status=status,
                cursor=cursor,
                limit=limit,
            )
        except DomainError as exc:
            return domain_error_response(exc)

    @target_router.post("/code-comments", response_model=CodeComment, status_code=201)
    async def create_code_comment(
        payload: CreateCodeCommentInput,
        service: Annotated[CodeCommentService, Depends(comment_service_dep)],
    ) -> CodeComment | JSONResponse:
        """创建行级代码批注并返回带标准 `ello://` 同构 `anchor` 的完整视图。"""
        try:
            return await service.create_comment(payload)
        except DomainError as exc:
            return domain_error_response(exc)

    @target_router.post("/code-comments/batch-send", response_model=BatchSendCodeCommentsResponse)
    async def batch_send_code_comments(
        payload: BatchSendCodeCommentsInput,
        service: Annotated[CodeCommentService, Depends(comment_service_dep)],
    ) -> BatchSendCodeCommentsResponse | JSONResponse:
        """原子将一批 `open` 批注标记为 `sent` 并推送 Global SSE 增量。"""
        try:
            return await service.batch_send_comments(payload)
        except DomainError as exc:
            return domain_error_response(exc)


def _register_item_routes(target_router: APIRouter, *, comment_service_dep: Any) -> None:
    @target_router.get("/code-comments/{comment_id}", response_model=CodeComment)
    async def get_code_comment(
        comment_id: str,
        service: Annotated[CodeCommentService, Depends(comment_service_dep)],
    ) -> CodeComment | JSONResponse:
        """读取单条代码批注详情。"""
        try:
            return await service.get_comment(comment_id)
        except DomainError as exc:
            return domain_error_response(exc)

    @target_router.patch("/code-comments/{comment_id}", response_model=CodeComment)
    async def update_code_comment(
        comment_id: str,
        payload: UpdateCodeCommentInput,
        service: Annotated[CodeCommentService, Depends(comment_service_dep)],
    ) -> CodeComment | JSONResponse:
        """按乐观锁 `expected_revision` 更新批注内容或状态（冲突返回 409）。"""
        try:
            return await service.update_comment(comment_id, payload)
        except DomainError as exc:
            return domain_error_response(exc)

    @target_router.delete("/code-comments/{comment_id}", status_code=204)
    async def delete_code_comment(
        comment_id: str,
        service: Annotated[CodeCommentService, Depends(comment_service_dep)],
    ) -> Response:
        """删除单条代码批注并广播 Global SSE 删除事件。"""
        try:
            await service.delete_comment(comment_id)
        except DomainError as exc:
            return domain_error_response(exc)
        return Response(status_code=204)


def _register_comment_routes(target_router: APIRouter, *, comment_service_dep: Any) -> None:
    _register_collection_routes(target_router, comment_service_dep=comment_service_dep)
    _register_item_routes(target_router, comment_service_dep=comment_service_dep)


def create_comments_router(
    *,
    comment_service: CodeCommentService | None = None,
    prefix: str = "/v1",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可独立挂载的代码批注路由（默认启用 fail-closed `require_auth` 鉴权）。"""
    effective_deps = list(dependencies) if dependencies is not None else [Depends(require_auth)]
    built = APIRouter(prefix=prefix, tags=["code-comments"], dependencies=effective_deps)

    def _resolve_service(request: Request) -> CodeCommentService:
        return comment_service if comment_service is not None else get_comment_service(request)

    _register_comment_routes(built, comment_service_dep=_resolve_service)
    return built


router = APIRouter(tags=["code-comments"], dependencies=[Depends(require_auth)])
_register_comment_routes(router, comment_service_dep=get_comment_service)

__all__ = [
    "create_comments_router",
    "get_comment_service",
    "register_v2_exception_handlers",
    "require_auth",
    "router",
]
