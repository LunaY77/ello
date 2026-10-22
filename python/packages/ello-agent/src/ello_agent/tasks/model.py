"""后台工具和子 Agent 共用的任务状态。"""

from dataclasses import dataclass
from enum import StrEnum
from typing import Literal


class TaskStatus(StrEnum):
    """后台任务生命周期；completed、failed、cancelled、uncertain 为终态。"""

    ACCEPTED = "accepted"
    RUNNING = "running"
    COMPLETED = "completed"
    FAILED = "failed"
    CANCEL_REQUESTED = "cancel_requested"
    CANCELLED = "cancelled"
    UNCERTAIN = "uncertain"


@dataclass(frozen=True)
class TaskRef:
    """任务的稳定标识和归属。"""

    task_id: str
    kind: Literal["tool", "agent"]
    owner_agent_id: str


@dataclass(frozen=True)
class TaskResult:
    """任务终态及模型可读的结果正文。"""

    ref: TaskRef
    status: TaskStatus
    content: str | None = None


@dataclass(frozen=True)
class TaskEvent:
    """任务内按序编号的一次状态变化。"""

    sequence: int
    status: TaskStatus
