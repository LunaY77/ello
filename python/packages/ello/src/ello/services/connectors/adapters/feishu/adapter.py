# pyright: strict
"""飞书可插拔连接器适配器：严格隔离于 `adapters/feishu/`，按 `peer_id`（`open_id`）全链路路由。"""

from __future__ import annotations

import asyncio
import contextlib
import json
import time
from collections.abc import Awaitable, Callable
from datetime import timedelta
from typing import Any, cast

import httpx
from pydantic import BaseModel, ConfigDict, Field

from ello.core.logging import log
from ello.models import ConnectorConnectionState
from ello_agent.errors import ElloError

from ...errors import ConnectorInvalidConfigError, DeliveryError
from ...protocol import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ConnectorConfig,
    ConnectorContext,
    DeliveryReceipt,
    InboundMessage,
    OutboundPayload,
    PeerKind,
    utc_now_iso,
)
from ...secrets import SecretStore
from .client import FEISHU_DEFAULT_BASE_URL, FeishuApiClient
from .socket import SocketListenFn, run_feishu_socket

FEISHU_KIND = "feishu"

_SOCKET_ERRORS = (
    ElloError,
    httpx.HTTPError,
    OSError,
    RuntimeError,
    ValueError,
    TypeError,
    TimeoutError,
)


class FeishuAdapterConfig(BaseModel):
    """飞书适配器非敏感扩展配置（存放在 `connectors.config_json` 中）。"""

    model_config = ConfigDict(frozen=True, extra="ignore")

    chunk_chars: int = Field(default=4000, ge=200, le=20000)
    dedupe_window_minutes: int = Field(default=60, ge=1, le=1440)
    reaction_emoji: str | None = Field(default="EYES", max_length=64)
    base_url: str = Field(default=FEISHU_DEFAULT_BASE_URL, min_length=1)
    reconnect_backoff_sec: float = Field(default=5.0, ge=0.05, le=300.0)


def _node_text(node: dict[str, Any], mentions: dict[str, str]) -> str:
    tag = node.get("tag")
    raw_text = node.get("text")
    text = raw_text if isinstance(raw_text, str) else ""
    if tag == "a":
        href = node.get("href")
        href_str = href if isinstance(href, str) else ""
        return f"{text} ({href_str})" if href_str and text.strip() and text != href_str else href_str or text
    if tag == "at":
        key = node.get("user_id")
        key_str = key if isinstance(key, str) else ""
        user_name = node.get("user_name")
        resolved = user_name if isinstance(user_name, str) and user_name else ""
        name = resolved or mentions.get(key_str) or text or key_str
        return name if name.startswith("@") else f"@{name}"
    if tag == "emotion":
        emoji = node.get("emoji_type")
        return f"[{emoji}]" if isinstance(emoji, str) and emoji else text
    if tag == "hr":
        return text or "---"
    return text


def _extract_post_text(content: dict[str, Any], mentions: dict[str, str]) -> str:
    empty_post: dict[str, Any] = {}
    raw_post: object = (
        content if "content" in content else content.get("zh_cn") or next(iter(content.values()), empty_post)
    )
    if not isinstance(raw_post, dict):
        return ""
    post = cast(dict[str, Any], raw_post)
    lines: list[str] = []
    title = post.get("title")
    if isinstance(title, str) and title:
        lines.append(title)
    rows = post.get("content")
    if isinstance(rows, list):
        for row in cast(list[object], rows):
            if not isinstance(row, list):
                continue
            pieces = [
                _node_text(cast(dict[str, Any], node), mentions)
                for node in cast(list[object], row)
                if isinstance(node, dict)
            ]
            lines.append("".join(pieces))
    return "\n".join(lines).strip()


def parse_feishu_inbound_frame(connector_id: str, frame: dict[str, Any]) -> InboundMessage | None:
    """将飞书长连接事件帧规范化为泛化 `InboundMessage`（按 `sender_open_id` 映射到 `peer_id`）。"""
    peer_id = frame.get("sender_open_id")
    message_id = frame.get("message_id")
    message_type = frame.get("message_type")
    if (
        not isinstance(peer_id, str)
        or not peer_id
        or not isinstance(message_id, str)
        or not message_id
        or not isinstance(message_type, str)
        or not message_type
    ):
        return None

    chat_type = frame.get("chat_type")
    peer_kind: PeerKind = "dm" if chat_type == "p2p" else "group"
    raw_content = frame.get("content")
    parsed_content: dict[str, Any] = {}
    if isinstance(raw_content, str) and raw_content.strip():
        try:
            loaded: object = json.loads(raw_content)
        except ValueError:
            return None
        if isinstance(loaded, dict):
            parsed_content = cast(dict[str, Any], loaded)

    raw_mentions = frame.get("mentions")
    mentions: dict[str, str] = (
        {k: v for k, v in cast(dict[object, object], raw_mentions).items() if isinstance(k, str) and isinstance(v, str)}
        if isinstance(raw_mentions, dict)
        else {}
    )

    if message_type == "text":
        raw_text = parsed_content.get("text")
        text = raw_text if isinstance(raw_text, str) else ""
    elif message_type == "post":
        text = _extract_post_text(parsed_content, mentions)
    else:
        text = f"[unsupported message_type: {message_type}]"

    raw_parent = frame.get("parent_id")
    reply_to_id = raw_parent if isinstance(raw_parent, str) and raw_parent else None
    raw_chat_id = frame.get("chat_id")
    metadata: dict[str, Any] = {"message_type": message_type}
    if isinstance(raw_chat_id, str) and raw_chat_id:
        metadata["chat_id"] = raw_chat_id

    return InboundMessage(
        connector_id=connector_id,
        peer_id=peer_id,
        peer_kind=peer_kind,
        message_id=message_id,
        text=text,
        reply_to_id=reply_to_id,
        received_at=utc_now_iso(),
        metadata=metadata,
    )


