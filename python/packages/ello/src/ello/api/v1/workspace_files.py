# pyright: strict
"""工作区目录懒加载树、强 ETag 文件读写与检索 v1 HTTP 路由（`/v1/worktrees/{wid}/{tree,files/content,search}`）。"""

import hmac
from collections.abc import Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Depends, FastAPI, Query, Request
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.security import HTTPAuthorizationCredentials
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, field_validator
from starlette.exceptions import HTTPException as StarletteHTTPException

from ello.api.deps import bearer_scheme
from ello.api.errors import Fault, JSONResponse
from ello.core.database import Database
from ello.core.errors import DomainError, ServerDrainingError
from ello.services.workspace.files import (
    DEFAULT_MAX_TREE_ENTRIES,
    DEFAULT_TREE_DEPTH,
    MAX_TREE_DEPTH,
    MAX_TREE_ENTRIES,
    FileContentResponse,
    FileService,
    TreeResponse,
)
from ello.services.workspace.search import (
    DEFAULT_SEARCH_LIMIT,
    MAX_SEARCH_LIMIT,
    SearchMode,
    SearchResponse,
    SearchService,
)


def _is_server_draining(request: Request) -> bool:
    if bool(getattr(request.app.state, "draining", False)):
        return True
    lifespan = getattr(request.app.state, "lifespan", None)
    if lifespan is not None and (
        bool(getattr(lifespan, "is_draining", False)) or bool(getattr(lifespan, "draining", False))
    ):
        return True
    shell = getattr(request.app.state, "shell", None)
    worker = getattr(shell, "worker", None) if shell is not None else None
    return bool(getattr(worker, "stopping", False))


def require_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> None:
    """校验 Bearer Token 与停机排水写门禁（默认 fail-closed）。"""
    if request.method == "OPTIONS":
        return
    raw_expected = getattr(request.app.state, "token", None)
    if isinstance(raw_expected, str):
        expected_token = raw_expected.encode("utf-8")
    elif isinstance(raw_expected, (bytes, bytearray)):
        expected_token = bytes(raw_expected)
    else:
        expected_token = b""
    if not expected_token:
        raise Fault(401, "A0005", "Unauthorized")
    if credentials is None or credentials.scheme.lower() != "bearer":
        raw_auth = request.headers.get("authorization", "")
        raise Fault(401, "A0009" if raw_auth else "A0005", "Unauthorized")
    if not hmac.compare_digest(credentials.credentials.encode("utf-8"), expected_token):
        raise Fault(401, "A0009", "Unauthorized")
    if _is_server_draining(request) and request.method not in ("GET", "HEAD"):
        raise ServerDrainingError()


def domain_error_response(exc: DomainError) -> JSONResponse:
    """将 `DomainError` 转换为标准 v2 JSON 错误信封响应。"""
    return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())


def _handle_domain_error(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, DomainError):
        logger.warning(
            "HTTP {} {} -> {} {}",
            request.method,
            request.url.path,
            exc.http_status,
            exc.to_envelope()["error"]["code"],
        )
        return domain_error_response(exc)
    return JSONResponse(
        status_code=500,
        content={"error": {"code": "INTERNAL_ERROR", "message": "Internal error", "retryable": False, "details": {}}},
    )


def _handle_fault_error(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, Fault):
        logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.status_code, exc.code)
        return JSONResponse(
            status_code=exc.status_code,
            content={
                "error": {
                    "code": exc.code,
                    "message": str(exc.detail),
                    "retryable": exc.status_code >= 500,
                    "details": dict(exc.details),
                }
            },
        )
    return _handle_domain_error(request, exc)


def _handle_validation_error(request: Request, exc: Exception) -> JSONResponse:
    encoded_errors: Any = []
    if isinstance(exc, RequestValidationError):
        encoded_errors = jsonable_encoder(exc.errors(), custom_encoder={BaseException: str})
    logger.warning("HTTP {} {} -> 422 VALIDATION_ERROR", request.method, request.url.path)
    return JSONResponse(
        status_code=422,
        content={
            "error": {
                "code": "VALIDATION_ERROR",
                "message": "Invalid request payload or query parameters.",
                "retryable": False,
                "details": {"errors": encoded_errors},
            }
        },
    )


