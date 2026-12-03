# pyright: strict
"""Browser / HostBridge 离线单元测试共用替身（FakeCommandRunner、FakeClock、FakeWebSocketTransport）。"""

from __future__ import annotations

import asyncio
import json
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

from ello.services.browser import SubprocessResult
from ello.services.realtime import WS_CLOSE_NORMAL


class FakeClock:
    """可手动推进的确定性 UTC 时钟替身。"""

    def __init__(self, start: datetime | None = None) -> None:
        self.now = start or datetime(2026, 12, 2, 10, 0, tzinfo=UTC)

    def tick(self, seconds: float = 1.0) -> None:
        self.now += timedelta(seconds=seconds)

    def __call__(self) -> datetime:
        return self.now


class FakeMonotonic:
    """可手动推进的确定性单调时钟替身。"""

    def __init__(self, start: float = 100.0) -> None:
        self.value = start

    def advance(self, seconds: float) -> None:
        self.value += seconds

    def __call__(self) -> float:
        return self.value


@dataclass(slots=True)
class RecordedCommand:
    """记录单次 `agent-browser` CLI 调用的完整入参（供断言 `--cdp`/`--profile`/`stdin`）。"""

    argv: tuple[str, ...]
    stdin_data: bytes | None
    env: dict[str, str] | None
    timeout: float


type RunnerHandler = Callable[[Sequence[str], bytes | None], SubprocessResult]


class FakeCommandRunner:
    """实现 `CommandRunner` 协议的离线测试替身，不拉起真实浏览器进程。"""

    def __init__(self, handler: RunnerHandler | None = None) -> None:
        self._handler = handler
        self.calls: list[RecordedCommand] = []
        self.closed = False
        self._queue: list[SubprocessResult] = []

    def enqueue(self, result: SubprocessResult) -> None:
        """预置下一次调用返回的结果。"""
        self._queue.append(result)

    def enqueue_json(self, payload: Mapping[str, Any], *, returncode: int = 0, stderr: str = "") -> None:
        """预置下一次调用返回的 JSON stdout。"""
        self._queue.append(
            SubprocessResult(
                returncode=returncode,
                stdout=json.dumps(dict(payload), ensure_ascii=False),
                stderr=stderr,
                pid=4242,
            )
        )

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        _ = cwd
        self.calls.append(
            RecordedCommand(
                argv=tuple(argv),
                stdin_data=stdin_data,
                env=dict(env) if env is not None else None,
                timeout=timeout,
            )
        )
        if self._queue:
            return self._queue.pop(0)
        if self._handler is not None:
            return self._handler(argv, stdin_data)
        return SubprocessResult(
            returncode=0,
            stdout=json.dumps({"ok": True, "output": "ok", "url": "http://localhost:5173", "title": "Local App"}),
            pid=4242,
        )

    async def close(self) -> None:
        self.closed = True


class FakeWebSocketTransport:
    """实现 `WebSocketTransport` 协议的内存异步测试替身。"""

    def __init__(self) -> None:
        self.accepted = False
        self.subprotocol: str | None = None
        self.closed = False
        self.close_code: int | None = None
        self.close_reason: str | None = None
        self.sent_text: list[str] = []
        self.sent_bytes: list[bytes] = []
        self._incoming_text: asyncio.Queue[str | None] = asyncio.Queue()
        self._incoming_bytes: asyncio.Queue[bytes] = asyncio.Queue()
        self._on_send: Callable[[str], None] | None = None

    def set_on_send(self, callback: Callable[[str], None]) -> None:
        """设置服务端发送文本帧时的即时钩子（供自动回传 JSON-RPC 响应）。"""
        self._on_send = callback

    async def accept(self, subprotocol: str | None = None) -> None:
        self.accepted = True
        self.subprotocol = subprotocol

    async def close(self, code: int = WS_CLOSE_NORMAL, reason: str | None = None) -> None:
        self.closed = True
        self.close_code = code
        self.close_reason = reason
        self._incoming_text.put_nowait(None)

    async def send_text(self, data: str) -> None:
        if self.closed:
            raise RuntimeError("transport closed")
        self.sent_text.append(data)
        if self._on_send is not None:
            self._on_send(data)

    async def send_bytes(self, data: bytes) -> None:
        if self.closed:
            raise RuntimeError("transport closed")
        self.sent_bytes.append(data)

    async def receive_text(self) -> str:
        item = await self._incoming_text.get()
        if item is None:
            raise RuntimeError("transport closed")
        return item

    async def receive_bytes(self) -> bytes:
        return await self._incoming_bytes.get()

    def push_text(self, data: str) -> None:
        self._incoming_text.put_nowait(data)

    def push_json(self, payload: Mapping[str, Any]) -> None:
        self._incoming_text.put_nowait(json.dumps(dict(payload), ensure_ascii=False))

    def push_eof(self) -> None:
        self._incoming_text.put_nowait(None)
