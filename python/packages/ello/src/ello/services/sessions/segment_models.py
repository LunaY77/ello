# pyright: strict
"""富文本 Composer 保序 `segments[]`、消息入站与运行中排队队列强类型模型。"""

from __future__ import annotations

from typing import Annotated, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models.enums import QueueDeliveryMode, QueueItemStatus
from ello.services.runs.ports import DeliveryMode, SubmissionDisposition

type SkillSourceKind = Literal["project", "personal", "bot", "plugin"]


class _StrictModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class TextSegment(_StrictModel):
    """行内纯文本段。"""

    type: Literal["text"] = "text"
    text: str


class BotMentionSegment(_StrictModel):
    """行内 `@bot` 原子块（支持单条消息内保序混排多个 Bot）。"""

    type: Literal["bot"] = "bot"
    bot_id: str | None = None
    name: str | None = None

    @model_validator(mode="after")
    def _require_identifier(self) -> Self:
        """确保 `@bot` 段至少提供非空 `bot_id` 或 `name`。"""
        has_id = isinstance(self.bot_id, str) and bool(self.bot_id.strip())
        has_name = isinstance(self.name, str) and bool(self.name.strip())
        if not has_id and not has_name:
            raise ValueError("Bot mention segment requires 'bot_id' or 'name'")
        return self


class FileMentionSegment(_StrictModel):
    """行内 `@file` 原子块。"""

    type: Literal["file"] = "file"
    path: str = Field(min_length=1)
    project_id: str | None = None
    start_line: int | None = Field(default=None, ge=1)
    end_line: int | None = Field(default=None, ge=1)

    @model_validator(mode="after")
    def _validate_lines(self) -> Self:
        """校验行号区间的先后约束。"""
        if self.end_line is not None and self.start_line is None:
            raise ValueError("end_line requires start_line in file mention segment")
        if self.start_line is not None and self.end_line is not None and self.end_line < self.start_line:
            raise ValueError("end_line must be >= start_line in file mention segment")
        return self


class ChatMentionSegment(_StrictModel):
    """行内 `@chat` 跨会话引用原子块。"""

    type: Literal["chat"] = "chat"
    session_id: str = Field(min_length=1)
    node_id: str | None = None
    title: str | None = None


class CommandSegment(_StrictModel):
    """行内 `/cmd` 斜杠命令原子块。"""

    type: Literal["cmd"] = "cmd"
    name: str = Field(min_length=1)
    args: str = ""


class SkillSegment(_StrictModel):
    """行内 `$skill` / `/skill` 技能原子块。"""

    type: Literal["skill"] = "skill"
    name: str = Field(min_length=1)
    source: SkillSourceKind | None = None


class ImageRefSegment(_StrictModel):
    """行内 `[Image #N]` 图片引用原子块（对应 `parts[]` 中第 `index` 张 `input_image`，支持 Rewind 无损还原）。"""

    type: Literal["image_ref"] = "image_ref"
    index: int = Field(ge=1)
    attachment_id: str = Field(min_length=1)


type MessageSegment = Annotated[
    TextSegment
    | BotMentionSegment
    | FileMentionSegment
    | ChatMentionSegment
    | CommandSegment
    | SkillSegment
    | ImageRefSegment,
    Field(discriminator="type"),
]


class ResolvedBotMention(_StrictModel):
    """按出现顺序解析后的 `@bot` 提及。"""

    position: int = Field(ge=0)
    bot_id: str
    name: str


class ResolvedFileMention(_StrictModel):
    """按出现顺序解析后的 `@file` 提及与规范 `ello://` URI。"""

    position: int = Field(ge=0)
    path: str
    uri: str | None = None
    start_line: int | None = None
    end_line: int | None = None


class ResolvedChatMention(_StrictModel):
    """按出现顺序解析后的 `@chat` 引用与规范 `ello://` URI。"""

    position: int = Field(ge=0)
    session_id: str
    node_id: str | None = None
    uri: str
    title: str | None = None


class MessageIngressRequest(_StrictModel):
    """消息入站请求：支持 D8 保序 `segments[]` 和/或结构化 `parts[]`、`delivery_mode` 与 `reply_to_node_id`。"""

    segments: list[MessageSegment] | None = None
    parts: list[dict[str, JsonValue]] | None = None
    delivery_mode: DeliveryMode = "auto"
    reply_to_node_id: str | None = None

    @model_validator(mode="after")
    def _require_payload(self) -> Self:
        """要求 `segments` 或 `parts` 至少一项非空。"""
        if not self.segments and not self.parts:
            raise ValueError("Message requires non-empty 'segments' or 'parts'")
        return self


class MessageIngressResponse(_StrictModel):
    """消息入站受理响应（支持 `Idempotency-Key` 精确回放）。"""

    session_id: str
    disposition: SubmissionDisposition
    delivery_mode: DeliveryMode
    input_id: str
    run_id: str | None = None
    node_id: str | None = None
    queue_item_id: str | None = None
    rendered_text: str
    mentioned_bots: tuple[ResolvedBotMention, ...] = ()
    file_mentions: tuple[ResolvedFileMention, ...] = ()
    chat_mentions: tuple[ResolvedChatMention, ...] = ()
    commands: tuple[str, ...] = ()
    skills: tuple[str, ...] = ()
    replayed: bool = False


class QueueItemResponse(_StrictModel):
    """运行中 Steer/Queue 缓冲队列项响应。"""

    id: str
    session_id: str
    delivery_mode: QueueDeliveryMode
    status: QueueItemStatus
    input_id: str
    source_kind: str = "app"
    text: str
    parts: tuple[dict[str, JsonValue], ...] = ()
    segments: tuple[dict[str, JsonValue], ...] = ()
    position: int
    created_at: str
    updated_at: str


class QueueListResponse(_StrictModel):
    """会话待处理队列响应。"""

    items: tuple[QueueItemResponse, ...]


class QueueItemPatchRequest(_StrictModel):
    """编辑排队中消息请求。"""

    segments: list[MessageSegment] | None = None
    parts: list[dict[str, JsonValue]] | None = None
    delivery_mode: QueueDeliveryMode | None = None


__all__ = [
    "BotMentionSegment",
    "ChatMentionSegment",
    "CommandSegment",
    "FileMentionSegment",
    "ImageRefSegment",
    "MessageIngressRequest",
    "MessageIngressResponse",
    "MessageSegment",
    "QueueItemPatchRequest",
    "QueueItemResponse",
    "QueueListResponse",
    "ResolvedBotMention",
    "ResolvedChatMention",
    "ResolvedFileMention",
    "SkillSegment",
    "SkillSourceKind",
    "TextSegment",
]
