"""一个 Agent 的后台 bash 进程及其读取游标。"""

import asyncio
import time
from collections import OrderedDict
from dataclasses import dataclass, field
from pathlib import Path

from loguru import logger

from ello_agent.environment import Process, ProcessOutput

DEFAULT_MAX_SHELLS = 256
DEFAULT_SHELL_TTL_SECONDS = 3600.0


@dataclass
class SessionShellState:
    """会话级前台 bash 状态：跨轮保持最新工作目录 `cwd`、导出变量增量 `env_delta` 与已取消变量 `unset_keys`。"""

    cwd: Path | None = None
    env_delta: dict[str, str] = field(default_factory=dict[str, str])
    unset_keys: set[str] = field(default_factory=set[str])


_KILL_TASKS: set[asyncio.Task[None]] = set()


def _on_kill_done(task: asyncio.Task[None], task_id: str) -> None:
    _KILL_TASKS.discard(task)
    if task.cancelled():
        return
    exc = task.exception()
    if exc is not None:
        logger.warning("Failed to kill evicted background shell task_id={}: {}", task_id, exc)


def _schedule_kill(process: Process, task_id: str) -> None:
    """在驱逐后台 shell 条目时异步终止其进程组，防止孤儿进程泄漏并消费异常。"""
    try:
        loop = asyncio.get_running_loop()
    except RuntimeError:
        logger.debug("No running event loop to kill evicted shell task_id={}", task_id)
        return
    task = loop.create_task(process.kill())
    _KILL_TASKS.add(task)
    task.add_done_callback(lambda done: _on_kill_done(done, task_id))


@dataclass
class _Shell:
    process: Process
    cursor: int = 0
    lock: asyncio.Lock = field(default_factory=asyncio.Lock)
    last_accessed: float = field(default_factory=time.monotonic)


class BackgroundShells:
    """一个 Agent 的后台 bash 进程及其读取游标，按 task_id 索引。

    每个进程只有一个游标：bash_output 与 bash 任务体的完成内容都经 `read_new` 推进它，
    每段输出只交给模型一次。条目在 Agent 生命周期内保留，进程结束后仍可读取，并受容量与 TTL 约束。
    """

    def __init__(self, *, max_shells: int = DEFAULT_MAX_SHELLS, ttl_seconds: float = DEFAULT_SHELL_TTL_SECONDS) -> None:
        self._shells: OrderedDict[str, _Shell] = OrderedDict()
        self._max_shells = max_shells
        self._ttl_seconds = ttl_seconds

    def add(self, task_id: str, process: Process) -> None:
        """登记 task_id 对应的后台进程。"""
        now = time.monotonic()
        self._evict(now)
        if self._max_shells > 0:
            while len(self._shells) >= self._max_shells:
                evicted_id, evicted_shell = self._shells.popitem(last=False)
                _schedule_kill(evicted_shell.process, evicted_id)
                logger.debug("Evicted oldest background shell task_id={}", evicted_id)
        self._shells[task_id] = _Shell(process, last_accessed=now)
        self._shells.move_to_end(task_id)

    def has(self, task_id: str) -> bool:
        """task_id 是否已登记为后台 bash 任务。"""
        return task_id in self._shells

    def process(self, task_id: str) -> Process:
        """task_id 对应的进程。

        Raises:
            KeyError: task_id 不是后台 bash 任务。
        """
        shell = self._shells[task_id]
        shell.last_accessed = time.monotonic()
        self._shells.move_to_end(task_id)
        return shell.process

    async def read_new(self, task_id: str, *, timeout: float = 0) -> ProcessOutput:
        """读取游标之后的输出并把游标推进到末尾；等待中被取消时游标不变。

        Raises:
            KeyError: task_id 不是后台 bash 任务。
        """
        shell = self._shells[task_id]
        shell.last_accessed = time.monotonic()
        self._shells.move_to_end(task_id)
        async with shell.lock:
            output = await shell.process.read(shell.cursor, timeout=timeout)
            shell.cursor = output.next_offset
        return output

    def _evict(self, now: float) -> None:
        cutoff = now - self._ttl_seconds
        evicted = 0
        while self._shells:
            oldest_id, oldest = next(iter(self._shells.items()))
            if oldest.last_accessed > cutoff:
                break
            self._shells.popitem(last=False)
            _schedule_kill(oldest.process, oldest_id)
            evicted += 1
        if evicted:
            logger.debug("Evicted {} expired background shells", evicted)
