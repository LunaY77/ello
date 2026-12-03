# pyright: strict
"""Ello v2 Browser 与 Desktop HostBridge FastAPI 路由（`WS /v1/hosts/bridge` + `/v1/browser/*`）。"""

from __future__ import annotations

from collections.abc import Callable, Coroutine, Sequence
from typing import Annotated, Any, Literal, cast

from fastapi import APIRouter, Depends, Path, Query, Request, Response, WebSocket, status
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.core.errors import DomainError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.models.enums import (
    BotPermissionMode,
    BrowserHostKind,
    BrowserProfileScope,
    SessionPermissionMode,
)
from ello.services.browser import (
    BrowserActionKind,
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserExecutionContext,
    BrowserProfileView,
    BrowserService,
    BrowserServiceError,
    BrowserSnapshotResult,
    BrowserTabView,
    CursorPosition,
    reject_browser_page_id,
)
from ello.services.host_bridge import DesktopHostInfo, HostBridge
from ello.services.permissions import PermissionPolicy
from ello.services.realtime.session_bus import HarnessId
from ello.services.realtime.ws import (
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_NORMAL,
    TokenVerifier,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketDrainingError,
)
from ello_agent.errors import ElloError
from ello_agent.secrets import SecretRef

from ..deps import require_auth
from ..errors import Fault

# ==================== 1. Request / Response Schema（严格 extra="forbid" + A2 守卫） ====================


class CreateBrowserProfileRequest(BaseModel):
    """创建浏览器隔离 Profile 的请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1, max_length=128)
    scope_kind: BrowserProfileScope = "global"
    owner_id: str | None = None
    partition_key: str | None = Field(default=None, min_length=1)
    profile_id: str | None = Field(default=None, min_length=1)


class BrowserProfileListResponse(BaseModel):
    """浏览器 Profile 列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[BrowserProfileView]


class CreateBrowserTabRequest(BaseModel):
    """创建浏览器标签页的请求体（强制 `browser_tab_id`、拒绝 `browser_page_id`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    profile_id: str = Field(min_length=1)
    session_id: str | None = None
    project_id: str | None = None
    url: str = Field(default="about:blank", min_length=1)
    title: str = ""
    is_pinned: bool = False
    opened_by: str = Field(default="user", min_length=1)
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class PatchBrowserTabRequest(BaseModel):
    """更新浏览器标签页元数据的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    url: str | None = Field(default=None, min_length=1)
    title: str | None = None
    host_kind: BrowserHostKind | None = None
    is_pinned: bool | None = None

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)


