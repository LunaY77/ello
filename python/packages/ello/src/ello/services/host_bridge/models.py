# pyright: strict
"""Desktop & Multi-Node HostBridge 领域模型、跨机执行 RPC 协议与配置定义。"""

from __future__ import annotations

import base64
from collections.abc import Mapping
from typing import Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

type HostCapability = Literal[
    "webview_browser",
    "design_mode",
    "macos_computer_use",
    "linux_shell",
    "docker_ops",
    "local_git",
    "local_fs",
    "windows_computer_use",
]
type ComputerTargetKind = Literal["local", "cloud", "headless"]
type BrowserRouteTarget = Literal["desktop", "headless"]
type HostNodeKind = Literal["desktop", "headless_node"]
type HostTransportKind = Literal["direct", "relay"]
type HostExecStreamKind = Literal["stdout", "stderr", "progress"]
type HostExecStatus = Literal["ok", "error", "cancelled", "timeout"]
type HostExecCancelStatus = Literal["cancelling", "ok", "error", "cancelled", "timeout", "not_found"]

DEFAULT_HEARTBEAT_INTERVAL_SEC: float = 15.0
DEFAULT_HEARTBEAT_TIMEOUT_SEC: float = 45.0
DEFAULT_MAX_INLINE_ARTIFACT_BYTES: int = 262_144  # 256 KB 小产物内联上限
DEFAULT_MAX_UPLOAD_ARTIFACT_BYTES: int = 50 * 1024 * 1024  # 50 MB HTTP 流式产物上传上限

KNOWN_HOST_CAPABILITIES: frozenset[str] = frozenset(
    {
        "webview_browser",
        "design_mode",
        "macos_computer_use",
        "linux_shell",
        "docker_ops",
        "local_git",
        "local_fs",
        "windows_computer_use",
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
    """宿主（桌面端或无头 `ello node`）通过 `host.register` JSON-RPC 2.0 注册的入参载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1, max_length=128)
    capabilities: tuple[HostCapability, ...] = Field(min_length=1)
    cdp_ws_url: str | None = Field(default=None, min_length=1)
    lease: HostLeaseMetadata = Field(default_factory=HostLeaseMetadata)
    platform: str | None = Field(default=None, max_length=64)
    shell_version: str | None = Field(default=None, max_length=64)
    display_name: str | None = Field(default=None, min_length=1, max_length=128)
    node_kind: HostNodeKind = "desktop"
    os: str | None = Field(default=None, max_length=64)
    arch: str | None = Field(default=None, max_length=64)
    transport: HostTransportKind = "direct"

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

    @property
    def effective_os(self) -> str | None:
        """返回归一化操作系统标识（优先显式 `os`，其次回退 `platform` 或 `lease.platform`）。"""
        return self.os or self.platform or self.lease.platform


class HostHeartbeatParams(BaseModel):
    """宿主通过 `host.heartbeat` JSON-RPC 2.0 上报保活与租约刷新的入参载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1, max_length=128)
    lease_epoch: int | None = Field(default=None, ge=1)
    capabilities: tuple[HostCapability, ...] | None = None
    cdp_ws_url: str | None = Field(default=None, min_length=1)
    lease: HostLeaseMetadata | None = None
    active_tab_count: int | None = Field(default=None, ge=0)
    active_jobs: int | None = Field(default=None, ge=0)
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
    """宿主通过 `host.unregister` 主动下线的入参载荷（携带 `lease_epoch` 防止旧连接误注销）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1, max_length=128)
    lease_epoch: int | None = Field(default=None, ge=1)
    reason: str | None = None


class DesktopHostInfo(BaseModel):
    """已注册执行宿主的不可变只读状态视图（向后兼容既有 `GET /v1/hosts` 字段并扩展多节点元数据）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    host_id: str = Field(min_length=1)
    connection_id: str = Field(min_length=1)
    capabilities: tuple[HostCapability, ...]
    cdp_ws_url: str | None = None
    lease: HostLeaseMetadata = Field(default_factory=HostLeaseMetadata)
    connected_at: str = Field(min_length=1)
    last_heartbeat_at: str = Field(min_length=1)
    healthy: bool = True
    display_name: str | None = None
    device_id: str | None = None
    node_kind: HostNodeKind = "desktop"
    os: str | None = None
    arch: str | None = None
    transport: HostTransportKind = "direct"
    active_jobs: int = Field(default=0, ge=0)
    lease_epoch: int = Field(default=1, ge=1)

    def has_capability(self, capability: HostCapability) -> bool:
        """检查该宿主是否宣告了指定能力。"""
        return capability in self.capabilities


class ExecutionRouteDecision(BaseModel):
    """`ExecutionHostRouter` 为单次浏览器执行做出的路由决策。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    target: BrowserRouteTarget
    host_id: str | None = None
    cdp_ws_url: str | None = None
    reason: str = Field(min_length=1)


class HostExecArtifactRef(BaseModel):
    """跨机执行回传的产物引用（`<= 256 KB` 可内联 `inline_base64`，`> 256 KB` 必须走 HTTP 上传引用 `artifact_id`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1, max_length=255)
    mime_type: str = Field(default="application/octet-stream", min_length=1, max_length=128)
    size_bytes: int = Field(ge=0)
    artifact_id: str | None = Field(default=None, min_length=1, max_length=128)
    inline_base64: str | None = None
    sha256: str | None = Field(default=None, min_length=64, max_length=64)

    @model_validator(mode="after")
    def _validate_tiered_delivery(self) -> Self:
        if self.artifact_id is None and self.inline_base64 is None:
            raise ValueError("HostExecArtifactRef requires either 'artifact_id' or 'inline_base64'.")
        if self.inline_base64 is not None:
            if self.size_bytes > DEFAULT_MAX_INLINE_ARTIFACT_BYTES:
                raise ValueError(
                    f"Artifacts larger than {DEFAULT_MAX_INLINE_ARTIFACT_BYTES} bytes must use HTTP upload "
                    "and reference 'artifact_id' instead of 'inline_base64'."
                )
            try:
                decoded = base64.b64decode(self.inline_base64.encode("ascii"), validate=True)
            except (ValueError, UnicodeEncodeError) as exc:
                raise ValueError("inline_base64 must be valid Base64.") from exc
            if len(decoded) > DEFAULT_MAX_INLINE_ARTIFACT_BYTES:
                raise ValueError(
                    f"Decoded inline_base64 exceeds max inline limit ({DEFAULT_MAX_INLINE_ARTIFACT_BYTES} bytes)."
                )
        return self


