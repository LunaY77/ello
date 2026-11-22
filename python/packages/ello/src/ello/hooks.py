"""会话钩子：会话生命周期的旁路观察者（记忆抽取、trace）。"""

from typing import Protocol

from ello_agent import AgentDefinition
from ello_agent.session import SessionObserver


class SessionHook(Protocol):
    """会话生命周期的旁路观察者；同步、不做 IO、不抛异常。"""

    def attach(self, session_id: str, definition: AgentDefinition) -> SessionObserver:
        """会话打开之后调用一次；返回的观察者接收之后的每条记录与每个 Agent 事件。

        definition 是该会话本次打开使用的定义（`Session.definition`）；Trace 用它命名 run span。
        """
        ...

    def closed(self, session_id: str, *, deleted: bool) -> None:
        """会话关闭之后调用；deleted 表示会话记录已被删除。"""
        ...