def _handle_starlette_http_error(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, StarletteHTTPException):
        logger.warning("HTTP {} {} -> {}", request.method, request.url.path, exc.status_code)
        return JSONResponse(
            status_code=exc.status_code,
            content={
                "error": {
                    "code": "HTTP_ERROR",
                    "message": str(exc.detail),
                    "retryable": exc.status_code >= 500,
                    "details": {},
                }
            },
        )
    return _handle_domain_error(request, exc)


def register_v2_exception_handlers(app: FastAPI) -> None:
    """为 v2 FastAPI 应用注册 `DomainError`、`Fault` 与 JSON 安全 `422` 校验异常处理器。"""
    app.add_exception_handler(DomainError, _handle_domain_error)
    app.add_exception_handler(Fault, _handle_fault_error)
    app.add_exception_handler(RequestValidationError, _handle_validation_error)
    app.add_exception_handler(StarletteHTTPException, _handle_starlette_http_error)


class WriteFileContentRequest(BaseModel):
    """`PUT /v1/worktrees/{wid}/files/content` 请求载荷（强制 `expected_etag` 与 `extra="forbid"`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    content: str
    expected_etag: str

    @field_validator("path")
    @classmethod
    def _validate_non_blank_path(cls, value: str) -> str:
        if not value.strip():
            raise ValueError("File path must not be blank.")
        return value


def get_file_service(request: Request) -> FileService:
    """从 `app.state` 解析或按 `v2_db` 构造 `FileService`。"""
    service = getattr(request.app.state, "file_service", None)
    if isinstance(service, FileService):
        return service
    v2_db = getattr(request.app.state, "v2_db", None)
    if isinstance(v2_db, Database):
        created = FileService(v2_db)
        request.app.state.file_service = created
        return created
    raise Fault(503, "SERVICE_UNAVAILABLE", "FileService is not configured")


def get_search_service(request: Request) -> SearchService:
    """从 `app.state` 解析或按 `v2_db` 构造 `SearchService`。"""
    service = getattr(request.app.state, "search_service", None)
    if isinstance(service, SearchService):
        return service
    v2_db = getattr(request.app.state, "v2_db", None)
    if isinstance(v2_db, Database):
        created = SearchService(v2_db)
        request.app.state.search_service = created
        return created
    raise Fault(503, "SERVICE_UNAVAILABLE", "SearchService is not configured")


def _register_file_content_routes(target_router: APIRouter, *, file_service_dep: Any) -> None:
    @target_router.get("/worktrees/{worktree_id}/files/content", response_model=FileContentResponse)
    async def read_worktree_file(
        worktree_id: str,
        file_service: Annotated[FileService, Depends(file_service_dep)],
        path: Annotated[str, Query(min_length=1)],
        allow_truncated: Annotated[bool, Query()] = False,
    ) -> FileContentResponse | JSONResponse:
        """读取单文件内容、强 ETag、语言标识与二进制标记（超 2MB 默认返回 413）。"""
        try:
            return await file_service.read_file(worktree_id, path, allow_truncated=allow_truncated)
        except DomainError as exc:
            return domain_error_response(exc)

    @target_router.put("/worktrees/{worktree_id}/files/content", response_model=FileContentResponse)
    async def write_worktree_file(
        worktree_id: str,
        payload: WriteFileContentRequest,
        file_service: Annotated[FileService, Depends(file_service_dep)],
    ) -> FileContentResponse | JSONResponse:
        """校验 `expected_etag` 并原子写入单文件（冲突返回 409 `ETAG_CONFLICT`）。"""
        try:
            return await file_service.write_file(
                worktree_id,
                payload.path,
                payload.content,
                expected_etag=payload.expected_etag,
            )
        except DomainError as exc:
            return domain_error_response(exc)


def _register_tree_and_search_routes(
    target_router: APIRouter,
    *,
    file_service_dep: Any,
    search_service_dep: Any,
) -> None:
    @target_router.get("/worktrees/{worktree_id}/tree", response_model=TreeResponse)
    async def get_worktree_tree(
        worktree_id: str,
        file_service: Annotated[FileService, Depends(file_service_dep)],
        path: Annotated[str, Query()] = "",
        depth: Annotated[int, Query(ge=1, le=MAX_TREE_DEPTH)] = DEFAULT_TREE_DEPTH,
        include_ignored: Annotated[bool, Query()] = False,
        max_entries: Annotated[int, Query(ge=1, le=MAX_TREE_ENTRIES)] = DEFAULT_MAX_TREE_ENTRIES,
    ) -> TreeResponse | JSONResponse:
        """懒加载指定 Worktree 的目录树（尊重 `.gitignore` 与真实路径边界）。"""
        try:
            return await file_service.get_tree(
                worktree_id,
                path=path,
                depth=depth,
                include_ignored=include_ignored,
                max_entries=max_entries,
            )
        except DomainError as exc:
            return domain_error_response(exc)

    @target_router.get("/worktrees/{worktree_id}/search", response_model=SearchResponse)
    async def search_worktree(
        worktree_id: str,
        search_service: Annotated[SearchService, Depends(search_service_dep)],
        mode: Annotated[SearchMode, Query()] = "contents",
        q: Annotated[str, Query()] = "",
        case_sensitive: Annotated[bool, Query()] = False,
        whole_word: Annotated[bool, Query()] = False,
        limit: Annotated[int, Query(ge=1, le=MAX_SEARCH_LIMIT)] = DEFAULT_SEARCH_LIMIT,
    ) -> SearchResponse | JSONResponse:
        """在指定 Worktree 内执行 `names` 或 `contents` 检索（支持 `rg` 与纯 Python 扫描）。"""
        try:
            return await search_service.search(
                worktree_id,
                mode=mode,
                query=q,
                case_sensitive=case_sensitive,
                whole_word=whole_word,
                limit=limit,
            )
        except DomainError as exc:
            return domain_error_response(exc)


def _register_workspace_file_routes(
    target_router: APIRouter,
    *,
    file_service_dep: Any,
    search_service_dep: Any,
) -> None:
    _register_tree_and_search_routes(
        target_router,
        file_service_dep=file_service_dep,
        search_service_dep=search_service_dep,
    )
    _register_file_content_routes(target_router, file_service_dep=file_service_dep)


def create_workspace_files_router(
    *,
    file_service: FileService | None = None,
    search_service: SearchService | None = None,
    prefix: str = "/v1",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可独立挂载的工作区文件与检索路由（默认启用 fail-closed `require_auth` 鉴权）。"""
    effective_deps = list(dependencies) if dependencies is not None else [Depends(require_auth)]
    built = APIRouter(prefix=prefix, tags=["workspace-files"], dependencies=effective_deps)

    def _resolve_files(request: Request) -> FileService:
        return file_service if file_service is not None else get_file_service(request)

    def _resolve_search(request: Request) -> SearchService:
        return search_service if search_service is not None else get_search_service(request)

    _register_workspace_file_routes(
        built,
        file_service_dep=_resolve_files,
        search_service_dep=_resolve_search,
    )
    return built


router = APIRouter(tags=["workspace-files"], dependencies=[Depends(require_auth)])
_register_workspace_file_routes(
    router,
    file_service_dep=get_file_service,
    search_service_dep=get_search_service,
)

__all__ = [
    "WriteFileContentRequest",
    "create_workspace_files_router",
    "domain_error_response",
    "get_file_service",
    "get_search_service",
    "register_v2_exception_handlers",
    "require_auth",
    "router",
]
