# pyright: strict
"""通道一：全局控制面增量事件总线（Global Delta SSE），支持单调 seq、环形重放、Last-Event-ID 续传与 resync_required。"""

from __future__ import annotations

from collections import deque
from collections.abc import AsyncIterator, Callable, Mapping
from types import TracebackType
from typing import Literal, Self
from uuid import uuid4

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ._sse import (
    UNSET,
    BoundedSubscriber,
    ClockFn,
    DisconnectSignal,
    UnsetType,
    format_sse_event,
    parse_last_event_id,
    stream_sse_items,
    utc_now_iso,
)
from .redaction import SecretRedactor, redact_tool_output

type DeltaOp = Literal["created", "updated", "deleted"]
type ResyncReason = Literal["cursor_evicted", "cursor_ahead", "invalid_cursor", "slow_consumer"]

KNOWN_GLOBAL_ENTITIES: frozenset[str] = frozenset(
    {
        "bot",
        "project",
        "worktree",
        "session",
        "run",
        "run_queue",
        "inbox",
        "swarm_task",
        "swarm_dispatch",
        "bot_message",
        "workflow",
        "workflow_run",
        "connector",
        "outbox",
        "code_comment",
        "memory",
        "memory_tidy",
        "models",
        "harness",
        "fs",
        "git",
        "browser",
        "design",
        "host_bridge",
        "settings",
    }
)

RESERVED_V3_ENTITIES: frozenset[str] = frozenset({"kb", "canvas"})

_DEFAULT_MAX_REPLAY = 1024
_DEFAULT_SUBSCRIBER_QUEUE = 256
_DEFAULT_HEARTBEAT_INTERVAL = 15.0


class BrowserTabUpdatedPayload(BaseModel):
    """`browser.tab_updated` 全局事件载荷；强制使用 `browser_tab_id`（A2 裁决）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    session_id: str | None = None
    project_id: str | None = None
    profile_id: str | None = None
    url: str = ""
    title: str = ""
    host_kind: Literal["desktop", "headless"] = "desktop"
    is_pinned: bool = False
    status: str | None = None


class DesignAnnotationsChangedPayload(BaseModel):
    """`design.annotations_changed` 全局事件载荷，用于多端同步未发送批注。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    session_id: str = Field(min_length=1)
    browser_tab_id: str | None = None
    annotation_ids: tuple[str, ...] = ()
    draft_count: int = Field(default=0, ge=0)


class SwarmTaskUpdatedPayload(BaseModel):
    """`swarm.task_updated` 全局事件载荷（任务状态、权威 `active_dispatch_id` 与产出摘要）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    task_id: str = Field(min_length=1)
    swarm_id: str = Field(min_length=1)
    coordinator_session_id: str = Field(min_length=1)
    title: str = Field(min_length=1)
    status: str = Field(min_length=1)
    active_dispatch_id: str | None = None
    assigned_bot_id: str | None = None
    assigned_session_id: str | None = None
    worktree_id: str | None = None
    result: dict[str, JsonValue] | None = None
    revision: int = Field(default=1, ge=1)


class SwarmDispatchUpdatedPayload(BaseModel):
    """`swarm.dispatch_updated` 全局事件载荷（派发尝试与 Fencing 状态变更）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    dispatch_id: str = Field(min_length=1)
    task_id: str = Field(min_length=1)
    swarm_id: str = Field(min_length=1)
    run_id: str | None = None
    session_id: str = Field(min_length=1)
    bot_id: str = Field(min_length=1)
    attempt: int = Field(ge=1)
    status: str = Field(min_length=1)


