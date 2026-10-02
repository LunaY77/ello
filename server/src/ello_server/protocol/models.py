"""握手与 Agent 运行的最小传输契约；Pydantic AI 的消息和 parts 以其原生 JSON 承载。"""

from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello_server.agent.tools import ToolDisplay
from ello_server.errors import ErrorCode


class ProtocolModel(BaseModel):
    """禁止传输对象携带未声明字段；`kind`、`type` 等带默认值的字段在 schema 中同样必填。"""

    model_config = ConfigDict(extra="forbid", json_schema_serialization_defaults_required=True)


class Handshake(ProtocolModel):
    """连接的协议版本、Server 身份与能力。"""

    kind: Literal["handshake"] = "handshake"
    protocol_version: Literal["v1"] = "v1"
    server_version: str
    daemon_id: str
    capabilities: list[str]
    ello_home: str


class RunStart(ProtocolModel):
    """Agent 运行已被接受。"""

    kind: Literal["agent.run.start"] = "agent.run.start"
    run_id: str
    agent_name: str


class ModelStreamPayload(ProtocolModel):
    """模型流事件；`event` 是 pydantic_ai ModelResponseStreamEvent 的 JSON。"""

    type: Literal["model_stream"] = "model_stream"
    event: JsonValue


class ModelRetryingPayload(ProtocolModel):
    """模型请求将重试；Client 应丢弃本次请求已显示的增量。"""

    type: Literal["model_retrying"] = "model_retrying"
    attempt: int = Field(ge=1)
    delay: float = Field(ge=0)
    code: ErrorCode
    message: str


class ToolCalledPayload(ProtocolModel):
    """工具调用开始；`part` 是 pydantic_ai ToolCallPart 的 JSON，`display` 是通用展示。"""

    type: Literal["tool_called"] = "tool_called"
    part: JsonValue
    display: ToolDisplay


class ToolFinishedPayload(ProtocolModel):
    """工具调用结束；`part` 是 pydantic_ai ToolReturnPart 或 RetryPromptPart 的 JSON。

    `summary` 是成功结果的一行摘要；失败、参数重试或无法识别的结果为 null。
    """

    type: Literal["tool_finished"] = "tool_finished"
    part: JsonValue
    summary: str | None


class ContextPrunedPayload(ProtocolModel):
    """较早的大工具结果在请求视图中被裁剪；`pruned` 是新裁剪的结果个数，`tokens_after` 为估算值。"""

    type: Literal["context_pruned"] = "context_pruned"
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)
    pruned: int = Field(ge=1)


CompactionTrigger = Literal["auto", "reactive", "manual"]


class CompactionStartedPayload(ProtocolModel):
    """开始压缩上下文。"""

    type: Literal["compaction_started"] = "compaction_started"
    trigger: CompactionTrigger


class ContextCompactedPayload(ProtocolModel):
    """上下文已压缩；`tokens_after` 是新视图的估算值。"""

    type: Literal["context_compacted"] = "context_compacted"
    trigger: CompactionTrigger
    tokens_before: int = Field(ge=0)
    tokens_after: int = Field(ge=0)


class CompactionFailedPayload(ProtocolModel):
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


class AgentEventMessage(ProtocolModel):
    """运行中按序发布的增量事件。"""

    kind: Literal["agent.event"] = "agent.event"
    run_id: str
    sequence: int = Field(ge=1)
    event: EventPayload


class Usage(ProtocolModel):
    """一次运行累计的模型用量。"""

    requests: int = Field(ge=0)
    tool_calls: int = Field(ge=0)
    input_tokens: int = Field(ge=0)
    output_tokens: int = Field(ge=0)


class RunResult(ProtocolModel):
    """运行成功结束。"""

    kind: Literal["agent.run.result"] = "agent.run.result"
    run_id: str
    output: str
    turns: int = Field(ge=1)
    usage: Usage


class RunError(ProtocolModel):
    """已接受的运行以错误或取消结束。"""

    kind: Literal["agent.run.error"] = "agent.run.error"
    run_id: str
    code: ErrorCode
    message: str


class ErrorInfo(ProtocolModel):
    """请求接受前失败时的错误码与文案。"""

    code: ErrorCode
    message: str


class RpcErrorResponse(ProtocolModel):
    """以 JSON-RPC 错误响应拒绝尚未接受的请求。"""

    jsonrpc: Literal["2.0"] = "2.0"
    id: str | int | None
    error: ErrorInfo


class MessageEnvelope(ProtocolModel):
    """封装 pydantic_ai 编码的消息 JSON，不重新定义消息语义。"""

    version: Literal[1] = 1
    messages: list[JsonValue]
