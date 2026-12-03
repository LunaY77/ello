# pyright: strict
"""SSE 协议帧编码、UTC 时间戳工具与有界订阅队列原语（realtime 域内部共用）。"""

from __future__ import annotations

import asyncio
import contextlib
import json
from collections.abc import AsyncIterator, Awaitable, Callable, Mapping
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Protocol

from pydantic import JsonValue

from .redaction import SecretRedactor

type ClockFn = Callable[[], datetime]


class SseSerializable(Protocol):
    """支持序列化为标准 SSE 线格式帧的事件对象协议。"""

    def to_sse(self, *, redactor: SecretRedactor | None = None) -> str:
        """返回完整 SSE 线格式文本帧。"""
        ...


class UnsetType:
    """内部哨兵类型，用于区分未传参与显式传入 None。"""


UNSET = UnsetType()


def utc_now_iso(clock: ClockFn | None = None) -> str:
    """返回 UTC 毫秒精度 ISO 8601 字符串（如 2026-12-01T05:45:14.123Z）。"""
    current = clock() if clock is not None else datetime.now(UTC)
    if current.tzinfo is None:
        current = current.replace(tzinfo=UTC)
    return current.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def parse_last_event_id(last_event_id: int | str | None) -> tuple[int | None, bool]:
    """解析 Last-Event-ID 游标。

    Returns:
        `(cursor, is_valid)`：`last_event_id is None` 返回 `(None, True)`；
        非法或负整数返回 `(None, False)`。
    """
    if last_event_id is None:
        return None, True
    if isinstance(last_event_id, bool):
        return None, False
    if isinstance(last_event_id, int):
        return (last_event_id, True) if last_event_id >= 0 else (None, False)
    stripped = last_event_id.strip()
    if not stripped:
        return None, True
    try:
        parsed = int(stripped)
    except ValueError:
        return None, False
    return (parsed, True) if parsed >= 0 else (None, False)


def _validate_sse_header_field(name: str, value: str) -> str:
    """拒绝 SSE 头部字段中包含 CR/LF 换行符以防止帧注入。"""
    if "\n" in value or "\r" in value:
        raise ValueError(f"SSE field '{name}' must not contain CR or LF characters")
    return value


def format_sse_heartbeat(comment: str = "ping") -> str:
    """格式化 SSE 心跳注释帧（默认 `: ping\\n\\n`）。"""
    safe_comment = _validate_sse_header_field("comment", comment)
    return f": {safe_comment}\n\n"


def format_sse_event(
    event_name: str,
    data: Mapping[str, JsonValue] | str,
    *,
    event_id: str | int | None = None,
    retry_ms: int | None = None,
    redactor: SecretRedactor | None = None,
) -> str:
    """将结构化载荷或纯文本编码为标准 SSE 线格式（id / event / retry / data）。"""
    safe_event = _validate_sse_header_field("event", event_name)
    lines: list[str] = []

    if event_id is not None:
        safe_id = _validate_sse_header_field("id", str(event_id))
        lines.append(f"id: {safe_id}")
    if safe_event:
        lines.append(f"event: {safe_event}")
    if retry_ms is not None:
        if retry_ms < 0:
            raise ValueError("retry_ms must be >= 0")
        lines.append(f"retry: {retry_ms}")

    if isinstance(data, str):
        serialized = redactor.redact_text(data) if redactor is not None else data
    else:
        payload: JsonValue = redactor.redact_value(data) if redactor is not None else dict(data)
        serialized = json.dumps(payload, ensure_ascii=False, separators=(",", ":"))

    normalized_data = serialized.replace("\r\n", "\n").replace("\r", "\n")
    lines.extend(f"data: {data_line}" for data_line in normalized_data.split("\n"))
    return "\n".join(lines) + "\n\n"


@dataclass(frozen=True, slots=True)
class DisconnectSignal:
    """内部订阅断开哨兵，用于确定性唤醒阻塞中的消费者。"""

    reason: str


class BoundedSubscriber[T]:
    """单个订阅者的有界异步队列句柄，支持慢消费者驱逐与优雅停机立即唤醒。"""

    def __init__(self, subscriber_id: str, *, maxsize: int) -> None:
        if maxsize < 1:
            raise ValueError("maxsize must be >= 1")
        self.subscriber_id = subscriber_id
        self.queue: asyncio.Queue[T | DisconnectSignal] = asyncio.Queue(maxsize=maxsize)
        self.evicted = False
        self.closed = False
        self.disconnect_reason: str | None = None

    def try_enqueue(self, item: T) -> bool:
        """非阻塞写入事件；若队列已满则返回 False，由调用方执行确定性驱逐。"""
        if self.closed or self.evicted:
            return False
        if self.queue.full():
            return False
        self.queue.put_nowait(item)
        return True

    def evict(self, reason: str = "slow_consumer") -> None:
        """清空积压事件并注入断开哨兵，使慢消费者下一次读取立即感知断开。"""
        if self.closed or self.evicted:
            return
        self.evicted = True
        self.disconnect_reason = reason
        self._drain_and_signal(reason)

    def close(self, reason: str = "closed") -> None:
        """幂等关闭订阅并立即唤醒阻塞在队列上的消费者。"""
        if self.closed:
            return
        self.closed = True
        if self.disconnect_reason is None:
            self.disconnect_reason = reason
        self._drain_and_signal(reason)

    def _drain_and_signal(self, reason: str) -> None:
        while not self.queue.empty():
            with contextlib.suppress(asyncio.QueueEmpty):
                self.queue.get_nowait()
        with contextlib.suppress(asyncio.QueueFull):
            self.queue.put_nowait(DisconnectSignal(reason=reason))


class _HeartbeatTick:
    """内部心跳超时哨兵。"""


_HEARTBEAT_TICK = _HeartbeatTick()


async def _poll_next_item[T: SseSerializable](
    next_item: Callable[[], Awaitable[T | None]],
    heartbeat_interval: float | None,
) -> T | _HeartbeatTick | None:
    """按可选超时轮询下一条事件，超时返回心跳哨兵。"""
    if heartbeat_interval is None:
        return await next_item()
    try:
        return await asyncio.wait_for(next_item(), timeout=heartbeat_interval)
    except TimeoutError:
        return _HEARTBEAT_TICK


async def stream_sse_items[T: SseSerializable](
    next_item: Callable[[], Awaitable[T | None]],
    is_done: Callable[[], bool],
    on_close: Callable[[], None],
    *,
    heartbeat_interval: float | None = None,
    redactor: SecretRedactor | None = None,
) -> AsyncIterator[str]:
    """统一将事件拉取器包装为带保活心跳与自动注销的 SSE 文本帧异步流。"""
    try:
        while True:
            polled = await _poll_next_item(next_item, heartbeat_interval)
            if isinstance(polled, _HeartbeatTick) and is_done():
                break
            if isinstance(polled, _HeartbeatTick):
                yield format_sse_heartbeat()
                continue
            if polled is None:
                break
            yield polled.to_sse(redactor=redactor)
    finally:
        on_close()
