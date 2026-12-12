# pyright: strict
"""Bot 注册与生命周期服务领域异常定义，统一继承 `DomainError`。"""

from __future__ import annotations

from ello.core.errors import DomainError, DomainErrorCode


class BotServiceError(DomainError):
    """Bot 控制面服务领域异常基类，由全局异常处理器映射为统一错误信封。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code: str = "BOT_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Bot service error."


class InvalidBotNameError(BotServiceError):
    """Bot 名称不符合规范（长度 1..64，禁止控制字符及 `@`、`/`、`\\`、反引号、括号尖括号）。"""

    error_code = "INVALID_BOT_NAME"
    http_status = 400
    default_message = "Bot name must be 1..64 valid characters without forbidden symbols or control characters."


class BotNameConflictError(BotServiceError):
    """目标 `name`（Unicode casefold 不区分大小写）已被其他 Bot 占用。"""

    code = DomainErrorCode.CONFLICT
    error_code = "BOT_NAME_CONFLICT"
    http_status = 409
    retryable = False
    default_message = "Bot name is already in use."

    def __init__(self, *, name: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Bot name '{name}' is already in use.",
            details={"name": name},
        )


class BotDeletePolicyError(BotServiceError):
    """违反 Bot 删除安全策略（例如硬删既未指定 `reassign_to_bot_id` 也未显式 `allow_orphan_archive=true`）。"""

    error_code = "BOT_DELETE_POLICY_VIOLATION"
    http_status = 400
    retryable = False
    default_message = "Hard deletion requires explicit reassign_to_bot_id or allow_orphan_archive=true."


class BotProjectForbiddenError(BotServiceError):
    """目标 Bot 未获得访问该 Project 的授权。"""

    code = DomainErrorCode.FORBIDDEN
    error_code = "BOT_PROJECT_FORBIDDEN"
    http_status = 403
    retryable = False
    default_message = "Bot is not authorized to access this project."

    def __init__(self, *, bot_id: str, project_id: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Bot '{bot_id}' is not authorized to access project '{project_id}'.",
            details={"bot_id": bot_id, "project_id": project_id},
        )


class BotArchivedError(BotServiceError):
    """目标 Bot 已归档停用，无法执行该操作或作为硬删接管目标。"""

    code = DomainErrorCode.CONFLICT
    error_code = "BOT_ARCHIVED"
    http_status = 409
    retryable = False
    default_message = "Target bot is archived."


class InvalidBotCursorError(BotServiceError):
    """Bot 列表分页游标格式非法。"""

    error_code = "INVALID_CURSOR"
    http_status = 400
    default_message = "Invalid pagination cursor."


__all__ = [
    "BotArchivedError",
    "BotDeletePolicyError",
    "BotNameConflictError",
    "BotProjectForbiddenError",
    "BotServiceError",
    "InvalidBotCursorError",
    "InvalidBotNameError",
]
