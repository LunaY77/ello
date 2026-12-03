# pyright: strict
"""通道二：单会话多类型复用 SSE 总线，统一承载四大 Harness 事件、背压驱逐与心跳保活。"""

from __future__ import annotations

from collections import OrderedDict, deque
from collections.abc import AsyncIterator, Mapping
from uuid import uuid4

from pydantic import JsonValue

from ello.core.logging import log

from ._sse import (
    UNSET,
    BoundedSubscriber,
    ClockFn,
    UnsetType,
    parse_last_event_id,
    utc_now_iso,
)
from .redaction import SecretRedactor
from .session_models import (
    HARNESS_IDS,
    BrowserAgentCursorPayload,
    BrowserHandoffRequiredPayload,
    HarnessId,
    SessionEventType,
    SessionResyncEvent,
    SessionResyncReason,
    SessionStreamEvent,
    SessionStreamItem,
)
from .session_subscription import SessionChannel, SessionSubscription

_DEFAULT_SESSION_REPLAY = 512
_DEFAULT_MAX_SESSIONS = 1024
_DEFAULT_SUBSCRIBER_QUEUE = 256
_DEFAULT_HEARTBEAT_INTERVAL = 15.0


class SessionEventBus:
    """通道二：单会话多类型复用 SSE 总线，支持四大 Harness 统一事件、有界重放与慢订阅驱逐。"""

    def __init__(
        self,
        *,
        max_replay: int = _DEFAULT_SESSION_REPLAY,
        max_sessions: int = _DEFAULT_MAX_SESSIONS,
        subscriber_queue_size: int = _DEFAULT_SUBSCRIBER_QUEUE,
        heartbeat_interval: float | None = _DEFAULT_HEARTBEAT_INTERVAL,
        redactor: SecretRedactor | None = None,
        clock: ClockFn | None = None,
    ) -> None:
        if max_replay < 1:
            raise ValueError("max_replay must be >= 1")
        if max_sessions < 1:
            raise ValueError("max_sessions must be >= 1")
        if subscriber_queue_size < 1:
            raise ValueError("subscriber_queue_size must be >= 1")
        if heartbeat_interval is not None and heartbeat_interval <= 0:
            raise ValueError("heartbeat_interval must be > 0 when set")

        self._max_replay = max_replay
        self._max_sessions = max_sessions
        self._subscriber_queue_size = subscriber_queue_size
        self._heartbeat_interval = heartbeat_interval
        self._redactor = redactor
        self._clock = clock

        self._channels: OrderedDict[str, SessionChannel] = OrderedDict()
        self._closed = False

    @property
    def is_closed(self) -> bool:
        """总线是否已关闭。"""
        return self._closed

    @property
    def session_count(self) -> int:
        """当前跟踪的会话通道数量。"""
        return len(self._channels)

    @property
    def total_subscriber_count(self) -> int:
        """全部会话上当前活跃订阅总数。"""
        return sum(len(channel.subscribers) for channel in self._channels.values())

    def subscriber_count(self, session_id: str) -> int:
        """返回指定会话当前的活跃订阅数。"""
        channel = self._channels.get(session_id)
        return len(channel.subscribers) if channel is not None else 0

    def latest_seq(self, session_id: str) -> int:
        """返回指定会话最新的事件序号（尚无事件时返回 0）。"""
        channel = self._channels.get(session_id)
        return channel.latest_seq if channel is not None else 0

    def _get_or_create_channel(self, session_id: str) -> SessionChannel:
        channel = self._channels.get(session_id)
        if channel is not None:
            self._channels.move_to_end(session_id)
            return channel

        channel = SessionChannel(max_replay=self._max_replay)
        self._channels[session_id] = channel
        self._evict_idle_sessions()
        return channel

    def _evict_idle_sessions(self) -> None:
        if len(self._channels) <= self._max_sessions:
            return
        idle_keys = [
            sid
            for sid, chan in self._channels.items()
            if not chan.subscribers and len(self._channels) > self._max_sessions
        ]
        for sid in idle_keys:
            if len(self._channels) <= self._max_sessions:
                break
            self._channels.pop(sid, None)

    def _remove_subscriber(self, session_id: str, subscriber_id: str) -> None:
        channel = self._channels.get(session_id)
        if channel is None:
            return
        channel.subscribers.pop(subscriber_id, None)
        if not channel.subscribers and not channel.ring:
            self._channels.pop(session_id, None)
        else:
            self._evict_idle_sessions()

    def _build_resync_event(
        self,
        session_id: str,
        channel: SessionChannel,
        reason: SessionResyncReason,
        *,
        requested_seq: int | None = None,
    ) -> SessionResyncEvent:
        oldest = channel.ring[0].seq if channel.ring else None
        return SessionResyncEvent(
            session_id=session_id,
            reason=reason,
            requested_seq=requested_seq,
            oldest_available_seq=oldest,
            latest_seq=channel.latest_seq,
            at=utc_now_iso(self._clock),
        )

    def publish(
        self,
        session_id: str,
        event: SessionEventType | str,
        *,
        harness: HarnessId,
        run_id: str | None = None,
        payload: Mapping[str, JsonValue] | None = None,
        at: str | None = None,
    ) -> SessionStreamEvent:
        """向指定会话发布统一结构化事件并扇出至全部活跃订阅者；校验失败时不创建空通道。"""
        if self._closed:
            raise RuntimeError("SessionEventBus is closed")

        event_type = SessionEventType(event)
        existing = self._channels.get(session_id)
        next_seq = (existing.latest_seq if existing is not None else 0) + 1
        envelope = SessionStreamEvent(
            seq=next_seq,
            event=event_type,
            session_id=session_id,
            harness=harness,
            run_id=run_id,
            payload=dict(payload) if payload is not None else {},
            at=at or utc_now_iso(self._clock),
        )
        channel = self._get_or_create_channel(session_id)
        channel.latest_seq = next_seq
        channel.ring.append(envelope)
        self._fanout(session_id, channel, envelope)
        return envelope

    def _fanout(
        self,
        session_id: str,
        channel: SessionChannel,
        envelope: SessionStreamEvent,
    ) -> None:
        evicted_ids = [sub_id for sub_id, sub in channel.subscribers.items() if not sub.try_enqueue(envelope)]
        for sub_id in evicted_ids:
            sub = channel.subscribers.pop(sub_id, None)
            if sub is None:
                continue
            sub.evict("slow_consumer")
            log.warning(
                "会话慢消费者队列已满，已确定性驱逐",
                event_name="realtime_session_subscriber_evicted",
                session_id=session_id,
                subscriber_id=sub_id,
                seq=envelope.seq,
                session_event=envelope.event.value,
            )

    def publish_browser_agent_cursor(
        self,
        session_id: str,
        payload: BrowserAgentCursorPayload,
        *,
        harness: HarnessId,
        run_id: str | None = None,
    ) -> SessionStreamEvent:
        """发布 `browser.agent_cursor` 会话事件。"""
        return self.publish(
            session_id,
            SessionEventType.BROWSER_AGENT_CURSOR,
            harness=harness,
            run_id=run_id,
            payload=payload.model_dump(mode="json", exclude_none=True),
        )

    def publish_browser_handoff_required(
        self,
        session_id: str,
        payload: BrowserHandoffRequiredPayload,
        *,
        harness: HarnessId,
        run_id: str | None = None,
    ) -> SessionStreamEvent:
        """发布 `browser.handoff_required` 会话事件（载荷统一使用 `browser_tab_id`）。"""
        return self.publish(
            session_id,
            SessionEventType.BROWSER_HANDOFF_REQUIRED,
            harness=harness,
            run_id=run_id,
            payload=payload.model_dump(mode="json", exclude_none=True),
        )

    def _build_initial_backlog(
        self,
        session_id: str,
        channel: SessionChannel,
        last_event_id: int | str | None,
    ) -> tuple[deque[SessionStreamItem], int]:
        cursor, valid = parse_last_event_id(last_event_id)
        if not valid:
            return (
                deque([self._build_resync_event(session_id, channel, "invalid_cursor")]),
                channel.latest_seq,
            )
        if cursor is None:
            return deque(), channel.latest_seq
        if cursor > channel.latest_seq:
            return (
                deque([self._build_resync_event(session_id, channel, "cursor_ahead", requested_seq=cursor)]),
                channel.latest_seq,
            )
        if cursor == channel.latest_seq:
            return deque(), cursor
        if not channel.ring or channel.ring[0].seq > cursor + 1:
            return (
                deque([self._build_resync_event(session_id, channel, "cursor_evicted", requested_seq=cursor)]),
                channel.latest_seq,
            )

        replayed: deque[SessionStreamItem] = deque(item for item in channel.ring if item.seq > cursor)
        return replayed, cursor

    def subscribe(
        self,
        session_id: str,
        *,
        last_event_id: int | str | None = None,
    ) -> SessionSubscription:
        """订阅指定会话的多类型事件流，支持 `Last-Event-ID` 断线续传。"""
        if not session_id.strip():
            raise ValueError("session_id must not be empty")
        subscriber_id = f"ssub_{uuid4().hex[:12]}"
        subscriber: BoundedSubscriber[SessionStreamEvent] = BoundedSubscriber(
            subscriber_id,
            maxsize=self._subscriber_queue_size,
        )
        if self._closed:
            subscriber.close("hub_closed")
            return SessionSubscription(
                self,
                session_id,
                subscriber,
                deque(),
                last_replayed_seq=self.latest_seq(session_id),
                on_close=self._remove_subscriber,
            )

        channel = self._get_or_create_channel(session_id)
        backlog, baseline_seq = self._build_initial_backlog(session_id, channel, last_event_id)
        channel.subscribers[subscriber_id] = subscriber
        log.debug(
            "会话事件流新增订阅",
            event_name="realtime_session_subscribed",
            session_id=session_id,
            subscriber_id=subscriber_id,
            last_event_id=last_event_id,
            backlog_size=len(backlog),
        )
        return SessionSubscription(
            self,
            session_id,
            subscriber,
            backlog,
            last_replayed_seq=baseline_seq,
            on_close=self._remove_subscriber,
        )

    async def stream_sse(
        self,
        session_id: str,
        *,
        last_event_id: int | str | None = None,
        heartbeat_interval: float | UnsetType | None = UNSET,
        redactor: SecretRedactor | UnsetType | None = UNSET,
    ) -> AsyncIterator[str]:
        """以标准 SSE 线格式输出指定会话的复用事件流及保活心跳。"""
        effective_heartbeat = (
            self._heartbeat_interval if isinstance(heartbeat_interval, UnsetType) else heartbeat_interval
        )
        effective_redactor = self._redactor if isinstance(redactor, UnsetType) else redactor
        async with self.subscribe(session_id, last_event_id=last_event_id) as subscription:
            async for frame in subscription.stream_sse(
                heartbeat_interval=effective_heartbeat,
                redactor=effective_redactor,
            ):
                yield frame

    def clear_session(self, session_id: str) -> None:
        """关闭指定会话的全部订阅并释放其环形重放缓冲。"""
        channel = self._channels.pop(session_id, None)
        if channel is None:
            return
        for sub in list(channel.subscribers.values()):
            sub.close("session_cleared")
        channel.subscribers.clear()
        channel.ring.clear()

    def close(self) -> None:
        """幂等关闭全部会话通道，立即唤醒并断开所有活跃订阅。"""
        if self._closed:
            return
        self._closed = True
        disconnected = 0
        for channel in self._channels.values():
            for sub in list(channel.subscribers.values()):
                sub.close("hub_closed")
                disconnected += 1
            channel.subscribers.clear()
        self._channels.clear()
        log.info(
            "会话事件总线已关闭",
            event_name="realtime_session_bus_closed",
            disconnected_count=disconnected,
        )


__all__ = [
    "HARNESS_IDS",
    "BrowserAgentCursorPayload",
    "BrowserHandoffRequiredPayload",
    "HarnessId",
    "SessionEventBus",
    "SessionEventType",
    "SessionResyncEvent",
    "SessionResyncReason",
    "SessionStreamEvent",
    "SessionStreamItem",
    "SessionSubscription",
]
