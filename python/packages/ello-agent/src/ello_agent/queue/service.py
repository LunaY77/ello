"""按交付边界管理 steer、follow_up、后台任务完成通知和用户 shell 命令的输出。

- steer、任务完成通知与 shell 输出在下一次模型请求前交付；
- follow_up 在当前运行结束后，作为下一轮运行的首批交付；
- 运行收尾时仍未交付的 shell 输出直接追加进历史，不引起新的模型请求。
"""

import asyncio
from uuid import uuid4

from ello_agent.images import UserInput
from ello_agent.messages import ShellRun

from .model import QueueItem, QueueKind, QueueReceipt, QueueSnapshot

_STEER_KINDS: frozenset[QueueKind] = frozenset({"steer", "task_completion", "shell_output"})
_CONTINUE_KINDS: frozenset[QueueKind] = frozenset({"steer", "task_completion"})
_USER_KINDS: frozenset[QueueKind] = frozenset({"steer", "follow_up"})
_ALL_KINDS: frozenset[QueueKind] = _STEER_KINDS | _USER_KINDS


class SteerQueue:
    """单个 Agent 的输入队列；同一幂等标识只会入队一次（撤回后可以再次入队）。"""

    def __init__(self) -> None:
        self._pending: list[QueueItem] = []
        self._accepted: dict[str, QueueItem] = {}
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

    def shell_output(self, text: str, *, item_id: str, command: str, exit_code: int) -> QueueReceipt:
        """接收一条用户 shell 命令的输出，按 steer 边界交付，但不使模型继续回答。"""
        return self._enqueue("shell_output", text, item_id, shell=ShellRun(command=command, exit_code=exit_code))

    def close(self) -> None:
        """之后到达的任务完成通知被丢弃；Agent 关闭时调用。"""
        self._closed = True

    def has_steer(self) -> bool:
        """是否有需要模型在本轮继续处理的输入（steer 或任务完成通知）。"""
        return any(item.kind in _CONTINUE_KINDS for item in self._pending)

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
        """取出 steer、任务完成通知和 shell 输出。"""
        return self._drain(_STEER_KINDS)

    def drain_shell(self) -> tuple[QueueItem, ...]:
        """取出 shell 输出；运行收尾时调用。"""
        return self._drain(frozenset({"shell_output"}))

    def withdraw(self) -> tuple[QueueItem, ...]:
        """撤回全部 steer 与 follow_up，保留任务完成通知与 shell 输出；撤回的幂等标识可以再次使用。"""
        withdrawn = self._drain(_USER_KINDS)
        for item in withdrawn:
            del self._accepted[item.idempotency_id]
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
        *,
        shell: ShellRun | None = None,
    ) -> QueueReceipt:
        key = idempotency_id or uuid4().hex
        if (known := self._accepted.get(key)) is not None:
            if (known.kind, known.content, known.task_id) != (kind, content, task_id):
                raise ValueError("Idempotency ID already used for different input")
            return QueueReceipt(known.sequence, key)
        self._sequence += 1
        item = QueueItem(self._sequence, kind, content, key, task_id, shell)
        self._accepted[key] = item
        self._pending.append(item)
        self._nonempty.set()
        return QueueReceipt(item.sequence, key)

    def _drain(self, kinds: frozenset[QueueKind]) -> tuple[QueueItem, ...]:
        ready = tuple(item for item in self._pending if item.kind in kinds)
        self._pending = [item for item in self._pending if item.kind not in kinds]
        return ready
