# pyright: strict
"""Ello v2 `SOUL.md`、Bot/Project 记忆与可撤回 `memTidy` HTTP 路由工厂。"""

from __future__ import annotations

from collections.abc import Callable, Coroutine, Sequence
from typing import Annotated, Any

from fastapi import APIRouter, BackgroundTasks, Body, Depends, Query, Request, Response
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute
from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import DomainError
from ello.services.memory_v2 import (
    BotMemoryListView,
    MemoryCoordinator,
    MemoryTidyRunPage,
    MemoryTidyRunView,
    MemoryTopicDetail,
    MemoryV2Error,
    ProjectMemoryListView,
    SoulDocument,
    UndoScope,
    UndoTidyResult,
)
from ello_agent.errors import (
    ElloError,
    MemoryConflictError,
    MemoryInvalidError,
    MemoryLimitError,
    MemoryNotFoundError,
)
from ello_agent.memory import MemoryMaintenance, MemoryType

from ..deps import require_auth
from ..errors import Fault

type MemoryCoordinatorProvider = MemoryCoordinator | Callable[[], MemoryCoordinator]

_MAX_TOPIC_DESCRIPTION = 120
_MAX_TOPIC_BODY = 8000


class SoulPutRequest(BaseModel):
    """原子更新 Bot `SOUL.md` 的严格请求体（强制强 ETag 乐观锁）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    content: str
    expected_etag: str = Field(min_length=1)


class MemoryTopicPutRequest(BaseModel):
    """创建或更新单个记忆主题的严格请求体（纯 string 字段，支持 `maintenance`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    description: str = Field(min_length=1, max_length=_MAX_TOPIC_DESCRIPTION)
    type: MemoryType
    body: str = Field(min_length=1, max_length=_MAX_TOPIC_BODY)
    expected_revision: str | None = None
    maintenance: MemoryMaintenance = "auto"


class MemoryTidyTriggerRequest(BaseModel):
    """手动触发记忆整理的可选参数体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    session_id: str | None = None


class MemoryTidyTriggerResponse(BaseModel):
    """手动触发记忆整理返回的 `202 Accepted` 异步追踪载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tidy_run_id: str
    bot_id: str
    status: str


class MemoryTidyUndoRequest(BaseModel):
    """一键 `Undo tidy-up` 请求体（默认 `index_only`，可选 `full`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    scope: UndoScope = "index_only"


def _v2_json_response(status_code: int, content: dict[str, Any]) -> JSONResponse:
    return JSONResponse(status_code=status_code, content=content, media_type="application/json; charset=utf-8")


def _translate_exception(exc: Exception) -> JSONResponse | None:
    if isinstance(exc, DomainError):
        return _v2_json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, MemoryV2Error):
        return _v2_json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, MemoryNotFoundError):
        return _v2_json_response(
            404,
            {"error": {"code": "MEMORY_NOT_FOUND", "message": exc.message, "retryable": False, "details": {}}},
        )
    if isinstance(exc, MemoryConflictError):
        return _v2_json_response(
            409,
            {"error": {"code": "MEMORY_CONFLICT", "message": exc.message, "retryable": True, "details": {}}},
        )
    if isinstance(exc, (MemoryInvalidError, MemoryLimitError)):
        code = "MEMORY_LIMIT" if isinstance(exc, MemoryLimitError) else "MEMORY_INVALID"
        return _v2_json_response(
            400,
            {"error": {"code": code, "message": exc.message, "retryable": False, "details": {}}},
        )
    if isinstance(exc, RequestValidationError):
        encoded_errors = jsonable_encoder(exc.errors(), custom_encoder={BaseException: str})
        return _v2_json_response(
            422,
            {
                "error": {
                    "code": "VALIDATION_ERROR",
                    "message": "Invalid request payload or query parameters.",
                    "retryable": False,
                    "details": {"errors": encoded_errors},
                }
            },
        )
    if isinstance(exc, ElloError):
        return _v2_json_response(
            400,
            {"error": {"code": exc.code.value, "message": exc.message, "retryable": False, "details": {}}},
        )
    return None


class _V2MemoryRoute(APIRoute):
    """将 v2 记忆/人格异常统一转换为标准 v2 错误信封。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        original = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            try:
                return await original(request)
            except Exception as exc:
                translated = _translate_exception(exc)
                if translated is not None:
                    return translated
                raise

        return _wrapped


def _resolve_coordinator(request: Request, provider: MemoryCoordinatorProvider | None) -> MemoryCoordinator:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "memory_coordinator", None)
    if isinstance(direct, MemoryCoordinator):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_coord = getattr(cp, "memory_coordinator", None)
    if isinstance(cp_coord, MemoryCoordinator):
        return cp_coord
    raise Fault(503, "SERVICE_UNAVAILABLE", "MemoryCoordinator is not configured on app.state.")


