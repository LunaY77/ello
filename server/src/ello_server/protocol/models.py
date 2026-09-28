"""握手与 Agent 运行的最小传输契约；Pydantic AI 的消息和 parts 以其原生 JSON 承载。"""

from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue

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
    """工具调用开始；`part` 是 pydantic_ai ToolCallPart 的 JSON。"""

    type: Literal["tool_called"] = "tool_called"
    part: JsonValue


class ToolFinishedPayload(ProtocolModel):
    """工具调用结束；`part` 是 pydantic_ai ToolReturnPart 或 RetryPromptPart 的 JSON。"""

    type: Literal["tool_finished"] = "tool_finished"
    part: JsonValue


EventPayload = Annotated[
    ModelStreamPayload | ModelRetryingPayload | ToolCalledPayload | ToolFinishedPayload,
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
