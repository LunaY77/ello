# pyright: strict
"""Ello v2 可插拔连接器控制面 FastAPI 路由（`/v1/connectors/*`，零特定平台硬编码）。"""

from __future__ import annotations

from collections.abc import Callable, Coroutine, Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Depends, FastAPI, Path, Query, Request, Response
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field

from ello.core.errors import DomainError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.services.connectors import (
    AdapterProbeResult,
    BotAclEntryView,
    ConnectorManager,
    ConnectorView,
    CreateConnectorInput,
    UpdateConnectorInput,
    WhitelistMemberInput,
    WhitelistMemberView,
)
from ello_agent.errors import ElloError

from ..deps import require_auth
from ..errors import Fault

type ConnectorManagerProvider = ConnectorManager | Callable[[], ConnectorManager]

_READ_ONLY_METHODS: frozenset[str] = frozenset({"GET", "HEAD", "OPTIONS"})


class ConnectorListResponse(BaseModel):
    """连接器游标分页列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[ConnectorView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class WhitelistListResponse(BaseModel):
    """连接器白名单成员列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[WhitelistMemberView, ...]


class BotAclGrantRequest(BaseModel):
    """为连接器授予指定 Bot 路由访问权限的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str = Field(min_length=1, max_length=64)


class BotAclListResponse(BaseModel):
    """连接器已授权 Bot 列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[BotAclEntryView, ...]


def _v2_json_response(status_code: int, content: dict[str, Any]) -> JSONResponse:
    return JSONResponse(status_code=status_code, content=content, media_type="application/json; charset=utf-8")


def _validation_error_response(exc: RequestValidationError) -> JSONResponse:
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


def _translate_exception(exc: Exception) -> JSONResponse | None:
    if isinstance(exc, DomainError):
        return _v2_json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, RequestValidationError):
        return _validation_error_response(exc)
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


def _is_draining_request(request: Request) -> bool:
    if request.method in _READ_ONLY_METHODS:
        return False
    state_lifespan = getattr(request.app.state, "lifespan", None)
    if isinstance(state_lifespan, LifespanCoordinator) and state_lifespan.is_draining:
        return True
    manager = getattr(request.app.state, "connector_manager", None)
    if isinstance(manager, ConnectorManager) and manager.lifespan is not None and manager.lifespan.is_draining:
        return True
    shell = getattr(request.app.state, "shell", None)
    shell_lifespan = getattr(shell, "lifespan", None)
    return isinstance(shell_lifespan, LifespanCoordinator) and shell_lifespan.is_draining


