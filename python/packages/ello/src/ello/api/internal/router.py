# pyright: strict
"""Internal Agent Bridge FastAPI 路由、单 Run 鉴权依赖、可插拔子路由挂载点与本地回环/UDS 服务宿主。

所有端口（`InternalMemoryPort` / `AskInboxPort` / `SlotReleaser` / `InternalBrowserPort`）均通过
Protocol 显式注入，零反向依赖 `ello.services.runs.scheduler`。
"""

from __future__ import annotations

import asyncio
import contextlib
import ipaddress
import os
import socket
from collections.abc import AsyncGenerator, Mapping, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from pathlib import Path
from typing import Annotated, Any, cast

import uvicorn
from fastapi import APIRouter, Body, Depends, FastAPI, Request, status
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from loguru import logger
from pydantic import JsonValue, ValidationError

from ello.core.errors import DomainError
from ello.middleware.trace_context import TraceContextMiddleware
from ello.observability.context import log_context_scope
from ello.services.browser.errors import BrowserServiceError
from ello.services.browser.models import BrowserBatchRequest, BrowserExecutionContext
from ello.services.permissions.models import PermissionPolicy
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output
from ello_agent.errors import ElloError

from .models import (
    InternalAskRequest,
    InternalAskResponse,
    InternalBrowserActionRequest,
    InternalBrowserActionRoute,
    InternalBrowserBatchRequest,
    InternalBrowserCloseRequest,
    InternalBrowserHandoffResumeRequest,
    InternalBrowserOpenRequest,
    InternalBrowserResponse,
    InternalBrowserSnapshotRequest,
    InternalBrowserTabsRequest,
    InternalErrorResponse,
    InternalMemoryReadRequest,
    InternalMemoryReadResponse,
    InternalMemorySearchRequest,
    InternalMemorySearchResponse,
    InternalMemoryWriteRequest,
    InternalMemoryWriteResponse,
)
from .ports import (
    AskInboxPort,
    InternalBrowserPort,
    InternalMailboxPort,
    InternalMemoryPort,
    InternalSwarmPort,
    SlotReleaser,
)
from .tokens import RunTokenRegistry, RunTokenScope

INTERNAL_API_PREFIX = "/internal/v1"


class InternalBridgeHttpError(Exception):
    """内部桥接路由内部使用的结构化 HTTP 异常。"""

    def __init__(
        self,
        status_code: int,
        error_code: str,
        message: str,
        *,
        retryable: bool = False,
        details: Mapping[str, JsonValue] | None = None,
    ) -> None:
        super().__init__(message)
        self.status_code = status_code
        self.error_code = error_code
        self.message = message
        self.retryable = retryable
        self.details: dict[str, JsonValue] = dict(details) if details is not None else {}

    def to_response(self) -> JSONResponse:
        """序列化为统一 `InternalErrorResponse` JSON 响应。"""
        body = InternalErrorResponse(
            error_code=self.error_code,
            message=self.message,
            retryable=self.retryable,
            details=self.details,
        )
        return JSONResponse(
            status_code=self.status_code,
            content=body.model_dump(mode="json"),
            media_type="application/json; charset=utf-8",
        )


def _default_redactor() -> SecretRedactor:
    return SecretRedactor()


@dataclass
class InternalBridgeDependencies:
    """Internal Agent Bridge 的显式依赖注入容器。"""

    token_registry: RunTokenRegistry
    memory_port: InternalMemoryPort | None = None
    ask_port: AskInboxPort | None = None
    slot_releaser: SlotReleaser | None = None
    browser_port: InternalBrowserPort | None = None
    swarm_port: InternalSwarmPort | None = None
    mailbox_port: InternalMailboxPort | None = None
    redactor: SecretRedactor = field(default_factory=_default_redactor)
    extra_routers: tuple[APIRouter, ...] = ()