class FeishuAdapter:
    """飞书连接器适配器：实现 `ConnectorAdapter` 协议，负责长连接收发、按 `peer_id` 投递与资源回收。"""

    kind: str = FEISHU_KIND

    def __init__(
        self,
        config: ConnectorConfig,
        secrets: SecretStore,
        *,
        transport: httpx.AsyncBaseTransport | None = None,
        listen_fn: SocketListenFn = run_feishu_socket,
        sleep_fn: Callable[[float], Awaitable[object]] = asyncio.sleep,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._connector_config = config
        self._secrets = secrets
        self._adapter_config = FeishuAdapterConfig.model_validate(config.config)
        self._transport = transport
        self._listen_fn = listen_fn
        self._sleep_fn = sleep_fn
        self._clock = clock

        self.chunk_limit: int = self._adapter_config.chunk_chars
        self.dedupe_window: timedelta | None = timedelta(minutes=self._adapter_config.dedupe_window_minutes)

        self._api: FeishuApiClient | None = None
        self._ctx: ConnectorContext | None = None
        self._loop_task: asyncio.Task[None] | None = None
        self._state: ConnectorConnectionState = "disconnected"
        self._last_error: str | None = None
        self._stopping = False

    @property
    def api_client(self) -> FeishuApiClient | None:
        """当前活跃的 `FeishuApiClient` 实例（供测试与诊断检查连接池释放状态）。"""
        return self._api

    async def _build_api_client(self) -> FeishuApiClient:
        app_id = (self._connector_config.app_id or "").strip()
        app_secret = await self._secrets.resolve(self._connector_config.secret_ref) or ""
        return FeishuApiClient(
            app_id=app_id,
            app_secret=app_secret,
            base_url=self._connector_config.endpoint or self._adapter_config.base_url,
            transport=self._transport,
            clock=self._clock,
        )

    async def connect(self, ctx: ConnectorContext) -> None:
        """解析凭据、初始化异步 HTTP 连接池并启动受监督的飞书长连接循环。"""
        if self._loop_task is not None and not self._loop_task.done():
            return
        self._ctx = ctx
        self._stopping = False
        api = await self._build_api_client()
        if not api.is_configured:
            await api.aclose()
            self._state = "error"
            self._last_error = "missing_credentials: app_id and app_secret are required"
            raise ConnectorInvalidConfigError(
                "Feishu connector requires both app_id and resolved app_secret.",
                details={"connector_id": ctx.connector_id},
            )
        self._api = api
        self._state = "connecting"
        self._last_error = None

        app_id = (self._connector_config.app_id or "").strip()
        app_secret = await self._secrets.resolve(self._connector_config.secret_ref) or ""
        ready_event = asyncio.Event()
        self._loop_task = asyncio.create_task(
            self._supervise_socket(ctx, app_id, app_secret, ready_event),
            name=f"feishu-adapter:{ctx.connector_id}",
        )
        with contextlib.suppress(TimeoutError):
            await asyncio.wait_for(ready_event.wait(), timeout=0.05)

    async def disconnect(self) -> None:
        """幂等停止长连接任务并关闭 `FeishuApiClient` 连接池，确保零泄漏任务与连接。"""
        self._stopping = True
        task = self._loop_task
        self._loop_task = None
        if task is not None and not task.done():
            task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await task
        api = self._api
        self._api = None
        if api is not None:
            await api.aclose()
        self._state = "disconnected"
        self._last_error = None

    async def health(self) -> AdapterHealth:
        """返回飞书适配器当前实时连接状态与错误诊断。"""
        return AdapterHealth(
            state=self._state,
            ready=(self._state == "connected" and self._api is not None and self._api.is_configured),
            detail=self._state,
            last_error=self._last_error,
            checked_at=utc_now_iso(),
        )

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        """通过 `FeishuApiClient` 向指定 `peer_id`（`open_id`）或回复目标发送单条消息。"""
        if self._api is None:
            raise DeliveryError(
                "rejected",
                retryable=True,
                error_code="FEISHU_NOT_CONNECTED",
                message="Feishu adapter is not connected.",
            )
        return await self._api.send_message(peer_id, payload)

    async def probe(self) -> AdapterProbeResult:
        """执行非破坏性飞书凭据与连通性自检；临时构造的客户端在 `finally` 中可靠释放。"""
        if self._api is not None:
            return await self._api.probe()
        temp_api = await self._build_api_client()
        try:
            return await temp_api.probe()
        finally:
            await temp_api.aclose()

    async def _supervise_socket(
        self,
        ctx: ConnectorContext,
        app_id: str,
        app_secret: str,
        ready_event: asyncio.Event,
    ) -> None:
        while not self._stopping:

            async def _mark_connected() -> None:
                self._state = "connected"
                self._last_error = None
                await ctx.on_state_change("connected", None)
                ready_event.set()
                log.info("飞书适配器长连接已建立", event_name="feishu_socket_connected", connector_id=ctx.connector_id)

            async def _on_frame(frame: dict[str, Any]) -> None:
                await self._dispatch_frame(ctx, frame)

            failed = False
            try:
                await self._listen_fn(app_id, app_secret, _mark_connected, _on_frame, ctx.redactor)
            except asyncio.CancelledError:
                raise
            except _SOCKET_ERRORS as exc:
                failed = True
                safe_err = ctx.redactor.redact_text(f"{type(exc).__name__}: {exc}", extra_secrets=(app_secret,))
                self._state = "error"
                self._last_error = safe_err
                ready_event.set()
                log.warning(
                    "飞书长连接异常",
                    event_name="feishu_socket_error",
                    connector_id=ctx.connector_id,
                    error=safe_err,
                )
                await ctx.on_state_change("error", safe_err)

            if self._stopping:
                return
            if not failed:
                self._state = "connecting"
                await ctx.on_state_change("connecting", None)
            await self._sleep_fn(self._adapter_config.reconnect_backoff_sec)

    async def _dispatch_frame(self, ctx: ConnectorContext, frame: dict[str, Any]) -> None:
        inbound = parse_feishu_inbound_frame(ctx.connector_id, frame)
        if inbound is None:
            log.warning(
                "忽略无法解析的飞书事件帧",
                event_name="feishu_frame_ignored",
                connector_id=ctx.connector_id,
            )
            return
        emoji = self._adapter_config.reaction_emoji
        if emoji and self._api is not None:
            try:
                await self._api.reaction(inbound.message_id, emoji)
            except _SOCKET_ERRORS as exc:
                log.debug(
                    "飞书表情回应失败",
                    event_name="feishu_reaction_failed",
                    message_id=inbound.message_id,
                    error=str(exc),
                )
        await ctx.on_inbound(inbound)


class FeishuAdapterFactory:
    """飞书连接器适配器工厂（向 `AdapterRegistry` 注册 `feishu` 类型）。"""

    kind: str = FEISHU_KIND

    def __init__(
        self,
        *,
        transport: httpx.AsyncBaseTransport | None = None,
        listen_fn: SocketListenFn = run_feishu_socket,
        sleep_fn: Callable[[float], Awaitable[object]] = asyncio.sleep,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._transport = transport
        self._listen_fn = listen_fn
        self._sleep_fn = sleep_fn
        self._clock = clock

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> FeishuAdapter:
        """构造新的 `FeishuAdapter` 实例。"""
        return FeishuAdapter(
            config,
            secrets,
            transport=self._transport,
            listen_fn=self._listen_fn,
            sleep_fn=self._sleep_fn,
            clock=self._clock,
        )


def register_feishu_adapter(
    registry: AdapterRegistry,
    *,
    transport: httpx.AsyncBaseTransport | None = None,
    listen_fn: SocketListenFn = run_feishu_socket,
    sleep_fn: Callable[[float], Awaitable[object]] = asyncio.sleep,
    clock: Callable[[], float] = time.monotonic,
    replace: bool = False,
) -> FeishuAdapterFactory:
    """将飞书适配器工厂注册到指定 `AdapterRegistry` 中。"""
    factory = FeishuAdapterFactory(
        transport=transport,
        listen_fn=listen_fn,
        sleep_fn=sleep_fn,
        clock=clock,
    )
    registry.register(factory, replace=replace)
    return factory


__all__ = [
    "FEISHU_KIND",
    "FeishuAdapter",
    "FeishuAdapterConfig",
    "FeishuAdapterFactory",
    "parse_feishu_inbound_frame",
    "register_feishu_adapter",
]
