# pyright: strict
"""多 Bot 群聊控制面请求与响应 Pydantic 模型（`ConfigDict(frozen=True, extra="forbid")`）。"""

from __future__ import annotations

from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.models.enums import BotGroupMessageSenderKind, BotGroupMessageStatus

DEFAULT_BOT_GROUP_MESSAGES_LIMIT = 50
MAX_BOT_GROUP_MESSAGES_LIMIT = 200
MAX_GROUP_NAME_LENGTH = 120
MAX_GROUP_MESSAGE_CONTENT_LENGTH = 32000
MAX_GROUP_MEMBERS = 64


class GroupReplyPolicyBot(BaseModel):
    """指定单一 Bot 回复策略。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["bot"] = "bot"
    bot_id: str = Field(min_length=1, max_length=128)


class GroupReplyPolicyAll(BaseModel):
    """群内全部有效 Bot 共同回复策略。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["all"] = "all"


class GroupReplyPolicyMentionedOnly(BaseModel):
    """仅当显式 `@` 提及时才回复的静默策略。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["mentioned_only"] = "mentioned_only"


type GroupReplyPolicy = Annotated[
    GroupReplyPolicyBot | GroupReplyPolicyAll | GroupReplyPolicyMentionedOnly,
    Field(discriminator="kind"),
]


class BotGroupLastMessagePreview(BaseModel):
    """群列表卡片使用的最新一条消息摘要。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    sender_kind: BotGroupMessageSenderKind
    sender_bot_id: str | None = None
    sender_name: str
    content: str
    status: BotGroupMessageStatus
    created_at: str


class BotGroupView(BaseModel):
    """多 Bot 群聊对外展示视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    name: str
    member_bot_ids: tuple[str, ...]
    reply_policy: GroupReplyPolicy
    muted: bool
    unread: bool
    last_message: BotGroupLastMessagePreview | None = None
    last_message_at: str | None = None
    revision: int = Field(ge=1)
    created_at: str
    updated_at: str


class BotGroupListResponse(BaseModel):
    """群聊列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[BotGroupView, ...]


class CreateBotGroupInput(BaseModel):
    """创建多 Bot 群聊请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1, max_length=MAX_GROUP_NAME_LENGTH)
    member_bot_ids: tuple[str, ...] = Field(min_length=1, max_length=MAX_GROUP_MEMBERS)
    reply_policy: GroupReplyPolicy | None = None
    muted: bool = False


class UpdateBotGroupInput(BaseModel):
    """更新多 Bot 群聊请求体（改名、成员增删/替换、改策略、改静音）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str | None = Field(default=None, min_length=1, max_length=MAX_GROUP_NAME_LENGTH)
    member_bot_ids: tuple[str, ...] | None = Field(default=None, min_length=1, max_length=MAX_GROUP_MEMBERS)
    add_bot_ids: tuple[str, ...] | None = Field(default=None, max_length=MAX_GROUP_MEMBERS)
    remove_bot_ids: tuple[str, ...] | None = Field(default=None, max_length=MAX_GROUP_MEMBERS)
    reply_policy: GroupReplyPolicy | None = None
    muted: bool | None = None


class MarkBotGroupReadInput(BaseModel):
    """标记群聊已读或未读请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    unread: bool = False


class BotGroupMessageView(BaseModel):
    """单条群消息对外展示视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    group_id: str
    sender_kind: BotGroupMessageSenderKind
    sender_bot_id: str | None = None
    sender_name: str
    content: str
    reply_policy: GroupReplyPolicy | None = None
    mentioned_bot_ids: tuple[str, ...] = ()
    status: BotGroupMessageStatus
    error_message: str | None = None
    created_at: str


class BotGroupMessageListResponse(BaseModel):
    """群消息游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[BotGroupMessageView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class SendBotGroupMessageInput(BaseModel):
    """发送群聊用户消息请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    content: str = Field(min_length=1, max_length=MAX_GROUP_MESSAGE_CONTENT_LENGTH)
    sender_name: str = Field(default="You", min_length=1, max_length=120)
    reply_policy: GroupReplyPolicy | None = None
    mentioned_bot_ids: tuple[str, ...] = Field(default=(), max_length=MAX_GROUP_MEMBERS)


class SendBotGroupMessageResponse(BaseModel):
    """发送群消息后的即时回执（含已落盘用户消息与本次实际调度的目标 Bot IDs）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    message: BotGroupMessageView
    effective_reply_policy: GroupReplyPolicy
    dispatched_bot_ids: tuple[str, ...]


__all__ = [
    "DEFAULT_BOT_GROUP_MESSAGES_LIMIT",
    "MAX_BOT_GROUP_MESSAGES_LIMIT",
    "MAX_GROUP_MEMBERS",
    "MAX_GROUP_MESSAGE_CONTENT_LENGTH",
    "MAX_GROUP_NAME_LENGTH",
    "BotGroupLastMessagePreview",
    "BotGroupListResponse",
    "BotGroupMessageListResponse",
    "BotGroupMessageView",
    "BotGroupView",
    "CreateBotGroupInput",
    "GroupReplyPolicy",
    "GroupReplyPolicyAll",
    "GroupReplyPolicyBot",
    "GroupReplyPolicyMentionedOnly",
    "MarkBotGroupReadInput",
    "SendBotGroupMessageInput",
    "SendBotGroupMessageResponse",
    "UpdateBotGroupInput",
]
