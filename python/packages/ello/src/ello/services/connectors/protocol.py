# pyright: strict
"""可插拔连接器核心协议、适配器工厂注册表、统一消息载荷与纯文本分片工具。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from typing import Literal, Protocol

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models import ConnectorConnectionState, ConnectorTransportMode, OutboxKind
from ello.services.realtime.redaction import SecretRedactor

from .errors import ConnectorAdapterNotFoundError
from .secrets import SecretSource, SecretStore

type PeerKind = Literal["dm", "group"]
type InboundAction = Literal[
    "dispatched",
    "session_reset",
    "bot_switched",
    "inbox_resolved",
    "inbox_ambiguous",
    "dropped_disabled",
    "dropped_not_whitelisted",
    "rejected_bot_acl",
    "rejected_no_bot",
    "rejected_bot_unavailable",
    "rejected_who_can_ask",
]


def utc_now_iso() -> str:
    """返回精确到毫秒的 UTC ISO 8601 时间戳。"""
    return datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def split_paragraphs(text: str, limit: int = 4000) -> list[str]:
    """按段落与字符上限切分出站文本，保证至少返回一个分片。"""
    effective_limit = max(1, limit)
    parts: list[str] = []
    current = ""
    for line in text.splitlines(keepends=True):
        if current and len(current) + len(line) > effective_limit:
            parts.append(current)
            current = ""
        for start in range(0, len(line), effective_limit):
            piece = line[start : start + effective_limit]
            if len(piece) == effective_limit:
                parts.append(piece)
            else:
                current += piece
    return [*parts, current] if current or not parts else parts


class _FrozenModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class ConnectorConfig(_FrozenModel):
    """传递给适配器的连接器不可变配置快照（不含明文密钥，仅传 `secret_ref`）。"""

    connector_id: str = Field(min_length=1)
    kind: str = Field(min_length=1)
    name: str = Field(min_length=1)
    enabled: bool = True
    transport_mode: ConnectorTransportMode | None = None
    endpoint: str | None = None
    app_id: str | None = None
    secret_ref: str | None = None
    config: dict[str, JsonValue] = Field(default_factory=dict)
    default_bot_id: str | None = None


class InboundAttachment(_FrozenModel):
    """外部 IM 入站附件元数据（图片或文件）。"""

    kind: Literal["image", "file"]
    name: str = Field(min_length=1)
    path: str = Field(min_length=1)
    media_type: str | None = None
    size_bytes: int = Field(default=0, ge=0)


class InboundMessage(_FrozenModel):
    """泛化入站消息模型，彻底按 `(connector_id, peer_id)` 建模。"""

    connector_id: str = Field(min_length=1)
    peer_id: str = Field(min_length=1)
    peer_kind: PeerKind = "dm"
    message_id: str = Field(min_length=1)
    text: str = ""
    reply_to_id: str | None = None
    attachments: tuple[InboundAttachment, ...] = ()
    received_at: str = Field(default_factory=utc_now_iso)
    metadata: dict[str, JsonValue] = Field(default_factory=dict)


class OutboundPayload(_FrozenModel):
    """泛化出站投递分片载荷。"""

    text: str
    kind: OutboxKind = "reply"
    reply_to: str | None = None
    idem_key: str = Field(min_length=1)
    part_index: int = Field(default=0, ge=0)
    part_total: int = Field(default=1, ge=1)
    metadata: dict[str, JsonValue] = Field(default_factory=dict)


class DeliveryReceipt(_FrozenModel):
    """连接器出站投递成功回执。"""

    external_message_id: str | None = None
    delivered_at: str = Field(default_factory=utc_now_iso)
    metadata: dict[str, JsonValue] = Field(default_factory=dict)


class AdapterHealth(_FrozenModel):
    """连接器适配器实时健康度快照。"""

    state: ConnectorConnectionState
    ready: bool
    detail: str | None = None
    last_error: str | None = None
    checked_at: str = Field(default_factory=utc_now_iso)


class AdapterProbeResult(_FrozenModel):
    """连接器连通性与凭据自检结构化结果。"""

    ok: bool
    kind: str = Field(min_length=1)
    latency_ms: int = Field(default=0, ge=0)
    detail: str | None = None
    error: str | None = None
    capabilities: tuple[str, ...] = ()


class InboundDispatchResult(_FrozenModel):
    """`ChannelRouter` 处理单条入站消息后的结构化分发结论。"""

    action: InboundAction
    connector_id: str
    peer_id: str
    bot_id: str | None = None
    session_id: str | None = None
    run_id: str | None = None
    inbox_item_id: str | None = None
    detail: str | None = None


class ConnectorView(_FrozenModel):
    """连接器对外安全视图：绝不回显明文凭据，仅暴露 `has_secret` 与 `secret_source`。"""

    id: str
    kind: str
    name: str
    mark: str = ""
    enabled: bool
    transport_mode: ConnectorTransportMode | None = None
    endpoint: str | None = None
    app_id: str | None = None
    has_secret: bool
    secret_source: SecretSource
    has_encrypt_key: bool = False
    encrypt_key_source: SecretSource = "none"
    config: dict[str, JsonValue] = Field(default_factory=dict)
    default_bot_id: str | None = None
    connection_state: ConnectorConnectionState
    last_error: str | None = None
    last_connected_at: str | None = None
    whitelist_count: int = Field(default=0, ge=0)
    allowed_bot_ids: tuple[str, ...] = ()
    revision: int = Field(ge=1)
    created_at: str
    updated_at: str


class WhitelistMemberView(_FrozenModel):
    """连接器白名单成员视图。"""

    connector_id: str
    peer_id: str
    peer_kind: PeerKind
    display_name: str
    note: str
    created_at: str


class BotAclEntryView(_FrozenModel):
    """连接器已授权 Bot 条目视图。"""

    connector_id: str
    bot_id: str


@dataclass(frozen=True, slots=True)
class ConnectorContext:
    """适配器连接阶段注入的运行时上下文（单向回调边界，严禁反向依赖控制面实现）。"""

    connector_id: str
    config: ConnectorConfig
    secrets: SecretStore
    redactor: SecretRedactor
    on_inbound: Callable[[InboundMessage], Awaitable[None]]
    on_state_change: Callable[[ConnectorConnectionState, str | None], Awaitable[None]]
    is_peer_allowed: Callable[[str], Awaitable[bool]]


class InboundSink(Protocol):
    """连接器入站消息接收端口（严格单向依赖）。"""

    async def handle_inbound(self, message: InboundMessage) -> InboundDispatchResult:
        """校验并路由单条外部入站消息。"""
        ...


class ConnectorAdapter(Protocol):
    """可插拔外部连接器适配器统一协议。"""

    kind: str
    chunk_limit: int
    dedupe_window: timedelta | None

    async def connect(self, ctx: ConnectorContext) -> None:
        """建立外部通道连接并开始监听入站事件（须可被 `disconnect` 干净终止）。"""
        ...

    async def disconnect(self) -> None:
        """幂等断开连接并释放全部子进程、连接池与后台任务。"""
        ...

    async def health(self) -> AdapterHealth:
        """返回适配器当前实时健康状态。"""
        ...

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        """向指定 `peer_id` 发送单条出站消息分片，失败抛出 `DeliveryError`。"""
        ...

    async def probe(self) -> AdapterProbeResult:
        """执行非破坏性凭据与连通性自检。"""
        ...


class AdapterFactory(Protocol):
    """按适配器 `kind` 构造 `ConnectorAdapter` 实例的工厂协议。"""

    kind: str

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> ConnectorAdapter:
        """基于不可变连接器配置与 `SecretStore` 构造新的适配器实例。"""
        ...


class AdapterRegistry:
    """动态连接器适配器工厂注册表（零硬编码适配器类型）。"""

    def __init__(self) -> None:
        self._factories: dict[str, AdapterFactory] = {}

    def register(self, factory: AdapterFactory, *, replace: bool = False) -> None:
        """注册指定 `kind` 的连接器适配器工厂。"""
        kind = factory.kind.strip().lower()
        if not kind:
            raise ValueError("Adapter factory kind must not be empty")
        if kind in self._factories and not replace:
            raise ValueError(f"Connector adapter kind '{kind}' is already registered")
        self._factories[kind] = factory

    def unregister(self, kind: str) -> bool:
        """注销指定 `kind` 的适配器工厂。"""
        return self._factories.pop(kind.strip().lower(), None) is not None

    def has(self, kind: str) -> bool:
        """判断指定 `kind` 是否已注册。"""
        return kind.strip().lower() in self._factories

    def kinds(self) -> tuple[str, ...]:
        """返回当前所有已注册适配器 `kind` 的排序快照。"""
        return tuple(sorted(self._factories.keys()))

    def get(self, kind: str) -> AdapterFactory:
        """按 `kind` 获取适配器工厂，未注册时抛出 `ConnectorAdapterNotFoundError`。"""
        normalized = kind.strip().lower()
        factory = self._factories.get(normalized)
        if factory is None:
            raise ConnectorAdapterNotFoundError(kind=kind, available_kinds=self.kinds())
        return factory

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> ConnectorAdapter:
        """按 `config.kind` 构造新的适配器实例。"""
        factory = self.get(config.kind)
        return factory.create(config, secrets)


__all__ = [
    "AdapterFactory",
    "AdapterHealth",
    "AdapterProbeResult",
    "AdapterRegistry",
    "BotAclEntryView",
    "ConnectorAdapter",
    "ConnectorConfig",
    "ConnectorContext",
    "ConnectorView",
    "DeliveryReceipt",
    "InboundAction",
    "InboundAttachment",
    "InboundDispatchResult",
    "InboundMessage",
    "InboundSink",
    "OutboundPayload",
    "PeerKind",
    "WhitelistMemberView",
    "split_paragraphs",
    "utc_now_iso",
]
