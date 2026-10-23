"""会话记录到 sessions 行的折叠；纯计算，不访问数据库。"""

from collections.abc import Iterator, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta

from ello_agent.messages import UsageTotals, total_usage
from ello_agent.session import (
    CompactionRecord,
    HeaderRecord,
    MessageRecord,
    RunEndedRecord,
    RunStartedRecord,
    SessionHeader,
    SessionRecord,
    SessionUpdatedRecord,
)

from .repository import ProjectedRunStatus

_EPOCH = datetime(1970, 1, 1, tzinfo=UTC)


@dataclass
class Projection:
    """一个 sessions 行的折叠状态；`fold` 按 seq 顺序吸收一条记录。"""

    cwd: str
    agent: str
    updated_at: datetime
    projected_seq: int
    title: str | None = None
    run_status: ProjectedRunStatus | None = None
    usage: UsageTotals = field(default_factory=UsageTotals)

    @classmethod
    def start(cls, header: SessionHeader) -> "Projection":
        """只有头记录时的投影。"""
        return cls(cwd=header.cwd, agent=header.agent, updated_at=header.created_at, projected_seq=0)

    def fold(self, record: SessionRecord) -> None:
        """吸收一条记录；compaction 只计入摘要用量，没有投影列的 kind 只推进 projected_seq。"""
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
                self._touch(updated.at)
            case _:
                pass
        self.projected_seq = record.seq

    def _touch(self, at: datetime) -> None:
        self.updated_at = max(self.updated_at, at)


def full_fold(records: Sequence[SessionRecord]) -> Projection:
    """从头记录开始折叠全部记录。"""
    header = records[0]
    assert isinstance(header, HeaderRecord)
    projection = Projection.start(header.data)
    for record in records[1:]:
        projection.fold(record)
    return projection


def delivered_inputs(records: Sequence[SessionRecord], *, after: int) -> Iterator[tuple[int, str]]:
    """seq 大于 after 的 user 消息中交付的 `(seq, input_id)`，按记录顺序。"""
    for record in records:
        if record.seq > after and isinstance(record, MessageRecord) and record.data.input_id is not None:
            yield record.seq, record.data.input_id


def to_millis(at: datetime) -> int:
    """UTC Unix 毫秒。"""
    return (at - _EPOCH) // timedelta(milliseconds=1)


def from_millis(millis: int) -> datetime:
    """UTC Unix 毫秒还原为带时区的 datetime。"""
    return _EPOCH + timedelta(milliseconds=millis)
