"""InputQueue 的内存实现与文件实现。"""

import asyncio
import json
import os
import re
from collections.abc import Collection
from pathlib import Path

from ello.runtime import QueuedInput

_SESSION_ID = re.compile(r"[0-9a-f]{32}")


class MemoryInputQueue:
    """进程内的输入队列；进程退出即丢失。用于测试与嵌入。"""

    def __init__(self) -> None:
        self._queues: dict[str, list[QueuedInput]] = {}

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """入队；同一 id 已在队列中时返回 False。

        Raises:
            ValueError: 同一 id 的输入内容不同。
        """
        queue = self._queues.setdefault(session_id, [])
        return _append(queue, item)

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """未交付的输入，按接收顺序。"""
        return list(self._queues.get(session_id, ()))

    async def remove(self, session_id: str, input_ids: Collection[str]) -> None:
        """移除这些 id。"""
        if (queue := self._queues.get(session_id)) is not None:
            queue[:] = [item for item in queue if item.id not in input_ids]
            if not queue:
                del self._queues[session_id]

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """移除并返回全部未交付的输入。"""
        return self._queues.pop(session_id, [])

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话。"""
        return list(self._queues)

    async def delete(self, session_id: str) -> None:
        """删除该会话的队列。"""
        self._queues.pop(session_id, None)


class FileInputQueue:
    """每个会话一个 `<root>/<session_id>.json`：未交付输入的列表，按接收顺序。

    每次修改先写同目录的临时文件、fsync，再原子替换；队列为空时删除文件。同一个 root 同时只能有一个进程使用。
    """

    def __init__(self, root: Path) -> None:
        self._root = root
        self._lock = asyncio.Lock()

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """入队并持久化；同一 id 已在队列中时返回 False。

        Raises:
            ValueError: 同一 id 的输入内容不同。
        """
        async with self._lock:
            queue = await asyncio.to_thread(self._read, session_id)
            if not _append(queue, item):
                return False
            await asyncio.to_thread(self._write, session_id, queue)
            return True

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """未交付的输入，按接收顺序。"""
        return await asyncio.to_thread(self._read, session_id)

    async def remove(self, session_id: str, input_ids: Collection[str]) -> None:
        """移除这些 id 并持久化；没有变化时不写文件。"""
        async with self._lock:
            queue = await asyncio.to_thread(self._read, session_id)
            kept = [item for item in queue if item.id not in input_ids]
            if len(kept) != len(queue):
                await asyncio.to_thread(self._write, session_id, kept)

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """移除并返回全部未交付的输入。"""
        async with self._lock:
            queue = await asyncio.to_thread(self._read, session_id)
            if queue:
                await asyncio.to_thread(self._write, session_id, [])
            return queue

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话：root 下的队列文件。"""
        return await asyncio.to_thread(self._sessions)

    async def delete(self, session_id: str) -> None:
        """删除该会话的队列文件。"""
        async with self._lock:
            await asyncio.to_thread(self._write, session_id, [])

    def _path(self, session_id: str) -> Path:
        if not _SESSION_ID.fullmatch(session_id):
            raise ValueError(f"Invalid session id: {session_id!r}")
        return self._root / f"{session_id}.json"

    def _read(self, session_id: str) -> list[QueuedInput]:
        try:
            data = json.loads(self._path(session_id).read_bytes())
        except FileNotFoundError:
            return []
        return [QueuedInput.model_validate(item) for item in data]

    def _write(self, session_id: str, queue: list[QueuedInput]) -> None:
        path = self._path(session_id)
        if not queue:
            path.unlink(missing_ok=True)
            return
        path.parent.mkdir(parents=True, exist_ok=True)
        temporary = path.with_suffix(".tmp")
        data = json.dumps([item.model_dump(mode="json") for item in queue], ensure_ascii=False).encode()
        with temporary.open("wb") as file:
            file.write(data)
            file.flush()
            os.fsync(file.fileno())
        temporary.replace(path)

    def _sessions(self) -> list[str]:
        if not self._root.is_dir():
            return []
        return [path.stem for path in self._root.glob("*.json") if _SESSION_ID.fullmatch(path.stem)]


def _append(queue: list[QueuedInput], item: QueuedInput) -> bool:
    for existing in queue:
        if existing.id == item.id:
            if existing != item:
                raise ValueError(f"Input id {item.id!r} was already used for a different input")
            return False
    queue.append(item)
    return True
