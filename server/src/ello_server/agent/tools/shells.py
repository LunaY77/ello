"""一个 Agent 的后台 bash 进程及其读取游标。"""

import asyncio
from dataclasses import dataclass, field

from ello_server.environment import Process, ProcessOutput


@dataclass
class _Shell:
    process: Process
    cursor: int = 0
    lock: asyncio.Lock = field(default_factory=asyncio.Lock)


class BackgroundShells:
    """一个 Agent 的后台 bash 进程及其读取游标，按 task_id 索引。

    每个进程只有一个游标：bash_output 与 bash 任务体的完成内容都经 `read_new` 推进它，
    每段输出只交给模型一次。条目在 Agent 生命周期内保留，进程结束后仍可读取。
    """

    def __init__(self) -> None:
        self._shells: dict[str, _Shell] = {}

    def add(self, task_id: str, process: Process) -> None:
        """登记 task_id 对应的后台进程。"""
        self._shells[task_id] = _Shell(process)

    def process(self, task_id: str) -> Process:
        """task_id 对应的进程。

        Raises:
            KeyError: task_id 不是后台 bash 任务。
        """
        return self._shells[task_id].process

    async def read_new(self, task_id: str, *, timeout: float = 0) -> ProcessOutput:
        """读取游标之后的输出并把游标推进到末尾；等待中被取消时游标不变。

        Raises:
            KeyError: task_id 不是后台 bash 任务。
        """
        shell = self._shells[task_id]
        async with shell.lock:
            output = await shell.process.read(shell.cursor, timeout=timeout)
            shell.cursor = output.next_offset
        return output