def _json_error(
    status_code: int,
    error_code: str,
    message: str,
    *,
    retryable: bool = False,
    details: Mapping[str, JsonValue] | None = None,
) -> JSONResponse:
    return InternalBridgeHttpError(
        status_code,
        error_code,
        message,
        retryable=retryable,
        details=details,
    ).to_response()


def _translate_bridge_exception(exc: Exception) -> JSONResponse | None:
    if isinstance(exc, InternalBridgeHttpError):
        return exc.to_response()
    if isinstance(exc, DomainError):
        domain_code = getattr(exc, "error_code", None)
        resolved_code = domain_code if isinstance(domain_code, str) and domain_code else exc.code.value
        return _json_error(
            exc.http_status,
            resolved_code,
            exc.message,
            retryable=exc.retryable,
            details=exc.details,
        )
    if isinstance(exc, BrowserServiceError):
        return _json_error(
            exc.http_status,
            exc.error_code,
            exc.message,
            retryable=exc.retryable,
            details=exc.details,
        )
    if isinstance(exc, (RequestValidationError, ValidationError)):
        raw_errors = exc.errors()
        encoded = cast(JsonValue, jsonable_encoder(raw_errors, custom_encoder={BaseException: str}))
        return _json_error(
            status.HTTP_422_UNPROCESSABLE_CONTENT,
            "VALIDATION_ERROR",
            "Invalid internal bridge request payload.",
            details={"errors": encoded},
        )
    if isinstance(exc, ValueError):
        return _json_error(
            status.HTTP_422_UNPROCESSABLE_CONTENT,
            "VALIDATION_ERROR",
            str(exc),
        )
    if isinstance(exc, ElloError):
        return _json_error(
            status.HTTP_400_BAD_REQUEST,
            exc.code.value,
            exc.message,
        )
    return None


def _extract_bearer_token(header_value: str | None) -> str | None:
    if not header_value:
        return None
    parts = header_value.strip().split(None, 1)
    if len(parts) != 2 or parts[0].lower() != "bearer":
        return None
    token = parts[1].strip()
    return token or None


def get_internal_bridge_deps(request: Request) -> InternalBridgeDependencies:
    """从 `app.state.internal_bridge_deps` 获取内部桥接依赖容器。"""
    deps = getattr(request.app.state, "internal_bridge_deps", None)
    if not isinstance(deps, InternalBridgeDependencies):
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "INTERNAL_BRIDGE_NOT_CONFIGURED",
            "Internal bridge dependencies are not configured on app.state.",
        )
    return deps


