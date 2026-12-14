# pyright: strict
"""HTTP/SSE/WebSocket 双通道鉴权（`api.token` + 设备级 Token）、角色硬隔离与停机排水门禁依赖。"""

from __future__ import annotations

import hmac
import inspect
from typing import Annotated, Literal, cast

from fastapi import Depends, Query, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from ello.api.runtime_protocol import RuntimeProtocol
from ello.core.errors import ForbiddenError, ServerDrainingError, UnauthorizedError
from ello.core.lifespan import LifespanCoordinator
from ello.services.auth import (
    DEFAULT_ROLE_SCOPES,
    DEVICE_TOKEN_PREFIX,
    LOCAL_ADMIN_PRINCIPAL,
    AuthPrincipal,
    AuthRole,
)
from ello.services.realtime.ws_protocol import is_default_ws_token_verifier

bearer_scheme = HTTPBearer(auto_error=False)

type StreamChannel = Literal["events", "session", "terminal", "host_bridge"]


def get_runtime(request: Request) -> RuntimeProtocol:
    """取得挂载在 ``app.state.runtime`` 上的唯一组合根；缺失时显式抛出 ``RuntimeError``。"""
    runtime = getattr(request.app.state, "runtime", None)
    if runtime is None:
        raise RuntimeError("AppRuntime is not configured on app.state.runtime.")
    return cast(RuntimeProtocol, runtime)


def get_runtime_or_none(request: Request) -> RuntimeProtocol | None:
    """尝试从 ``app.state.runtime`` 解析运行时（仅用于显式支持降级探测的可选依赖）。"""
    runtime = getattr(request.app.state, "runtime", None)
    return cast(RuntimeProtocol, runtime) if runtime is not None else None


def get_lifespan(request: Request) -> LifespanCoordinator | None:
    """从唯一运行时取得可选的 ``LifespanCoordinator``。"""
    runtime = get_runtime_or_none(request)
    return runtime.lifespan if runtime is not None else None


def get_real_client_ip(request: Request) -> str:
    """严格从 TCP 连接对端 ``request.client`` 读取真实来源 IP，绝不信任伪造的 ``X-Forwarded-For``。"""
    if request.client is None:
        return "127.0.0.1"
    host = request.client.host.strip()
    return host or "unknown"


async def authenticate_token(
    runtime: RuntimeProtocol | None,
    raw_token: str | None,
    *,
    client_ip: str | None = None,
) -> AuthPrincipal | None:
    """校验单个 Bearer 令牌：先常时比对本机 ``api.token``，再校验 ``ello_dev_`` 设备级 Token。"""
    if runtime is None or not raw_token:
        return None
    expected = runtime.api_token_bytes
    if expected and hmac.compare_digest(raw_token.encode("utf-8"), expected):
        return LOCAL_ADMIN_PRINCIPAL
    if raw_token.startswith(DEVICE_TOKEN_PREFIX):
        device_service = getattr(runtime.modules, "device_auth_service", None)
        if device_service is None:
            return None
        return await device_service.authenticate_device_token(
            raw_token,
            client_ip=client_ip,
        )
    return None


async def _authenticate_bearer_request(
    request: Request,
    credentials: HTTPAuthorizationCredentials | None,
) -> AuthPrincipal | None:
    if credentials is None or credentials.scheme.lower() != "bearer":
        return None
    runtime = get_runtime_or_none(request)
    return await authenticate_token(
        runtime,
        credentials.credentials,
        client_ip=get_real_client_ip(request),
    )


def _set_request_principal(request: Request, principal: AuthPrincipal) -> None:
    request.state.auth_principal = principal


def get_auth_principal(request: Request) -> AuthPrincipal:
    """从 ``request.state.auth_principal`` 读取当前已鉴权主体。"""
    principal = getattr(request.state, "auth_principal", None)
    if isinstance(principal, AuthPrincipal):
        return principal
    raise UnauthorizedError(missing=True)


def get_optional_auth_principal(request: Request) -> AuthPrincipal | None:
    """读取当前已鉴权主体；未设置时返回 None。"""
    principal = getattr(request.state, "auth_principal", None)
    return principal if isinstance(principal, AuthPrincipal) else None


def _assert_not_draining_for_write(request: Request) -> None:
    if request.method in ("GET", "HEAD", "OPTIONS"):
        return
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()


