"""会话 JSONL 的记录模型：每行 `{"seq", "kind", "data"}`，按 `kind` 判别。

`message` 记录的 data 是 Pydantic AI 原生 `ModelMessage`，不定义平行的消息类型。整行由
`RECORD` 序列化（`exclude_none=True`）和校验。
"""

from collections.abc import Sequence
from datetime import datetime
from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, TypeAdapter
from pydantic_ai.messages import ModelMessage
from pydantic_ai.settings import ThinkingLevel
from pydantic_ai.usage import RequestUsage, RunUsage

from ello_server.agent import Checkpoint
from ello_server.errors import ErrorCode

FORMAT_VERSION = 1

type RunStatus = Literal["completed", "failed", "cancelled", "interrupted"]


class _Model(BaseModel):
    # 与 pydantic_ai 的 ModelMessagesTypeAdapter 一致，bytes 以 base64 编码。
    model_config = ConfigDict(frozen=True, extra="forbid", ser_json_bytes="base64", val_json_bytes="base64")


class SessionHeader(_Model):
    """会话级元数据；只出现在第 0 行。`agent` 是内置定义名或定义文件的绝对路径。

    `interactive` 为 False 的会话不暴露需要用户应答的工具；旧记录没有该字段时为 True。
    """

    v: Literal[1] = FORMAT_VERSION
    id: str
    created_at: datetime
    cwd: str
    agent: str
    model: str
    interactive: bool = True


class RunStartedData(_Model):
    """一次运行开始。"""

    run_id: str
    at: datetime


class RunEndedData(_Model):
    """一次运行结束；`usage` 只在 completed 时记录，`error_code`、`error_message` 只在 failed 时记录。

    `aborted_usage` 只在 cancelled 或 failed 时出现：流式中断、因此没有写出响应的那次请求中
    provider 已报告的用量，不与 `ModelResponse` 记录重复计数。
    """

    run_id: str
    at: datetime
    status: RunStatus
    usage: RunUsage | None = None
    error_code: ErrorCode | None = None
    error_message: str | None = None
    aborted_usage: RequestUsage | None = None


class SessionModelSettings(_Model):
    """会话层对请求设置的覆盖；字段名与 Pydantic AI ModelSettings 的键相同。`None` 表示使用档案与定义的值。"""

    thinking: ThinkingLevel | None = None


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
    """`message` 记录：一条定稿的 ModelMessage。"""

    kind: Literal["message"] = "message"
    data: ModelMessage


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