class BotMessageEventPayload(BaseModel):
    """`bot.message_created` 与 `bot.message_consumed` 全局事件载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    message_id: str = Field(min_length=1)
    swarm_id: str = Field(min_length=1)
    from_bot_id: str = Field(min_length=1)
    from_session_id: str | None = None
    to_bot_id: str = Field(min_length=1)
    to_session_id: str | None = None
    thread_id: str | None = None
    reply_to_msg_id: str | None = None
    kind: str = Field(min_length=1)
    status: str = Field(min_length=1)
    dispatch_id: str | None = None
    payload: dict[str, JsonValue] = Field(default_factory=dict)


class GlobalDeltaEvent(BaseModel):
    """全局控制面增量事件信封；`entity` 为开放字符串，原生放行 v2 全域及 v3 `kb`/`canvas`。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    seq: int = Field(ge=1)
    event: str = Field(default="entity.changed", min_length=1)
    entity: str = Field(min_length=1)
    entity_id: str = Field(min_length=1)
    op: DeltaOp
    revision: int | None = Field(default=None, ge=0)
    payload: dict[str, JsonValue] = Field(default_factory=dict)
    scope: dict[str, str] = Field(default_factory=dict)
    at: str = Field(min_length=1)

    @model_validator(mode="after")
    def _enforce_browser_tab_id_contract(self) -> Self:
        is_browser_or_design = (
            self.entity in ("browser", "design")
            or self.event.startswith("browser.")
            or self.event.startswith("design.")
        )
        if is_browser_or_design and "browser_page_id" in self.payload:
            raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2)")
        if self.event == "browser.tab_updated":
            tab_id = self.payload.get("browser_tab_id")
            if not isinstance(tab_id, str) or not tab_id.strip():
                raise ValueError("browser.tab_updated payload requires non-empty 'browser_tab_id'")
        return self

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """编码为标准 SSE 线格式（含 `id:`、`event:`、`data:`），支持可选脱敏。"""
        data: dict[str, JsonValue] = self.model_dump(mode="json")
        return format_sse_event(self.event, data, event_id=self.seq, redactor=redactor)


