"""会话摘要：从会话记录折叠出列表中的一行，以及按 updated_at、id 降序的分页。三个 SessionStore 实现共用。"""

import base64
from collections.abc import Iterable, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from typing import Literal

from pydantic import BaseModel, ConfigDict

from ello_agent.errors import SessionInvalidError
from ello_agent.messages import UsageTotals, total_usage

from .records import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    RunEndedRecord,
    RunStartedRecord,
    RunStatus,
    SessionHeader,
    SessionRecord,
    SessionUpdatedRecord,
)

type SessionRunStatus = Literal["running"] | RunStatus
"""最后一次运行的状态；`running` 只在该会话的 writer 仍在本进程中打开时出现，否则推导为 `interrupted`。"""

MAX_PAGE = 200
_EPOCH = datetime(1970, 1, 1, tzinfo=UTC)


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class SessionSummary(_Model):
    """会话列表中的一行；全部字段由会话记录派生。"""

    id: str
    cwd: str
    agent: str
    title: str | None
    run_status: SessionRunStatus | None
    usage: UsageTotals
    updated_at: datetime


class SessionPage(_Model):
    """一页会话列表；`next_cursor` 为 None 表示没有下一页。"""

    items: list[SessionSummary]
    next_cursor: str | None


@dataclass
class Fold:
    """一个会话摘要的折叠状态；按 seq 顺序 `add` 每条记录。"""

    id: str
    cwd: str
    agent: str
    updated_at: datetime
    title: str | None = None
    run_status: RunStatus | Literal["running"] | None = None
    usage: UsageTotals = field(default_factory=UsageTotals)

    @classmethod
    def start(cls, header: SessionHeader) -> "Fold":
        """只有头记录时的摘要。"""
        return cls(id=header.id, cwd=header.cwd, agent=header.agent, updated_at=header.created_at)

    @classmethod
    def of(cls, records: Sequence[SessionRecord]) -> "Fold":
        """从头记录开始折叠全部记录。"""
        if not records or not isinstance(records[0], HeaderRecord):
            raise SessionInvalidError("Session record 0 must be a header")
        fold = cls.start(records[0].data)
        for record in records[1:]:
            fold.add(record)
        return fold

    def add(self, record: SessionRecord) -> None:
        """吸收一条记录；compaction 只计入摘要请求的用量，其余没有摘要字段的 kind 不改变摘要。"""
        match record:
            case MessageRecord(data=message):
                self.usage += total_usage([message])
            case CompactionRecord(data=checkpoint):
                self.usage += checkpoint.usage
            case RunStartedRecord(data=started):
                self.run_status = "running"
                self._touch(started.at)
            case RunEndedRecord(data=ended):
                if ended.aborted_usage is not None:
                    self.usage = self.usage.add(ended.aborted_usage, requests=1)
                self.run_status = ended.status
                self._touch(ended.at)
            case SessionUpdatedRecord(data=updated):
                self.title = updated.title
            case _:
                pass

    def summary(self, *, writer_open: bool) -> SessionSummary:
        """当前摘要；没有打开的 writer 时，未结束的运行显示为 `interrupted`（崩溃留下，resume 时修补）。"""
        status = self.run_status
        if status == "running" and not writer_open:
            status = "interrupted"
        return SessionSummary(
            id=self.id,
            cwd=self.cwd,
            agent=self.agent,
            title=self.title,
            run_status=status,
            usage=self.usage,
            updated_at=self.updated_at,
        )

    def _touch(self, at: datetime) -> None:
        self.updated_at = max(self.updated_at, at)


def page(
    summaries: Iterable[SessionSummary],
    *,
    cwd: str | None = None,
    agent: str | None = None,
    cursor: str | None = None,
    limit: int = 50,
) -> SessionPage:
    """按 updated_at、id 降序分页；cwd、agent 为可选的精确匹配过滤。

    Raises:
        ValueError: limit 不在 1..200 之间，或 cursor 不是本函数返回的值。
    """
    check_limit(limit)
    after = decode_cursor(cursor) if cursor is not None else None
    rows = sorted(
        (
            s
            for s in summaries
            if (cwd is None or s.cwd == cwd)
            and (agent is None or s.agent == agent)
            and (after is None or (to_millis(s.updated_at), s.id) < after)
        ),
        key=lambda s: (to_millis(s.updated_at), s.id),
        reverse=True,
    )
    items = rows[:limit]
    more = len(rows) > limit
    return SessionPage(items=items, next_cursor=encode_cursor(items[-1]) if more else None)


def check_limit(limit: int) -> None:
    """列表的页大小必须在 1..200 之间。

    Raises:
        ValueError: 超出范围。
    """
    if not 1 <= limit <= MAX_PAGE:
        raise ValueError(f"limit must be between 1 and {MAX_PAGE}")


def encode_cursor(last: SessionSummary) -> str:
    """一页最后一行之后的位置：`<updated_at 毫秒>:<id>` 的 urlsafe base64。"""
    return base64.urlsafe_b64encode(f"{to_millis(last.updated_at)}:{last.id}".encode()).decode()


def decode_cursor(cursor: str) -> tuple[int, str]:
    """游标中的 `(updated_at 毫秒, id)`。

    Raises:
        ValueError: 不是 encode_cursor 返回的值。
    """
    try:
        at, last = base64.urlsafe_b64decode(cursor.encode()).decode().split(":", 1)
        return int(at), last
    except (ValueError, UnicodeDecodeError):
        raise ValueError("Invalid cursor") from None


def to_millis(at: datetime) -> int:
    """UTC Unix 毫秒。"""
    return (at - _EPOCH) // timedelta(milliseconds=1)


def from_millis(millis: int) -> datetime:
    """UTC Unix 毫秒还原为带时区的 datetime。"""
    return _EPOCH + timedelta(milliseconds=millis)