async def require_run_scope(
    request: Request,
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> AsyncGenerator[RunTokenScope]:
    """校验单 Run `Bearer ELLO_RUN_TOKEN`，绑定 Loguru 运行上下文并返回已认证的 `RunTokenScope`。"""
    token = _extract_bearer_token(request.headers.get("authorization"))
    scope = deps.token_registry.verify(token)
    if scope is None:
        logger.warning("拒绝无效或已吊销的单 Run 桥接请求 path={}", request.url.path)
        raise InternalBridgeHttpError(
            status.HTTP_401_UNAUTHORIZED,
            "INVALID_RUN_TOKEN",
            "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.",
        )
    with log_context_scope(run_id=scope.run_id, session_id=scope.session_id, bot_id=scope.bot_id):
        yield scope


def _build_browser_context(
    scope: RunTokenScope,
    *,
    computer_target: str | None = None,
    is_background_workflow: bool = False,
    preferred_host_id: str | None = None,
) -> BrowserExecutionContext:
    return BrowserExecutionContext(
        bot_id=scope.bot_id,
        session_id=scope.session_id,
        run_id=scope.run_id,
        session_permission_mode=scope.permission_mode,
        permission_policy=PermissionPolicy(allow_full_access=scope.allow_full_access),
        computer_target=computer_target,
        is_background_workflow=is_background_workflow,
        preferred_host_id=preferred_host_id,
        harness=scope.harness,
        actor=f"bot:{scope.bot_id}",
    )


async def _handle_memory_search(
    body: InternalMemorySearchRequest,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMemorySearchResponse:
    if deps.memory_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MEMORY_PORT_UNAVAILABLE",
            "Memory backend port is not configured.",
        )
    rows = await deps.memory_port.search(
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        query=body.query,
        limit=body.limit,
        scope=body.scope,
    )
    raw_items: list[JsonValue] = [dict(row) for row in rows]
    safe_items = redact_tool_output("memory_search", raw_items, redactor=deps.redactor)
    items_list = cast(list[dict[str, JsonValue]], safe_items)
    logger.debug(
        "internal memory search run_id={} bot_id={} scope={} count={}",
        scope.run_id,
        scope.bot_id,
        body.scope,
        len(items_list),
    )
    return InternalMemorySearchResponse(scope=body.scope, items=items_list)


async def _handle_memory_read(
    body: InternalMemoryReadRequest,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMemoryReadResponse:
    if deps.memory_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MEMORY_PORT_UNAVAILABLE",
            "Memory backend port is not configured.",
        )
    entry = await deps.memory_port.read(
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        topic=body.topic,
        scope=body.scope,
    )
    safe_dict = redact_tool_output("memory_read", dict(entry), redactor=deps.redactor)
    logger.debug(
        "internal memory read run_id={} bot_id={} scope={} topic={}",
        scope.run_id,
        scope.bot_id,
        body.scope,
        body.topic,
    )
    return InternalMemoryReadResponse(scope=body.scope, topic=body.topic, data=safe_dict)


async def _handle_memory_write(
    body: InternalMemoryWriteRequest,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalMemoryWriteResponse:
    if deps.memory_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "MEMORY_PORT_UNAVAILABLE",
            "Memory backend port is not configured.",
        )
    written = await deps.memory_port.write(
        bot_id=scope.bot_id,
        project_id=scope.project_id,
        topic=body.topic,
        content=body.content,
        expected_revision=body.expected_revision,
        scope=body.scope,
    )
    safe_dict = redact_tool_output("memory_write", dict(written), redactor=deps.redactor)
    logger.info(
        "internal memory write run_id={} bot_id={} scope={} topic={}",
        scope.run_id,
        scope.bot_id,
        body.scope,
        body.topic,
    )
    return InternalMemoryWriteResponse(scope=body.scope, topic=body.topic, data=safe_dict)


async def _wait_for_ask_with_slot_release(
    *,
    ask_port: AskInboxPort,
    slot_releaser: SlotReleaser | None,
    scope: RunTokenScope,
    inbox_item_id: str,
    timeout_seconds: float | None,
) -> InternalAskResponse:
    slot_released = False
    if slot_releaser is not None:
        await slot_releaser.release_llm_slot(
            run_id=scope.run_id,
            session_id=scope.session_id,
            bot_id=scope.bot_id,
            inbox_item_id=inbox_item_id,
        )
        slot_released = True
        logger.info(
            "ask --wait 已释放 LLM 并发槽 run_id={} session_id={} inbox_item_id={}",
            scope.run_id,
            scope.session_id,
            inbox_item_id,
        )
    try:
        resolution = await ask_port.wait_for_resolution(inbox_item_id, timeout_seconds=timeout_seconds)
    except TimeoutError:
        return InternalAskResponse(
            inbox_item_id=inbox_item_id,
            status="timeout",
            approved=False,
            choice=None,
            note="Timed out waiting for user decision.",
        )
    finally:
        if slot_released and slot_releaser is not None:
            await asyncio.shield(
                slot_releaser.reacquire_llm_slot(
                    run_id=scope.run_id,
                    session_id=scope.session_id,
                    bot_id=scope.bot_id,
                    inbox_item_id=inbox_item_id,
                )
            )
            logger.info(
                "ask --wait 已重获 LLM 并发槽 run_id={} session_id={} inbox_item_id={}",
                scope.run_id,
                scope.session_id,
                inbox_item_id,
            )

    return InternalAskResponse(
        inbox_item_id=resolution.inbox_item_id,
        status=resolution.status,
        approved=resolution.approved,
        choice=resolution.choice,
        note=resolution.note,
    )


async def _handle_ask(
    body: InternalAskRequest,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
) -> InternalAskResponse:
    if deps.ask_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "ASK_PORT_UNAVAILABLE",
            "Ask inbox port is not configured.",
        )
    created = await deps.ask_port.create_choice_item(
        session_id=scope.session_id,
        bot_id=scope.bot_id,
        run_id=scope.run_id,
        question=body.question,
        options=body.options,
        recommended=body.recommended,
        note=body.note,
        dispatch_id=scope.dispatch_id,
    )
    logger.info(
        "internal ask created run_id={} session_id={} inbox_item_id={} wait={}",
        scope.run_id,
        scope.session_id,
        created.inbox_item_id,
        body.wait,
    )
    if not body.wait:
        discard_fn = getattr(deps.ask_port, "discard_waiter", None)
        if callable(discard_fn):
            discard_fn(created.inbox_item_id)
        return InternalAskResponse(inbox_item_id=created.inbox_item_id, status="pending")

    try:
        response = await _wait_for_ask_with_slot_release(
            ask_port=deps.ask_port,
            slot_releaser=deps.slot_releaser,
            scope=scope,
            inbox_item_id=created.inbox_item_id,
            timeout_seconds=body.timeout_seconds,
        )
    except BaseException:
        discard_fn = getattr(deps.ask_port, "discard_waiter", None)
        if callable(discard_fn):
            discard_fn(created.inbox_item_id)
        raise
    safe_choice = deps.redactor.redact_text(response.choice) if response.choice is not None else None
    safe_note = deps.redactor.redact_text(response.note) if response.note is not None else None
    return response.model_copy(update={"choice": safe_choice, "note": safe_note})


