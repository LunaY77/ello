# pyright: strict
"""Desktop HostBridge 与 ExecutionHostRouter 领域模型与配置定义。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

type HostCapability = Literal["webview_browser", "design_mode", "macos_computer_use"]
type ComputerTargetKind = Literal["local", "cloud", "headless"]
type BrowserRouteTarget = Literal["desktop", "headless"]

KNOWN_HOST_CAPABILITIES: frozenset[str] = frozenset(
    {
        "webview_browser",
        "design_mode",
        "macos_computer_use",
    }
)


def _reject_browser_page_id(data: object) -> object:
    """拦截已废弃键名 `browser_page_id`，强制使用 `browser_tab_id`。"""
    if isinstance(data, Mapping):
        mapping = cast(Mapping[object, object], data)
        if "browser_page_id" in mapping:
            raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).")
        return mapping
    return data


class HostLeaseMetadata(BaseModel):
    """桌面端 CDP 租约与宿主运行元数据。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    lease_id: str | None = Field(default=None, min_length=1)
    cdp_ws_url: str | None = Field(default=None, min_length=1)
    cdp_token_header: str | None = None
    electron_version: str | None = None
    platform: str | None = None
    app_version: str | None = None
    metadata: dict[str, JsonValue] = Field(default_factory=dict)

    @model_validator(mode="before")
    @classmethod
    def _guard_a2(cls, data: object) -> object:
        return _reject_browser_page_id(data)


class HostRegisterParams(BaseModel):
    """桌面宿主通过 `host.register` JSON-RPC 2.0 注册的入参载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1, max_length=128)
    capabilities: tuple[HostCapability, ...] = Field(min_length=1)
    cdp_ws_url: str | None = Field(default=None, min_length=1)
    lease: HostLeaseMetadata = Field(default_factory=HostLeaseMetadata)
    platform: str | None = Field(default=None, max_length=64)
    shell_version: str | None = Field(default=None, max_length=64)

    @model_validator(mode="after")
    def _deduplicate_and_sync_cdp(self) -> Self:
        if self.cdp_ws_url is not None and not self.cdp_ws_url.startswith(("ws://", "wss://")):
            raise ValueError("cdp_ws_url must start with 'ws://' or 'wss://'.")
        if self.lease.cdp_ws_url is not None and not self.lease.cdp_ws_url.startswith(("ws://", "wss://")):
            raise ValueError("lease.cdp_ws_url must start with 'ws://' or 'wss://'.")
        return self

    @property
    def effective_cdp_ws_url(self) -> str | None:
        """返回生效的 CDP WebSocket URL（顶层字段优先，否则取 lease 元数据）。"""
        return self.cdp_ws_url or self.lease.cdp_ws_url


class HostHeartbeatParams(BaseModel):
    """桌面宿主通过 `host.heartbeat` JSON-RPC 2.0 上报保活与租约刷新的入参载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1, max_length=128)
    capabilities: tuple[HostCapability, ...] | None = None
    cdp_ws_url: str | None = Field(default=None, min_length=1)
    lease: HostLeaseMetadata | None = None
    active_tab_count: int | None = Field(default=None, ge=0)
    at: str | None = Field(default=None, max_length=64)

    @model_validator(mode="after")
    def _validate_cdp(self) -> Self:
        if self.cdp_ws_url is not None and not self.cdp_ws_url.startswith(("ws://", "wss://")):
            raise ValueError("cdp_ws_url must start with 'ws://' or 'wss://'.")
        if (
            self.lease is not None
            and self.lease.cdp_ws_url is not None
            and not self.lease.cdp_ws_url.startswith(("ws://", "wss://"))
        ):
            raise ValueError("lease.cdp_ws_url must start with 'ws://' or 'wss://'.")
        return self


class HostUnregisterParams(BaseModel):
    """桌面宿主通过 `host.unregister` 主动下线的入参载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1, max_length=128)
    reason: str | None = None


class DesktopHostInfo(BaseModel):
    """已注册桌面宿主的不可变只读状态视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1)
    connection_id: str = Field(min_length=1)
    capabilities: tuple[HostCapability, ...]
    cdp_ws_url: str | None = None
    lease: HostLeaseMetadata = Field(default_factory=HostLeaseMetadata)
    connected_at: str = Field(min_length=1)
    last_heartbeat_at: str = Field(min_length=1)
    healthy: bool = True

    def has_capability(self, capability: HostCapability) -> bool:
        """检查该桌面宿主是否宣告了指定能力。"""
        return capability in self.capabilities


class ExecutionRouteDecision(BaseModel):
    """`ExecutionHostRouter` 为单次浏览器执行做出的路由决策。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    target: BrowserRouteTarget
    host_id: str | None = None
    cdp_ws_url: str | None = None
    reason: str = Field(min_length=1)


class HostBridgeConfig(BaseModel):
    """Desktop HostBridge 不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    heartbeat_timeout_sec: float = Field(default=45.0, gt=0)
    rpc_timeout_sec: float = Field(default=30.0, gt=0)
    max_hosts: int = Field(default=16, ge=1)
    channel: str = Field(default="host_bridge", min_length=1)


__all__ = [
    "KNOWN_HOST_CAPABILITIES",
    "BrowserRouteTarget",
    "ComputerTargetKind",
    "DesktopHostInfo",
    "ExecutionRouteDecision",
    "HostBridgeConfig",
    "HostCapability",
    "HostHeartbeatParams",
    "HostLeaseMetadata",
    "HostRegisterParams",
    "HostUnregisterParams",
]
