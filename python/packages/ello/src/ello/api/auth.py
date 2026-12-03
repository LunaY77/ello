# pyright: strict
"""HTTP Bearer 鉴权、一次性流短票据鉴权与停机排水门禁依赖。"""

from __future__ import annotations

import hmac
from typing import Annotated

from fastapi import Depends, Query, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from ello.api.errors import Fault
from ello.core.errors import ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.core.runtime import AppRuntime, StreamTicketStore

bearer_scheme = HTTPBearer(auto_error=False)


def get_runtime_or_none(request: Request) -> AppRuntime | None:
    """尝试从 ``app.state`` 解析 ``AppRuntime``（未配置时返回 None）。"""
    runtime = getattr(request.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime
    control_plane = getattr(request.app.state, "control_plane", None)
    return control_plane if isinstance(control_plane, AppRuntime) else None


def get_lifespan(request: Request) -> LifespanCoordinator | None:
    """从应用状态获取可选的 ``LifespanCoordinator``。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.lifespan
    lifespan = getattr(request.app.state, "lifespan", None)
    return lifespan if isinstance(lifespan, LifespanCoordinator) else None


def _expected_token_bytes(request: Request) -> bytes:
    raw = getattr(request.app.state, "token", None)
    if isinstance(raw, (bytes, bytearray)):
        return bytes(raw)
    if isinstance(raw, str):
        return raw.encode("utf-8")
    return b""


def _verify_bearer(request: Request, credentials: HTTPAuthorizationCredentials | None) -> bool:
    expected = _expected_token_bytes(request)
    if not expected or credentials is None or credentials.scheme.lower() != "bearer":
        return False
    return hmac.compare_digest(credentials.credentials.encode("utf-8"), expected)


def _assert_not_draining_for_write(request: Request) -> None:
    if request.method in ("GET", "HEAD", "OPTIONS"):
        return
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()
    if bool(getattr(request.app.state, "draining", False)):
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
        raise Fault(401, "UNAUTHORIZED" if raw_auth else "MISSING_AUTH", "Unauthorized")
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
    store = (
        runtime.resources.stream_tickets if runtime is not None else getattr(request.app.state, "stream_tickets", None)
    )
    if ticket and isinstance(store, StreamTicketStore) and store.consume(ticket):
        return
    raise Fault(401, "UNAUTHORIZED", "Unauthorized")


def require_not_draining(request: Request) -> None:
    """校验服务未进入停机排水态；排水时拒绝全部受控浏览器与宿主操作请求并返回 503。"""
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()
    if bool(getattr(request.app.state, "draining", False)):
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
    "get_runtime_or_none",
    "require_auth",
    "require_not_draining",
    "require_stream_auth",
    "require_write_not_draining",
]
