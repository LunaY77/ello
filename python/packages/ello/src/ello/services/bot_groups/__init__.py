# pyright: strict
"""多 Bot 群聊控制面领域服务统一出口。"""

from __future__ import annotations

from .executor import (
    BotGroupReplyExecutor,
    BotGroupReplyRequest,
    SchedulerBotGroupReplyExecutor,
    build_group_reply_prompt,
)
from .models import (
    DEFAULT_BOT_GROUP_MESSAGES_LIMIT,
    MAX_BOT_GROUP_MESSAGES_LIMIT,
    MAX_GROUP_MEMBERS,
    MAX_GROUP_MESSAGE_CONTENT_LENGTH,
    MAX_GROUP_NAME_LENGTH,
    BotGroupLastMessagePreview,
    BotGroupListResponse,
    BotGroupMessageListResponse,
    BotGroupMessageView,
    BotGroupView,
    CreateBotGroupInput,
    GroupReplyPolicy,
    GroupReplyPolicyAll,
    GroupReplyPolicyBot,
    GroupReplyPolicyMentionedOnly,
    MarkBotGroupReadInput,
    SendBotGroupMessageInput,
    SendBotGroupMessageResponse,
    UpdateBotGroupInput,
)
from .repository import BotGroupRepository
from .routing import (
    bot_display_label,
    extract_mentioned_handles,
    is_bot_active_responder,
    resolve_default_reply_policy,
    resolve_effective_reply_policy,
    resolve_group_responders,
)
from .service import DEFAULT_MAX_CONCURRENT_REPLIES, BotGroupService

__all__ = [
    "DEFAULT_BOT_GROUP_MESSAGES_LIMIT",
    "DEFAULT_MAX_CONCURRENT_REPLIES",
    "MAX_BOT_GROUP_MESSAGES_LIMIT",
    "MAX_GROUP_MEMBERS",
    "MAX_GROUP_MESSAGE_CONTENT_LENGTH",
    "MAX_GROUP_NAME_LENGTH",
    "BotGroupLastMessagePreview",
    "BotGroupListResponse",
    "BotGroupMessageListResponse",
    "BotGroupMessageView",
    "BotGroupReplyExecutor",
    "BotGroupReplyRequest",
    "BotGroupRepository",
    "BotGroupService",
    "BotGroupView",
    "CreateBotGroupInput",
    "GroupReplyPolicy",
    "GroupReplyPolicyAll",
    "GroupReplyPolicyBot",
    "GroupReplyPolicyMentionedOnly",
    "MarkBotGroupReadInput",
    "SchedulerBotGroupReplyExecutor",
    "SendBotGroupMessageInput",
    "SendBotGroupMessageResponse",
    "UpdateBotGroupInput",
    "bot_display_label",
    "build_group_reply_prompt",
    "extract_mentioned_handles",
    "is_bot_active_responder",
    "resolve_default_reply_policy",
    "resolve_effective_reply_policy",
    "resolve_group_responders",
]
