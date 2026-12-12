"""会话第四版（DAG JSONL v4）不可变记录模型与节点锚定水位。"""

from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from typing import Annotated, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, TypeAdapter, model_validator

from ello_agent.context.checkpoint import SUMMARY_PREAMBLE, Checkpoint
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    InputTextPart,
    ItemMeta,
    JsonObject,
    Message,
    MessageItem,
    OutputTextPart,
    ReasoningItem,
    SourceCitation,
    UsageTotals,
    UserMessageItem,
    content_text,
)
from ello_agent.models import ReasoningEffort

from .records import RunEndedData, RunStartedData

FORMAT_VERSION_V4: Literal[4] = 4


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class SessionHeaderV4(_Model):
    """纯内核 v4 会话头记录（seq=0），不含宿主 harness 字段。"""

    v: Literal[4] = FORMAT_VERSION_V4
    id: str = Field(min_length=1)
    created_at: datetime
    cwd: str
    agent: str = Field(min_length=1)
    model: str = Field(min_length=1)
    parent_session_id: str | None = None
    forked_from_node_id: str | None = None


class ItemDataV4(_Model):
    """v4 消息节点载荷；助手记录可携带可选 `source_citations[]`。"""

    item: MessageItem
    meta: ItemMeta
    source_citations: tuple[SourceCitation, ...] | None = None

    @model_validator(mode="after")
    def _validate_citations(self) -> Self:
        if self.source_citations is not None and not isinstance(
            self.item, (AssistantMessageItem, ReasoningItem, FunctionCallItem)
        ):
            raise ValueError("source_citations is only allowed on assistant records")
        return self

    @classmethod
    def from_message(cls, message: Message, *, source_citations: Sequence[SourceCitation] | None = None) -> Self:
        """从核心 Message 构造 v4 item 载荷。"""
        citations = tuple(source_citations) if source_citations is not None else None
        return cls(item=message.item, meta=message.meta, source_citations=citations)

    def to_message(self) -> Message:
        """还原为内核 Message。"""
        return Message(item=self.item, meta=self.meta)


class CheckpointV4(_Model):
    """以不可变 `first_kept_node_id` 锚定的上下文压缩检查点。"""

    summary: str
    first_kept_node_id: str = Field(min_length=1)
    read_files: tuple[str, ...] = ()
    modified_files: tuple[str, ...] = ()
    tokens_before: int = Field(ge=0)
    usage: UsageTotals = Field(default_factory=UsageTotals)
    git_head_sha: str | None = None
    ledger_snapshot: str | None = None

    def render(self) -> str:
        """渲染压缩摘要前言、正文与 WorkingLedger（或文件清单）。"""
        sections = [SUMMARY_PREAMBLE, self.summary]
        if self.ledger_snapshot:
            sections.append(self.ledger_snapshot)
        elif self.read_files or self.modified_files:
            lines = ["## Files"]
            if self.read_files:
                lines += ["Read:", *(f"- {path}" for path in self.read_files)]
            if self.modified_files:
                lines += ["Modified:", *(f"- {path}" for path in self.modified_files)]
            sections.append("\n".join(lines))
        return "\n\n".join(sections)

    def to_checkpoint(self, node_to_index: Mapping[str, int]) -> Checkpoint | None:
        """按活跃链 `node_id -> chain_index` 映射为视图 Checkpoint；节点不在活跃链上时返回 None。"""
        index = node_to_index.get(self.first_kept_node_id)
        if index is None:
            return None
        return Checkpoint(
            summary=self.summary,
            first_kept=index,
            read_files=self.read_files,
            modified_files=self.modified_files,
            tokens_before=self.tokens_before,
            usage=self.usage,
            first_kept_node_id=self.first_kept_node_id,
            git_head_sha=self.git_head_sha,
            ledger_snapshot=self.ledger_snapshot,
        )


class PruneDataV4(_Model):
    """以不可变 `before_node_id` 锚定的请求级工具输出裁剪水位。"""

    before_node_id: str = Field(min_length=1)
    inclusive: bool = False

    def resolve_index(self, node_to_index: Mapping[str, int]) -> int | None:
        """映射为活跃链下标；节点不在活跃链上时返回 None。"""
        index = node_to_index.get(self.before_node_id)
        if index is None:
            return None
        return index + 1 if self.inclusive else index


class SessionModelSettingsV4(_Model):
    """v4 会话级模型覆盖参数。"""

    reasoning_effort: ReasoningEffort | None = None
    fast: bool | None = None


class SessionParamsV4(_Model):
    """v4 会话当前可变参数快照。"""

    model: str = Field(min_length=1)
    model_settings: SessionModelSettingsV4 = SessionModelSettingsV4()
    title: str | None = Field(default=None, min_length=1, max_length=80)


class SessionUpdatedDataV4(SessionParamsV4):
    """v4 `session.updated` 参数全量快照。"""


class RewindAppliedData(_Model):
    """非破坏性 Rewind 审计记录：不删改任何历史字节，只记录活跃头指针切换。"""

    rewind_id: str = Field(min_length=1)
    before_node_id: str = Field(min_length=1)
    prev_head_node_id: str = Field(min_length=1)
    new_head_node_id: str | None = None
    discarded_count: int = Field(ge=0)
    prefill_text: str = ""
    prefill_attachments: tuple[JsonObject, ...] = ()
    revert_files: bool = False
    git_checkpoint_ref: str | None = None
    pre_rewind_git_ref: str | None = None


