# pyright: strict
"""统一 RealtimeHub 门面：聚合全局增量 SSE、单会话多 Harness SSE、WebSocket 管理器与脱敏管线。"""

from __future__ import annotations

from collections.abc import AsyncIterator, Mapping
from types import TracebackType
from typing import Self, overload

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.logging import log

from ._sse import UNSET, ClockFn, UnsetType
from .global_bus import (
    BotMessageEventPayload,
    BrowserTabUpdatedPayload,
    DeltaOp,
    DesignAnnotationsChangedPayload,
    GlobalDeltaEvent,
    GlobalEventBus,
    GlobalSubscription,
    SwarmDispatchUpdatedPayload,
    SwarmTaskUpdatedPayload,
)
from .redaction import InMemorySecretRegistry, SecretRedactor, SecretRegistry
from .session_bus import (
    BrowserAgentCursorPayload,
    BrowserHandoffRequiredPayload,
    HarnessId,
    SessionEventBus,
    SessionEventType,
    SessionStreamEvent,
    SessionSubscription,
)
from .ws import MonotonicClockFn, TokenVerifier, WebSocketConfig, WebSocketManager


class RealtimeHubConfig(BaseModel):
    """RealtimeHub 统一不可变配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    global_replay_size: int = Field(default=1024, ge=1)
    session_replay_size: int = Field(default=512, ge=1)
    max_tracked_sessions: int = Field(default=1024, ge=1)
    subscriber_queue_size: int = Field(default=256, ge=1)
    sse_heartbeat_interval: float | None = Field(default=15.0, gt=0)
    redact_sse: bool = True
    ws: WebSocketConfig = Field(default_factory=WebSocketConfig)


class RealtimeHubStats(BaseModel):
    """RealtimeHub 运行期可观测快照。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    global_latest_seq: int
    global_subscribers: int
    tracked_sessions: int
    session_subscribers: int
    ws_connections: int
    ws_heartbeat_tasks: int
    closed: bool


