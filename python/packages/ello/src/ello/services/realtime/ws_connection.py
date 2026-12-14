# pyright: strict
"""受管理的单个异步 WebSocket 连接封装（发送互斥锁、心跳状态与 JSON-RPC 关联）。"""

from __future__ import annotations

import asyncio
import json
import time
from collections.abc import Mapping

from pydantic import JsonValue

from ello.core.logging import log

from .ws_jsonrpc import JsonRpcCorrelator
from .ws_protocol import (
    WS_CLOSE_NORMAL,
    JsonRpcId,
    JsonRpcParams,
    MonotonicClockFn,
    WebSocketTransport,
    parse_json_object,
)


class ManagedWebSocket:
    """受管理的单个异步 WebSocket 连接，封装发送互斥锁、心跳状态与 JSON-RPC 关联器。"""

    def __init__(
        self,
        connection_id: str,
        channel: str,
        transport: WebSocketTransport,
        *,
        correlator: JsonRpcCorrelator,
        device_id: str | None = None,
        metadata: Mapping[str, JsonValue] | None = None,
        monotonic_clock: MonotonicClockFn = time.monotonic,
    ) -> None:
        self.connection_id = connection_id
        self.channel = channel
        self.metadata: dict[str, JsonValue] = dict(metadata) if metadata is not None else {}
        resolved_device_id = device_id
        if resolved_device_id is None:
            raw_meta_device = self.metadata.get("device_id")
            if isinstance(raw_meta_device, str) and raw_meta_device.strip():
                resolved_device_id = raw_meta_device.strip()
        self.device_id: str | None = resolved_device_id
        if resolved_device_id is not None:
            self.metadata["device_id"] = resolved_device_id
        self.correlator = correlator

        self._transport = transport
        self._monotonic = monotonic_clock
        self._send_lock = asyncio.Lock()
        self._closed = False
        self._close_code: int | None = None
        self._close_reason: str | None = None

        now = monotonic_clock()
        self._connected_at = now
        self._last_activity_at = now
        self._last_ping_sent_at: float | None = None
        self._awaiting_pong_since: float | None = None

    @property
    def is_closed(self) -> bool:
        """连接是否已关闭。"""
        return self._closed

    @property
    def close_code(self) -> int | None:
        """关闭状态码（未关闭时为 None）。"""
        return self._close_code

    @property
    def close_reason(self) -> str | None:
        """关闭原因（未关闭时为 None）。"""
        return self._close_reason

    @property
    def connected_at(self) -> float:
        """建连时的单调时钟时间戳。"""
        return self._connected_at

    @property
    def last_activity_at(self) -> float:
        """最近一次入站活动或 pong 的单调时钟时间戳。"""
        return self._last_activity_at

    @property
    def last_ping_sent_at(self) -> float | None:
        """最近一次发送 ping 帧的单调时钟时间戳（未发送时为 None）。"""
        return self._last_ping_sent_at

    @property
    def awaiting_pong_since(self) -> float | None:
        """当前等待 pong 的起始时间戳（未等待时为 None）。"""
        return self._awaiting_pong_since

    def record_activity(self) -> None:
        """刷新入站活动时间戳。"""
        self._last_activity_at = self._monotonic()

    def record_pong(self) -> None:
        """收到对端 pong 心跳回执，刷新活跃时间并清除等待标记。"""
        self._last_activity_at = self._monotonic()
        self._awaiting_pong_since = None

    async def send_text(self, data: str) -> None:
        """串行发送 UTF-8 文本帧，避免多协程并发交错写破坏帧边界。"""
        async with self._send_lock:
            if self._closed:
                raise RuntimeError(f"WebSocket connection {self.connection_id} is closed")
            await self._transport.send_text(data)

    async def send_bytes(self, data: bytes) -> None:
        """串行发送原始二进制帧（如 PTY UTF-8 字节流）。"""
        async with self._send_lock:
            if self._closed:
                raise RuntimeError(f"WebSocket connection {self.connection_id} is closed")
            await self._transport.send_bytes(data)

    async def send_json(self, payload: Mapping[str, JsonValue]) -> None:
        """将结构化字典序列化为紧凑 JSON 并串行发送。"""
        await self.send_text(json.dumps(dict(payload), ensure_ascii=False, separators=(",", ":")))

    async def send_ping(self) -> None:
        """向对端发送应用层 ping 帧并记录 pong 等待起点。"""
        now = self._monotonic()
        await self.send_json({"type": "ping", "ts": now})
        self._last_ping_sent_at = now
        if self._awaiting_pong_since is None:
            self._awaiting_pong_since = now

    async def receive_text(self) -> str:
        """接收一条文本帧并自动刷新活跃时间。"""
        text = await self._transport.receive_text()
        self.record_activity()
        return text

    async def receive_bytes(self) -> bytes:
        """接收一条二进制帧并自动刷新活跃时间。"""
        data = await self._transport.receive_bytes()
        self.record_activity()
        return data

    async def handle_control_text(self, raw_text: str) -> bool:
        """处理 ping/pong 心跳帧与 JSON-RPC 2.0 协议帧；非控制帧返回 False 交由业务层消费。"""
        self.record_activity()
        payload = parse_json_object(raw_text)
        if payload is None:
            return False

        msg_type = payload.get("type")
        if msg_type == "pong":
            self.record_pong()
            return True
        if msg_type == "ping":
            await self.send_json({"type": "pong"})
            return True
        if payload.get("jsonrpc") == "2.0":
            return await self.correlator.handle_text(raw_text, self.send_text)
        return False

    async def rpc_call(
        self,
        method: str,
        params: JsonRpcParams = None,
        *,
        timeout: float = 30.0,
        request_id: JsonRpcId | None = None,
    ) -> JsonValue:
        """经本连接发起 JSON-RPC 2.0 请求并等待对端结果。"""
        return await self.correlator.call(
            self.send_text,
            method,
            params,
            timeout=timeout,
            request_id=request_id,
        )

    async def rpc_notify(self, method: str, params: JsonRpcParams = None) -> None:
        """经本连接发送 JSON-RPC 2.0 单向通知。"""
        await self.correlator.notify(self.send_text, method, params)

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str = "") -> None:
        """幂等关闭连接、取消全部在途 JSON-RPC 请求并释放传输。"""
        if self._closed:
            return
        self._closed = True
        self._close_code = code
        self._close_reason = reason
        self.correlator.cancel_all(reason or f"WebSocket closed ({code})")
        async with self._send_lock:
            try:
                await self._transport.close(code=code, reason=reason)
            except (OSError, RuntimeError) as exc:
                log.debug(
                    "关闭 WebSocket 传输时连接已断开",
                    event_name="ws_transport_already_closed",
                    connection_id=self.connection_id,
                    error=str(exc),
                )
