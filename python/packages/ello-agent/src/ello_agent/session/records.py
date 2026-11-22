"""会话 JSONL 的记录模型：每行 `{"seq", "kind", "data"}`，按 `kind` 判别。

`message` 记录的 data 是一条 `Message`：LiteLLM Chat 消息加 Ello 的元数据。整行由 `RECORD` 序列化
（`exclude_none=True`）和校验。版本 2 起使用 LiteLLM 格式；版本 1（Pydantic AI 格式）不再读取。
"""

from collections.abc import Sequence
from datetime import datetime
from typing import Annotated, Any, Literal

from pydantic import BaseModel, ConfigDict, Field, TypeAdapter, model_validator

from ello_agent.context import Checkpoint
from ello_agent.errors import ErrorCode
from ello_agent.messages import Message, ResponseUsage, UsageTotals
from ello_agent.models import ReasoningEffort

FORMAT_VERSION = 2

type RunStatus = Literal["completed", "failed", "cancelled", "interrupted"]


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class SessionHeader(_Model):
    """会话级元数据；只出现在第 0 行。`agent` 是内置定义名或定义文件的绝对路径。

    读取时忽略版本 2 早期记录中的 `interactive` 字段。
    """

    v: Literal[2] = FORMAT_VERSION
    id: str
    created_at: datetime
    cwd: str
    agent: str
    model: str

    @model_validator(mode="before")
    @classmethod
    def _ignore_interactive(cls, data: Any) -> Any:
        if isinstance(data, dict) and "interactive" in data:
            return {key: value for key, value in data.items() if key != "interactive"}  # pyright: ignore[reportUnknownVariableType]
        return data


class RunStartedData(_Model):
    """一次运行开始。"""

    run_id: str
    at: datetime


class RunEndedData(_Model):
    """一次运行结束；`usage` 只在 completed 时记录，`error_code`、`error_message` 只在 failed 时记录。

    `aborted_usage` 只在 cancelled 或 failed 时出现：流式中断、因此没有写出响应的那次请求中
    provider 已报告的用量，不与 assistant 消息记录重复计数。
    """

    run_id: str
    at: datetime
    status: RunStatus
    usage: UsageTotals | None = None
    error_code: ErrorCode | None = None
    error_message: str | None = None
    aborted_usage: ResponseUsage | None = None


class SessionModelSettings(_Model):
    """会话层对请求参数的覆盖；`None` 表示使用档案与定义的值，`reasoning_effort = "off"` 表示不传推理强度。"""

    reasoning_effort: ReasoningEffort | None = None


class SessionParams(_Model):
    """会话当前生效的可变参数；与最后一条 session.updated 一致（没有时取头记录的模型）。"""

    model: str = Field(min_length=1)
    model_settings: SessionModelSettings = SessionModelSettings()
    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionUpdatedData(SessionParams):
    """会话参数更新：写入时刻的全部可变参数（全量快照），之后的 resume 取最后一条。"""

    at: datetime


class PruneData(_Model):
    """请求级工具输出裁剪的水位前移：历史索引小于 `before` 的工具结果在视图中被截断。"""

    before: int = Field(ge=0)


class _Record(_Model):
    seq: int = Field(ge=0)


class HeaderRecord(_Record):
    """`session.created` 记录。"""

    kind: Literal["session.created"] = "session.created"
    data: SessionHeader


class MessageRecord(_Record):
    """`message` 记录：一条定稿的消息。"""

    kind: Literal["message"] = "message"
    data: Message


class RunStartedRecord(_Record):
    """`run.started` 记录。"""

    kind: Literal["run.started"] = "run.started"
    data: RunStartedData


class RunEndedRecord(_Record):
    """`run.ended` 记录。"""

    kind: Literal["run.ended"] = "run.ended"
    data: RunEndedData


class CompactionRecord(_Record):
    """`compaction` 记录：一个 compaction checkpoint 的全部字段。"""

    kind: Literal["compaction"] = "compaction"
    data: Checkpoint


class PruneRecord(_Record):
    """`prune` 记录：一次裁剪水位前移。"""

    kind: Literal["prune"] = "prune"
    data: PruneData


class SessionUpdatedRecord(_Record):
    """`session.updated` 记录。"""

    kind: Literal["session.updated"] = "session.updated"
    data: SessionUpdatedData


type SessionRecord = Annotated[
    HeaderRecord
    | MessageRecord
    | RunStartedRecord
    | RunEndedRecord
    | CompactionRecord
    | PruneRecord
    | SessionUpdatedRecord,
    Field(discriminator="kind"),
]
RECORD: TypeAdapter[SessionRecord] = TypeAdapter(SessionRecord)


def session_params(records: Sequence[SessionRecord]) -> SessionParams:
    """会话当前的可变参数：最后一条 `session.updated` 的全部字段；没有时取头记录的模型。`records[0]` 必须是头记录。"""
    updated = next((r.data for r in reversed(records) if isinstance(r, SessionUpdatedRecord)), None)
    if updated is not None:
        return SessionParams(model=updated.model, model_settings=updated.model_settings, title=updated.title)
    header = records[0].data
    assert isinstance(header, SessionHeader)
    return SessionParams(model=header.model)


def record_of(
    seq: int, data: Message | Checkpoint | PruneData | RunStartedData | RunEndedData | SessionUpdatedData
) -> SessionRecord:
    """按数据的类型构造第 seq 条记录（头记录之外的全部 kind）；writer 共用。"""
    match data:
        case Message():
            return MessageRecord(seq=seq, data=data)
        case Checkpoint():
            return CompactionRecord(seq=seq, data=data)
        case PruneData():
            return PruneRecord(seq=seq, data=data)
        case RunStartedData():
            return RunStartedRecord(seq=seq, data=data)
        case RunEndedData():
            return RunEndedRecord(seq=seq, data=data)
        case SessionUpdatedData():
            return SessionUpdatedRecord(seq=seq, data=data)
