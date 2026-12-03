# pyright: strict
"""通道一：全局控制面增量事件总线（Global Delta SSE），支持单调 seq、环形重放、Last-Event-ID 续传与 resync_required。"""

from __future__ import annotations

from collections import deque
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
from .global_models import (
    KNOWN_GLOBAL_ENTITIES,
    RESERVED_V3_ENTITIES,
    BotMessageEventPayload,
    BrowserTabUpdatedPayload,
    DeltaOp,
    DesignAnnotationsChangedPayload,
    GlobalDeltaEvent,
    GlobalStreamItem,
    ResyncReason,
    ResyncRequiredEvent,
    SwarmDispatchUpdatedPayload,
    SwarmTaskUpdatedPayload,
    build_bot_message_scope,
    build_browser_tab_scope,
    build_swarm_dispatch_scope,
    build_swarm_task_scope,
)
from .global_subscription import GlobalSubscription
from .redaction import SecretRedactor, redact_tool_output

_DEFAULT_MAX_REPLAY = 1024
_DEFAULT_SUBSCRIBER_QUEUE = 256
_DEFAULT_HEARTBEAT_INTERVAL = 15.0


class GlobalEventBus:
    """通道一：全局控制面增量事件总线，提供有界重放环、精确续传与慢消费者隔离。"""

    def __init__(
        self,
        *,
        max_replay: int = _DEFAULT_MAX_REPLAY,
        subscriber_queue_size: int = _DEFAULT_SUBSCRIBER_QUEUE,
        heartbeat_interval: float | None = _DEFAULT_HEARTBEAT_INTERVAL,
        redactor: SecretRedactor | None = None,
        clock: ClockFn | None = None,
        emit_resync_on_evict: bool = True,
    ) -> None:
        if max_replay < 1:
            raise ValueError("max_replay must be >= 1")
        if subscriber_queue_size < 1:
            raise ValueError("subscriber_queue_size must be >= 1")
        if heartbeat_interval is not None and heartbeat_interval <= 0:
            raise ValueError("heartbeat_interval must be > 0 when set")

        self._max_replay = max_replay
        self._subscriber_queue_size = subscriber_queue_size
        self._heartbeat_interval = heartbeat_interval
        self._redactor = redactor
        self._clock = clock
        self._emit_resync_on_evict = emit_resync_on_evict

        self._latest_seq = 0
        self._ring: deque[GlobalDeltaEvent] = deque(maxlen=max_replay)
        self._subscribers: dict[str, BoundedSubscriber[GlobalDeltaEvent]] = {}
        self._authoritative_only_entities: frozenset[str] = frozenset()
        self._closed = False

    def seed_seq(self, seq: int) -> None:
        """以持久化 `change_events` 的最新序号初始化/推进基线序号，避免重启后游标超前误报。"""
        if seq < 0:
            raise ValueError("seed seq must be >= 0")
        if seq > self._latest_seq:
            self._latest_seq = seq

    def set_authoritative_only_entities(self, entities: frozenset[str]) -> None:
        """声明由持久化 `change_events` 桥接器权威发布的实体集合，抑制业务层重复广播与序号漂移。"""
        self._authoritative_only_entities = frozenset(entities)

    @property
    def latest_seq(self) -> int:
        """当前已发布的最新单调序号（尚未发布时为 0）。"""
        return self._latest_seq

    @property
    def oldest_available_seq(self) -> int | None:
        """环形缓冲内最早可重放的事件序号；缓冲为空时为 None。"""
        return self._ring[0].seq if self._ring else None

    @property
    def subscriber_count(self) -> int:
        """当前活跃订阅者数量。"""
        return len(self._subscribers)

    @property
    def is_closed(self) -> bool:
        """总线是否已关闭。"""
        return self._closed

    def _build_resync_event(
        self,
        reason: ResyncReason,
        *,
        requested_seq: int | None = None,
    ) -> ResyncRequiredEvent:
        return ResyncRequiredEvent(
            reason=reason,
            requested_seq=requested_seq,
            oldest_available_seq=self.oldest_available_seq,
            latest_seq=self._latest_seq,
            at=utc_now_iso(self._clock),
        )

    def _remove_subscriber(self, subscriber_id: str) -> None:
        self._subscribers.pop(subscriber_id, None)

    def _resolve_next_seq(self, seq: int | None) -> int:
        if seq is None:
            return self._latest_seq + 1
        if seq <= self._latest_seq:
            raise ValueError(f"Global event seq must be strictly monotonic: got {seq}, latest is {self._latest_seq}")
        return seq

    def publish(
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
        """发布全局增量事件并向所有活跃订阅者广播；校验失败不污染单调序号，慢消费者被确定性驱逐。"""
        if self._closed:
            raise RuntimeError("GlobalEventBus is closed")

        if not authoritative and entity in self._authoritative_only_entities:
            return GlobalDeltaEvent(
                seq=max(1, self._latest_seq),
                event=event,
                entity=entity,
                entity_id=entity_id,
                op=op,
                revision=revision,
                payload=dict(payload) if payload is not None else {},
                scope=dict(scope) if scope is not None else {},
                at=at or utc_now_iso(self._clock),
            )

        candidate_seq = self._resolve_next_seq(seq)
        delta = GlobalDeltaEvent(
            seq=candidate_seq,
            event=event,
            entity=entity,
            entity_id=entity_id,
            op=op,
            revision=revision,
            payload=dict(payload) if payload is not None else {},
            scope=dict(scope) if scope is not None else {},
            at=at or utc_now_iso(self._clock),
        )
        self._latest_seq = candidate_seq
        self._ring.append(delta)
        self._fanout(delta)
        return delta

    def _fanout(self, delta: GlobalDeltaEvent) -> None:
        evicted_ids = [sub_id for sub_id, sub in self._subscribers.items() if not sub.try_enqueue(delta)]
        for sub_id in evicted_ids:
            sub = self._subscribers.pop(sub_id, None)
            if sub is None:
                continue
            sub.evict("slow_consumer")
            log.warning(
                "全局事件流慢消费者队列已满，已驱逐",
                event_name="realtime_global_subscriber_evicted",
                subscriber_id=sub_id,
                seq=delta.seq,
                entity=delta.entity,
            )

    def _redact_event_payload(
        self,
        event_name: str,
        raw_payload: Mapping[str, JsonValue],
    ) -> dict[str, JsonValue]:
        redactor = self._redactor if self._redactor is not None else SecretRedactor()
        return redact_tool_output(event_name, dict(raw_payload), redactor=redactor)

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
        """发布 `browser.tab_updated` 事件（载荷统一采用 `browser_tab_id`）。"""
        derived = build_browser_tab_scope(payload, dict(scope) if scope is not None else {})
        return self.publish(
            entity="browser",
            entity_id=payload.browser_tab_id,
            op=op,
            revision=revision,
            payload=payload.model_dump(mode="json", exclude_none=True),
            event="browser.tab_updated",
            scope=derived,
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
        """发布 `design.annotations_changed` 事件以同步页面批注变更。"""
        derived = dict(scope) if scope is not None else {}
        derived.setdefault("session_id", payload.session_id)
        return self.publish(
            entity="design",
            entity_id=payload.session_id,
            op=op,
            revision=revision,
            payload=payload.model_dump(mode="json", exclude_none=True),
            event="design.annotations_changed",
            scope=derived,
            seq=seq,
        )

    def _publish_redacted(
        self,
        entity: str,
        entity_id: str,
        event_name: str,
        op: DeltaOp,
        raw: Mapping[str, JsonValue],
        scope: dict[str, str],
        *,
        revision: int | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        safe = self._redact_event_payload(event_name, raw)
        return self.publish(
            entity, entity_id, op, revision=revision, payload=safe, event=event_name, scope=scope, seq=seq
        )

    def publish_swarm_task_updated(
        self,
        payload: SwarmTaskUpdatedPayload,
        *,
        op: DeltaOp = "updated",
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `swarm.task_updated` 增量事件。"""
        derived = build_swarm_task_scope(payload, dict(scope) if scope is not None else {})
        raw = payload.model_dump(mode="json", exclude_none=True)
        return self._publish_redacted(
            "swarm_task", payload.task_id, "swarm.task_updated", op, raw, derived, revision=payload.revision, seq=seq
        )

    def publish_swarm_dispatch_updated(
        self,
        payload: SwarmDispatchUpdatedPayload,
        *,
        op: DeltaOp = "updated",
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `swarm.dispatch_updated` 增量事件。"""
        derived = build_swarm_dispatch_scope(payload, dict(scope) if scope is not None else {})
        raw = payload.model_dump(mode="json", exclude_none=True)
        return self._publish_redacted(
            "swarm_dispatch", payload.dispatch_id, "swarm.dispatch_updated", op, raw, derived, seq=seq
        )

    def publish_bot_message_created(
        self,
        payload: BotMessageEventPayload,
        *,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `bot.message_created` 增量事件。"""
        derived = build_bot_message_scope(payload, dict(scope) if scope is not None else {})
        raw = payload.model_dump(mode="json", exclude_none=True)
        return self._publish_redacted(
            "bot_message", payload.message_id, "bot.message_created", "created", raw, derived, seq=seq
        )

    def publish_bot_message_consumed(
        self,
        payload: BotMessageEventPayload,
        *,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `bot.message_consumed` 增量事件。"""
        derived = build_bot_message_scope(payload, dict(scope) if scope is not None else {})
        raw = payload.model_dump(mode="json", exclude_none=True)
        return self._publish_redacted(
            "bot_message", payload.message_id, "bot.message_consumed", "updated", raw, derived, seq=seq
        )

    def replay_since(
        self,
        after_seq: int,
        *,
        limit: int | None = None,
    ) -> tuple[list[GlobalDeltaEvent], bool]:
        """按游标查询可重放的增量事件切片；若游标已跌出窗口或超前则返回 `resync_required=True`。"""
        if after_seq < 0 or after_seq > self._latest_seq:
            return [], True
        if after_seq == self._latest_seq:
            return [], False
        if not self._ring or self._ring[0].seq > after_seq + 1:
            return [], True

        replayed = [item for item in self._ring if item.seq > after_seq]
        if limit is not None and limit >= 0:
            replayed = replayed[:limit]
        return replayed, False

    def _build_initial_backlog(
        self,
        last_event_id: int | str | None,
    ) -> tuple[deque[GlobalStreamItem], int]:
        cursor, valid = parse_last_event_id(last_event_id)
        if not valid:
            return deque([self._build_resync_event("invalid_cursor")]), self._latest_seq
        if cursor is None:
            return deque(), self._latest_seq
        if cursor > self._latest_seq:
            return deque([self._build_resync_event("cursor_ahead", requested_seq=cursor)]), self._latest_seq
        if cursor == self._latest_seq:
            return deque(), cursor

        replayed, needs_resync = self.replay_since(cursor)
        if needs_resync:
            return deque([self._build_resync_event("cursor_evicted", requested_seq=cursor)]), self._latest_seq
        return deque(replayed), cursor

    def subscribe(self, *, last_event_id: int | str | None = None) -> GlobalSubscription:
        """订阅全局增量事件流，支持 `Last-Event-ID` 无缝重放与落后重同步。"""
        subscriber_id = f"gsub_{uuid4().hex[:12]}"
        subscriber: BoundedSubscriber[GlobalDeltaEvent] = BoundedSubscriber(
            subscriber_id,
            maxsize=self._subscriber_queue_size,
        )

        def _make_resync(reason: ResyncReason, requested_seq: int | None) -> ResyncRequiredEvent:
            return self._build_resync_event(reason, requested_seq=requested_seq)

        if self._closed:
            subscriber.close("hub_closed")
            return GlobalSubscription(
                self,
                subscriber,
                deque(),
                last_replayed_seq=self._latest_seq,
                emit_resync_on_evict=self._emit_resync_on_evict,
                on_close=self._remove_subscriber,
                make_resync=_make_resync,
            )

        backlog, baseline_seq = self._build_initial_backlog(last_event_id)
        self._subscribers[subscriber_id] = subscriber
        log.debug(
            "全局事件流新增订阅",
            event_name="realtime_global_subscribed",
            subscriber_id=subscriber_id,
            last_event_id=last_event_id,
            backlog_size=len(backlog),
        )
        return GlobalSubscription(
            self,
            subscriber,
            backlog,
            last_replayed_seq=baseline_seq,
            emit_resync_on_evict=self._emit_resync_on_evict,
            on_close=self._remove_subscriber,
            make_resync=_make_resync,
        )

    async def stream_sse(
        self,
        *,
        last_event_id: int | str | None = None,
        heartbeat_interval: float | UnsetType | None = UNSET,
        redactor: SecretRedactor | UnsetType | None = UNSET,
    ) -> AsyncIterator[str]:
        """以标准 SSE 线格式持续输出全局事件流与保活心跳。"""
        effective_heartbeat = (
            self._heartbeat_interval if isinstance(heartbeat_interval, UnsetType) else heartbeat_interval
        )
        effective_redactor = self._redactor if isinstance(redactor, UnsetType) else redactor
        async with self.subscribe(last_event_id=last_event_id) as subscription:
            async for frame in subscription.stream_sse(
                heartbeat_interval=effective_heartbeat,
                redactor=effective_redactor,
            ):
                yield frame

    def close(self) -> None:
        """幂等关闭全局总线，立即唤醒并断开全部活跃订阅。"""
        if self._closed:
            return
        self._closed = True
        active = list(self._subscribers.values())
        self._subscribers.clear()
        for sub in active:
            sub.close("hub_closed")
        log.info(
            "全局事件总线已关闭",
            event_name="realtime_global_bus_closed",
            disconnected_count=len(active),
        )


__all__ = [
    "KNOWN_GLOBAL_ENTITIES",
    "RESERVED_V3_ENTITIES",
    "BotMessageEventPayload",
    "BrowserTabUpdatedPayload",
    "DeltaOp",
    "DesignAnnotationsChangedPayload",
    "GlobalDeltaEvent",
    "GlobalEventBus",
    "GlobalStreamItem",
    "GlobalSubscription",
    "ResyncReason",
    "ResyncRequiredEvent",
    "SwarmDispatchUpdatedPayload",
    "SwarmTaskUpdatedPayload",
]
