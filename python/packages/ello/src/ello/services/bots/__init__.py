# pyright: strict
"""多 Bot 注册与生命周期管理服务包。"""

from .errors import (
    BotArchivedError,
    BotDeletePolicyError,
    BotNameConflictError,
    BotProjectForbiddenError,
    BotServiceError,
    InvalidBotCursorError,
    InvalidBotNameError,
)
from .models import (
    BOT_NAME_MAX_LENGTH,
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
)
from .naming import (
    FORBIDDEN_BOT_NAME_CHARS,
    mask_non_mention_spans,
    match_bot_mentions_longest,
    match_leading_bot_mention,
    normalize_bot_name_key,
    validate_bot_name,
)
from .repository import BotProjectRepository, BotRepository
from .service import BotRegistry

__all__ = [
    "BOT_NAME_MAX_LENGTH",
    "FORBIDDEN_BOT_NAME_CHARS",
    "BotArchivedError",
    "BotDeleteMode",
    "BotDeletePolicyError",
    "BotDetailView",
    "BotMemoryTidyConfig",
    "BotNameConflictError",
    "BotNotifyPrefs",
    "BotPage",
    "BotPatrolConfig",
    "BotProjectForbiddenError",
    "BotProjectGrant",
    "BotProjectRepository",
    "BotRegistry",
    "BotRepository",
    "BotRuntimeSummary",
    "BotServiceError",
    "BotToolsConfig",
    "BotView",
    "CreateBotInput",
    "DeleteBotResult",
    "InvalidBotCursorError",
    "InvalidBotNameError",
    "ReasoningEffortLevel",
    "UpdateBotInput",
    "mask_non_mention_spans",
    "match_bot_mentions_longest",
    "match_leading_bot_mention",
    "normalize_bot_name_key",
    "validate_bot_name",
]
