"""在 Agent 运行事件与传输对象之间映射。"""

from collections.abc import Sequence

from pydantic import TypeAdapter
from pydantic_ai.messages import (
    ModelMessage,
    ModelMessagesTypeAdapter,
    ModelResponseStreamEvent,
    RetryPromptPart,
    ToolCallPart,
    ToolReturnPart,
)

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
from ello_server.errors import ElloError, InternalError, RunCancelledError

from .models import (
    AgentEventMessage,
    CompactionFailedPayload,
    CompactionStartedPayload,
    ContextCompactedPayload,
    ContextPrunedPayload,
    ErrorInfo,
    EventPayload,
    MessageEnvelope,
    ModelRetryingPayload,
    ModelStreamPayload,
    RpcErrorResponse,
    RunError,
    RunResult,
    RunStart,
    ToolCalledPayload,
    ToolFinishedPayload,
    Usage,
)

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


def request_error(error: Exception, request_id: str | int | None) -> RpcErrorResponse:
    """为尚未接受的请求构造 JSON-RPC 错误响应；未知异常不泄露细节。"""
    safe = error if isinstance(error, ElloError) else InternalError(error)
    return RpcErrorResponse(id=request_id, error=ErrorInfo(code=safe.code, message=safe.message))


def encode_messages(messages: Sequence[ModelMessage]) -> MessageEnvelope:
    """用 pydantic_ai 的序列化器编码消息，保留 provider 元数据。"""
    return MessageEnvelope(messages=ModelMessagesTypeAdapter.dump_python(list(messages), mode="json"))


def decode_messages(envelope: MessageEnvelope) -> list[ModelMessage]:
    """校验并恢复消息。

    Raises:
        ValidationError: 内层消息不符合 pydantic_ai 消息契约。
    """
    return ModelMessagesTypeAdapter.validate_python(envelope.messages)
