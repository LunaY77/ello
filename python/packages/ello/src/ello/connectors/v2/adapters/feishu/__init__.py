# pyright: strict
"""飞书 v2 可插拔连接器适配器公共导出（严格隔离于本子包）。"""

from __future__ import annotations

from .adapter import (
    FEISHU_KIND,
    FeishuAdapter,
    FeishuAdapterConfig,
    FeishuAdapterFactory,
    parse_feishu_inbound_frame,
    register_feishu_adapter,
)
from .client import (
    CONTENT_ERROR_CODES,
    FEISHU_DEFAULT_BASE_URL,
    RATE_LIMIT_CODES,
    REFUSED_ERROR_CODES,
    TOKEN_INVALID_CODES,
    FeishuApiClient,
    ResourceTooLargeError,
)
from .socket import (
    SocketConnectedCallback,
    SocketListenFn,
    SocketReceiveCallback,
    run_feishu_socket,
)

register_adapter = register_feishu_adapter

__all__ = [
    "CONTENT_ERROR_CODES",
    "FEISHU_DEFAULT_BASE_URL",
    "FEISHU_KIND",
    "RATE_LIMIT_CODES",
    "REFUSED_ERROR_CODES",
    "TOKEN_INVALID_CODES",
    "FeishuAdapter",
    "FeishuAdapterConfig",
    "FeishuAdapterFactory",
    "FeishuApiClient",
    "ResourceTooLargeError",
    "SocketConnectedCallback",
    "SocketListenFn",
    "SocketReceiveCallback",
    "parse_feishu_inbound_frame",
    "register_adapter",
    "register_feishu_adapter",
    "run_feishu_socket",
]