async def require_any_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> AuthPrincipal:
    """校验任意合法身份（`local_admin` / `ui_client` / `execution_node`）与停机写排水门禁。"""
    if request.method == "OPTIONS":
        return LOCAL_ADMIN_PRINCIPAL
    principal = await _authenticate_bearer_request(request, credentials)
    if principal is None:
        raw_auth = request.headers.get("authorization", "")
        raise UnauthorizedError(missing=not raw_auth)
    _set_request_principal(request, principal)
    _assert_not_draining_for_write(request)
    return principal


async def require_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> None:
    """校验控制面管理/UI 鉴权：放行 `local_admin` 与 `ui_client`，拒绝 `execution_node`（403）。"""
    if request.method == "OPTIONS":
        return
    principal = await _authenticate_bearer_request(request, credentials)
    if principal is None:
        raw_auth = request.headers.get("authorization", "")
        raise UnauthorizedError(missing=not raw_auth)
    _set_request_principal(request, principal)
    if not principal.can_manage_control_plane:
        raise ForbiddenError(
            "Execution nodes are not permitted to access control plane management endpoints.",
            details={"role": principal.role},
        )
    _assert_not_draining_for_write(request)


async def require_node_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> AuthPrincipal:
    """校验执行节点路由鉴权：仅允许 `local_admin` 与 `execution_node`，拒绝 `ui_client`（403）。"""
    if request.method == "OPTIONS":
        return LOCAL_ADMIN_PRINCIPAL
    principal = await _authenticate_bearer_request(request, credentials)
    if principal is None:
        raw_auth = request.headers.get("authorization", "")
        raise UnauthorizedError(missing=not raw_auth)
    _set_request_principal(request, principal)
    if not principal.can_connect_host_bridge:
        raise ForbiddenError(
            "UI clients are not permitted to access execution node endpoints.",
            details={"role": principal.role},
        )
    _assert_not_draining_for_write(request)
    return principal


async def _principal_from_ticket(
    runtime: RuntimeProtocol,
    ticket: str,
    *,
    channel: StreamChannel,
) -> AuthPrincipal | None:
    record, channel_allowed = runtime.resources.stream_tickets.consume_record(ticket, channel=channel)
    if record is None:
        return None
    if not channel_allowed:
        raise ForbiddenError(
            f"Stream ticket is not permitted for channel '{channel}'.",
            details={"channel": channel, "role": record.role},
        )
    if record.device_id is not None:
        device_service = getattr(runtime.modules, "device_auth_service", None)
        if device_service is None or not await device_service.is_device_active(record.device_id):
            raise UnauthorizedError("Device has been revoked.")
        role: AuthRole = cast(AuthRole, record.role or "ui_client")
        return AuthPrincipal(
            kind="device",
            device_id=record.device_id,
            role=role,
            scopes=DEFAULT_ROLE_SCOPES[role],
        )
    return LOCAL_ADMIN_PRINCIPAL


async def require_stream_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
    ticket: Annotated[str | None, Query()] = None,
) -> None:
    """校验 SSE 流式入口：支持 Bearer Header 或一次性流短票据，并拒绝 `execution_node` 访问控制面流。"""
    if request.method == "OPTIONS":
        return
    principal = await _authenticate_bearer_request(request, credentials)
    if principal is not None:
        _set_request_principal(request, principal)
        if not principal.can_manage_control_plane:
            raise ForbiddenError(
                "Execution nodes are not permitted to subscribe to control plane event streams.",
                details={"role": principal.role},
            )
        return
    runtime = get_runtime_or_none(request)
    if runtime is not None and ticket:
        channel: StreamChannel = "session" if "/sessions/" in request.url.path else "events"
        ticket_principal = await _principal_from_ticket(runtime, ticket, channel=channel)
        if ticket_principal is not None:
            _set_request_principal(request, ticket_principal)
            if not ticket_principal.can_manage_control_plane:
                raise ForbiddenError(
                    "Execution nodes are not permitted to subscribe to control plane event streams.",
                    details={"role": ticket_principal.role},
                )
            return
    raise UnauthorizedError()


async def _evaluate_custom_ws_verifier(
    runtime: RuntimeProtocol,
    presented_token: str | None,
) -> bool:
    """仅当运行时注入了非默认自定义 `ws_token_verifier` 时求值；严禁回退调用默认 `make_ws_token_verifier`。"""
    verifier = runtime.ws_token_verifier
    if verifier is None or is_default_ws_token_verifier(verifier):
        return False
    result = verifier(presented_token)
    if inspect.isawaitable(result):
        return bool(await result)
    return bool(result)


