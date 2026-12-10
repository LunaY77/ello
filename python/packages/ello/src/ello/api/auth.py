# pyright: strict
"""HTTP Bearer 鉴权、一次性流短票据鉴权与停机排水门禁依赖（严格基于 `app.state.runtime` 单一真源）。"""

from __future__ import annotations

import hmac
from typing import Annotated, cast

from fastapi import Depends, Query, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from ello.api.runtime_protocol import RuntimeProtocol
from ello.core.errors import ServerDrainingError, UnauthorizedError
from ello.core.lifespan import LifespanCoordinator

bearer_scheme = HTTPBearer(auto_error=False)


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


def _verify_bearer(request: Request, credentials: HTTPAuthorizationCredentials | None) -> bool:
    runtime = get_runtime_or_none(request)
    expected = runtime.api_token_bytes if runtime is not None else b""
    if not expected or credentials is None or credentials.scheme.lower() != "bearer":
        return False
    return hmac.compare_digest(credentials.credentials.encode("utf-8"), expected)


def _assert_not_draining_for_write(request: Request) -> None:
    if request.method in ("GET", "HEAD", "OPTIONS"):
        return
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()


def require_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> None:
    """校验 fail-closed Bearer Token 与停机写排水门禁。"""
    if request.method == "OPTIONS":
        return
    if not _verify_bearer(request, credentials):
        raw_auth = request.headers.get("authorization", "")
        raise UnauthorizedError(missing=not raw_auth)
    _assert_not_draining_for_write(request)


def require_stream_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
    ticket: Annotated[str | None, Query()] = None,
) -> None:
    """校验流式 SSE 入口：支持 Bearer Header 或经 ``/v1/auth/stream-ticket`` 签发的一次性短票据。"""
    if request.method == "OPTIONS":
        return
    if _verify_bearer(request, credentials):
        return
    runtime = get_runtime_or_none(request)
    if runtime is not None and ticket and runtime.resources.stream_tickets.consume(ticket):
        return
    raise UnauthorizedError()


def require_not_draining(request: Request) -> None:
    """校验服务未进入停机排水态；排水时拒绝全部受控浏览器与宿主操作请求并返回 503。"""
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()


def require_write_not_draining(request: Request) -> None:
    """校验写请求未处于停机排水态（供覆盖鉴权但保留排水校验的路由使用）。"""
    _assert_not_draining_for_write(request)


AuthDep = Annotated[None, Depends(require_auth)]
StreamAuthDep = Annotated[None, Depends(require_stream_auth)]
NotDrainingDep = Annotated[None, Depends(require_not_draining)]
WriteNotDrainingDep = Annotated[None, Depends(require_write_not_draining)]

__all__ = [
    "AuthDep",
    "NotDrainingDep",
    "StreamAuthDep",
    "WriteNotDrainingDep",
    "bearer_scheme",
    "get_lifespan",
    "get_runtime",
    "get_runtime_or_none",
    "require_auth",
    "require_not_draining",
    "require_stream_auth",
    "require_write_not_draining",
]