class HostExecStartParams(BaseModel):
    """主脑 -> 节点 `host.exec.start` 通用跨机执行请求参数。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    call_id: str = Field(min_length=1, max_length=128)
    idempotency_key: str = Field(min_length=1, max_length=128)
    capability: HostCapability
    action: str = Field(min_length=1, max_length=128)
    args: dict[str, JsonValue] = Field(default_factory=dict)
    cwd: str | None = None
    env_overrides: dict[str, str] | None = None
    timeout_sec: float = Field(default=60.0, gt=0, le=3600.0)
    stream: bool = True
    max_inline_bytes: int = Field(
        default=DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
        ge=0,
        le=DEFAULT_MAX_INLINE_ARTIFACT_BYTES,
    )


class HostExecStartResult(BaseModel):
    """节点 -> 主脑 `host.exec.start` 受理回执。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    accepted: bool = True
    pid_group: int | None = None
    deduplicated: bool = False


class HostExecChunkParams(BaseModel):
    """节点 -> 主脑 `host.exec.chunk` 流式输出通知帧（必带 `lease_epoch` 防止旧连接串台）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    call_id: str = Field(min_length=1, max_length=128)
    lease_epoch: int = Field(ge=1)
    seq: int = Field(ge=1)
    stream: HostExecStreamKind
    data: str


class HostExecFinishParams(BaseModel):
    """节点 -> 主脑 `host.exec.finish` 终态回执通知帧。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    call_id: str = Field(min_length=1, max_length=128)
    lease_epoch: int = Field(ge=1)
    status: HostExecStatus
    exit_code: int | None = None
    result: JsonValue = None
    artifacts: tuple[HostExecArtifactRef, ...] = ()
    duration_ms: int = Field(default=0, ge=0)


class HostExecCancelParams(BaseModel):
    """主脑 -> 节点 `host.exec.cancel` 幂等取消请求参数。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    call_id: str = Field(min_length=1, max_length=128)
    reason: str | None = Field(default=None, max_length=256)


class HostExecCancelResult(BaseModel):
    """节点 -> 主脑 `host.exec.cancel` 幂等取消响应（已结束任务返回当前终态而非报错）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    call_id: str = Field(min_length=1, max_length=128)
    status: HostExecCancelStatus
    already_finished: bool = False
    exit_code: int | None = None


class HostExecOutcome(BaseModel):
    """主脑侧 `HostBridge.exec_on_host` 聚合的跨机执行最终结果（含已脱敏流式输出与产物引用）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    call_id: str = Field(min_length=1)
    host_id: str = Field(min_length=1)
    lease_epoch: int = Field(ge=1)
    status: HostExecStatus
    exit_code: int | None = None
    result: JsonValue = None
    artifacts: tuple[HostExecArtifactRef, ...] = ()
    duration_ms: int = Field(default=0, ge=0)
    chunks: tuple[HostExecChunkParams, ...] = ()
    stdout: str = ""
    stderr: str = ""


class HostBridgeConfig(BaseModel):
    """HostBridge 不可变配置（心跳超时默认 45s，支持自定义产物上传体积上限）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    heartbeat_timeout_sec: float = Field(default=DEFAULT_HEARTBEAT_TIMEOUT_SEC, gt=0)
    rpc_timeout_sec: float = Field(default=30.0, gt=0)
    max_hosts: int = Field(default=16, ge=1)
    channel: str = Field(default="host_bridge", min_length=1)
    max_artifact_bytes: int = Field(default=DEFAULT_MAX_UPLOAD_ARTIFACT_BYTES, ge=1)


__all__ = [
    "DEFAULT_HEARTBEAT_INTERVAL_SEC",
    "DEFAULT_HEARTBEAT_TIMEOUT_SEC",
    "DEFAULT_MAX_INLINE_ARTIFACT_BYTES",
    "DEFAULT_MAX_UPLOAD_ARTIFACT_BYTES",
    "KNOWN_HOST_CAPABILITIES",
    "BrowserRouteTarget",
    "ComputerTargetKind",
    "DesktopHostInfo",
    "ExecutionRouteDecision",
    "HostBridgeConfig",
    "HostCapability",
    "HostExecArtifactRef",
    "HostExecCancelParams",
    "HostExecCancelResult",
    "HostExecCancelStatus",
    "HostExecChunkParams",
    "HostExecFinishParams",
    "HostExecOutcome",
    "HostExecStartParams",
    "HostExecStartResult",
    "HostExecStatus",
    "HostExecStreamKind",
    "HostHeartbeatParams",
    "HostLeaseMetadata",
    "HostNodeKind",
    "HostRegisterParams",
    "HostTransportKind",
    "HostUnregisterParams",
]
