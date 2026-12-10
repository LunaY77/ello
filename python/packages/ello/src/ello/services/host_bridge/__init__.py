# pyright: strict
"""Desktop HostBridge 能力包：提供双向 JSON-RPC 2.0 桌面桥接、宿主注册表与执行路由。"""

from __future__ import annotations

from .bridge import HostBridge, HostEventHook, normalize_rpc_result_dict
from .errors import DesktopHostUnavailableError
from .models import (
    KNOWN_HOST_CAPABILITIES,
    BrowserRouteTarget,
    ComputerTargetKind,
    DesktopHostInfo,
    ExecutionRouteDecision,
    HostBridgeConfig,
    HostCapability,
    HostHeartbeatParams,
    HostLeaseMetadata,
    HostRegisterParams,
    HostUnregisterParams,
)
from .registry import ExecutionHostRegistry
from .router import ExecutionHostRouter, HeadlessExecutor

__all__ = [
    "KNOWN_HOST_CAPABILITIES",
    "BrowserRouteTarget",
    "ComputerTargetKind",
    "DesktopHostInfo",
    "DesktopHostUnavailableError",
    "ExecutionHostRegistry",
    "ExecutionHostRouter",
    "ExecutionRouteDecision",
    "HeadlessExecutor",
    "HostBridge",
    "HostBridgeConfig",
    "HostCapability",
    "HostEventHook",
    "HostHeartbeatParams",
    "HostLeaseMetadata",
    "HostRegisterParams",
    "HostUnregisterParams",
    "normalize_rpc_result_dict",
]