def _register_soul_routes(router: APIRouter, memory_coordinator: MemoryCoordinatorProvider | None) -> None:
    @router.get("/bots/{bot_id}/soul", response_model=SoulDocument)
    async def get_bot_soul(request: Request, bot_id: str) -> SoulDocument:
        """读取指定 Bot 的 `SOUL.md` 正文与强 ETag。"""
        return await _resolve_coordinator(request, memory_coordinator).read_soul(bot_id)

    @router.put("/bots/{bot_id}/soul", response_model=SoulDocument)
    async def put_bot_soul(request: Request, bot_id: str, payload: SoulPutRequest) -> SoulDocument:
        """按强 ETag 乐观锁原子更新 `SOUL.md`（冲突返回 409 `ETAG_CONFLICT`）。"""
        return await _resolve_coordinator(request, memory_coordinator).write_soul(
            bot_id,
            content=payload.content,
            expected_etag=payload.expected_etag,
        )


def _register_bot_tidy_routes(router: APIRouter, memory_coordinator: MemoryCoordinatorProvider | None) -> None:
    @router.post("/bots/{bot_id}/memory/tidy", response_model=MemoryTidyTriggerResponse, status_code=202)
    async def trigger_bot_memory_tidy(
        request: Request,
        bot_id: str,
        background_tasks: BackgroundTasks,
        payload: Annotated[MemoryTidyTriggerRequest | None, Body()] = None,
    ) -> MemoryTidyTriggerResponse:
        """手动异步触发 Bot 记忆整理，返回 `202 Accepted` 与 `tidy_run_id`。"""
        coord = _resolve_coordinator(request, memory_coordinator)
        session_id = payload.session_id if payload is not None else None
        prepared = await coord.prepare_tidy(bot_id, session_id=session_id)
        background_tasks.add_task(coord.execute_prepared_tidy, prepared.id)
        return MemoryTidyTriggerResponse(
            tidy_run_id=prepared.id,
            bot_id=prepared.bot_id,
            status=prepared.status,
        )

    @router.get("/bots/{bot_id}/memory/tidy-runs", response_model=MemoryTidyRunPage)
    async def list_bot_tidy_runs(
        request: Request,
        bot_id: str,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 20,
    ) -> MemoryTidyRunPage:
        """游标分页查询 Bot 记忆整理审计历史。"""
        return await _resolve_coordinator(request, memory_coordinator).list_tidy_runs(
            bot_id,
            cursor=cursor,
            limit=limit,
        )

    @router.get("/bots/{bot_id}/memory/tidy-runs/{run_id}", response_model=MemoryTidyRunView)
    async def get_bot_tidy_run(request: Request, bot_id: str, run_id: str) -> MemoryTidyRunView:
        """查询单次记忆整理审计详情。"""
        return await _resolve_coordinator(request, memory_coordinator).get_tidy_run(bot_id, run_id)

    @router.post("/bots/{bot_id}/memory/tidy-runs/{run_id}/undo", response_model=UndoTidyResult)
    async def undo_bot_tidy_run(
        request: Request,
        bot_id: str,
        run_id: str,
        payload: Annotated[MemoryTidyUndoRequest | None, Body()] = None,
    ) -> UndoTidyResult:
        """一键撤回指定记忆整理运行（支持 `index_only` 与 `full` 两种范围）。"""
        scope: UndoScope = payload.scope if payload is not None else "index_only"
        return await _resolve_coordinator(request, memory_coordinator).undo_tidy_run(bot_id, run_id, scope=scope)


