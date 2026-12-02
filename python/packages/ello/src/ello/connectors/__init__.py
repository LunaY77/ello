# pyright: strict
"""可插拔外部连接器包：统一导出 v2 `ConnectorManager`、`ChannelRouter`、`OutboxV2` 与凭据抽象。"""

from __future__ import annotations

from .v2 import (
    AdapterFactory,
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ChannelRouter,
    ConnectorAdapter,
    ConnectorContext,
    ConnectorManager,
    DeliveryReceipt,
    InboundAttachment,
    InboundMessage,
    OutboxV2,
    SecretStore,
)

__all__ = [
    "AdapterFactory",
    "AdapterHealth",
    "AdapterProbeResult",
    "AdapterRegistry",
    "ChannelRouter",
    "ConnectorAdapter",
    "ConnectorContext",
    "ConnectorManager",
    "DeliveryReceipt",
    "InboundAttachment",
    "InboundMessage",
    "OutboxV2",
    "SecretStore",
]
