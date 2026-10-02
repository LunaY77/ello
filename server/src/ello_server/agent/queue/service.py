"""按交付边界管理 steer、follow_up 和后台任务完成通知。

- steer 与任务完成通知在下一次模型请求前交付；
- follow_up 在当前运行结束后交付。
"""

from uuid import uuid4

from ello_server.agent.images import UserInput

from .model import QueueItem, QueueKind, QueueReceipt, QueueSnapshot

_STEER_KINDS: frozenset[QueueKind] = frozenset({"steer", "task_completion"})


class SteerQueue:
    """单个 Agent 的输入队列；同一幂等标识只会入队一次。"""

    def __init__(self) -> None:
        self._pending: list[QueueItem] = []
        self._accepted: dict[str, QueueItem] = {}

    def steer(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """接收在下一次模型请求前交付的输入。"""
        return self._enqueue("steer", content, idempotency_id)

    def follow_up(self, content: UserInput, idempotency_id: str | None = None) -> QueueReceipt:
        """接收在当前运行结束后交付的输入。"""
        return self._enqueue("follow_up", content, idempotency_id)

    def task_completion(self, task_id: str, content: str) -> QueueReceipt:
        """接收后台任务的完成通知，按 steer 边界交付。"""
        return self._enqueue("task_completion", content, f"task:{task_id}", task_id)

    def has_steer(self) -> bool:
        """是否有等待下一次模型请求的输入。"""
        return any(item.kind in _STEER_KINDS for item in self._pending)

    def drain_steer(self) -> tuple[QueueItem, ...]:
        """取出 steer 和任务完成通知。"""
        return self._drain(_STEER_KINDS)

    def drain_follow_up(self) -> tuple[QueueItem, ...]:
        """取出 follow_up。"""
        return self._drain(frozenset({"follow_up"}))

    def snapshot(self) -> QueueSnapshot:
        """返回仍待交付的输入。"""
        return QueueSnapshot(tuple(self._pending))

    def _enqueue(
        self, kind: QueueKind, content: UserInput, idempotency_id: str | None, task_id: str | None = None
    ) -> QueueReceipt:
        key = idempotency_id or uuid4().hex
        if (known := self._accepted.get(key)) is not None:
            if (known.kind, known.content, known.task_id) != (kind, content, task_id):
                raise ValueError("Idempotency ID already used for different input")
            return QueueReceipt(known.sequence, key)
        item = QueueItem(len(self._accepted) + 1, kind, content, key, task_id)
        self._accepted[key] = item
        self._pending.append(item)
        return QueueReceipt(item.sequence, key)

    def _drain(self, kinds: frozenset[QueueKind]) -> tuple[QueueItem, ...]:
        ready = tuple(item for item in self._pending if item.kind in kinds)
        self._pending = [item for item in self._pending if item.kind not in kinds]
        return ready
