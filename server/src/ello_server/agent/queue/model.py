"""SteerQueue 的队列项和接收回执。"""

from dataclasses import dataclass
from typing import Literal

from ello_server.agent.images import UserInput

INPUT_ID_METADATA = "input_ids"
"""交付请求 `ModelRequest.metadata` 中的键：本条请求交付的队列输入 id 列表，按顺序。"""

QueueKind = Literal["steer", "follow_up", "task_completion", "shell_output"]

SHELL_METADATA = "shell"
"""交付请求 `ModelRequest.metadata` 中的键：用户 shell 命令 id 到 `{"command", "exit_code"}` 的映射。"""


@dataclass(frozen=True)
class QueueItem:
    """一条按序、可幂等交付的 Agent 输入；任务完成通知与 shell 输出的 content 总是文本。

    `shell` 只在 shell 输出上出现：`{"command": ..., "exit_code": ...}`，交付时写入请求的 metadata。
    """

    sequence: int
    kind: QueueKind
    content: UserInput
    idempotency_id: str
    task_id: str | None = None
    shell: dict[str, object] | None = None


@dataclass(frozen=True)
class QueueReceipt:
    """输入已入队的确认。"""

    sequence: int
    idempotency_id: str


@dataclass(frozen=True)
class QueueSnapshot:
    """仍待交付的输入。"""

    pending: tuple[QueueItem, ...]
