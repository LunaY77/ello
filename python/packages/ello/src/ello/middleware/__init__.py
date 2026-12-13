# pyright: strict
"""HTTP 请求链路中间件：请求标识、W3C Trace Context、访问日志与请求体大小限制。"""

from __future__ import annotations

from .body_limit import MAX_BODY, BodyLimitMiddleware
from .network_boundary import (
    NetworkBoundaryMiddleware,
    extract_real_client_ip,
    is_allowed_listen_host,
    is_allowed_source_ip,
    is_private_lan_or_tailscale_ip,
    normalize_ip_address,
)
from .request_context import AccessLogMiddleware, RequestIDMiddleware
from .trace_context import TraceContextMiddleware

__all__ = [
    "MAX_BODY",
    "AccessLogMiddleware",
    "BodyLimitMiddleware",
    "NetworkBoundaryMiddleware",
    "RequestIDMiddleware",
    "TraceContextMiddleware",
    "extract_real_client_ip",
    "is_allowed_listen_host",
    "is_allowed_source_ip",
    "is_private_lan_or_tailscale_ip",
    "normalize_ip_address",
]
