# pyright: strict
"""PTY 客户端流式订阅句柄。"""

from __future__ import annotations

import asyncio
from typing import Protocol

from ello.services.workspace.pty.models import PtyStreamItem


class _UnsubscribeTarget(Protocol):
    def unsubscribe(self, queue: asyncio.Queue[PtyStreamItem]) -> None: ...


class PtySubscription:
    """单个客户端挂载到 PTY 终端的订阅句柄：携带原子 128KB 回放快照与实时输出队列。"""

    def __init__(
        self,
        session: _UnsubscribeTarget,
        queue: asyncio.Queue[PtyStreamItem],
        *,
        replay_bytes: bytes,
        exited: bool,
        exit_code: int | None,
    ) -> None:
        self._session = session
        self.queue = queue
        self.replay_bytes = replay_bytes
        self.exited = exited
        self.exit_code = exit_code
        self._closed = False

    def close(self) -> None:
        """幂等注销订阅队列；绝不终止底层 PTY 进程。"""
        if self._closed:
            return
        self._closed = True
        self._session.unsubscribe(self.queue)


__all__ = ["PtySubscription"]