def _register_bot_memory_routes(router: APIRouter, memory_coordinator: MemoryCoordinatorProvider | None) -> None:
    @router.get("/bots/{bot_id}/memory", response_model=BotMemoryListView)
    async def list_bot_memory(
        request: Request,
        bot_id: str,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
        include_manual: Annotated[bool, Query()] = True,
    ) -> BotMemoryListView:
        """游标分页列出 Bot 记忆主题、待审 `inferred` 数量与最近 `tidy_run` 摘要。"""
        return await _resolve_coordinator(request, memory_coordinator).list_bot_memory(
            bot_id,
            cursor=cursor,
            limit=limit,
            include_manual=include_manual,
        )

    # 先注册固定路径 /tidy 与 /tidy-runs，避免被动态路径 /{topic} 抢先匹配
    _register_bot_tidy_routes(router, memory_coordinator)

    @router.get("/bots/{bot_id}/memory/{topic}", response_model=MemoryTopicDetail)
    async def get_bot_memory_topic(request: Request, bot_id: str, topic: str) -> MemoryTopicDetail:
        """读取指定 Bot 的单个记忆主题详情。"""
        return await _resolve_coordinator(request, memory_coordinator).get_bot_topic(bot_id, topic)

    @router.put("/bots/{bot_id}/memory/{topic}", response_model=MemoryTopicDetail)
    async def put_bot_memory_topic(
        request: Request,
        bot_id: str,
        topic: str,
        payload: MemoryTopicPutRequest,
    ) -> MemoryTopicDetail:
        """创建或更新指定 Bot 的单个记忆主题（支持 `maintenance: manual` 与乐观锁）。"""
        return await _resolve_coordinator(request, memory_coordinator).put_bot_topic(
            bot_id,
            topic,
            description=payload.description,
            memory_type=payload.type,
            body=payload.body,
            expected_revision=payload.expected_revision,
            maintenance=payload.maintenance,
        )

    @router.delete("/bots/{bot_id}/memory/{topic}", status_code=204)
    async def delete_bot_memory_topic(
        request: Request,
        bot_id: str,
        topic: str,
        expected_revision: Annotated[str, Query(min_length=1)],
    ) -> Response:
        """按 `expected_revision` 删除指定 Bot 的单个记忆主题。"""
        await _resolve_coordinator(request, memory_coordinator).delete_bot_topic(
            bot_id,
            topic,
            expected_revision=expected_revision,
        )
        return Response(status_code=204)


def _register_project_memory_routes(router: APIRouter, memory_coordinator: MemoryCoordinatorProvider | None) -> None:
    @router.get("/projects/{project_id}/memory", response_model=ProjectMemoryListView)
    async def list_project_memory(
        request: Request,
        project_id: str,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
        include_manual: Annotated[bool, Query()] = True,
    ) -> ProjectMemoryListView:
        """游标分页列出项目共享记忆主题（严守 `$ELLO_HOME/projects/<pid>/memory/` 目录层次）。"""
        return await _resolve_coordinator(request, memory_coordinator).list_project_memory(
            project_id,
            cursor=cursor,
            limit=limit,
            include_manual=include_manual,
        )

    @router.get("/projects/{project_id}/memory/{topic}", response_model=MemoryTopicDetail)
    async def get_project_memory_topic(request: Request, project_id: str, topic: str) -> MemoryTopicDetail:
        """读取项目共享记忆单个主题详情。"""
        return await _resolve_coordinator(request, memory_coordinator).get_project_topic(project_id, topic)

    @router.put("/projects/{project_id}/memory/{topic}", response_model=MemoryTopicDetail)
    async def put_project_memory_topic(
        request: Request,
        project_id: str,
        topic: str,
        payload: MemoryTopicPutRequest,
    ) -> MemoryTopicDetail:
        """创建或更新项目共享记忆单个主题。"""
        return await _resolve_coordinator(request, memory_coordinator).put_project_topic(
            project_id,
            topic,
            description=payload.description,
            memory_type=payload.type,
            body=payload.body,
            expected_revision=payload.expected_revision,
            maintenance=payload.maintenance,
        )

    @router.delete("/projects/{project_id}/memory/{topic}", status_code=204)
    async def delete_project_memory_topic(
        request: Request,
        project_id: str,
        topic: str,
        expected_revision: Annotated[str, Query(min_length=1)],
    ) -> Response:
        """按 `expected_revision` 删除项目共享记忆单个主题。"""
        await _resolve_coordinator(request, memory_coordinator).delete_project_topic(
            project_id,
            topic,
            expected_revision=expected_revision,
        )
        return Response(status_code=204)


def create_memory_v2_router(
    memory_coordinator: MemoryCoordinatorProvider | None = None,
    *,
    prefix: str = "/v1",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可注入 `MemoryCoordinator` 的 v2 记忆与 `SOUL.md` FastAPI 路由。"""
    api_router = APIRouter(
        prefix=prefix,
        tags=["memory-v2"],
        dependencies=list(dependencies) if dependencies is not None else [],
        route_class=_V2MemoryRoute,
    )
    _register_soul_routes(api_router, memory_coordinator)
    _register_bot_memory_routes(api_router, memory_coordinator)
    _register_project_memory_routes(api_router, memory_coordinator)
    return api_router


router = create_memory_v2_router(prefix="", dependencies=[Depends(require_auth)])

__all__ = [
    "MemoryCoordinatorProvider",
    "MemoryTidyTriggerRequest",
    "MemoryTidyTriggerResponse",
    "MemoryTidyUndoRequest",
    "MemoryTopicPutRequest",
    "SoulPutRequest",
    "create_memory_v2_router",
    "router",
]