async def authenticate_ws_credentials(
    runtime: RuntimeProtocol | None,
    presented_token: str | None,
    *,
    channel: StreamChannel,
    client_ip: str | None = None,
) -> tuple[AuthPrincipal | None, int, str]:
    """统一鉴权 WebSocket 凭据并返回 ``(principal_or_none, close_code, reason)``。

    - 角色或通道不匹配（如 `ui_client` 连 `host_bridge` 或 `execution_node` 连 `terminal`）返回 `4403`，
      且绝不回退任何自定义校验器；
    - 凭据缺失、无效或已吊销返回 `4401`；仅在常规鉴权未命中（`4401`）且调用方/测试显式注入了
      非默认自定义 `runtime.ws_token_verifier` 时才回退求值一次，严禁回退默认 `make_ws_token_verifier`。
    """
    if runtime is None or not presented_token:
        return None, 4401, "Unauthorized"

    principal = await authenticate_token(runtime, presented_token, client_ip=client_ip)
    if principal is None:
        record, channel_allowed = runtime.resources.stream_tickets.consume_record(presented_token, channel=channel)
        if record is not None:
            if not channel_allowed:
                return None, 4403, f"Forbidden for channel {channel}"
            if record.device_id is not None:
                device_service = getattr(runtime.modules, "device_auth_service", None)
                if device_service is None or not await device_service.is_device_active(record.device_id):
                    return None, 4401, "Device revoked"
                role = cast(AuthRole, record.role or "ui_client")
                principal = AuthPrincipal(
                    kind="device",
                    device_id=record.device_id,
                    role=role,
                    scopes=DEFAULT_ROLE_SCOPES[role],
                )
            else:
                principal = LOCAL_ADMIN_PRINCIPAL
        elif not (
            presented_token.startswith(DEVICE_TOKEN_PREFIX)
            and getattr(runtime.modules, "device_auth_service", None) is not None
        ) and await _evaluate_custom_ws_verifier(runtime, presented_token):
            principal = LOCAL_ADMIN_PRINCIPAL
        else:
            return None, 4401, "Unauthorized"

    if channel == "host_bridge" and not principal.can_connect_host_bridge:
        return None, 4403, "Forbidden: ui_client cannot connect to host bridge"
    if channel != "host_bridge" and not principal.can_manage_control_plane:
        return None, 4403, f"Forbidden: execution_node cannot access {channel}"
    return principal, 1000, ""


def require_not_draining(request: Request) -> None:
    """校验服务未进入停机排水态；排水时拒绝全部受控浏览器与宿主操作请求并返回 503。"""
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()


def require_write_not_draining(request: Request) -> None:
    """校验写请求未处于停机排水态（供覆盖鉴权但保留排水校验的路由使用）。"""
    _assert_not_draining_for_write(request)


AuthDep = Annotated[None, Depends(require_auth)]
AnyAuthDep = Annotated[AuthPrincipal, Depends(require_any_auth)]
NodeAuthDep = Annotated[AuthPrincipal, Depends(require_node_auth)]
AuthPrincipalDep = Annotated[AuthPrincipal, Depends(get_auth_principal)]
OptionalAuthPrincipalDep = Annotated[AuthPrincipal | None, Depends(get_optional_auth_principal)]
StreamAuthDep = Annotated[None, Depends(require_stream_auth)]
NotDrainingDep = Annotated[None, Depends(require_not_draining)]
WriteNotDrainingDep = Annotated[None, Depends(require_write_not_draining)]

__all__ = [
    "AnyAuthDep",
    "AuthDep",
    "AuthPrincipalDep",
    "NodeAuthDep",
    "NotDrainingDep",
    "OptionalAuthPrincipalDep",
    "StreamAuthDep",
    "StreamChannel",
    "WriteNotDrainingDep",
    "authenticate_token",
    "authenticate_ws_credentials",
    "bearer_scheme",
    "get_auth_principal",
    "get_lifespan",
    "get_optional_auth_principal",
    "get_real_client_ip",
    "get_runtime",
    "get_runtime_or_none",
    "require_any_auth",
    "require_auth",
    "require_node_auth",
    "require_not_draining",
    "require_stream_auth",
    "require_write_not_draining",
]
