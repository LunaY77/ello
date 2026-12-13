# pyright: strict
"""Internal Agent Bridge 鉴权依赖、异常映射、Trace 提取与作用域守卫。"""

from __future__ import annotations

from collections.abc import AsyncGenerator, Mapping
from dataclasses import dataclass, field
from typing import Annotated, cast

from fastapi import APIRouter, Depends, FastAPI, Request, status
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from pydantic import JsonValue, ValidationError

from ello.core.errors import DomainError
from ello.core.logging import log
from ello.observability.context import log_context_scope
from ello.services.browser.errors import BrowserServiceError
from ello.services.computer import ComputerService
from ello.services.github import GitHubService
from ello.services.items import WorkItemService
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output
from ello.services.workbench import WorkbenchStageService
from ello.services.workspace.git.service import GitService
from ello.tracing.context import get_current_trace_context, normalize_tracestate, parse_traceparent
from ello_agent.errors import ElloError

from .models import InternalErrorResponse
from .ports import (
    AskInboxPort,
    InternalBotOfferPort,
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
    work_item_service: WorkItemService | None = None
    git_service: GitService | None = None
    bot_offer_port: InternalBotOfferPort | None = None
    workbench_stage_service: WorkbenchStageService | None = None
    github_service: GitHubService | None = None
    computer_service: ComputerService | None = None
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
        return _json_error(status.HTTP_422_UNPROCESSABLE_CONTENT, "VALIDATION_ERROR", str(exc))
    if isinstance(exc, ElloError):
        return _json_error(status.HTTP_400_BAD_REQUEST, exc.code.value, exc.message)
    return None


def register_bridge_exception_handlers(app: FastAPI) -> None:
    """为 Internal Bridge FastAPI 应用注册统一异常处理器。"""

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
    """校验单 Run `Bearer ELLO_RUN_TOKEN`，绑定日志运行上下文并返回已认证的 `RunTokenScope`。"""
    token = _extract_bearer_token(request.headers.get("authorization"))
    scope = deps.token_registry.verify(token)
    if scope is None:
        log.warning(
            "拒绝无效或已吊销的单 Run 桥接请求",
            event_name="internal_bridge_auth_rejected",
            path=request.url.path,
        )
        raise InternalBridgeHttpError(
            status.HTTP_401_UNAUTHORIZED,
            "INVALID_RUN_TOKEN",
            "Missing, invalid, expired, or revoked ELLO_RUN_TOKEN.",
        )
    with log_context_scope(run_id=scope.run_id, session_id=scope.session_id, bot_id=scope.bot_id):
        yield scope


def assert_scope_headers_match(request: Request, scope: RunTokenScope) -> None:
    """防止调用方通过伪造 `X-Ello-*` 头部冒充其他 Bot/Session/Run 身份。"""
    checks = (
        ("x-ello-run-id", scope.run_id),
        ("x-ello-session-id", scope.session_id),
        ("x-ello-bot-id", scope.bot_id),
    )
    for header_name, expected in checks:
        provided = request.headers.get(header_name)
        if provided is not None and provided.strip() and provided.strip() != expected:
            raise InternalBridgeHttpError(
                status.HTTP_403_FORBIDDEN,
                "SWARM_SCOPE_FORBIDDEN",
                f"Header '{header_name}' does not match the authenticated run token scope.",
                details={"header": header_name, "expected": expected},
            )


def extract_trace_headers(
    request: Request,
    *,
    body_traceparent: str | None,
    body_tracestate: str | None,
) -> tuple[str | None, str | None]:
    """优先从请求体或入站头提取 W3C Trace Context，缺失时回退当前活跃上下文。"""
    raw_tp = body_traceparent or request.headers.get("traceparent")
    raw_ts = body_tracestate or request.headers.get("tracestate")
    if raw_tp and raw_tp.strip():
        parsed = parse_traceparent(raw_tp, tracestate=raw_ts)
        if parsed is not None:
            return parsed.traceparent, parsed.tracestate
        cleaned_ts = normalize_tracestate(raw_ts)
        return raw_tp.strip(), cleaned_ts
    active = get_current_trace_context()
    if active is not None:
        return active.traceparent, normalize_tracestate(raw_ts) or active.tracestate
    return None, normalize_tracestate(raw_ts)


def redact_dict(
    tool_name: str,
    data: dict[str, JsonValue],
    deps: InternalBridgeDependencies,
) -> dict[str, JsonValue]:
    """对内部桥接工具响应字典执行敏感凭据脱敏。"""
    return redact_tool_output(tool_name, data, redactor=deps.redactor)


InternalDepsDep = Annotated[InternalBridgeDependencies, Depends(get_internal_bridge_deps)]
RunScopeDep = Annotated[RunTokenScope, Depends(require_run_scope)]

__all__ = [
    "INTERNAL_API_PREFIX",
    "InternalBridgeDependencies",
    "InternalBridgeHttpError",
    "InternalDepsDep",
    "RunScopeDep",
    "assert_scope_headers_match",
    "extract_trace_headers",
    "get_internal_bridge_deps",
    "redact_dict",
    "register_bridge_exception_handlers",
    "require_run_scope",
]
