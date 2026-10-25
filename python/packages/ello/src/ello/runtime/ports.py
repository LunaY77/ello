"""Engine 消费的端口：持久化输入队列（只保存已接收、尚未交付给模型的输入，实现在 `ello.store`），
以及会话生命周期的旁路钩子。"""

from collections.abc import Collection
from typing import Literal, Protocol

from pydantic import BaseModel, ConfigDict, Field

from ello_agent import AgentDefinition, UserInput
from ello_agent.session import SessionObserver

type InputKind = Literal["steer", "follow_up"]


class QueuedInput(BaseModel):
    """一条已接收、尚未交付给模型的输入。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1, max_length=128)
    kind: InputKind
    content: UserInput


class InputQueue(Protocol):
    """持久化输入队列：每个会话一组按接收顺序排列的未交付输入。

    交付由 ActiveSession 在输入出现在会话记录中之后 `remove`；已交付输入的去重由会话记录负责，不在这里。
    """

    async def enqueue(self, session_id: str, item: QueuedInput) -> bool:
        """持久化一条输入；同一 id 已在队列中时返回 False，不重复入队。

        Raises:
            ValueError: 队列中同一 id 的输入 kind 或 content 不同。
        """
        ...

    async def pending(self, session_id: str) -> list[QueuedInput]:
        """尚未交付的输入，按接收顺序。"""
        ...

    async def remove(self, session_id: str, input_ids: Collection[str]) -> None:
        """从队列移除这些 id（已交付）；不在队列中的 id 忽略。"""
        ...

    async def withdraw(self, session_id: str) -> list[QueuedInput]:
        """移除该会话全部未交付的输入并按接收顺序返回。"""
        ...

    async def sessions_with_pending(self) -> list[str]:
        """有未交付输入的会话 ID。"""
        ...

    async def delete(self, session_id: str) -> None:
        """删除该会话的队列；会话被删除时调用。"""
        ...


class SessionHook(Protocol):
    """Engine 中会话生命周期的旁路观察者（记忆抽取等）；同步、不做 IO、不抛异常。"""

    def attach(self, session_id: str, definition: AgentDefinition) -> SessionObserver:
        """会话注册到 Engine 之后调用一次；返回的观察者接收之后的每条记录与每个 Agent 事件。

        definition 是该会话本次打开使用的定义（`Session.definition`）；Trace 用它命名 run span。
        """
        ...

    def closed(self, session_id: str, *, deleted: bool) -> None:
        """会话从 Engine 注销之后调用；deleted 表示会话记录已被删除。"""
        ...
