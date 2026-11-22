"""会话历史的消息：LiteLLM Chat 消息 dict，加上 Ello 附加在消息之外的元数据。

`chat` 原样交给 `litellm.acompletion(messages=...)`，不做任何转换；Ello 的元数据（输入 id、
用量、工具结果的 outcome 与工具的结构化 metadata）放在 `Message` 上，不进消息 dict，
因为 provider 可能拒收未知键。

Chat 消息在运行时是普通 dict，JSON Schema 取自 LiteLLM 自己的 TypedDict。TypedDict 不直接作
pydantic 字段：其中的 `Iterable` 字段校验后是一次性迭代器，序列化第二次时内容为空。
"""

import warnings
from collections.abc import Iterable, Sequence
from datetime import UTC, datetime
from typing import Annotated, Any, Literal, Self

from litellm import Usage
from litellm.types.llms.openai import (
    ChatCompletionAssistantMessage,
    ChatCompletionAssistantToolCall,
    ChatCompletionDeltaChunk,
    ChatCompletionImageObject,
    ChatCompletionRedactedThinkingBlock,
    ChatCompletionSystemMessage,
    ChatCompletionTextObject,
    ChatCompletionThinkingBlock,
    ChatCompletionToolMessage,
    ChatCompletionToolParam,
    ChatCompletionUsageBlock,
    ChatCompletionUserMessage,
)
from pydantic import (
    BaseModel,
    ConfigDict,
    Field,
    GetJsonSchemaHandler,
    JsonValue,
    PlainSerializer,
    TypeAdapter,
    model_validator,
)
from pydantic.json_schema import JsonSchemaValue
from pydantic_core import CoreSchema


class _LiteLLMSchema:
    """让 `dict[str, Any]` 字段的 JSON Schema 取自 LiteLLM 的 TypedDict；校验与序列化仍按普通 dict。

    TypedDict 的 core schema 只在生成 JSON Schema 时构造，导入本模块不付出这笔开销。
    """

    def __init__(self, source: object) -> None:
        self._source = source

    def __get_pydantic_json_schema__(self, core_schema: CoreSchema, handler: GetJsonSchemaHandler) -> JsonSchemaValue:
        with warnings.catch_warnings():
            # LiteLLM 的部分 TypedDict 字段标了 ReadOnly；这里只取 schema，不关心可变性。
            warnings.simplefilter("ignore", UserWarning)
            core = TypeAdapter(self._source).core_schema
        return handler(core)


class ChatDeltaSchema(ChatCompletionDeltaChunk, total=False):
    """`Delta.model_dump(exclude_none=True)` 中 Ello 转发的键：LiteLLM 的增量块加上推理字段。"""

    reasoning_content: str
    thinking_blocks: list[ChatCompletionThinkingBlock | ChatCompletionRedactedThinkingBlock]


type JsonObject = dict[str, Any]

ChatMessage = Annotated[
    JsonObject,
    _LiteLLMSchema(
        Annotated[
            ChatCompletionUserMessage
            | ChatCompletionAssistantMessage
            | ChatCompletionToolMessage
            | ChatCompletionSystemMessage,
            Field(discriminator="role"),
        ]
    ),
]
"""一条 LiteLLM Chat 消息：user、assistant、tool 或 system。"""

ChatDelta = Annotated[JsonObject, _LiteLLMSchema(ChatDeltaSchema)]
"""流式响应的一个增量（`choices[0].delta`）：content、reasoning_content 拼接，tool_calls 按 index 合并。"""

ToolCall = Annotated[JsonObject, _LiteLLMSchema(ChatCompletionAssistantToolCall)]
"""assistant 消息中的一个工具调用：`{"id", "type": "function", "function": {"name", "arguments"}}`。"""

ContentPart = Annotated[JsonObject, _LiteLLMSchema(ChatCompletionTextObject | ChatCompletionImageObject)]
"""用户输入或工具结果中的一个内容块：`{"type": "text", "text"}` 或 `{"type": "image_url", "image_url": {"url"}}`。"""

ToolSpec = Annotated[JsonObject, _LiteLLMSchema(ChatCompletionToolParam)]
"""传给 `acompletion(tools=...)` 的一个函数工具。"""


