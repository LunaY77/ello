"""快照与状态模型：协议层直接用作 payload。"""

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field
from pydantic_ai.messages import ModelResponse
from pydantic_ai.usage import RunUsage

from ello_server.session import SessionParams

from .ports import QueuedInput

SHELL_OUTPUT_BYTES = 30_000
"""用户 shell 命令交给模型的输出上限（字节）。"""


class _Model(BaseModel):
    # 与 session/records.py 相同：图片字节在快照和事件中以 base64 往返。
    model_config = ConfigDict(frozen=True, extra="forbid", ser_json_bytes="base64", val_json_bytes="base64")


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

    total: RunUsage
    context: ContextUsage


class SessionSnapshot(_Model):
    """一个已打开会话在某个 revision 上的完整可见状态；正文不在快照中，按 `seq` 从会话记录读取。"""

    session_id: str
    revision: int = Field(ge=0)
    seq: int = Field(ge=0)
    cwd: str
    agent: str
    params: SessionParams
    status: SessionStatus
    partial: ModelResponse | None
    queue: list[QueuedInput]
    usage: SessionUsage
    # TODO(code-mode)：tool_mode；TODO(request_user_input)：interactive 与 requests。


class ShellResult(_Model):
    """一条用户 shell 命令的结果；`text` 是交给模型的全文。"""

    id: str
    exit_code: int
    text: str
    delivery: Literal["history", "queued"]
