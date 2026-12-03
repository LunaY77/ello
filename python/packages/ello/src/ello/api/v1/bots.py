# pyright: strict
"""Ello v2 多 Bot 控制面 HTTP 路由工厂（`/v1/bots/*`）。"""

from __future__ import annotations

from collections.abc import Callable, Coroutine, Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Body, Depends, Query, Request, Response
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute
from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import DomainError
from ello.models.enums import ProjectAccessRole
from ello.services.bots import (
    BotDeleteMode,
    BotDetailView,
    BotPage,
    BotProjectGrant,
    BotRegistry,
    BotServiceError,
    BotView,
    CreateBotInput,
    DeleteBotResult,
    UpdateBotInput,
)
from ello_agent.errors import ElloError

from ..deps import require_auth
from ..errors import Fault

type BotRegistryProvider = BotRegistry | Callable[[], BotRegistry]


class BotActionRequest(BaseModel):
    """Bot 状态切换动作（pause / resume / mute / unmute）可选乐观锁请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int | None = Field(default=None, ge=1)


class BotProjectGrantRequest(BaseModel):
    """为 Bot 授予或更新项目访问权限的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    access_role: ProjectAccessRole = "member"


class BotProjectListResponse(BaseModel):
    """指定 Bot 获权访问的项目列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[BotProjectGrant, ...]


def _v2_json_response(status_code: int, content: dict[str, Any]) -> JSONResponse:
    return JSONResponse(status_code=status_code, content=content, media_type="application/json; charset=utf-8")


def _translate_exception(exc: Exception) -> JSONResponse | None:
    if isinstance(exc, DomainError):
        return _v2_json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, BotServiceError):
        return _v2_json_response(exc.http_status, exc.to_envelope())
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
            {
                "error": {
                    "code": exc.code.value,
                    "message": exc.message,
                    "retryable": False,
                    "details": {},
                }
            },
        )
    return None


class _V2BotsRoute(APIRoute):
    """将 v2 Bot 领域异常与参数校验错误统一封装为标准 v2 错误信封。"""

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


def _resolve_registry(request: Request, provider: BotRegistryProvider | None) -> BotRegistry:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "bot_registry", None)
    if isinstance(direct, BotRegistry):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_reg = getattr(cp, "bot_registry", None)
    if isinstance(cp_reg, BotRegistry):
        return cp_reg
    raise Fault(503, "SERVICE_UNAVAILABLE", "BotRegistry is not configured on app.state.")


def _register_bot_crud_routes(router: APIRouter, bot_registry: BotRegistryProvider | None) -> None:
    @router.get("/bots", response_model=BotPage)
    async def list_bots(
        request: Request,
        include_archived: Annotated[bool, Query()] = False,
        include_paused: Annotated[bool, Query()] = True,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> BotPage:
        """游标分页列出 Bot 及只读 `runtime_summary`。"""
        return await _resolve_registry(request, bot_registry).list(
            include_archived=include_archived,
            include_paused=include_paused,
            cursor=cursor,
            limit=limit,
        )

    @router.post("/bots", response_model=BotView, status_code=201)
    async def create_bot(request: Request, payload: CreateBotInput) -> BotView:
        """创建新 Bot，初始化目录与 `SOUL.md` 并自动建立唯一 `Home Chat`。"""
        return await _resolve_registry(request, bot_registry).create(payload)

    @router.get("/bots/{bot_id}", response_model=BotDetailView)
    async def get_bot(request: Request, bot_id: str) -> BotDetailView:
        """读取 Bot 完整详情（含只读 `runtime_summary` 与轻量 `memory_stats`）。"""
        return await _resolve_registry(request, bot_registry).get_detail(bot_id)

    @router.patch("/bots/{bot_id}", response_model=BotView)
    async def update_bot(request: Request, bot_id: str, payload: UpdateBotInput) -> BotView:
        """按乐观锁 `expected_revision` 更新 Bot 配置态与可变唯一 `handle`。"""
        return await _resolve_registry(request, bot_registry).update(bot_id, payload)

    @router.delete("/bots/{bot_id}", response_model=DeleteBotResult)
    async def delete_bot(
        request: Request,
        bot_id: str,
        mode: Annotated[BotDeleteMode, Query()] = "archive",
        reassign_to_bot_id: Annotated[str | None, Query()] = None,
        allow_orphan_archive: Annotated[bool, Query()] = False,
        expected_revision: Annotated[int | None, Query(ge=1)] = None,
    ) -> DeleteBotResult:
        """按 D6 策略删除 Bot：默认软归档 `archive`，硬删必须显式移交或开启 `allow_orphan_archive=true`。"""
        return await _resolve_registry(request, bot_registry).delete(
            bot_id,
            mode=mode,
            reassign_to_bot_id=reassign_to_bot_id,
            allow_orphan_archive=allow_orphan_archive,
            expected_revision=expected_revision,
        )


def _register_bot_lifecycle_routes(router: APIRouter, bot_registry: BotRegistryProvider | None) -> None:
    @router.post("/bots/{bot_id}/pause", response_model=BotView)
    async def pause_bot(
        request: Request,
        bot_id: str,
        payload: Annotated[BotActionRequest | None, Body()] = None,
    ) -> BotView:
        """暂停 Bot 定时巡检与自动接活。"""
        expected = payload.expected_revision if payload is not None else None
        return await _resolve_registry(request, bot_registry).pause(bot_id, expected_revision=expected)

    @router.post("/bots/{bot_id}/resume", response_model=BotView)
    async def resume_bot(
        request: Request,
        bot_id: str,
        payload: Annotated[BotActionRequest | None, Body()] = None,
    ) -> BotView:
        """恢复已暂停 Bot 的自动巡检与接活。"""
        expected = payload.expected_revision if payload is not None else None
        return await _resolve_registry(request, bot_registry).resume(bot_id, expected_revision=expected)

    @router.post("/bots/{bot_id}/mute", response_model=BotView)
    async def mute_bot(
        request: Request,
        bot_id: str,
        payload: Annotated[BotActionRequest | None, Body()] = None,
    ) -> BotView:
        """静音 Bot 系统通知。"""
        expected = payload.expected_revision if payload is not None else None
        return await _resolve_registry(request, bot_registry).mute(bot_id, expected_revision=expected)

    @router.post("/bots/{bot_id}/unmute", response_model=BotView)
    async def unmute_bot(
        request: Request,
        bot_id: str,
        payload: Annotated[BotActionRequest | None, Body()] = None,
    ) -> BotView:
        """取消 Bot 系统通知静音。"""
        expected = payload.expected_revision if payload is not None else None
        return await _resolve_registry(request, bot_registry).unmute(bot_id, expected_revision=expected)


def _register_bot_project_routes(router: APIRouter, bot_registry: BotRegistryProvider | None) -> None:
    @router.get("/bots/{bot_id}/projects", response_model=BotProjectListResponse)
    async def list_bot_projects(request: Request, bot_id: str) -> BotProjectListResponse:
        """列举指定 Bot 获权访问的项目列表。"""
        items = await _resolve_registry(request, bot_registry).list_projects(bot_id)
        return BotProjectListResponse(items=items)

    @router.put("/bots/{bot_id}/projects/{project_id}", response_model=BotProjectGrant)
    async def grant_bot_project(
        request: Request,
        bot_id: str,
        project_id: str,
        payload: Annotated[BotProjectGrantRequest | None, Body()] = None,
    ) -> BotProjectGrant:
        """为 Bot 授予或更新对指定 Project 的访问角色。"""
        role: ProjectAccessRole = payload.access_role if payload is not None else "member"
        return await _resolve_registry(request, bot_registry).grant_project(bot_id, project_id, access_role=role)

    @router.delete("/bots/{bot_id}/projects/{project_id}", status_code=204)
    async def revoke_bot_project(request: Request, bot_id: str, project_id: str) -> Response:
        """撤销 Bot 对指定 Project 的访问权限。"""
        await _resolve_registry(request, bot_registry).revoke_project(bot_id, project_id)
        return Response(status_code=204)


def create_bots_router(
    bot_registry: BotRegistryProvider | None = None,
    *,
    prefix: str = "/v1",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可注入 `BotRegistry` 的 v2 Bots FastAPI 路由（供单测与装配层复用）。"""
    api_router = APIRouter(
        prefix=prefix,
        tags=["bots"],
        dependencies=list(dependencies) if dependencies is not None else [],
        route_class=_V2BotsRoute,
    )
    _register_bot_crud_routes(api_router, bot_registry)
    _register_bot_lifecycle_routes(api_router, bot_registry)
    _register_bot_project_routes(api_router, bot_registry)
    return api_router


router = create_bots_router(prefix="", dependencies=[Depends(require_auth)])

__all__ = [
    "BotActionRequest",
    "BotProjectGrantRequest",
    "BotProjectListResponse",
    "BotRegistryProvider",
    "create_bots_router",
    "router",
]
