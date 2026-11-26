"""Responses 原始 item、会话元数据和无状态请求投影。"""

from collections.abc import Iterable, Sequence
from datetime import UTC, datetime
from typing import Annotated, Any, Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Discriminator, Field, JsonValue, Tag

type JsonObject = dict[str, Any]
type ToolSpec = JsonObject
type ToolOutcome = Literal["success", "failed", "retry"]


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class _ExtraModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="allow")


class InputTextPart(_ExtraModel):
    """用户输入文本块。"""

    type: Literal["input_text"] = "input_text"
    text: str


class OutputTextPart(_ExtraModel):
    """模型输出文本块。"""

    type: Literal["output_text"] = "output_text"
    text: str
    annotations: list[JsonValue] = Field(default_factory=lambda: [])


class InputImagePart(_ExtraModel):
    """图片输入块。"""

    type: Literal["input_image"] = "input_image"
    image_url: str


class RefusalPart(_ExtraModel):
    """模型拒答块。"""

    type: Literal["refusal"] = "refusal"
    refusal: str


type ContentPart = Annotated[
    InputTextPart | OutputTextPart | InputImagePart | RefusalPart,
    Field(discriminator="type"),
]
type Content = str | list[ContentPart]


class ReasoningSummaryPart(_ExtraModel):
    """推理摘要文本块。"""

    type: Literal["summary_text"] = "summary_text"
    text: str


class UserMessageItem(_ExtraModel):
    """用户消息 item。"""

    type: Literal["message"] = "message"
    role: Literal["user"] = "user"
    content: Content


class SystemMessageItem(_ExtraModel):
    """系统指令 item。"""

    type: Literal["message"] = "message"
    role: Literal["system"] = "system"
    content: str


class AssistantMessageItem(_ExtraModel):
    """助手消息 item。"""

    type: Literal["message"] = "message"
    role: Literal["assistant"] = "assistant"
    content: Content = Field(default_factory=lambda: [])


class ReasoningItem(_ExtraModel):
    """推理项，按档案可携带加密推理内容。"""

    type: Literal["reasoning"] = "reasoning"
    id: str | None = None
    summary: list[ReasoningSummaryPart] = Field(default_factory=lambda: [])
    encrypted_content: str | None = None


class FunctionCallItem(_ExtraModel):
    """模型发起的函数调用 item。"""

    type: Literal["function_call"] = "function_call"
    call_id: str
    name: str
    arguments: str = "{}"


class FunctionCallOutputItem(_ExtraModel):
    """工具执行结果 item。"""

    type: Literal["function_call_output"] = "function_call_output"
    call_id: str
    output: Content


def _item_discriminator(value: Any) -> str:
    if isinstance(value, dict):
        raw = cast("dict[str, Any]", value)
        kind = raw.get("type")
        return f"message:{raw.get('role')}" if kind == "message" else str(kind)
    kind = getattr(value, "type", None)
    return f"message:{getattr(value, 'role', None)}" if kind == "message" else str(kind)


type MessageItem = Annotated[
    Annotated[UserMessageItem, Tag("message:user")]
    | Annotated[SystemMessageItem, Tag("message:system")]
    | Annotated[AssistantMessageItem, Tag("message:assistant")]
    | Annotated[ReasoningItem, Tag("reasoning")]
    | Annotated[FunctionCallItem, Tag("function_call")]
    | Annotated[FunctionCallOutputItem, Tag("function_call_output")],
    Discriminator(_item_discriminator),
]


class ResponseUsage(_Model):
    """上游报告的本次请求用量。"""

    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    reasoning_tokens: int = 0


class ItemMeta(_Model):
    """会话侧元数据，不发送给上游。"""

    at: datetime = Field(default_factory=lambda: datetime.now(UTC))
    run_id: str
    input_id: str | None = None
    response_id: str | None = None
    model: str | None = None
    usage: ResponseUsage | None = None
    outcome: ToolOutcome | None = None
    metadata: JsonValue = None