class _V2ConnectorsRoute(APIRoute):
    """统一执行停机排水 503 检查、领域错误信封映射与 422 `jsonable_encoder` 序列化。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        original = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            if _is_draining_request(request):
                err = ServerDrainingError()
                logger.warning("HTTP {} {} -> 503 SERVER_DRAINING", request.method, request.url.path)
                return _v2_json_response(err.http_status, err.to_envelope())
            try:
                return await original(request)
            except Exception as exc:
                translated = _translate_exception(exc)
                if translated is not None:
                    logger.warning("HTTP {} {} -> {}", request.method, request.url.path, translated.status_code)
                    return translated
                raise

        return _wrapped


def register_connectors_exception_handlers(app: FastAPI) -> None:
    """在 FastAPI 应用上注册连接器领域错误与 422 参数校验统一错误处理器。"""

    async def _on_domain_error(request: Request, exc: Exception) -> JSONResponse:
        translated = _translate_exception(exc)
        if translated is not None:
            return translated
        raise exc

    async def _on_validation_error(request: Request, exc: Exception) -> JSONResponse:
        if isinstance(exc, RequestValidationError):
            return _validation_error_response(exc)
        raise exc

    app.add_exception_handler(DomainError, _on_domain_error)
    app.add_exception_handler(RequestValidationError, _on_validation_error)


def get_connector_manager(request: Request) -> ConnectorManager:
    """从 FastAPI 应用状态获取 `ConnectorManager` 实例（支持 `app.state` 或 `shell` 挂载）。"""
    direct = getattr(request.app.state, "connector_manager", None)
    if isinstance(direct, ConnectorManager):
        return direct
    shell = getattr(request.app.state, "shell", None)
    nested = getattr(shell, "connector_manager", None)
    if isinstance(nested, ConnectorManager):
        return nested
    raise Fault(503, "A0001", "ConnectorManager is not configured on app.state")


def _resolve_manager(request: Request, provider: ConnectorManagerProvider | None) -> ConnectorManager:
    if provider is None:
        return get_connector_manager(request)
    return provider() if callable(provider) else provider


def _check_manager_draining(request: Request, manager: ConnectorManager) -> None:
    if request.method not in _READ_ONLY_METHODS and manager.lifespan is not None and manager.lifespan.is_draining:
        raise ServerDrainingError()


def _paginate_connectors(
    items: list[ConnectorView],
    *,
    cursor: str | None,
    limit: int,
) -> ConnectorListResponse:
    start_idx = 0
    if cursor is not None:
        matched = next((idx + 1 for idx, item in enumerate(items) if item.id == cursor), None)
        if matched is not None:
            start_idx = matched
    sliced = items[start_idx : start_idx + limit + 1]
    has_more = len(sliced) > limit
    page_items = sliced[:limit]
    next_cursor = page_items[-1].id if has_more and page_items else None
    return ConnectorListResponse(items=tuple(page_items), next_cursor=next_cursor, has_more=has_more)


def _register_crud_routes(router: APIRouter, provider: ConnectorManagerProvider | None) -> None:
    @router.get("", response_model=ConnectorListResponse)
    async def list_connectors(
        request: Request,
        kind: Annotated[str | None, Query()] = None,
        enabled_only: Annotated[bool, Query()] = False,
        cursor: Annotated[str | None, Query()] = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> ConnectorListResponse:
        """分页列举可插拔连接器安全视图（绝不回显明文凭据）。"""
        manager = _resolve_manager(request, provider)
        items = await manager.list_connectors(kind=kind, enabled_only=enabled_only)
        return _paginate_connectors(items, cursor=cursor, limit=limit)

    @router.post("", response_model=ConnectorView, status_code=201)
    async def create_connector(request: Request, payload: CreateConnectorInput) -> ConnectorView:
        """创建可插拔连接器并写入 Secret-Ref 凭据句柄。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.create_connector(payload)

    @router.get("/{cid}", response_model=ConnectorView)
    async def get_connector(request: Request, cid: Annotated[str, Path(min_length=1)]) -> ConnectorView:
        """查询单个连接器的配置摘要、连接态与凭据来源（无明文）。"""
        manager = _resolve_manager(request, provider)
        return await manager.get_connector(cid)

    @router.patch("/{cid}", response_model=ConnectorView)
    async def update_connector(
        request: Request,
        cid: Annotated[str, Path(min_length=1)],
        payload: UpdateConnectorInput,
    ) -> ConnectorView:
        """按乐观锁 `expected_revision` 更新连接器配置与凭据句柄。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.update_connector(cid, payload)

    @router.delete("/{cid}", status_code=204)
    async def delete_connector(request: Request, cid: Annotated[str, Path(min_length=1)]) -> Response:
        """热停并删除连接器及其密钥引用。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        await manager.delete_connector(cid)
        return Response(status_code=204)


def _register_lifecycle_routes(router: APIRouter, provider: ConnectorManagerProvider | None) -> None:
    @router.post("/{cid}/start", response_model=ConnectorView)
    async def start_connector(request: Request, cid: Annotated[str, Path(min_length=1)]) -> ConnectorView:
        """运行期热启动连接器适配器。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.start(cid)

    @router.post("/{cid}/stop", response_model=ConnectorView)
    async def stop_connector(request: Request, cid: Annotated[str, Path(min_length=1)]) -> ConnectorView:
        """运行期热停止连接器适配器并释放资源。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.stop(cid)

    @router.post("/{cid}/reconnect", response_model=ConnectorView)
    async def reconnect_connector(request: Request, cid: Annotated[str, Path(min_length=1)]) -> ConnectorView:
        """运行期原子热重连连接器适配器。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.reconnect(cid)

    @router.post("/{cid}/probe", response_model=AdapterProbeResult)
    async def probe_connector(request: Request, cid: Annotated[str, Path(min_length=1)]) -> AdapterProbeResult:
        """执行非破坏性凭据与连通性自检。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.probe(cid)


