"""Server 级内存任务注册表：提交、查询、等待、取消和状态事件。"""

import asyncio
import time
from collections import deque
from collections.abc import AsyncIterator, Awaitable, Callable
from dataclasses import dataclass, field
from typing import Literal
from uuid import uuid4

from loguru import logger

from .model import TaskEvent, TaskRef, TaskResult, TaskStatus

TaskExecutor = Callable[[], Awaitable[str]]
CompletionCallback = Callable[[TaskResult], None]

DEFAULT_MAX_TERMINAL_RECORDS = 1024
DEFAULT_TERMINAL_TTL_SECONDS = 3600.0


@dataclass
class _Record:
    ref: TaskRef
    on_complete: CompletionCallback | None
    status: TaskStatus = TaskStatus.ACCEPTED
    events: list[TaskEvent] = field(default_factory=list[TaskEvent])
    # 每次状态变化都会 set 当前 Event 并换上新的，订阅者先取 Event 再读事件，不会漏唤醒。
    changed: asyncio.Event = field(default_factory=asyncio.Event)
    finished: asyncio.Event = field(default_factory=asyncio.Event)
    result: TaskResult | None = None
    runner: asyncio.Task[None] | None = None
    finished_at: float | None = None

    @property
    def done(self) -> bool:
        return self.result is not None