class Message(_Model):
    """原始 item 与其会话元数据。"""

    item: MessageItem
    meta: ItemMeta

    @classmethod
    def user(
        cls, content: str | Sequence[ContentPart | JsonObject], *, input_id: str | None = None, run_id: str = ""
    ) -> Self:
        """以输入块构造用户消息。"""
        parts: Content = [text_part(content)] if isinstance(content, str) else [coerce_part(p) for p in content]
        return cls(
            item=UserMessageItem(content=parts),
            meta=ItemMeta(run_id=run_id, input_id=input_id),
        )

    @classmethod
    def system(cls, text: str) -> Self:
        """请求构建时产生的系统指令，不写入会话。"""
        return cls(item=SystemMessageItem(content=text), meta=ItemMeta(run_id=""))

    @classmethod
    def tool(
        cls,
        call_id: str,
        content: str | Sequence[ContentPart | JsonObject],
        *,
        outcome: ToolOutcome = "success",
        metadata: JsonValue = None,
        run_id: str = "",
    ) -> Self:
        """一个工具结果。"""
        output: Content = content if isinstance(content, str) else [coerce_part(p) for p in content]
        return cls(
            item=FunctionCallOutputItem(call_id=call_id, output=output),
            meta=ItemMeta(outcome=outcome, metadata=metadata, run_id=run_id),
        )

    @property
    def role(self) -> str:
        """item 在对话中的参与方。"""
        match self.item:
            case UserMessageItem() | SystemMessageItem() | AssistantMessageItem():
                return self.item.role
            case FunctionCallOutputItem():
                return "tool"
            case _:
                return "assistant"

    @property
    def content(self) -> Content | None:
        """消息正文或工具输出；推理与函数调用 item 返回 None。"""
        match self.item:
            case FunctionCallOutputItem(output=output):
                return output
            case (
                UserMessageItem(content=content)
                | SystemMessageItem(content=content)
                | AssistantMessageItem(content=content)
            ):
                return content
            case _:
                return None

    @property
    def text(self) -> str:
        """提取消息中的纯文本内容。"""
        return content_text(self.content)

    @property
    def tool_calls(self) -> list[FunctionCallItem]:
        """该消息携带的工具调用列表。"""
        return [self.item] if isinstance(self.item, FunctionCallItem) else []

    @property
    def tool_call_id(self) -> str | None:
        """工具结果消息对应的调用 ID。"""
        return self.item.call_id if isinstance(self.item, FunctionCallOutputItem) else None

    def with_content(self, content: str | Sequence[ContentPart | JsonObject]) -> Self:
        """生成请求视图中的内容替换。"""
        normalized: Content = content if isinstance(content, str) else [coerce_part(p) for p in content]
        match self.item:
            case FunctionCallOutputItem():
                updated = self.item.model_copy(update={"output": normalized})
            case UserMessageItem() | AssistantMessageItem():
                updated = self.item.model_copy(update={"content": normalized})
            case SystemMessageItem():
                updated = self.item.model_copy(
                    update={"content": normalized if isinstance(normalized, str) else content_text(normalized)}
                )
            case _:
                return self
        return self.model_copy(update={"item": updated})

    @property
    def at(self) -> datetime:
        return self.meta.at

    @property
    def usage(self) -> ResponseUsage | None:
        return self.meta.usage

    @property
    def metadata(self) -> JsonValue:
        return self.meta.metadata

    @property
    def outcome(self) -> ToolOutcome | None:
        return self.meta.outcome

    @property
    def model(self) -> str | None:
        return self.meta.model

    @property
    def input_id(self) -> str | None:
        return self.meta.input_id


class UsageTotals(_Model):
    """累计请求、工具调用和 token 用量。"""

    requests: int = 0
    tool_calls: int = 0
    prompt_tokens: int = 0
    completion_tokens: int = 0
    cache_read_tokens: int = 0
    cache_write_tokens: int = 0

    def add(self, usage: ResponseUsage | None = None, *, requests: int = 0, tool_calls: int = 0) -> Self:
        """加上一次响应的用量与计数，返回新的累计。"""
        values = self.model_dump()
        values["requests"] += requests
        values["tool_calls"] += tool_calls
        if usage is not None:
            values["prompt_tokens"] += usage.input_tokens
            values["completion_tokens"] += usage.output_tokens
            values["cache_read_tokens"] += usage.cached_tokens
        return type(self)(**values)

    def __add__(self, other: Self) -> Self:
        return type(self)(**{key: value + getattr(other, key) for key, value in self.model_dump().items()})


def coerce_part(part: ContentPart | JsonObject) -> ContentPart:
    if isinstance(part, (InputTextPart, OutputTextPart, InputImagePart, RefusalPart)):
        return part
    kind = part.get("type")
    if kind == "input_text":
        return InputTextPart.model_validate(part)
    if kind == "output_text":
        return OutputTextPart.model_validate(part)
    if kind == "input_image":
        return InputImagePart.model_validate(part)
    if kind == "refusal":
        return RefusalPart.model_validate(part)
    raise ValueError(f"Unsupported content part type: {kind!r}")


def content_text(content: object) -> str:
    """按顺序拼接内容块中的文本。"""
    if isinstance(content, str):
        return content
    if not isinstance(content, list):
        return ""
    items = cast("list[Any]", content)
    texts: list[str] = []
    for part in items:
        if isinstance(part, (InputTextPart, OutputTextPart)):
            texts.append(part.text)
        elif isinstance(part, dict):
            raw = cast("dict[str, Any]", part)
            if raw.get("type") in ("output_text", "input_text") and isinstance(text := raw.get("text"), str):
                texts.append(text)
    return "\n\n".join(texts)


def is_image_part(part: object) -> bool:
    """判断内容块是否为图片输入。"""
    if isinstance(part, InputImagePart):
        return True
    if isinstance(part, dict):
        raw = cast("dict[str, Any]", part)
        return raw.get("type") == "input_image"
    return False


def image_url(part: ContentPart | JsonObject) -> str:
    """提取图片内容块的 URL。"""
    if isinstance(part, InputImagePart):
        return part.image_url
    if isinstance(part, dict):
        return str(part["image_url"])
    raise TypeError(f"Expected InputImagePart, got {type(part).__name__}")


def text_part(text: str) -> InputTextPart:
    """构造输入文本块。"""
    return InputTextPart(text=text)


def total_usage(messages: Iterable[Message]) -> UsageTotals:
    """汇总一组消息的请求、工具调用与 token 用量。"""
    totals = UsageTotals()
    for message in messages:
        if message.usage is not None:
            totals = totals.add(message.usage, requests=1)
        elif message.role == "tool" and message.outcome != "retry":
            totals = totals.add(tool_calls=1)
    return totals


def project(messages: Sequence[Message]) -> list[JsonObject]:
    """只在发送前剥离服务端字段，舍去没有后继输出的推理项。"""
    seen: set[str | None] = set()
    items: list[JsonObject] = []
    for message in reversed(messages):
        item = message.item
        if isinstance(item, SystemMessageItem):
            continue
        if isinstance(item, ReasoningItem):
            if message.meta.response_id in seen:
                items.append(
                    item.model_dump(
                        mode="json", include={"type", "id", "summary", "encrypted_content"}, exclude_none=True
                    )
                )
        else:
            items.append(item.model_dump(mode="json", exclude={"id", "status"}, exclude_none=True))
        if message.meta.response_id:
            seen.add(message.meta.response_id)
    return items[::-1]
