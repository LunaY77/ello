"""Session 领域事件：一个信封加一个以 `type` 判别的 body。协议层把 SessionEvent 原样作为会话通知的 payload。

全部字段都是 Pydantic AI 原生类型、会话记录模型或本模块的模型，不定义平行的消息 DTO。
"""

from typing import Annotated, Literal

from pydantic import Field
from pydantic_ai.messages import ModelResponseStreamEvent, RetryPromptPart, ToolCallPart, ToolReturnPart

from ello_server.agent import AgentEvent, CompactionTrigger
from ello_server.agent.events import (
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ContextPruned,
    ModelRetrying,
    ModelStream,
    ToolCalled,
    ToolFinished,
)
from ello_server.agent.tools import ToolDisplay
from ello_server.errors import ErrorInfo
from ello_server.session import SessionRecord

from .models import PendingRequest, SessionStatus, SessionUsage, _Model
from .ports import QueuedInput


class RecordAppended(_Model):
    """一条会话记录（与 JSONL 中的一行相同，含 seq）。"""

    type: Literal["record"] = "record"
    record: SessionRecord


class ModelStreamed(_Model):
    """模型流式响应的一个原生事件。"""

    type: Literal["model.stream"] = "model.stream"
    run_id: str
    event: ModelResponseStreamEvent


class ModelRetried(_Model):
    """本次模型请求失败并将重试；Client 丢弃本次请求已显示的增量。"""

    type: Literal["model.retrying"] = "model.retrying"
    run_id: str
    attempt: int = Field(ge=1)
    delay: float = Field(ge=0)
    error: ErrorInfo


class ToolCallStarted(_Model):
    """一个工具调用开始执行。"""

    type: Literal["tool.called"] = "tool.called"
    run_id: str
    part: ToolCallPart
    display: ToolDisplay


class ToolCallFinished(_Model):
    """一个工具调用已有结果。"""

    type: Literal["tool.finished"] = "tool.finished"
    run_id: str
    part: ToolReturnPart | RetryPromptPart
    summary: str | None


class ToolOutputPruned(_Model):
    """较早的大工具结果在请求视图中被裁剪。"""

    type: Literal["context.pruned"] = "context.pruned"
    run_id: str
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)
    pruned: int = Field(ge=1)


class CompactionBegan(_Model):
    """开始压缩上下文；手动压缩不属于运行，`run_id` 为 None。"""

    type: Literal["compaction.started"] = "compaction.started"
    run_id: str | None
    trigger: CompactionTrigger


class CompactionSucceeded(_Model):
    """上下文已压缩。"""

    type: Literal["context.compacted"] = "context.compacted"
    run_id: str | None
    trigger: CompactionTrigger
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)


class CompactionErrored(_Model):
    """本次压缩失败；`disabled` 表示已停止自动压缩。"""

    type: Literal["compaction.failed"] = "compaction.failed"
    run_id: str | None
    trigger: CompactionTrigger
    error: ErrorInfo
    disabled: bool


class QueueChanged(_Model):
    """待交付输入变化后的全量列表。"""

    type: Literal["queue.changed"] = "queue.changed"
    queue: list[QueuedInput]


class StatusChanged(_Model):
    """会话状态变化。"""

    type: Literal["status.changed"] = "status.changed"
    status: SessionStatus


class UsageChanged(_Model):
    """会话累计用量或上下文占用变化。"""

    type: Literal["usage.changed"] = "usage.changed"
    usage: SessionUsage


class RequestOpened(_Model):
    """一个待应答请求开始等待。"""

    type: Literal["request.opened"] = "request.opened"
    request: PendingRequest


class RequestResolved(_Model):
    """待应答请求结束；回答随之后的 tool.finished 与工具结果记录到达。"""

    type: Literal["request.resolved"] = "request.resolved"
    request_id: str
    outcome: Literal["answered", "cancelled"]


type SessionEventBody = Annotated[
    RecordAppended
    | ModelStreamed
    | ModelRetried
    | ToolCallStarted
    | ToolCallFinished
    | ToolOutputPruned
    | CompactionBegan
    | CompactionSucceeded
    | CompactionErrored
    | QueueChanged
    | StatusChanged
    | UsageChanged
    | RequestOpened
    | RequestResolved,
    Field(discriminator="type"),
]


class SessionEvent(_Model):
    """一个会话事件：`revision` 是发布后的会话 revision。"""

    session_id: str
    revision: int = Field(ge=1)
    body: SessionEventBody


def to_body(event: AgentEvent) -> SessionEventBody | None:
    """把 Agent 事件转为会话事件 body；运行边界以记录为准，不单独发布。"""
    run_id = event.run_id or None
    match event:
        case ModelStream(event=stream):
            return ModelStreamed(run_id=event.run_id, event=stream)
        case ModelRetrying(attempt=attempt, delay=delay, error=error):
            return ModelRetried(run_id=event.run_id, attempt=attempt, delay=delay, error=ErrorInfo.of(error))
        case ToolCalled(part=part, display=display):
            return ToolCallStarted(run_id=event.run_id, part=part, display=display)
        case ToolFinished(part=part, summary=summary):
            return ToolCallFinished(run_id=event.run_id, part=part, summary=summary)
        case ContextPruned(tokens_before=before, tokens_after=after, pruned=pruned):
            return ToolOutputPruned(run_id=event.run_id, tokens_before=before, tokens_after=after, pruned=pruned)
        case CompactionStarted(trigger=trigger):
            return CompactionBegan(run_id=run_id, trigger=trigger)
        case ContextCompacted(trigger=trigger, tokens_before=before, tokens_after=after):
            return CompactionSucceeded(run_id=run_id, trigger=trigger, tokens_before=before, tokens_after=after)
        case CompactionFailed(trigger=trigger, error=error, disabled=disabled):
            return CompactionErrored(run_id=run_id, trigger=trigger, error=ErrorInfo.of(error), disabled=disabled)
        case _:
            return None