class BrowserTabListResponse(BaseModel):
    """浏览器标签页列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[BrowserTabView]


class TabActionHttpRequest(BaseModel):
    """执行单步浏览器动作的 HTTP 入参（支持权限上下文与 `SecretRef`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    action: BrowserActionKind
    url: str | None = None
    selector: str | None = None
    ref: str | None = None
    value: str | None = None
    secret_ref: SecretRef | None = None
    key: str | None = None
    expect_url: str | None = None
    delta: bool = True
    interactive_only: bool = True
    compact: bool = True
    timeout_ms: int = Field(default=15_000, ge=100, le=120_000)
    cursor: CursorPosition | None = None
    extra_args: dict[str, JsonValue] = Field(default_factory=dict)
    bot_id: str = Field(default="bot_system", min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    session_permission_mode: SessionPermissionMode = "accept_edits"
    bot_permission_mode: BotPermissionMode = "inherit"
    allow_full_access: bool = False
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None
    harness: HarnessId = "native"
    actor: str = Field(default="user", min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    def to_domain(self) -> tuple[BrowserActionRequest, BrowserExecutionContext]:
        """转换为领域 `BrowserActionRequest` 与 `BrowserExecutionContext`。"""
        req = BrowserActionRequest(
            action=self.action,
            url=self.url,
            selector=self.selector,
            ref=self.ref,
            value=self.value,
            secret_ref=self.secret_ref,
            key=self.key,
            expect_url=self.expect_url,
            delta=self.delta,
            interactive_only=self.interactive_only,
            compact=self.compact,
            timeout_ms=self.timeout_ms,
            cursor=self.cursor,
            extra_args=self.extra_args,
        )
        ctx = BrowserExecutionContext(
            bot_id=self.bot_id,
            session_id=self.session_id,
            run_id=self.run_id,
            session_permission_mode=self.session_permission_mode,
            bot_permission_mode=self.bot_permission_mode,
            permission_policy=PermissionPolicy(allow_full_access=self.allow_full_access),
            computer_target=self.computer_target,
            is_background_workflow=self.is_background_workflow,
            preferred_host_id=self.preferred_host_id,
            harness=self.harness,
            actor=self.actor,
        )
        return req, ctx


class TabBatchHttpRequest(BaseModel):
    """执行 `browser_batch` 多步合批动作的 HTTP 入参。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    steps: tuple[BrowserActionRequest, ...] = Field(min_length=1, max_length=50)
    bail: bool = True
    expect_url: str | None = None
    bot_id: str = Field(default="bot_system", min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    session_permission_mode: SessionPermissionMode = "accept_edits"
    bot_permission_mode: BotPermissionMode = "inherit"
    allow_full_access: bool = False
    computer_target: str | None = None
    is_background_workflow: bool = False
    preferred_host_id: str | None = None
    harness: HarnessId = "native"
    actor: str = Field(default="user", min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return reject_browser_page_id(data)

    def to_domain(self) -> tuple[BrowserBatchRequest, BrowserExecutionContext]:
        """转换为领域 `BrowserBatchRequest` 与 `BrowserExecutionContext`。"""
        req = BrowserBatchRequest(steps=self.steps, bail=self.bail, expect_url=self.expect_url)
        ctx = BrowserExecutionContext(
            bot_id=self.bot_id,
            session_id=self.session_id,
            run_id=self.run_id,
            session_permission_mode=self.session_permission_mode,
            bot_permission_mode=self.bot_permission_mode,
            permission_policy=PermissionPolicy(allow_full_access=self.allow_full_access),
            computer_target=self.computer_target,
            is_background_workflow=self.is_background_workflow,
            preferred_host_id=self.preferred_host_id,
            harness=self.harness,
            actor=self.actor,
        )
        return req, ctx


class HandoffResumeRequest(BaseModel):
    """人工完成接管后恢复标签页的请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    action: Literal["completed", "cancel"] = "completed"
    note: str | None = None
    expected_args_hash: str | None = Field(default=None, min_length=1)
    decided_via: str = Field(default="app", min_length=1)


class HandoffResumeResponse(BaseModel):
    """人工接管恢复后的响应体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tab: BrowserTabView
    resolved_inbox_item_id: str | None = None


class HostListResponse(BaseModel):
    """在线桌面宿主列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[DesktopHostInfo]


# ==================== 2. 统一错误信封转换与排水门禁 ====================


def _json_response(status_code: int, content: dict[str, Any]) -> JSONResponse:
    return JSONResponse(status_code=status_code, content=content, media_type="application/json; charset=utf-8")


def _translate_exception(exc: Exception) -> JSONResponse | None:
    if isinstance(exc, DomainError):
        return _json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, BrowserServiceError):
        return _json_response(exc.http_status, exc.to_envelope())
    if isinstance(exc, RequestValidationError):
        encoded_errors = jsonable_encoder(exc.errors(), custom_encoder={BaseException: str})
        return _json_response(
            status.HTTP_422_UNPROCESSABLE_CONTENT,
            {
                "error": {
                    "code": "VALIDATION_ERROR",
                    "message": "Invalid browser request payload or query parameters.",
                    "retryable": False,
                    "details": {"errors": encoded_errors},
                }
            },
        )
    if isinstance(exc, Fault):
        return _json_response(
            exc.status_code,
            {
                "error": {
                    "code": exc.code,
                    "message": str(exc.detail),
                    "retryable": False,
                    "details": exc.details,
                }
            },
        )
    if isinstance(exc, ValueError):
        return _json_response(
            status.HTTP_422_UNPROCESSABLE_CONTENT,
            {
                "error": {
                    "code": "VALIDATION_ERROR",
                    "message": str(exc),
                    "retryable": False,
                    "details": {},
                }
            },
        )
    if isinstance(exc, ElloError):
        return _json_response(
            status.HTTP_400_BAD_REQUEST,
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


class _V2BrowserRoute(APIRoute):
    """将浏览器领域异常、`DomainError` 与 `RequestValidationError`（经 `jsonable_encoder`）转为 v2 信封。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        original = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            lifespan = getattr(request.app.state, "lifespan", None)
            if isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining:
                return _json_response(
                    status.HTTP_503_SERVICE_UNAVAILABLE,
                    ServerDrainingError().to_envelope(),
                )
            try:
                return await original(request)
            except Exception as exc:
                translated = _translate_exception(exc)
                if translated is not None:
                    return translated
                raise

        return _wrapped


def require_not_draining(request: Request) -> None:
    """校验 `LifespanCoordinator.is_draining`；服务进入停机排水态时拒绝新请求并返回 503。"""
    lifespan = getattr(request.app.state, "lifespan", None)
    if isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining:
        raise ServerDrainingError()


def get_browser_service(request: Request) -> BrowserService:
    """从 `app.state.browser_service` 获取 `BrowserService` 实例。"""
    service = getattr(request.app.state, "browser_service", None)
    if not isinstance(service, BrowserService):
        raise Fault(503, "BROWSER_NOT_CONFIGURED", "BrowserService is not configured on app.state.")
    return service


def get_host_bridge(request: Request) -> HostBridge:
    """从 `app.state.host_bridge` 获取 `HostBridge` 实例。"""
    bridge = getattr(request.app.state, "host_bridge", None)
    if not isinstance(bridge, HostBridge):
        raise Fault(503, "HOST_BRIDGE_NOT_CONFIGURED", "HostBridge is not configured on app.state.")
    return bridge


class _StarletteWebSocketAdapter:
    """将 FastAPI/Starlette `WebSocket` 适配为 Wave 0 `WebSocketTransport` 协议。"""

    def __init__(self, websocket: WebSocket) -> None:
        self._ws = websocket

    async def accept(self, subprotocol: str | None = None) -> None:
        await self._ws.accept(subprotocol=subprotocol)

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str | None = None) -> None:
        await self._ws.close(code=code, reason=reason or "")

    async def send_text(self, data: str) -> None:
        await self._ws.send_text(data)

    async def send_bytes(self, data: bytes) -> None:
        await self._ws.send_bytes(data)

    async def receive_text(self) -> str:
        return await self._ws.receive_text()

    async def receive_bytes(self) -> bytes:
        return await self._ws.receive_bytes()


# ==================== 3. 路由处理器 ====================


async def _list_hosts(bridge: Annotated[HostBridge, Depends(get_host_bridge)]) -> HostListResponse:
    return HostListResponse(items=bridge.registry.list_hosts(only_alive=True))


async def _list_profiles(
    service: Annotated[BrowserService, Depends(get_browser_service)],
    scope_kind: Annotated[BrowserProfileScope | None, Query()] = None,
) -> BrowserProfileListResponse:
    items = await service.list_profiles(scope_kind=scope_kind)
    return BrowserProfileListResponse(items=items)


async def _create_profile(
    body: CreateBrowserProfileRequest,
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserProfileView:
    return await service.create_profile(
        name=body.name,
        scope_kind=body.scope_kind,
        owner_id=body.owner_id,
        partition_key=body.partition_key,
        profile_id=body.profile_id,
    )


async def _get_profile(
    profile_id: Annotated[str, Path(min_length=1)],
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserProfileView:
    return await service.get_profile(profile_id)


async def _delete_profile(
    profile_id: Annotated[str, Path(min_length=1)],
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> Response:
    await service.delete_profile(profile_id)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


async def _list_tabs(
    service: Annotated[BrowserService, Depends(get_browser_service)],
    session_id: Annotated[str | None, Query()] = None,
    project_id: Annotated[str | None, Query()] = None,
) -> BrowserTabListResponse:
    items = await service.list_tabs(session_id=session_id, project_id=project_id)
    return BrowserTabListResponse(items=items)


async def _create_tab(
    body: CreateBrowserTabRequest,
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserTabView:
    return await service.create_tab(
        profile_id=body.profile_id,
        session_id=body.session_id,
        project_id=body.project_id,
        url=body.url,
        title=body.title,
        is_pinned=body.is_pinned,
        opened_by=body.opened_by,
        computer_target=body.computer_target,
        is_background_workflow=body.is_background_workflow,
        preferred_host_id=body.preferred_host_id,
    )


async def _get_tab(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserTabView:
    return await service.get_tab(browser_tab_id)


async def _patch_tab(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: PatchBrowserTabRequest,
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserTabView:
    return await service.update_tab(
        browser_tab_id,
        url=body.url,
        title=body.title,
        host_kind=body.host_kind,
        is_pinned=body.is_pinned,
    )


async def _delete_tab(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: Annotated[BrowserService, Depends(get_browser_service)],
    actor: Annotated[str, Query(min_length=1)] = "user",
    force: Annotated[bool, Query()] = False,
) -> Response:
    await service.close_tab(browser_tab_id, actor=actor, force=force)
    return Response(status_code=status.HTTP_204_NO_CONTENT)


async def _execute_tab_action(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: TabActionHttpRequest,
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserActionResult:
    req, ctx = body.to_domain()
    return await service.execute_action(browser_tab_id, req, ctx=ctx)


async def _execute_tab_batch(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: TabBatchHttpRequest,
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> BrowserBatchResult:
    req, ctx = body.to_domain()
    return await service.execute_batch(browser_tab_id, req, ctx=ctx)


async def _get_tab_snapshot(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    service: Annotated[BrowserService, Depends(get_browser_service)],
    delta: Annotated[bool, Query()] = True,
    interactive_only: Annotated[bool, Query()] = True,
    compact: Annotated[bool, Query()] = True,
    selector: Annotated[str | None, Query()] = None,
    bot_id: Annotated[str, Query(min_length=1)] = "bot_system",
    session_id: Annotated[str | None, Query()] = None,
    session_permission_mode: Annotated[SessionPermissionMode, Query()] = "accept_edits",
    computer_target: Annotated[str | None, Query()] = None,
) -> BrowserSnapshotResult:
    ctx = BrowserExecutionContext(
        bot_id=bot_id,
        session_id=session_id,
        session_permission_mode=session_permission_mode,
        computer_target=computer_target,
    )
    return await service.capture_snapshot(
        browser_tab_id,
        delta=delta,
        interactive_only=interactive_only,
        compact=compact,
        selector=selector,
        ctx=ctx,
    )


async def _resume_tab_handoff(
    browser_tab_id: Annotated[str, Path(min_length=1)],
    body: HandoffResumeRequest,
    service: Annotated[BrowserService, Depends(get_browser_service)],
) -> HandoffResumeResponse:
    tab, resolved_id = await service.resume_handoff(
        browser_tab_id,
        action=body.action,
        note=body.note,
        expected_args_hash=body.expected_args_hash,
        decided_via=body.decided_via,
    )
    return HandoffResumeResponse(tab=tab, resolved_inbox_item_id=resolved_id)


async def _ws_host_bridge_endpoint(websocket: WebSocket) -> None:
    """`WS /v1/hosts/bridge` 双向 JSON-RPC 2.0 桌面宿主桥接入口（常时鉴权 + 停机排水保护）。"""
    lifespan = getattr(websocket.app.state, "lifespan", None)
    if isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining:
        await websocket.close(code=WS_CLOSE_GOING_AWAY, reason="Server draining")
        return

    bridge = getattr(websocket.app.state, "host_bridge", None)
    if not isinstance(bridge, HostBridge):
        await websocket.close(code=WS_CLOSE_GOING_AWAY, reason="HostBridge not configured")
        return

    raw_token = getattr(websocket.app.state, "token", None)
    expected_token: str | bytes | None = raw_token if isinstance(raw_token, (str, bytes)) else None
    raw_verifier = getattr(websocket.app.state, "ws_token_verifier", None)
    verifier = cast(TokenVerifier | None, raw_verifier if callable(raw_verifier) else None)
    enable_heartbeat = bool(getattr(websocket.app.state, "ws_enable_heartbeat", True))

    adapter = _StarletteWebSocketAdapter(websocket)
    try:
        await bridge.serve_connection(
            adapter,
            headers=dict(websocket.headers.items()),
            query_params=dict(websocket.query_params.items()),
            expected_token=expected_token,
            verifier=verifier,
            enable_heartbeat=enable_heartbeat,
        )
    except (WebSocketAuthError, WebSocketDrainingError, WebSocketCapacityError) as exc:
        logger.debug("HostBridge WebSocket 握手被拒绝: {}", exc.message)


# ==================== 4. 路由工厂与默认受保护 Router ====================


def create_browser_router(
    *,
    prefix: str = "",
    dependencies: Sequence[Any] = (),
) -> APIRouter:
    """构造挂载 `WS /hosts/bridge`、`/browser/profiles` 与 `/browser/tabs` 的 FastAPI 路由器。"""
    outer = APIRouter(prefix=prefix, tags=["browser"])

    # HTTP 路由统一绑定鉴权依赖、停机排水门禁与 v2 错误信封转换器
    http_router = APIRouter(
        tags=["browser"],
        dependencies=[*dependencies, Depends(require_not_draining)],
        route_class=_V2BrowserRoute,
    )
    http_router.add_api_route("/hosts", _list_hosts, methods=["GET"], response_model=HostListResponse)

    # Profile CRUD
    http_router.add_api_route(
        "/browser/profiles",
        _list_profiles,
        methods=["GET"],
        response_model=BrowserProfileListResponse,
    )
    http_router.add_api_route(
        "/browser/profiles",
        _create_profile,
        methods=["POST"],
        response_model=BrowserProfileView,
        status_code=status.HTTP_201_CREATED,
    )
    http_router.add_api_route(
        "/browser/profiles/{profile_id}",
        _get_profile,
        methods=["GET"],
        response_model=BrowserProfileView,
    )
    http_router.add_api_route(
        "/browser/profiles/{profile_id}",
        _delete_profile,
        methods=["DELETE"],
        status_code=status.HTTP_204_NO_CONTENT,
    )

    # Tab CRUD + Action + Batch + Snapshot(--delta) + Handoff Resume
    http_router.add_api_route(
        "/browser/tabs",
        _list_tabs,
        methods=["GET"],
        response_model=BrowserTabListResponse,
    )
    http_router.add_api_route(
        "/browser/tabs",
        _create_tab,
        methods=["POST"],
        response_model=BrowserTabView,
        status_code=status.HTTP_201_CREATED,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}",
        _get_tab,
        methods=["GET"],
        response_model=BrowserTabView,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}",
        _patch_tab,
        methods=["PATCH"],
        response_model=BrowserTabView,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}",
        _delete_tab,
        methods=["DELETE"],
        status_code=status.HTTP_204_NO_CONTENT,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}/action",
        _execute_tab_action,
        methods=["POST"],
        response_model=BrowserActionResult,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}/batch",
        _execute_tab_batch,
        methods=["POST"],
        response_model=BrowserBatchResult,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}/snapshot",
        _get_tab_snapshot,
        methods=["GET"],
        response_model=BrowserSnapshotResult,
    )
    http_router.add_api_route(
        "/browser/tabs/{browser_tab_id}/handoff/resume",
        _resume_tab_handoff,
        methods=["POST"],
        response_model=HandoffResumeResponse,
    )

    outer.include_router(http_router)
    # WebSocket 端点内部执行常时 Bearer/ticket 鉴权与 is_draining 门禁（避免 HTTPBearer 与 WebSocket scope 冲突）
    outer.add_api_websocket_route("/hosts/bridge", _ws_host_bridge_endpoint)
    return outer


router = create_browser_router(dependencies=[Depends(require_auth)])

__all__ = [
    "BrowserProfileListResponse",
    "BrowserTabListResponse",
    "CreateBrowserProfileRequest",
    "CreateBrowserTabRequest",
    "HandoffResumeRequest",
    "HandoffResumeResponse",
    "HostListResponse",
    "PatchBrowserTabRequest",
    "TabActionHttpRequest",
    "TabBatchHttpRequest",
    "create_browser_router",
    "get_browser_service",
    "get_host_bridge",
    "require_not_draining",
    "router",
]
