"""Engine 消费的持久化输入队列端口；SQLite 的 StateRepository 实现它。"""

from collections.abc import Sequence
from typing import Literal, Protocol

from pydantic import BaseModel, ConfigDict, Field
from pydantic_ai.messages import UserContent

type InputKind = Literal["steer", "follow_up"]


class QueuedInput(BaseModel):
    """一条已接收、尚未交付给模型的输入。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1, max_length=128)
    kind: InputKind
    # TODO(context)：图片输入合入后改为 ello_server.agent 导出的 UserInput，两者是同一个联合类型。
    content: str | Sequence[UserContent]


class InputQueue(Protocol):
    """持久化输入队列端口；SQLite 的 StateRepository 实现它。"""

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """持久化一条输入并分配会话内顺序；返回 False 表示该 id 已接收过（含已交付），不重复入队。

        Raises:
            ValueError: 同一 id 已用于 kind 或 content 不同的输入。
        """
        ...

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """尚未交付的输入，按接收顺序。"""
        ...

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话 ID。"""
        ...

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """删除该会话全部未交付的输入并按接收顺序返回；已交付的行不变。"""
        ...