def _dump_usage(usage: Usage) -> JsonObject:
    return usage.model_dump(exclude_none=True)


ResponseUsage = Annotated[
    Usage, PlainSerializer(_dump_usage, return_type=dict[str, Any]), _LiteLLMSchema(ChatCompletionUsageBlock)
]
"""一次响应的 LiteLLM `Usage`。LiteLLM 在构造时删掉了未出现的字段，pydantic 的默认序列化会对此报警告，
这里交给它自己的 `model_dump`（去掉空字段）；JSON Schema 取 LiteLLM 的用量块 TypedDict。"""

type Content = str | list[ContentPart]
"""user 与 tool 消息的 content：文本，或文本与图片的序列。"""

type ToolOutcome = Literal["success", "failed", "retry"]
"""工具结果：成功、执行失败，或调用本身不合法（未知工具、参数校验失败）而请模型重试。"""


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class Message(_Model):
    """历史中的一条消息：`chat` 是 LiteLLM Chat 消息，其余字段是 Ello 的元数据，按角色出现。

    - user：`input_id` 是交付它的队列输入 id（直接追加的输入没有）。
    - assistant：`usage` 是这次响应的用量，`model` 是发起请求的模型引用。
    - tool：`outcome` 与 `metadata`（工具的结构化输出，给 Client 渲染）。

    读取时忽略版本 2 早期记录中 user 消息上的 `shell` 字段（用户 shell 命令）。
    """

    # JSON Schema 标题沿用 ChatRecord。
    model_config = ConfigDict(title="ChatRecord")

    chat: ChatMessage
    at: datetime = Field(default_factory=lambda: datetime.now(UTC))
    input_id: str | None = None
    usage: ResponseUsage | None = None
    model: str | None = None
    outcome: ToolOutcome | None = None
    metadata: JsonValue = None

    @model_validator(mode="before")
    @classmethod
    def _ignore_shell(cls, data: Any) -> Any:
        if isinstance(data, dict) and "shell" in data:
            return {key: value for key, value in data.items() if key != "shell"}  # pyright: ignore[reportUnknownVariableType]
        return data

    @classmethod
    def user(cls, content: Content, *, input_id: str | None = None) -> Self:
        """一条用户消息。"""
        return cls(chat={"role": "user", "content": content}, input_id=input_id)

    @classmethod
    def system(cls, text: str) -> Self:
        """一条 system 消息。"""
        return cls(chat={"role": "system", "content": text})

    @classmethod
    def tool(
        cls, call_id: str, content: Content, *, outcome: ToolOutcome = "success", metadata: JsonValue = None
    ) -> Self:
        """一个工具调用的结果。"""
        return cls(
            chat={"role": "tool", "tool_call_id": call_id, "content": content}, outcome=outcome, metadata=metadata
        )

    @property
    def role(self) -> str:
        """Chat 消息的角色。"""
        return self.chat["role"]

    @property
    def text(self) -> str:
        """消息内容中的全部文本，按顺序拼接；图片不计入。"""
        return content_text(self.chat.get("content"))

    @property
    def tool_calls(self) -> list[JsonObject]:
        """assistant 消息中的工具调用；其他角色为空。"""
        return list(self.chat.get("tool_calls") or ()) if self.role == "assistant" else []

    @property
    def tool_call_id(self) -> str | None:
        """tool 消息回应的工具调用 id；其他角色为 None。"""
        return self.chat.get("tool_call_id") if self.role == "tool" else None

    def with_chat(self, chat: JsonObject) -> Self:
        """元数据不变、换一条 Chat 消息；用于请求视图中的裁剪与降级。"""
        return self.model_copy(update={"chat": chat})