class TaskRegistry:
    """跨 Agent 管理后台任务；工具任务和 Agent 任务共享同一套状态与取消语义。"""

    def __init__(
        self,
        *,
        max_terminal_records: int = DEFAULT_MAX_TERMINAL_RECORDS,
        terminal_ttl_seconds: float = DEFAULT_TERMINAL_TTL_SECONDS,
    ) -> None:
        self._records: dict[str, _Record] = {}
        self._terminal_order: deque[str] = deque()
        self._max_terminal_records = max_terminal_records
        self._terminal_ttl_seconds = terminal_ttl_seconds

    def submit(
        self,
        executor: TaskExecutor,
        *,
        owner_agent_id: str,
        kind: Literal["tool", "agent"] = "tool",
        task_id: str | None = None,
        on_complete: CompletionCallback | None = None,
    ) -> TaskRef:
        """提交后台执行；重复的 task_id 返回原任务，不会启动第二个任务。

        Raises:
            ValueError: task_id 已属于其他 Agent 或其他任务类别。
        """
        task_id = task_id or uuid4().hex
        if (existing := self._records.get(task_id)) is not None:
            if (existing.ref.owner_agent_id, existing.ref.kind) != (owner_agent_id, kind):
                raise ValueError("Task ID belongs to another owner or task kind")
            return existing.ref
        self._evict_terminal(time.monotonic())
        record = _Record(TaskRef(task_id, kind, owner_agent_id), on_complete)
        self._records[task_id] = record
        self._record_event(record, TaskStatus.ACCEPTED)
        record.runner = asyncio.create_task(self._execute(record, executor))
        logger.debug("Submitted background task id={} kind={} owner={}", task_id, kind, owner_agent_id)
        return record.ref

    def reference(self, task_id: str) -> TaskRef:
        """读取任务引用。

        Raises:
            KeyError: 任务不存在。
        """
        return self._records[task_id].ref

    def status(self, task_id: str) -> TaskStatus:
        """读取任务当前状态。

        Raises:
            KeyError: 任务不存在。
        """
        return self._records[task_id].status

    async def wait(self, task_id: str) -> TaskResult:
        """等待任务进入终态。

        Raises:
            KeyError: 任务不存在。
        """
        record = self._records[task_id]
        await record.finished.wait()
        if record.result is None:
            raise RuntimeError(f"Task {task_id} finished without a result")
        return record.result

    def cancel(self, task_id: str) -> TaskStatus:
        """请求取消任务并返回请求后的状态；不承诺已发生的副作用被撤销。

        Raises:
            KeyError: 任务不存在。
        """
        record = self._records[task_id]
        if record.done or record.status == TaskStatus.CANCEL_REQUESTED:
            return record.status
        not_started = record.status == TaskStatus.ACCEPTED
        self._record_event(record, TaskStatus.CANCEL_REQUESTED)
        logger.debug("Cancelling background task id={} not_started={}", task_id, not_started)
        if record.runner is not None:
            record.runner.cancel()
        # 尚未开始执行的协程被取消时不会进入 _execute 的异常处理，需要在这里收口。
        if not_started:
            self._finish(record, TaskStatus.CANCELLED)
        return record.status

    async def cancel_owner(self, owner_agent_id: str) -> None:
        """取消该 Agent 拥有的全部未结束任务并等待它们结束；这些任务的完成回调不再调用。"""
        records = [r for r in self._records.values() if r.ref.owner_agent_id == owner_agent_id and not r.done]
        for record in records:
            record.on_complete = None
            self.cancel(record.ref.task_id)
        runners = [record.runner for record in records if record.runner is not None]
        await asyncio.gather(*runners, return_exceptions=True)

    def mark_uncertain(self, task_id: str) -> None:
        """副作用结果无法确认时，把任务置为 uncertain 终态。

        Raises:
            KeyError: 任务不存在。
            ValueError: 任务已经结束。
        """
        record = self._records[task_id]
        if record.done:
            raise ValueError("Task already finished")
        logger.warning("Marking background task id={} as uncertain", task_id)
        try:
            self._finish(record, TaskStatus.UNCERTAIN)
        finally:
            if record.runner is not None:
                record.runner.cancel()

    async def events(self, task_id: str) -> AsyncIterator[TaskEvent]:
        """按序产出已有和后续的状态事件，任务结束后停止。

        Raises:
            KeyError: 任务不存在。
        """
        record = self._records[task_id]
        offset = 0
        while True:
            changed = record.changed
            while offset < len(record.events):
                offset += 1
                yield record.events[offset - 1]
            if record.done:
                return
            await changed.wait()

    async def _execute(self, record: _Record, executor: TaskExecutor) -> None:
        self._record_event(record, TaskStatus.RUNNING)
        try:
            content = await executor()
        except asyncio.CancelledError:
            self._finish(record, TaskStatus.CANCELLED)
        except Exception:  # noqa: BLE001  # 后台任务执行边界捕获全部未知异常并转 FAILED 状态
            logger.exception("Background task {} failed", record.ref.task_id)
            self._finish(record, TaskStatus.FAILED)
        else:
            self._finish(record, TaskStatus.COMPLETED, content)

    def _finish(self, record: _Record, status: TaskStatus, content: str | None = None) -> None:
        if record.done:
            return
        now = time.monotonic()
        record.result = TaskResult(record.ref, status, content)
        record.finished_at = now
        self._record_event(record, status)
        record.finished.set()
        self._terminal_order.append(record.ref.task_id)
        logger.debug("Finished background task id={} status={}", record.ref.task_id, status.value)
        if record.on_complete is not None:
            try:
                record.on_complete(record.result)
            except Exception:  # noqa: BLE001  # 完成回调异常隔离，不得影响任务表清理
                logger.exception("Task {} completion callback failed", record.ref.task_id)
        self._evict_terminal(now)

    def _evict_terminal(self, now: float) -> None:
        cutoff = now - self._terminal_ttl_seconds
        evicted = 0
        while self._terminal_order:
            oldest_id = self._terminal_order[0]
            record = self._records.get(oldest_id)
            if record is None or not record.done:
                self._terminal_order.popleft()
                continue
            expired = record.finished_at is not None and record.finished_at <= cutoff
            over_cap = len(self._terminal_order) > self._max_terminal_records
            if not expired and not over_cap:
                break
            self._terminal_order.popleft()
            self._records.pop(oldest_id, None)
            evicted += 1
        if evicted:
            logger.debug("Evicted {} terminal task records", evicted)

    def _record_event(self, record: _Record, status: TaskStatus) -> None:
        record.status = status
        record.events.append(TaskEvent(len(record.events) + 1, status))
        record.changed.set()
        record.changed = asyncio.Event()
