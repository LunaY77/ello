# pyright: strict
"""Tailscale / LAN / Loopback 网络来源边界校验中间件（严禁轻信 X-Forwarded-For）。"""

from __future__ import annotations

import ipaddress
from collections.abc import Sequence
from typing import cast

from starlette.responses import JSONResponse
from starlette.types import ASGIApp, Receive, Scope, Send

from ello.core.errors import ForbiddenError
from ello.core.logging import log

_ALLOWED_IPV4_NETWORKS: tuple[ipaddress.IPv4Network, ...] = (
    ipaddress.IPv4Network("127.0.0.0/8"),  # Loopback
    ipaddress.IPv4Network("10.0.0.0/8"),  # RFC 1918 LAN
    ipaddress.IPv4Network("172.16.0.0/12"),  # RFC 1918 LAN
    ipaddress.IPv4Network("192.168.0.0/16"),  # RFC 1918 LAN
    ipaddress.IPv4Network("169.254.0.0/16"),  # Link-local
    ipaddress.IPv4Network("100.64.0.0/10"),  # Tailscale / RFC 6598 CGNAT
)

_ALLOWED_IPV6_NETWORKS: tuple[ipaddress.IPv6Network, ...] = (
    ipaddress.IPv6Network("::1/128"),  # Loopback
    ipaddress.IPv6Network("fe80::/10"),  # Link-local
    ipaddress.IPv6Network("fc00::/7"),  # Unique Local Address (ULA)
    ipaddress.IPv6Network("fd7a:115c:a1e0::/48"),  # Tailscale IPv6 ULA
)

_WS_CLOSE_FORBIDDEN = 4403


def normalize_ip_address(raw_ip: str) -> ipaddress.IPv4Address | ipaddress.IPv6Address | None:
    """解析 IP 字符串并解包 `::ffff:` IPv4-mapped IPv6 与 IPv6 Zone ID；非法时返回 None。"""
    cleaned = raw_ip.strip()
    if not cleaned:
        return None
    if cleaned.startswith("[") and cleaned.endswith("]"):
        cleaned = cleaned[1:-1]
    if "%" in cleaned:
        cleaned = cleaned.split("%", 1)[0]
    try:
        addr = ipaddress.ip_address(cleaned)
    except ValueError:
        return None
    if isinstance(addr, ipaddress.IPv6Address) and addr.ipv4_mapped is not None:
        return addr.ipv4_mapped
    return addr


def is_private_lan_or_tailscale_ip(addr: ipaddress.IPv4Address | ipaddress.IPv6Address) -> bool:
    """判断归一化后的 IP 地址是否属于 Loopback、LAN（含 link-local / ULA）或 Tailscale 网段。"""
    if isinstance(addr, ipaddress.IPv4Address):
        return any(addr in net for net in _ALLOWED_IPV4_NETWORKS)
    return any(addr in net for net in _ALLOWED_IPV6_NETWORKS)


def is_allowed_source_ip(
    raw_ip: str | None,
    *,
    allow_public: bool = False,
    refuse_public: bool = False,
) -> bool:
    """校验真实对端 IP 是否被当前网络边界策略放行；`refuse_public` 拥有最高拒绝优先级。"""
    if raw_ip is None:
        # Unix Domain Socket 无 TCP peer，属于本机进程通信
        return True
    cleaned = raw_ip.strip()
    if cleaned == "testclient":
        # Starlette 进程内 TestClient 合成对端标识（真实 TCP 连接均由内核 getpeername 返回数值 IP）
        return True
    addr = normalize_ip_address(cleaned)
    if addr is None:
        return False
    if is_private_lan_or_tailscale_ip(addr):
        return True
    return allow_public and not refuse_public


def is_allowed_listen_host(
    host: str,
    *,
    allow_remote: bool = False,
    allow_public: bool = False,
    refuse_public: bool = False,
) -> bool:
    """校验监听地址：放行 Loopback/LAN/Tailscale 及通配监听，公网直绑需 `allow_public` 且无 `refuse_public`。"""
    cleaned = host.strip()
    if not cleaned:
        return False
    if cleaned.lower() == "localhost":
        return True
    addr = normalize_ip_address(cleaned)
    if addr is None:
        return allow_public and not refuse_public
    if addr.is_unspecified:
        # 监听 0.0.0.0 / :: 时由 NetworkBoundaryMiddleware 对每个真实来源 IP 执行边界拦截
        return True
    if is_private_lan_or_tailscale_ip(addr):
        return True
    if refuse_public:
        return False
    return allow_public or allow_remote


def extract_real_client_ip(scope: Scope) -> str | None:
    """严格从 ASGI 传输层 `scope['client']` 提取真实对端 IP，绝不信任 `X-Forwarded-For` 等伪造头。"""
    client = scope.get("client")
    if client is None:
        return None
    if isinstance(client, Sequence) and not isinstance(client, (str, bytes)):
        seq = cast(Sequence[object], client)
        if len(seq) >= 1 and isinstance(seq[0], str):
            return seq[0].strip()
    return ""


class NetworkBoundaryMiddleware:
    """HTTP 与 WebSocket 统一来源 IP 边界中间件：放行 Loopback/LAN/Tailscale，拒绝未授权公网来源。"""

    def __init__(
        self,
        app: ASGIApp,
        *,
        allow_public: bool = False,
        refuse_public: bool = False,
    ) -> None:
        self.app = app
        self._allow_public = allow_public
        self._refuse_public = refuse_public

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        scope_type = scope.get("type")
        if scope_type not in ("http", "websocket"):
            await self.app(scope, receive, send)
            return

        client_ip = extract_real_client_ip(scope)
        if is_allowed_source_ip(
            client_ip,
            allow_public=self._allow_public,
            refuse_public=self._refuse_public,
        ):
            await self.app(scope, receive, send)
            return

        log.warning(
            "网络边界策略拒绝未授权公网来源连接",
            event_name="network_boundary_rejected",
            scope_type=scope_type,
            client_ip=client_ip or "unknown",
            path=str(scope.get("path", "")),
        )
        if scope_type == "websocket":
            await send({"type": "websocket.close", "code": _WS_CLOSE_FORBIDDEN, "reason": "Public IP forbidden"})
            return

        error = ForbiddenError(
            "Source IP is outside the permitted loopback, LAN, or Tailscale network boundary.",
            details={"reason": "network_boundary_denied"},
        )
        response = JSONResponse(
            content=error.to_envelope(),
            status_code=error.http_status,
            media_type="application/json; charset=utf-8",
        )
        await response(scope, receive, send)


__all__ = [
    "NetworkBoundaryMiddleware",
    "extract_real_client_ip",
    "is_allowed_listen_host",
    "is_allowed_source_ip",
    "is_private_lan_or_tailscale_ip",
    "normalize_ip_address",
]
