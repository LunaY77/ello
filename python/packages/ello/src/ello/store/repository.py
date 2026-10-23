"""StateRepository 端口：会话投影与 Engine 的持久化输入队列；领域模型不出现 SQLAlchemy 类型。"""

from collections.abc import Callable, Sequence
from datetime import datetime
from typing import Literal, Protocol

from pydantic import BaseModel, ConfigDict

from ello.runtime import InputQueue
from ello_agent.messages import UsageTotals
from ello_agent.session import SessionRecord
from ello_agent.session.records import RunStatus

type ProjectedRunStatus = Literal["running"] | RunStatus


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class SessionSummary(_Model):
    """会话列表中的一行；全部字段由会话记录派生。"""

    id: str
    cwd: str
    agent: str
    title: str | None
    run_status: ProjectedRunStatus | None
    usage: UsageTotals
    updated_at: datetime


class SessionPage(_Model):
    """一页会话列表；`next_cursor` 为 None 表示没有下一页。"""

    items: list[SessionSummary]
    next_cursor: str | None


class StateRepository(InputQueue, Protocol):
    """结构化状态端口：会话投影，加上 Engine 的持久化输入队列（InputQueue）。

    `enqueue` 对投影中没有的会话抛 SessionNotFoundError。
    """

    async def apply(self, session_id: str, records: Sequence[SessionRecord], *, writer_open: bool) -> None:
        """把会话记录折叠进投影并标记交付，在同一事务里设置 writer_open。

        records 以头记录开始时全量折叠；否则增量折叠，seq 不大于已投影位置的记录被跳过。

        Raises:
            SessionNotFoundError: 投影中没有该会话，且 records 不以头记录开始。
        """
        ...

    async def delete(self, session_id: str) -> None:
        """删除会话投影及其全部队列行；没有该会话时什么也不做。"""
        ...

    async def get_session(self, session_id: str) -> SessionSummary:
        """返回一个会话的摘要。

        Raises:
            SessionNotFoundError: 投影中没有该会话。
        """
        ...

    async def list_sessions(
        self, *, cwd: str | None = None, agent: str | None = None, cursor: str | None = None, limit: int = 50
    ) -> SessionPage:
        """按 updated_at、id 降序分页列出会话；cwd、agent 为可选的精确匹配过滤。

        Raises:
            ValueError: limit 不在 1..200 之间，或 cursor 不是本方法返回的值。
        """
        ...

    def subscribe(self, listener: Callable[[str], None]) -> Callable[[], None]:
        """登记投影提交监听器，返回取消函数；apply 与 delete 提交后以 session_id 调用。"""
        ...

    async def session_ids(self) -> set[str]:
        """投影中全部会话 id。只供恢复扫描使用。"""
        ...

    async def open_writers(self) -> list[str]:
        """投影中 writer_open 为真的会话 id：上一次打开后没有正常关闭。只供恢复扫描使用。"""
        ...