class UsageTotals(_Model):
    """累计用量：请求次数、工具调用数与 token；由单次响应的 LiteLLM `Usage` 相加得到。

    `prompt_tokens` 含缓存读写的 token（LiteLLM 的口径），`cache_read_tokens`、`cache_write_tokens` 是其中的部分。
    """

    requests: int = 0
    tool_calls: int = 0
    prompt_tokens: int = 0
    completion_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0

    def add(self, usage: Usage | None = None, *, requests: int = 0, tool_calls: int = 0) -> Self:
        """加上一次响应的用量与计数，返回新的累计。"""
        values = self.model_dump()
        values["requests"] += requests
        values["tool_calls"] += tool_calls
        if usage is not None:
            details = usage.prompt_tokens_details
            values["prompt_tokens"] += usage.prompt_tokens or 0
            values["completion_tokens"] += usage.completion_tokens or 0
            values["cache_read_tokens"] += (details.cached_tokens if details else None) or 0
            values["cache_write_tokens"] += (getattr(details, "cache_write_tokens", None) if details else None) or 0
        return type(self)(**values)

    def __add__(self, other: Self) -> Self:
        return type(self)(**{key: value + getattr(other, key) for key, value in self.model_dump().items()})


def content_text(content: object) -> str:
    """content（文本、内容块序列或 None）中的文本，按顺序以空行拼接；图片不计入。"""
    if content is None:
        return ""
    if isinstance(content, str):
        return content
    return "\n\n".join(part["text"] for part in _parts(content) if part.get("type") == "text")


def is_image_part(part: object) -> bool:
    """是否为图片内容块。"""
    return isinstance(part, dict) and part.get("type") == "image_url"


def image_url(part: JsonObject) -> str:
    """图片内容块的 URL（data URL 或 http(s)）。"""
    value = part["image_url"]
    return value if isinstance(value, str) else value["url"]


def text_part(text: str) -> JsonObject:
    """一个文本内容块。"""
    return {"type": "text", "text": text}


def total_usage(messages: Iterable[Message]) -> UsageTotals:
    """一组消息的累计：每条 assistant 消息计一次请求，每个执行过的工具调用（outcome 不是 retry）计一次。"""
    totals = UsageTotals()
    for message in messages:
        if message.role == "assistant":
            totals = totals.add(message.usage, requests=1)
        elif message.role == "tool" and message.outcome != "retry":
            totals = totals.add(tool_calls=1)
    return totals


def apply_delta(partial: JsonObject | None, delta: JsonObject) -> JsonObject:
    """把一个流式增量合并进正在生成的 assistant 消息，返回新消息（OpenAI 流规则）。

    content、reasoning_content 拼接；thinking 块的文本拼接到最后一个未签名的块，签名随后到达；
    tool_calls 按 index 合并：id 与函数名取首次出现的值，arguments 拼接。
    """
    message: JsonObject = dict(partial) if partial is not None else {"role": "assistant", "content": None}
    for key in ("content", "reasoning_content"):
        if isinstance(delta.get(key), str):
            message[key] = (message.get(key) or "") + delta[key]
    if delta.get("thinking_blocks"):
        blocks: list[JsonObject] = list(message.get("thinking_blocks") or ())
        for block in delta["thinking_blocks"]:
            last = blocks[-1] if blocks else None
            if last is not None and last["type"] == block["type"] == "thinking" and not last.get("signature"):
                merged = {**last, "thinking": last.get("thinking", "") + block.get("thinking", "")}
                if block.get("signature"):
                    merged["signature"] = block["signature"]
                blocks[-1] = merged
            else:
                blocks.append(dict(block))
        message["thinking_blocks"] = blocks
    if delta.get("tool_calls"):
        calls: list[JsonObject] = list(message.get("tool_calls") or ())
        for chunk in delta["tool_calls"]:
            index = chunk.get("index", len(calls))
            while len(calls) <= index:
                calls.append({"id": "", "type": "function", "function": {"name": "", "arguments": ""}})
            call, function = calls[index], chunk.get("function") or {}
            calls[index] = {
                **call,
                "id": call["id"] or chunk.get("id") or "",
                "function": {
                    "name": call["function"]["name"] or function.get("name") or "",
                    "arguments": call["function"]["arguments"] + (function.get("arguments") or ""),
                },
            }
        message["tool_calls"] = calls
    return message


def _parts(content: object) -> Sequence[JsonObject]:
    return [part for part in content if isinstance(part, dict)] if isinstance(content, list) else []
