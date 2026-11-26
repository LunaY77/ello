"""按交付边界管理 steer、follow_up 和后台任务完成通知。

- steer 与任务完成通知在下一次模型请求前交付；
- follow_up 在当前运行结束后，作为下一轮运行的首批交付。
"""

import asyncio
import hashlib
import time
from collections import OrderedDict
from dataclasses import dataclass
from uuid import uuid4

from loguru import logger
from pydantic import TypeAdapter

from ello_agent.images import UserInput

from .model import QueueItem, QueueKind, QueueReceipt, QueueSnapshot

_STEER_KINDS: frozenset[QueueKind] = frozenset({"steer", "task_completion"})
_USER_KINDS: frozenset[QueueKind] = frozenset({"steer", "follow_up"})
_ALL_KINDS: frozenset[QueueKind] = _STEER_KINDS | _USER_KINDS
_USER_INPUT_ADAPTER: TypeAdapter[UserInput] = TypeAdapter(UserInput)

DEFAULT_MAX_ACCEPTED = 1024
DEFAULT_ACCEPTED_TTL_SECONDS = 3600.0


@dataclass(frozen=True)
class _AcceptedRecord:
    sequence: int
    kind: QueueKind
    digest: str
    task_id: str | None
    accepted_at: float


def _content_digest(content: UserInput) -> str:
    payload = content.encode("utf-8") if isinstance(content, str) else _USER_INPUT_ADAPTER.dump_json(content)
    return hashlib.sha256(payload).hexdigest()


class SteerQueue:
    """单个 Agent 的输入队列；同一幂等标识只会入队一次（撤回后可以再次入队）。"""

    def __init__(
        self,
        *,
        max_accepted: int = DEFAULT_MAX_ACCEPTED,
        accepted_ttl_seconds: float = DEFAULT_ACCEPTED_TTL_SECONDS,
    ) -> None:
        self._pending: list[QueueItem] = []
        self._accepted: OrderedDict[tuple[bool, str], _AcceptedRecord] = OrderedDict()
        self._max_accepted = max_accepted
        self._accepted_ttl_seconds = accepted_ttl_seconds
        self._sequence = 0
        self._nonempty = asyncio.Event()
        self._closed = False

    def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """接收在下一次模型请求前交付的输入。"""
        return self._enqueue("steer", content, idempotency_id)

    def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """接收在当前运行结束后交付的输入。"""
        return self._enqueue("follow_up", content, idempotency_id)

    def task_completion(self, task_id: str, content: str) -> QueueReceipt | None:
        """接收后台任务的完成通知，按 steer 边界交付；队列关闭后丢弃并返回 None。"""
        if self._closed:
            return None
        return self._enqueue("task_completion", content, f"task:{task_id}", task_id)

    def close(self) -> None:
        """之后到达的任务完成通知被丢弃；Agent 关闭时调用。"""
        self._closed = True
        logger.debug("SteerQueue closed with {} pending items", len(self._pending))

    def has_steer(self) -> bool:
        """是否有需要模型在本轮继续处理的输入（steer 或任务完成通知）。"""
        return any(item.kind in _STEER_KINDS for item in self._pending)

    def has_pending(self) -> bool:
        """是否有任何待交付的项。"""
        return bool(self._pending)

    async def wait_nonempty(self) -> None:
        """队列非空时返回，不取出队列项。"""
        while not self._pending:
            self._nonempty.clear()
            await self._nonempty.wait()

    def drain_all(self) -> tuple[QueueItem, ...]:
        """按接收顺序取出全部待交付项；运行的第一次模型请求前调用。"""
        return self._drain(_ALL_KINDS)

    def drain_steer(self) -> tuple[QueueItem, ...]:
        """取出 steer 与任务完成通知。"""
        return self._drain(_STEER_KINDS)

    def withdraw(self) -> tuple[QueueItem, ...]:
        """撤回全部 steer 与 follow_up，保留任务完成通知；撤回的幂等标识可以再次使用。"""
        withdrawn = self._drain(_USER_KINDS)
        for item in withdrawn:
            self._accepted.pop((False, item.idempotency_id), None)
        if withdrawn:
            logger.debug("Withdrew {} user items from SteerQueue", len(withdrawn))
        return withdrawn

    def snapshot(self) -> QueueSnapshot:
        """返回仍待交付的输入。"""
        return QueueSnapshot(tuple(self._pending))

    def _enqueue(
        self,
        kind: QueueKind,
        content: UserInput,
        idempotency_id: str | None,
        task_id: str | None = None,
    ) -> QueueReceipt:
        now = time.monotonic()
        self._evict_accepted(now)
        if idempotency_id is not None:
            scope_key = (task_id is not None, idempotency_id)
            digest = _content_digest(content)
            if (known := self._accepted.get(scope_key)) is not None:
                if (known.kind, known.digest, known.task_id) != (kind, digest, task_id):
                    logger.warning("Idempotency conflict on key={} kind={}", idempotency_id, kind)
                    raise ValueError("Idempotency ID already used for different input")
                self._accepted.move_to_end(scope_key)
                logger.debug("Deduplicated {} item key={} seq={}", kind, idempotency_id, known.sequence)
                return QueueReceipt(known.sequence, idempotency_id)
            self._sequence += 1
            item = QueueItem(self._sequence, kind, content, idempotency_id, task_id)
            if self._max_accepted > 0:
                while len(self._accepted) >= self._max_accepted:
                    self._accepted.popitem(last=False)
                self._accepted[scope_key] = _AcceptedRecord(self._sequence, kind, digest, task_id, now)
        else:
            key = uuid4().hex
            self._sequence += 1
            item = QueueItem(self._sequence, kind, content, key, task_id)
        self._pending.append(item)
        self._nonempty.set()
        logger.debug("Enqueued {} item seq={} task_id={}", kind, item.sequence, task_id)
        return QueueReceipt(item.sequence, item.idempotency_id)

    def _evict_accepted(self, now: float) -> None:
        cutoff = now - self._accepted_ttl_seconds
        while self._accepted:
            _, oldest = next(iter(self._accepted.items()))
            if oldest.accepted_at > cutoff:
                break
            self._accepted.popitem(last=False)

    def _drain(self, kinds: frozenset[QueueKind]) -> tuple[QueueItem, ...]:
        ready = tuple(item for item in self._pending if item.kind in kinds)
        self._pending = [item for item in self._pending if item.kind not in kinds]
        return ready
