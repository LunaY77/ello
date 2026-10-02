"""`ello-server exec --json` 的行格式：每个运行事件一行 JSON。

exec 是过渡入口，它的行格式不属于协议 v1，也不生成 schema；`ello -p --output-format stream-json`
取代它之后随 exec 一起删除。Pydantic AI 的消息和 parts 以其原生 JSON 承载。
"""

from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue, TypeAdapter
from pydantic_ai.messages import ModelResponseStreamEvent, RetryPromptPart, ToolCallPart, ToolReturnPart

from ello_server.agent import CompactionTrigger
from ello_server.agent.events import (
    AgentEvent,
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ContextPruned,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    ToolCalled,
    ToolFinished,
)
from ello_server.agent.tools import ToolDisplay
from ello_server.errors import ErrorCode, RunCancelledError


class _Line(BaseModel):
    model_config = ConfigDict(extra="forbid")


class RunStart(_Line):
    """Agent 运行已被接受。"""

    kind: Literal["agent.run.start"] = "agent.run.start"
    run_id: str
    agent_name: str


class ModelStreamPayload(_Line):
    """模型流事件；`event` 是 pydantic_ai ModelResponseStreamEvent 的 JSON。"""

    type: Literal["model_stream"] = "model_stream"
    event: JsonValue


class ModelRetryingPayload(_Line):
    """模型请求将重试；Client 应丢弃本次请求已显示的增量。"""

    type: Literal["model_retrying"] = "model_retrying"
    attempt: int = Field(ge=1)
    delay: float = Field(ge=0)
    code: ErrorCode
    message: str


class ToolCalledPayload(_Line):
    """工具调用开始；`part` 是 pydantic_ai ToolCallPart 的 JSON，`display` 是通用展示。"""

    type: Literal["tool_called"] = "tool_called"
    part: JsonValue
    display: ToolDisplay


class ToolFinishedPayload(_Line):
    """工具调用结束；`part` 是 pydantic_ai ToolReturnPart 或 RetryPromptPart 的 JSON。

    `summary` 是成功结果的一行摘要；失败、参数重试或无法识别的结果为 null。
    """

    type: Literal["tool_finished"] = "tool_finished"
    part: JsonValue
    summary: str | None


class ContextPrunedPayload(_Line):
    """较早的大工具结果在请求视图中被裁剪；`pruned` 是新裁剪的结果个数，`tokens_after` 为估算值。"""

    type: Literal["context_pruned"] = "context_pruned"
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)
    pruned: int = Field(ge=1)


class CompactionStartedPayload(_Line):
    """开始压缩上下文。"""

    type: Literal["compaction_started"] = "compaction_started"
    trigger: CompactionTrigger


class ContextCompactedPayload(_Line):
    """上下文已压缩；`tokens_after` 是新视图的估算值。"""

    type: Literal["context_compacted"] = "context_compacted"
    trigger: CompactionTrigger
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)


class CompactionFailedPayload(_Line):
    """本次压缩失败；`disabled` 表示该 Agent 已停止自动压缩。"""

    type: Literal["compaction_failed"] = "compaction_failed"
    trigger: CompactionTrigger
    code: ErrorCode
    message: str
    disabled: bool


EventPayload = Annotated[
    ModelStreamPayload
    | ModelRetryingPayload
    | ToolCalledPayload
    | ToolFinishedPayload
    | ContextPrunedPayload
    | CompactionStartedPayload
    | ContextCompactedPayload
    | CompactionFailedPayload,
    Field(discriminator="type"),
]


class AgentEventMessage(_Line):
    """运行中按序发布的增量事件。"""

    kind: Literal["agent.event"] = "agent.event"
    run_id: str
    sequence: int = Field(ge=1)
    event: EventPayload


class Usage(_Line):
    """一次运行累计的模型用量。"""

    requests: int = Field(ge=0)
    tool_calls: int = Field(ge=0)
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)


class RunResult(_Line):
    """运行成功结束。"""

    kind: Literal["agent.run.result"] = "agent.run.result"
    run_id: str
    output: str
    turns: int = Field(ge=1)
    usage: Usage


class RunError(_Line):
    """已接受的运行以错误或取消结束。"""

    kind: Literal["agent.run.error"] = "agent.run.error"
    run_id: str
    code: ErrorCode
    message: str


type RunMessage = RunStart | AgentEventMessage | RunResult | RunError

_STREAM_EVENT = TypeAdapter[ModelResponseStreamEvent](ModelResponseStreamEvent)
_TOOL_CALL = TypeAdapter(ToolCallPart)
_TOOL_RESULT = TypeAdapter[ToolReturnPart | RetryPromptPart](ToolReturnPart | RetryPromptPart)


def run_message(event: AgentEvent, agent_name: str) -> RunMessage:
    """把运行事件映射为对应的传输对象。"""
    match event:
        case RunStarted():
            return RunStart(run_id=event.run_id, agent_name=agent_name)
        case RunCompleted(result=result):
            usage = Usage(
                requests=result.usage.requests,
                tool_calls=result.usage.tool_calls,
                input_tokens=result.usage.input_tokens,
                output_tokens=result.usage.output_tokens,
            )
            return RunResult(run_id=event.run_id, output=result.output, turns=result.turns, usage=usage)
        case RunFailed(error=error):
            return RunError(run_id=event.run_id, code=error.code, message=error.message)
        case RunCancelled():
            error = RunCancelledError()
            return RunError(run_id=event.run_id, code=error.code, message=error.message)
        case _:
            return AgentEventMessage(run_id=event.run_id, sequence=event.sequence, event=_payload(event))


type _StreamEvent = (
    ModelStream
    | ModelRetrying
    | ToolCalled
    | ToolFinished
    | ContextPruned
    | CompactionStarted
    | ContextCompacted
    | CompactionFailed
)


def _payload(event: _StreamEvent) -> EventPayload:
    match event:
        case ModelStream():
            return ModelStreamPayload(event=_STREAM_EVENT.dump_python(event.event, mode="json"))
        case ModelRetrying():
            return ModelRetryingPayload(
                attempt=event.attempt, delay=event.delay, code=event.error.code, message=event.error.message
            )
        case ToolCalled():
            return ToolCalledPayload(part=_TOOL_CALL.dump_python(event.part, mode="json"), display=event.display)
        case ToolFinished():
            return ToolFinishedPayload(part=_TOOL_RESULT.dump_python(event.part, mode="json"), summary=event.summary)
        case ContextPruned():
            return ContextPrunedPayload(
                tokens_before=event.tokens_before, tokens_after=event.tokens_after, pruned=event.pruned
            )
        case CompactionStarted():
            return CompactionStartedPayload(trigger=event.trigger)
        case ContextCompacted():
            return ContextCompactedPayload(
                trigger=event.trigger, tokens_before=event.tokens_before, tokens_after=event.tokens_after
            )
        case CompactionFailed():
            return CompactionFailedPayload(
                trigger=event.trigger, code=event.error.code, message=event.error.message, disabled=event.disabled
            )
