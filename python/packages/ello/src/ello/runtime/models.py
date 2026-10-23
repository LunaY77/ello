"""快照与状态模型：协议层直接用作 payload。"""

from typing import Literal

from pydantic import AwareDatetime, BaseModel, ConfigDict, Field

from ello_agent.messages import ChatMessage, UsageTotals
from ello_agent.session import SessionParams
from ello_agent.tools import UserInputRequest

from .ports import QueuedInput

SHELL_OUTPUT_BYTES = 30_000
"""用户 shell 命令交给模型的输出上限（字节）。"""


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class SessionStatus(_Model):
    """会话当前在做什么。"""

    state: Literal["idle", "running", "compacting"]
    run_id: str | None = None


class ContextUsage(_Model):
    """当前请求视图的大小；比例由 Client 计算。"""

    tokens: int = Field(ge=0)
    window: int | None


class SessionUsage(_Model):
    """会话累计用量与当前上下文占用。"""

    total: UsageTotals
    context: ContextUsage


class PendingRequest(_Model):
    """一个等待用户回答的请求；`id` 是发起它的 tool_call_id，`created_at` 是 ActiveSession 收到它的时刻。"""

    id: str
    run_id: str
    created_at: AwareDatetime
    params: UserInputRequest


class SessionSnapshot(_Model):
    """一个已打开会话在某个 revision 上的完整可见状态；正文不在快照中，按 `seq` 从会话记录读取。

    `partial` 是正在生成的 assistant 消息（已收到的增量按 OpenAI 流规则合并的结果）。
    """

    session_id: str
    revision: int = Field(ge=0)
    seq: int = Field(ge=0)
    cwd: str
    agent: str
    interactive: bool
    params: SessionParams
    status: SessionStatus
    partial: ChatMessage | None
    queue: list[QueuedInput]
    requests: list[PendingRequest]
    usage: SessionUsage
    # TODO(code-mode)：tool_mode。


class ShellResult(_Model):
    """一条用户 shell 命令的结果；`text` 是交给模型的全文。"""

    id: str
    exit_code: int
    text: str
    delivery: Literal["history", "queued"]