class RewindRestoredData(_Model):
    """服务端原子 Restore 审计记录：将活跃头指针无损恢复到回退前节点。"""

    rewind_id: str = Field(min_length=1)
    restored_head_node_id: str = Field(min_length=1)
    previous_head_node_id: str | None = None
    restored_git_ref: str | None = None


class SystemNoticeData(_Model):
    """追加至会话时间线的轻量系统通知（如记忆整理回执、外部热重载通知）。"""

    code: str = Field(min_length=1)
    text: str
    metadata: JsonObject | None = None


class _RecordV4(_Model):
    v: Literal[4] = FORMAT_VERSION_V4
    node_id: str = Field(min_length=1)
    parent_node_id: str | None = None
    seq: int = Field(ge=0)
    created_at: datetime = Field(default_factory=lambda: datetime.now(UTC))
    run_id: str | None = None
    reply_to_node_id: str | None = None
    git_checkpoint_ref: str | None = None
    has_file_changes: bool = False
    input_id: str | None = None
    source_kind: str | None = None
    source_connector_id: str | None = None


class HeaderRecordV4(_RecordV4):
    """`session.created` v4 头记录。"""

    kind: Literal["session.created"] = "session.created"
    data: SessionHeaderV4


class ItemRecordV4(_RecordV4):
    """`item` v4 消息节点记录。"""

    kind: Literal["item"] = "item"
    data: ItemDataV4


class RunStartedRecordV4(_RecordV4):
    """`run.started` v4 记录。"""

    kind: Literal["run.started"] = "run.started"
    data: RunStartedData


class RunEndedRecordV4(_RecordV4):
    """`run.ended` v4 记录。"""

    kind: Literal["run.ended"] = "run.ended"
    data: RunEndedData


class CompactionRecordV4(_RecordV4):
    """`compaction` v4 记录。"""

    kind: Literal["compaction"] = "compaction"
    data: CheckpointV4


class PruneRecordV4(_RecordV4):
    """`prune` v4 记录。"""

    kind: Literal["prune"] = "prune"
    data: PruneDataV4


class SessionUpdatedRecordV4(_RecordV4):
    """`session.updated` v4 记录。"""

    kind: Literal["session.updated"] = "session.updated"
    data: SessionUpdatedDataV4


class RewindAppliedRecordV4(_RecordV4):
    """`rewind.applied` v4 控制记录。"""

    kind: Literal["rewind.applied"] = "rewind.applied"
    data: RewindAppliedData


class RewindRestoredRecordV4(_RecordV4):
    """`rewind.restored` v4 控制记录。"""

    kind: Literal["rewind.restored"] = "rewind.restored"
    data: RewindRestoredData


class SystemNoticeRecordV4(_RecordV4):
    """`system.notice` v4 记录。"""

    kind: Literal["system.notice"] = "system.notice"
    data: SystemNoticeData


type SessionRecordV4 = Annotated[
    HeaderRecordV4
    | ItemRecordV4
    | RunStartedRecordV4
    | RunEndedRecordV4
    | CompactionRecordV4
    | PruneRecordV4
    | SessionUpdatedRecordV4
    | RewindAppliedRecordV4
    | RewindRestoredRecordV4
    | SystemNoticeRecordV4,
    Field(discriminator="kind"),
]

RECORD_V4: TypeAdapter[SessionRecordV4] = TypeAdapter(SessionRecordV4)

CONTROL_RECORD_KINDS: frozenset[str] = frozenset({"session.created", "rewind.applied", "rewind.restored"})


def extract_prefill(record: SessionRecordV4) -> tuple[str, tuple[JsonObject, ...]]:
    """从被回退目标记录提取回填 Composer 的纯文本与非纯文本附件块列表。"""
    if not isinstance(record, ItemRecordV4):
        return "", ()
    item = record.data.item
    if not isinstance(item, UserMessageItem):
        return content_text(record.data.to_message().content), ()
    content = item.content
    if isinstance(content, str):
        return content, ()
    text = content_text(content)
    attachments = tuple(
        part.model_dump(mode="json", exclude_none=True)
        for part in content
        if not isinstance(part, (InputTextPart, OutputTextPart))
    )
    return text, attachments


__all__ = [
    "CONTROL_RECORD_KINDS",
    "FORMAT_VERSION_V4",
    "RECORD_V4",
    "CheckpointV4",
    "CompactionRecordV4",
    "HeaderRecordV4",
    "ItemDataV4",
    "ItemRecordV4",
    "PruneDataV4",
    "PruneRecordV4",
    "RewindAppliedData",
    "RewindAppliedRecordV4",
    "RewindRestoredData",
    "RewindRestoredRecordV4",
    "SessionHeaderV4",
    "SessionModelSettingsV4",
    "SessionParamsV4",
    "SessionRecordV4",
    "SessionUpdatedDataV4",
    "SessionUpdatedRecordV4",
    "SourceCitation",
    "SystemNoticeData",
    "SystemNoticeRecordV4",
    "extract_prefill",
]