class RealtimeHub:
    """三通道实时通信门面：统一管理通道一 Global SSE、通道二 Session SSE、通道三 WS 与脱敏管线。"""

    def __init__(
        self,
        *,
        config: RealtimeHubConfig | None = None,
        secret_registry: SecretRegistry | None = None,
        redactor: SecretRedactor | None = None,
        ws_token: str | bytes | None = None,
        ws_token_verifier: TokenVerifier | None = None,
        clock: ClockFn | None = None,
        monotonic_clock: MonotonicClockFn | None = None,
    ) -> None:
        self._config = config or RealtimeHubConfig()
        if redactor is not None:
            self._redactor = redactor
        else:
            registry = secret_registry if secret_registry is not None else InMemorySecretRegistry()
            self._redactor = SecretRedactor(registry=registry)

        sse_redactor = self._redactor if self._config.redact_sse else None
        self._global_bus = GlobalEventBus(
            max_replay=self._config.global_replay_size,
            subscriber_queue_size=self._config.subscriber_queue_size,
            heartbeat_interval=self._config.sse_heartbeat_interval,
            redactor=sse_redactor,
            clock=clock,
        )
        self._session_bus = SessionEventBus(
            max_replay=self._config.session_replay_size,
            max_sessions=self._config.max_tracked_sessions,
            subscriber_queue_size=self._config.subscriber_queue_size,
            heartbeat_interval=self._config.sse_heartbeat_interval,
            redactor=sse_redactor,
            clock=clock,
        )
        if monotonic_clock is not None:
            self._ws = WebSocketManager(
                config=self._config.ws,
                default_token=ws_token,
                token_verifier=ws_token_verifier,
                monotonic_clock=monotonic_clock,
            )
        else:
            self._ws = WebSocketManager(
                config=self._config.ws,
                default_token=ws_token,
                token_verifier=ws_token_verifier,
            )
        self._closed = False

    @property
    def config(self) -> RealtimeHubConfig:
        """当前 Hub 配置。"""
        return self._config

    @property
    def global_bus(self) -> GlobalEventBus:
        """通道一：全局增量 SSE 事件总线。"""
        return self._global_bus

    @property
    def session_bus(self) -> SessionEventBus:
        """通道二：单会话多 Harness 复用 SSE 总线。"""
        return self._session_bus

    @property
    def ws(self) -> WebSocketManager:
        """通道三：WebSocket 连接与 JSON-RPC 管理器。"""
        return self._ws

    @property
    def redactor(self) -> SecretRedactor:
        """输出脱敏管线实例。"""
        return self._redactor

    @property
    def is_closed(self) -> bool:
        """Hub 是否已关闭。"""
        return self._closed

    def stats(self) -> RealtimeHubStats:
        """返回三通道当前订阅、连接与任务统计快照。"""
        return RealtimeHubStats(
            global_latest_seq=self._global_bus.latest_seq,
            global_subscribers=self._global_bus.subscriber_count,
            tracked_sessions=self._session_bus.session_count,
            session_subscribers=self._session_bus.total_subscriber_count,
            ws_connections=self._ws.active_count,
            ws_heartbeat_tasks=self._ws.heartbeat_task_count,
            closed=self._closed,
        )

    def publish_global(
        self,
        entity: str,
        entity_id: str,
        op: DeltaOp,
        *,
        revision: int | None = None,
        payload: Mapping[str, JsonValue] | None = None,
        event: str = "entity.changed",
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
        at: str | None = None,
        authoritative: bool = False,
    ) -> GlobalDeltaEvent:
        """发布通道一全局增量事件。"""
        return self._global_bus.publish(
            entity,
            entity_id,
            op,
            revision=revision,
            payload=payload,
            event=event,
            scope=scope,
            seq=seq,
            at=at,
            authoritative=authoritative,
        )

    def publish_browser_tab_updated(
        self,
        payload: BrowserTabUpdatedPayload,
        *,
        op: DeltaOp = "updated",
        revision: int | None = None,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
        authoritative: bool = False,
    ) -> GlobalDeltaEvent:
        """发布全局 `browser.tab_updated` 事件（强制 `browser_tab_id`）。"""
        return self._global_bus.publish_browser_tab_updated(
            payload,
            op=op,
            revision=revision,
            scope=scope,
            seq=seq,
            authoritative=authoritative,
        )

    def publish_design_annotations_changed(
        self,
        payload: DesignAnnotationsChangedPayload,
        *,
        op: DeltaOp = "updated",
        revision: int | None = None,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布全局 `design.annotations_changed` 事件。"""
        return self._global_bus.publish_design_annotations_changed(
            payload,
            op=op,
            revision=revision,
            scope=scope,
            seq=seq,
        )

    def publish_swarm_task_updated(
        self,
        payload: SwarmTaskUpdatedPayload,
        *,
        op: DeltaOp = "updated",
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布全局脱敏 `swarm.task_updated` 事件。"""
        return self._global_bus.publish_swarm_task_updated(payload, op=op, scope=scope, seq=seq)

    def publish_swarm_dispatch_updated(
        self,
        payload: SwarmDispatchUpdatedPayload,
        *,
        op: DeltaOp = "updated",
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布全局脱敏 `swarm.dispatch_updated` 事件。"""
        return self._global_bus.publish_swarm_dispatch_updated(payload, op=op, scope=scope, seq=seq)

    def publish_bot_message_created(
        self,
        payload: BotMessageEventPayload,
        *,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布全局脱敏 `bot.message_created` 事件。"""
        return self._global_bus.publish_bot_message_created(payload, scope=scope, seq=seq)

    def publish_bot_message_consumed(
        self,
        payload: BotMessageEventPayload,
        *,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布全局脱敏 `bot.message_consumed` 事件。"""
        return self._global_bus.publish_bot_message_consumed(payload, scope=scope, seq=seq)

    def subscribe_global(self, *, last_event_id: int | str | None = None) -> GlobalSubscription:
        """订阅通道一全局增量流。"""
        return self._global_bus.subscribe(last_event_id=last_event_id)

    def stream_global_sse(
        self,
        *,
        last_event_id: int | str | None = None,
        heartbeat_interval: float | UnsetType | None = UNSET,
        redact: bool | None = None,
    ) -> AsyncIterator[str]:
        """以 SSE 线格式流式消费通道一全局增量事件。"""
        effective_heartbeat = (
            self._config.sse_heartbeat_interval if isinstance(heartbeat_interval, UnsetType) else heartbeat_interval
        )
        should_redact = self._config.redact_sse if redact is None else redact
        effective_redactor = self._redactor if should_redact else None
        return self._global_bus.stream_sse(
            last_event_id=last_event_id,
            heartbeat_interval=effective_heartbeat,
            redactor=effective_redactor,
        )

    def publish_session(
        self,
        session_id: str,
        event: SessionEventType | str,
        *,
        harness: HarnessId,
        run_id: str | None = None,
        payload: Mapping[str, JsonValue] | None = None,
        at: str | None = None,
    ) -> SessionStreamEvent:
        """发布通道二单会话结构化事件。"""
        return self._session_bus.publish(
            session_id,
            event,
            harness=harness,
            run_id=run_id,
            payload=payload,
            at=at,
        )

    def publish_browser_agent_cursor(
        self,
        session_id: str,
        payload: BrowserAgentCursorPayload,
        *,
        harness: HarnessId,
        run_id: str | None = None,
    ) -> SessionStreamEvent:
        """发布单会话 `browser.agent_cursor` 事件。"""
        return self._session_bus.publish_browser_agent_cursor(
            session_id,
            payload,
            harness=harness,
            run_id=run_id,
        )

    def publish_browser_handoff_required(
        self,
        session_id: str,
        payload: BrowserHandoffRequiredPayload,
        *,
        harness: HarnessId,
        run_id: str | None = None,
    ) -> SessionStreamEvent:
        """发布单会话 `browser.handoff_required` 事件（强制 `browser_tab_id`）。"""
        return self._session_bus.publish_browser_handoff_required(
            session_id,
            payload,
            harness=harness,
            run_id=run_id,
        )

    def subscribe_session(
        self,
        session_id: str,
        *,
        last_event_id: int | str | None = None,
    ) -> SessionSubscription:
        """订阅通道二单会话多类型流。"""
        return self._session_bus.subscribe(session_id, last_event_id=last_event_id)

    def stream_session_sse(
        self,
        session_id: str,
        *,
        last_event_id: int | str | None = None,
        heartbeat_interval: float | UnsetType | None = UNSET,
        redact: bool | None = None,
    ) -> AsyncIterator[str]:
        """以 SSE 线格式流式消费通道二单会话事件。"""
        effective_heartbeat = (
            self._config.sse_heartbeat_interval if isinstance(heartbeat_interval, UnsetType) else heartbeat_interval
        )
        should_redact = self._config.redact_sse if redact is None else redact
        effective_redactor = self._redactor if should_redact else None
        return self._session_bus.stream_sse(
            session_id,
            last_event_id=last_event_id,
            heartbeat_interval=effective_heartbeat,
            redactor=effective_redactor,
        )

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: str,
        meta: Mapping[str, object] | None = None,
    ) -> str: ...

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: Mapping[str, JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> dict[str, JsonValue]: ...

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: list[JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> list[JsonValue]: ...

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: JsonValue,
        meta: Mapping[str, object] | None = None,
    ) -> JsonValue: ...

    def redact_tool_output(
        self,
        tool: str,
        content: JsonValue | Mapping[str, JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> JsonValue:
        """使用 Hub 内置脱敏器清洗工具输出。"""
        return self._redactor.redact_tool_output(tool, content, meta)

    async def close(self) -> None:
        """幂等关闭全部三通道订阅与 WebSocket 连接，确保停机后零游离任务。"""
        if self._closed:
            return
        self._closed = True
        self._global_bus.close()
        self._session_bus.close()
        await self._ws.close()
        log.info("RealtimeHub 已完成全部通道关闭与资源回收", event_name="realtime_hub_closed")

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self,
        _exc_type: type[BaseException] | None,
        _exc_val: BaseException | None,
        _exc_tb: TracebackType | None,
    ) -> None:
        await self.close()


__all__ = ["RealtimeHub", "RealtimeHubConfig", "RealtimeHubStats"]