async def _dispatch_browser_action(
    action: InternalBrowserActionRoute,
    payload: Mapping[str, Any],
    scope: RunTokenScope,
    browser_port: InternalBrowserPort,
) -> JsonValue:
    if action == "tabs":
        req = InternalBrowserTabsRequest.model_validate(payload)
        if req.session_id is not None and req.session_id != scope.session_id:
            logger.warning(
                "拒绝跨会话列举浏览器标签页 run_id={} requested_session_id={} scope_session_id={}",
                scope.run_id,
                req.session_id,
                scope.session_id,
            )
            raise InternalBridgeHttpError(
                status.HTTP_403_FORBIDDEN,
                "SCOPE_MISMATCH",
                "Requested session_id does not match the authenticated run scope.",
                details={"requested_session_id": req.session_id, "scope_session_id": scope.session_id},
            )
        if req.project_id is not None and req.project_id != scope.project_id:
            logger.warning(
                "拒绝跨项目列举浏览器标签页 run_id={} requested_project_id={} scope_project_id={}",
                scope.run_id,
                req.project_id,
                scope.project_id,
            )
            raise InternalBridgeHttpError(
                status.HTTP_403_FORBIDDEN,
                "SCOPE_MISMATCH",
                "Requested project_id does not match the authenticated run scope.",
                details={"requested_project_id": req.project_id, "scope_project_id": scope.project_id},
            )
        tabs = await browser_port.list_tabs(
            session_id=scope.session_id,
            project_id=scope.project_id,
        )
        return cast(JsonValue, {"items": [tab.model_dump(mode="json") for tab in tabs]})

    if action == "open":
        req = InternalBrowserOpenRequest.model_validate(payload)
        tab = await browser_port.create_tab(
            profile_id=req.profile_id,
            session_id=scope.session_id,
            project_id=scope.project_id,
            url=req.url,
            title=req.title,
            is_pinned=req.is_pinned,
            opened_by=f"bot:{scope.bot_id}",
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        return cast(JsonValue, tab.model_dump(mode="json"))

    if action == "snapshot":
        req = InternalBrowserSnapshotRequest.model_validate(payload)
        ctx = _build_browser_context(
            scope,
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        snap = await browser_port.capture_snapshot(
            req.browser_tab_id,
            delta=req.delta,
            interactive_only=req.interactive_only,
            compact=req.compact,
            selector=req.selector,
            ctx=ctx,
        )
        return cast(JsonValue, snap.model_dump(mode="json"))

    if action == "action":
        req = InternalBrowserActionRequest.model_validate(payload)
        ctx = _build_browser_context(
            scope,
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        res = await browser_port.execute_action(req.browser_tab_id, req.to_domain_action(), ctx=ctx)
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "batch":
        req = InternalBrowserBatchRequest.model_validate(payload)
        ctx = _build_browser_context(
            scope,
            computer_target=req.computer_target,
            is_background_workflow=req.is_background_workflow,
            preferred_host_id=req.preferred_host_id,
        )
        batch_req = BrowserBatchRequest(steps=req.steps, bail=req.bail, expect_url=req.expect_url)
        res = await browser_port.execute_batch(req.browser_tab_id, batch_req, ctx=ctx)
        return cast(JsonValue, res.model_dump(mode="json"))

    if action == "close":
        req = InternalBrowserCloseRequest.model_validate(payload)
        await browser_port.close_tab(req.browser_tab_id, actor=f"bot:{scope.bot_id}", force=req.force)
        return cast(JsonValue, {"browser_tab_id": req.browser_tab_id, "closed": True})

    req = InternalBrowserHandoffResumeRequest.model_validate(payload)
    tab, resolved_id = await browser_port.resume_handoff(
        req.browser_tab_id,
        action=req.action,
        note=req.note,
        expected_args_hash=req.expected_args_hash,
        decided_via=req.decided_via,
    )
    return cast(JsonValue, {"tab": tab.model_dump(mode="json"), "resolved_inbox_item_id": resolved_id})


async def _handle_browser(
    action: InternalBrowserActionRoute,
    scope: Annotated[RunTokenScope, Depends(require_run_scope)],
    deps: Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)],
    body: Annotated[dict[str, Any] | None, Body()] = None,
) -> InternalBrowserResponse:
    if deps.browser_port is None:
        raise InternalBridgeHttpError(
            status.HTTP_503_SERVICE_UNAVAILABLE,
            "BROWSER_PORT_UNAVAILABLE",
            "Browser service port is not configured.",
        )
    payload: Mapping[str, Any] = body if body is not None else {}
    raw_data = await _dispatch_browser_action(action, payload, scope, deps.browser_port)
    safe_data = redact_tool_output(f"browser_{action}", raw_data, redactor=deps.redactor)
    logger.debug(
        "internal browser action={} run_id={} bot_id={} session_id={}",
        action,
        scope.run_id,
        scope.bot_id,
        scope.session_id,
    )
    return InternalBrowserResponse(action=action, data=safe_data)


def create_internal_bridge_router(
    *,
    prefix: str = INTERNAL_API_PREFIX,
    extra_routers: Sequence[APIRouter] = (),
) -> APIRouter:
    """构造挂载 `/internal/v1/*` 的可插拔内部桥接路由器（预留 `extra_routers` 挂载 `/swarm`、`/mail`）。"""
    router = APIRouter(
        prefix=prefix,
        tags=["internal-bridge"],
    )
    router.add_api_route(
        "/memory/search",
        _handle_memory_search,
        methods=["POST"],
        response_model=InternalMemorySearchResponse,
    )
    router.add_api_route(
        "/memory/read",
        _handle_memory_read,
        methods=["POST"],
        response_model=InternalMemoryReadResponse,
    )
    router.add_api_route(
        "/memory/write",
        _handle_memory_write,
        methods=["POST"],
        response_model=InternalMemoryWriteResponse,
    )
    router.add_api_route(
        "/ask",
        _handle_ask,
        methods=["POST"],
        response_model=InternalAskResponse,
    )
    router.add_api_route(
        "/browser/{action}",
        _handle_browser,
        methods=["POST"],
        response_model=InternalBrowserResponse,
    )
    for subrouter in extra_routers:
        router.include_router(subrouter)
    return router


def mount_internal_subrouter(
    app: FastAPI,
    subrouter: APIRouter,
    *,
    prefix: str = "",
) -> None:
    """向已创建的 Internal Bridge FastAPI 应用零冲突挂载扩展子路由（如 `/swarm`、`/mail`）。"""
    effective_prefix = f"{INTERNAL_API_PREFIX}{prefix}" if prefix else INTERNAL_API_PREFIX
    app.include_router(subrouter, prefix=effective_prefix)


def _register_bridge_exception_handlers(app: FastAPI) -> None:
    async def _handle_known(_request: Request, exc: Exception) -> JSONResponse:
        translated = _translate_bridge_exception(exc)
        if translated is not None:
            return translated
        return _json_error(
            status.HTTP_500_INTERNAL_SERVER_ERROR,
            "INTERNAL_ERROR",
            "Internal agent bridge encountered an unexpected error.",
        )

    for exc_type in (
        InternalBridgeHttpError,
        DomainError,
        BrowserServiceError,
        RequestValidationError,
        ValidationError,
        ValueError,
        ElloError,
    ):
        app.add_exception_handler(exc_type, _handle_known)


def create_internal_bridge_app(
    deps: InternalBridgeDependencies,
    *,
    extra_routers: Sequence[APIRouter] = (),
) -> FastAPI:
    """创建仅面向本机内部 Agent CLI 通信的独立 FastAPI 应用（不暴露 OpenAPI 文档）。"""
    app = FastAPI(
        title="Ello Internal Agent Bridge",
        docs_url=None,
        redoc_url=None,
        openapi_url=None,
    )
    app.state.internal_bridge_deps = deps
    app.add_middleware(TraceContextMiddleware)
    _register_bridge_exception_handlers(app)
    combined_extra = (*deps.extra_routers, *extra_routers)
    app.include_router(create_internal_bridge_router(extra_routers=combined_extra))
    if deps.swarm_port is not None:
        from .swarm_router import create_swarm_internal_router

        mount_internal_subrouter(app, create_swarm_internal_router())
    if deps.mailbox_port is not None:
        from .swarm_router import create_mail_internal_router

        mount_internal_subrouter(app, create_mail_internal_router())
    return app


def validate_bridge_bind_target(
    *,
    host: str | None = None,
    uds_path: Path | None = None,
) -> None:
    """严格校验内部桥接监听目标：仅允许本机回环地址（`127.0.0.1`/`::1`/`localhost`）或 Unix Domain Socket。"""
    if host is not None and uds_path is not None:
        raise ValueError("Specify either loopback host or uds_path, not both.")
    if uds_path is not None:
        if not str(uds_path).strip() or "\x00" in str(uds_path):
            raise ValueError("Invalid Unix Domain Socket path.")
        return
    target = (host or "127.0.0.1").strip()
    if target == "localhost":
        return
    try:
        addr = ipaddress.ip_address(target)
    except ValueError as exc:
        raise ValueError(f"Internal bridge host must be loopback (127.0.0.1/::1/localhost), got {host!r}.") from exc
    if not addr.is_loopback:
        raise ValueError(f"Refusing to bind Internal Agent Bridge to non-loopback host {host!r}.")


class _NoSignalUvicornServer(uvicorn.Server):
    """不接管进程信号的 Uvicorn 实例，适配内嵌事件循环生命周期管理。"""

    def install_signal_handlers(self) -> None:
        return None


class LocalInternalBridgeServer:
    """仅绑定 `127.0.0.1` 或 `0600` Unix Domain Socket 的内嵌 Internal Agent Bridge 服务器。"""

    def __init__(
        self,
        app: FastAPI,
        *,
        host: str | None = None,
        port: int = 0,
        uds_path: Path | None = None,
    ) -> None:
        validate_bridge_bind_target(host=host, uds_path=uds_path)
        self._app = app
        self._host = host if uds_path is None else None
        self._port = port
        self._uds_path = uds_path
        self._socket: socket.socket | None = None
        self._server: _NoSignalUvicornServer | None = None
        self._task: asyncio.Task[None] | None = None
        self._bridge_url: str | None = None

    @property
    def bridge_url(self) -> str:
        """服务器启动后的 `ELLO_BRIDGE_URL`（`http://127.0.0.1:<port>` 或 `unix://<path>`）。"""
        if self._bridge_url is None:
            raise RuntimeError("LocalInternalBridgeServer has not been started.")
        return self._bridge_url

    def _bind_socket_sync(self) -> tuple[socket.socket, str]:
        if self._uds_path is not None:
            self._uds_path.parent.mkdir(parents=True, exist_ok=True)
            if self._uds_path.exists():
                self._uds_path.unlink()
            sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            sock.bind(str(self._uds_path))
            os.chmod(self._uds_path, 0o600)
            sock.listen(128)
            sock.setblocking(False)
            return sock, f"unix://{self._uds_path}"

        bind_host = self._host or "127.0.0.1"
        family = socket.AF_INET6 if ":" in bind_host else socket.AF_INET
        sock = socket.socket(family, socket.SOCK_STREAM)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind((bind_host, self._port))
        sock.listen(128)
        sock.setblocking(False)
        bound_port = int(sock.getsockname()[1])
        formatted_host = f"[{bind_host}]" if ":" in bind_host else bind_host
        return sock, f"http://{formatted_host}:{bound_port}"

    async def start(self) -> str:
        """绑定本地套接字并在当前事件循环后台启动内部桥接服务，返回 `ELLO_BRIDGE_URL`。"""
        if self._task is not None:
            return self.bridge_url
        sock, url = await asyncio.to_thread(self._bind_socket_sync)
        self._socket = sock
        self._bridge_url = url
        config = uvicorn.Config(
            self._app,
            access_log=False,
            log_level="warning",
            lifespan="off",
        )
        server = _NoSignalUvicornServer(config)
        self._server = server
        self._task = asyncio.create_task(server.serve(sockets=[sock]))
        while not server.started:
            if self._task.done():
                exc = self._task.exception()
                raise RuntimeError(f"Internal bridge failed to start: {exc}") from exc
            await asyncio.sleep(0.01)
        logger.info("Internal Agent Bridge 已启动 url={}", url)
        return url

    async def stop(self) -> None:
        """幂等停止内部桥接服务并清理监听套接字与 UDS 文件。"""
        server = self._server
        task = self._task
        self._server = None
        self._task = None
        if server is not None:
            server.should_exit = True
        if task is not None:
            with contextlib.suppress(asyncio.CancelledError):
                await asyncio.wait_for(task, timeout=5.0)
        if self._socket is not None:
            with contextlib.suppress(OSError):
                self._socket.close()
            self._socket = None
        if self._uds_path is not None:
            await asyncio.to_thread(self._uds_path.unlink, missing_ok=True)
        self._bridge_url = None

    @asynccontextmanager
    async def running(self) -> AsyncGenerator[str]:
        """异步上下文管理器：启动服务并在退出时自动回收套接字。"""
        url = await self.start()
        try:
            yield url
        finally:
            await self.stop()


__all__ = [
    "INTERNAL_API_PREFIX",
    "InternalBridgeDependencies",
    "InternalBridgeHttpError",
    "LocalInternalBridgeServer",
    "create_internal_bridge_app",
    "create_internal_bridge_router",
    "get_internal_bridge_deps",
    "mount_internal_subrouter",
    "require_run_scope",
    "validate_bridge_bind_target",
]