class ResyncRequiredEvent(BaseModel):
    """当客户端游标落后于环形窗口、超前、非法或消费过慢时下发的重同步指令。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    event: Literal["resync_required"] = "resync_required"
    reason: ResyncReason
    requested_seq: int | None = None
    oldest_available_seq: int | None = None
    latest_seq: int = Field(ge=0)
    at: str = Field(min_length=1)

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """编码为 `event: resync_required` SSE 帧（不携带 `id:` 以避免误推进游标）。"""
        data: dict[str, JsonValue] = self.model_dump(mode="json")
        return format_sse_event(self.event, data, redactor=redactor)


type GlobalStreamItem = GlobalDeltaEvent | ResyncRequiredEvent


class GlobalSubscription:
    """全局事件流订阅句柄：支持异步上下文管理、有序重放+实时衔接与自动注销。"""

    def __init__(
        self,
        bus: GlobalEventBus,
        subscriber: BoundedSubscriber[GlobalDeltaEvent],
        backlog: deque[GlobalStreamItem],
        *,
        last_replayed_seq: int,
        emit_resync_on_evict: bool,
        on_close: Callable[[str], None],
        make_resync: Callable[[ResyncReason, int | None], ResyncRequiredEvent],
    ) -> None:
        self._bus = bus
        self._subscriber = subscriber
        self._backlog = backlog
        self._last_emitted_seq = last_replayed_seq
        self._emit_resync_on_evict = emit_resync_on_evict
        self._on_close = on_close
        self._make_resync = make_resync
        self._exhausted = False
        self._unsubscribed = False

    @property
    def subscriber_id(self) -> str:
        """订阅唯一标识。"""
        return self._subscriber.subscriber_id

    @property
    def evicted(self) -> bool:
        """是否因慢消费者背压被驱逐。"""
        return self._subscriber.evicted

    @property
    def closed(self) -> bool:
        """订阅是否已关闭。"""
        return self._subscriber.closed or self._exhausted

    @property
    def disconnect_reason(self) -> str | None:
        """订阅断开原因（如 `slow_consumer`、`hub_closed`、`client_closed`）。"""
        return self._subscriber.disconnect_reason

    def close(self, reason: str = "client_closed") -> None:
        """幂等关闭并从总线注销该订阅。"""
        self._exhausted = True
        self._subscriber.close(reason)
        if not self._unsubscribed:
            self._unsubscribed = True
            self._on_close(self._subscriber.subscriber_id)

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self,
        _exc_type: type[BaseException] | None,
        _exc_val: BaseException | None,
        _exc_tb: TracebackType | None,
    ) -> None:
        self.close()

    def __aiter__(self) -> Self:
        return self

    async def next_item(self) -> GlobalStreamItem | None:
        """读取下一条事件；流已结束或断开时返回 None。"""
        if self._exhausted:
            return None
        if self._backlog:
            item = self._backlog.popleft()
            if isinstance(item, GlobalDeltaEvent):
                self._last_emitted_seq = max(self._last_emitted_seq, item.seq)
            return item

        while True:
            queued = await self._subscriber.queue.get()
            if isinstance(queued, DisconnectSignal):
                if queued.reason == "slow_consumer" and self._emit_resync_on_evict:
                    self._exhausted = True
                    return self._make_resync("slow_consumer", self._last_emitted_seq or None)
                self._exhausted = True
                return None
            if queued.seq <= self._last_emitted_seq:
                continue
            self._last_emitted_seq = queued.seq
            return queued

    async def __anext__(self) -> GlobalStreamItem:
        item = await self.next_item()
        if item is None:
            self.close(self._subscriber.disconnect_reason or "completed")
            raise StopAsyncIteration
        return item

    async def stream_sse(
        self,
        *,
        heartbeat_interval: float | None = None,
        redactor: SecretRedactor | None = None,
    ) -> AsyncIterator[str]:
        """以标准 SSE 文本帧输出该订阅的全部事件及周期心跳，退出时自动清理。"""
        async for frame in stream_sse_items(
            self.next_item,
            lambda: self._exhausted or self._bus.is_closed,
            self.close,
            heartbeat_interval=heartbeat_interval,
            redactor=redactor,
        ):
            yield frame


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
        evicted_ids: list[str] = []
        for sub_id, sub in self._subscribers.items():
            if not sub.try_enqueue(delta):
                evicted_ids.append(sub_id)
        for sub_id in evicted_ids:
            sub = self._subscribers.pop(sub_id, None)
            if sub is not None:
                sub.evict("slow_consumer")
                logger.warning(
                    "全局事件流慢消费者 {} 队列已满，已驱逐 (seq={}, entity={})",
                    sub_id,
                    delta.seq,
                    delta.entity,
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
        """发布 `browser.tab_updated` 事件（载荷统一采用 `browser_tab_id`）。"""
        derived_scope = dict(scope) if scope is not None else {}
        if payload.session_id and "session_id" not in derived_scope:
            derived_scope["session_id"] = payload.session_id
        if payload.project_id and "project_id" not in derived_scope:
            derived_scope["project_id"] = payload.project_id
        return self.publish(
            entity="browser",
            entity_id=payload.browser_tab_id,
            op=op,
            revision=revision,
            payload=payload.model_dump(mode="json", exclude_none=True),
            event="browser.tab_updated",
            scope=derived_scope,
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
        derived_scope = dict(scope) if scope is not None else {}
        derived_scope.setdefault("session_id", payload.session_id)
        return self.publish(
            entity="design",
            entity_id=payload.session_id,
            op=op,
            revision=revision,
            payload=payload.model_dump(mode="json", exclude_none=True),
            event="design.annotations_changed",
            scope=derived_scope,
            seq=seq,
        )

    def _redact_event_payload(
        self,
        event_name: str,
        raw_payload: Mapping[str, JsonValue],
    ) -> dict[str, JsonValue]:
        redactor = self._redactor if self._redactor is not None else SecretRedactor()
        return redact_tool_output(event_name, dict(raw_payload), redactor=redactor)

    def publish_swarm_task_updated(
        self,
        payload: SwarmTaskUpdatedPayload,
        *,
        op: DeltaOp = "updated",
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `swarm.task_updated` 增量事件。"""
        derived_scope = dict(scope) if scope is not None else {}
        derived_scope.setdefault("swarm_id", payload.swarm_id)
        if payload.assigned_bot_id:
            derived_scope.setdefault("bot_id", payload.assigned_bot_id)
        if payload.assigned_session_id:
            derived_scope.setdefault("session_id", payload.assigned_session_id)
        safe_payload = self._redact_event_payload(
            "swarm.task_updated",
            payload.model_dump(mode="json", exclude_none=True),
        )
        return self.publish(
            entity="swarm_task",
            entity_id=payload.task_id,
            op=op,
            revision=payload.revision,
            payload=safe_payload,
            event="swarm.task_updated",
            scope=derived_scope,
            seq=seq,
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
        derived_scope = dict(scope) if scope is not None else {}
        derived_scope.setdefault("swarm_id", payload.swarm_id)
        derived_scope.setdefault("bot_id", payload.bot_id)
        derived_scope.setdefault("session_id", payload.session_id)
        safe_payload = self._redact_event_payload(
            "swarm.dispatch_updated",
            payload.model_dump(mode="json", exclude_none=True),
        )
        return self.publish(
            entity="swarm_dispatch",
            entity_id=payload.dispatch_id,
            op=op,
            payload=safe_payload,
            event="swarm.dispatch_updated",
            scope=derived_scope,
            seq=seq,
        )

    def publish_bot_message_created(
        self,
        payload: BotMessageEventPayload,
        *,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `bot.message_created` 增量事件。"""
        derived_scope = dict(scope) if scope is not None else {}
        derived_scope.setdefault("swarm_id", payload.swarm_id)
        derived_scope.setdefault("bot_id", payload.to_bot_id)
        if payload.to_session_id:
            derived_scope.setdefault("session_id", payload.to_session_id)
        safe_payload = self._redact_event_payload(
            "bot.message_created",
            payload.model_dump(mode="json", exclude_none=True),
        )
        return self.publish(
            entity="bot_message",
            entity_id=payload.message_id,
            op="created",
            payload=safe_payload,
            event="bot.message_created",
            scope=derived_scope,
            seq=seq,
        )

    def publish_bot_message_consumed(
        self,
        payload: BotMessageEventPayload,
        *,
        scope: Mapping[str, str] | None = None,
        seq: int | None = None,
    ) -> GlobalDeltaEvent:
        """发布脱敏后的 `bot.message_consumed` 增量事件。"""
        derived_scope = dict(scope) if scope is not None else {}
        derived_scope.setdefault("swarm_id", payload.swarm_id)
        derived_scope.setdefault("bot_id", payload.to_bot_id)
        if payload.to_session_id:
            derived_scope.setdefault("session_id", payload.to_session_id)
        safe_payload = self._redact_event_payload(
            "bot.message_consumed",
            payload.model_dump(mode="json", exclude_none=True),
        )
        return self.publish(
            entity="bot_message",
            entity_id=payload.message_id,
            op="updated",
            payload=safe_payload,
            event="bot.message_consumed",
            scope=derived_scope,
            seq=seq,
        )

    def replay_since(
        self,
        after_seq: int,
        *,
        limit: int | None = None,
    ) -> tuple[list[GlobalDeltaEvent], bool]:
        """按游标查询可重放的增量事件切片；若游标已跌出窗口或超前则返回 `resync_required=True`。"""
        if after_seq < 0:
            return [], True
        if after_seq > self._latest_seq:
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
        logger.debug(
            "全局事件流新增订阅 {} (last_event_id={}, backlog={})",
            subscriber_id,
            last_event_id,
            len(backlog),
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
        logger.info("全局事件总线已关闭，断开 {} 个活跃订阅", len(active))
