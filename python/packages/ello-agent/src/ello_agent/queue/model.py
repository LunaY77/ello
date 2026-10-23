"""SteerQueue 的队列项和接收回执。"""

from dataclasses import dataclass
from typing import Literal

from ello_agent.images import UserInput
from ello_agent.messages import ShellRun

QueueKind = Literal["steer", "follow_up", "task_completion", "shell_output"]


@dataclass(frozen=True)
class QueueItem:
    """一条按序、可幂等交付的 Agent 输入；任务完成通知与 shell 输出的 content 总是文本。

    `shell` 只在 shell 输出上出现，交付时写在 user 消息上；交付的每条 user 消息带 `input_id = idempotency_id`。
    """

    sequence: int
    kind: QueueKind
    content: UserInput
    idempotency_id: str
    task_id: str | None = None
    shell: ShellRun | None = None


@dataclass(frozen=True)
class QueueReceipt:
    """输入已入队的确认。"""

    sequence: int
    idempotency_id: str


@dataclass(frozen=True)
class QueueSnapshot:
    """仍待交付的输入。"""

    pending: tuple[QueueItem, ...]