def _register_access_control_routes(router: APIRouter, provider: ConnectorManagerProvider | None) -> None:
    @router.get("/{cid}/whitelist", response_model=WhitelistListResponse)
    async def list_whitelist(request: Request, cid: Annotated[str, Path(min_length=1)]) -> WhitelistListResponse:
        """列举指定连接器的全部白名单成员。"""
        manager = _resolve_manager(request, provider)
        items = await manager.list_whitelist(cid)
        return WhitelistListResponse(items=tuple(items))

    @router.post("/{cid}/whitelist", response_model=WhitelistMemberView, status_code=201)
    async def upsert_whitelist_member(
        request: Request,
        cid: Annotated[str, Path(min_length=1)],
        payload: WhitelistMemberInput,
    ) -> WhitelistMemberView:
        """新增或更新连接器白名单成员（受个人订阅制 CLI 合规门禁保护）。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.upsert_whitelist_member(cid, payload)

    @router.delete("/{cid}/whitelist/{peer_id}", status_code=204)
    async def remove_whitelist_member(
        request: Request,
        cid: Annotated[str, Path(min_length=1)],
        peer_id: Annotated[str, Path(min_length=1)],
    ) -> Response:
        """从连接器白名单中移除指定联系人。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        await manager.remove_whitelist_member(cid, peer_id)
        return Response(status_code=204)

    @router.get("/{cid}/bot-acl", response_model=BotAclListResponse)
    async def list_bot_acl(request: Request, cid: Annotated[str, Path(min_length=1)]) -> BotAclListResponse:
        """列举指定连接器允许路由访问的 Bot 列表。"""
        manager = _resolve_manager(request, provider)
        items = await manager.list_bot_acl(cid)
        return BotAclListResponse(items=tuple(items))

    @router.post("/{cid}/bot-acl", response_model=BotAclEntryView, status_code=201)
    async def grant_bot_acl_post(
        request: Request,
        cid: Annotated[str, Path(min_length=1)],
        payload: BotAclGrantRequest,
    ) -> BotAclEntryView:
        """为连接器授予指定 Bot 的路由访问权限。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.grant_bot_acl(cid, payload.bot_id)

    @router.put("/{cid}/bot-acl/{bot_id}", response_model=BotAclEntryView)
    async def grant_bot_acl_put(
        request: Request,
        cid: Annotated[str, Path(min_length=1)],
        bot_id: Annotated[str, Path(min_length=1)],
    ) -> BotAclEntryView:
        """幂等授予连接器访问指定 Bot 的路由权限。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        return await manager.grant_bot_acl(cid, bot_id)

    @router.delete("/{cid}/bot-acl/{bot_id}", status_code=204)
    async def revoke_bot_acl(
        request: Request,
        cid: Annotated[str, Path(min_length=1)],
        bot_id: Annotated[str, Path(min_length=1)],
    ) -> Response:
        """撤销连接器对指定 Bot 的路由访问权限。"""
        manager = _resolve_manager(request, provider)
        _check_manager_draining(request, manager)
        await manager.revoke_bot_acl(cid, bot_id)
        return Response(status_code=204)


def create_connectors_router(
    manager: ConnectorManagerProvider | None = None,
    *,
    prefix: str = "/connectors",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可插拔连接器控制面 FastAPI 路由器（支持显式注入或从 `app.state` 解析）。"""
    api_router = APIRouter(
        prefix=prefix,
        tags=["connectors"],
        dependencies=list(dependencies) if dependencies is not None else [],
        route_class=_V2ConnectorsRoute,
    )
    _register_crud_routes(api_router, manager)
    _register_lifecycle_routes(api_router, manager)
    _register_access_control_routes(api_router, manager)
    return api_router


router = create_connectors_router(dependencies=[Depends(require_auth)])

__all__ = [
    "BotAclGrantRequest",
    "BotAclListResponse",
    "ConnectorListResponse",
    "ConnectorManagerProvider",
    "WhitelistListResponse",
    "create_connectors_router",
    "get_connector_manager",
    "register_connectors_exception_handlers",
    "router",
]
