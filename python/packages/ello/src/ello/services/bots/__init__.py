# pyright: strict
"""Ello v2 多 Bot 注册与生命周期管理服务包。"""

from .errors import (
    BotArchivedError,
    BotDeletePolicyError,
    BotHandleConflictError,
    BotServiceError,
    InvalidBotCursorError,
    InvalidBotHandleError,
)
from .models import (
    BOT_HANDLE_PATTERN,
    BotDeleteMode,
    BotDetailView,
    BotMemoryTidyConfig,
    BotNotifyPrefs,
    BotPage,
    BotPatrolConfig,
    BotProjectGrant,
    BotRuntimeSummary,
    BotToolsConfig,
    BotView,
    CreateBotInput,
    DeleteBotResult,
    ReasoningEffortLevel,
    UpdateBotInput,
    validate_bot_handle,
)
from .registry import BotRegistry

__all__ = [
    "BOT_HANDLE_PATTERN",
    "BotArchivedError",
    "BotDeleteMode",
    "BotDeletePolicyError",
    "BotDetailView",
    "BotHandleConflictError",
    "BotMemoryTidyConfig",
    "BotNotifyPrefs",
    "BotPage",
    "BotPatrolConfig",
    "BotProjectGrant",
    "BotRegistry",
    "BotRuntimeSummary",
    "BotServiceError",
    "BotToolsConfig",
    "BotView",
    "CreateBotInput",
    "DeleteBotResult",
    "InvalidBotCursorError",
    "InvalidBotHandleError",
    "ReasoningEffortLevel",
    "UpdateBotInput",
    "validate_bot_handle",
]
