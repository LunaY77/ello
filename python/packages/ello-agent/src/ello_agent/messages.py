"""Responses 原始 item、会话元数据和无状态请求投影。"""

from collections.abc import Iterable, Sequence
from datetime import UTC, datetime
from typing import Any, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue

type JsonObject = dict[str, Any]
type ContentPart = JsonObject
type ToolSpec = JsonObject
type ToolCall = JsonObject
type Content = str | list[ContentPart]
type ToolOutcome = Literal["success", "failed", "retry"]


class _Model(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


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

    item: JsonObject
    meta: ItemMeta

    @classmethod
    def user(cls, content: Content, *, input_id: str | None = None, run_id: str = "") -> Self:
        """以输入块构造用户消息。"""
        return cls(
            item={
                "type": "message",
                "role": "user",
                "content": [text_part(content)] if isinstance(content, str) else content,
            },
            meta=ItemMeta(run_id=run_id, input_id=input_id),
        )

    @classmethod
    def system(cls, text: str) -> Self:
        """请求构建时产生的系统指令，不写入会话。"""
        return cls(item={"type": "message", "role": "system", "content": text}, meta=ItemMeta(run_id=""))

    @classmethod
    def tool(
        cls,
        call_id: str,
        content: Content,
        *,
        outcome: ToolOutcome = "success",
        metadata: JsonValue = None,
        run_id: str = "",
    ) -> Self:
        """一个工具结果。"""
        return cls(
            item={"type": "function_call_output", "call_id": call_id, "output": content},
            meta=ItemMeta(outcome=outcome, metadata=metadata, run_id=run_id),
        )

    @property
    def role(self) -> str:
        """item 在对话中的参与方。"""
        return self.item.get("role") or ("tool" if self.item["type"] == "function_call_output" else "assistant")

    @property
    def content(self) -> Any:
        return self.item.get("output" if self.role == "tool" else "content")

    @property
    def text(self) -> str:
        return content_text(self.content)

    @property
    def tool_calls(self) -> list[JsonObject]:
        return [self.item] if self.item["type"] == "function_call" else []

    @property
    def tool_call_id(self) -> str | None:
        return self.item.get("call_id") if self.role == "tool" else None

    def with_content(self, content: Content) -> Self:
        """生成请求视图中的内容替换。"""
        return self.model_copy(update={"item": {**self.item, "output" if self.role == "tool" else "content": content}})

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


def content_text(content: object) -> str:
    """按顺序拼接内容块中的文本。"""
    if isinstance(content, str):
        return content
    return (
        "\n\n".join(
            part["text"]
            for part in content
            if isinstance(part, dict) and part.get("type") in ("output_text", "input_text")
        )
        if isinstance(content, list)
        else ""
    )


def is_image_part(part: object) -> bool:
    return isinstance(part, dict) and part.get("type") == "input_image"


def image_url(part: JsonObject) -> str:
    return part["image_url"]


def text_part(text: str) -> JsonObject:
    return {"type": "input_text", "text": text}


def total_usage(messages: Iterable[Message]) -> UsageTotals:
    totals = UsageTotals()
    for m in messages:
        if m.usage is not None:
            totals = totals.add(m.usage, requests=1)
        elif m.role == "tool" and m.outcome != "retry":
            totals = totals.add(tool_calls=1)
    return totals


def project(messages: Sequence[Message]) -> list[JsonObject]:
    """只在发送前剥离服务端字段，舍去没有后继输出的推理项。"""
    seen: set[str | None] = set()
    items: list[JsonObject] = []
    for message in reversed(messages):
        item = message.item
        if message.role == "system":
            continue
        if item["type"] == "reasoning":
            if message.meta.response_id in seen:
                items.append({k: v for k, v in item.items() if k in ("type", "id", "summary", "encrypted_content")})
        else:
            items.append({k: v for k, v in item.items() if k not in ("id", "status")})
        if message.meta.response_id:
            seen.add(message.meta.response_id)
    return items[::-1]
