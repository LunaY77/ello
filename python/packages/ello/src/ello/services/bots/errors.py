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


class InvalidBotHandleError(BotServiceError):
    """Bot 短名 `handle` 不符合规范正则 `^[a-z0-9][a-z0-9-]{1,23}$`。"""

    error_code = "INVALID_BOT_HANDLE"
    http_status = 400
    default_message = "Bot handle must match ^[a-z0-9][a-z0-9-]{1,23}$."


class BotHandleConflictError(BotServiceError):
    """目标 `handle` 已被其他 Bot 占用。"""

    code = DomainErrorCode.CONFLICT
    error_code = "BOT_HANDLE_CONFLICT"
    http_status = 409
    retryable = False
    default_message = "Bot handle is already in use."

    def __init__(self, *, handle: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Bot handle '{handle}' is already in use.",
            details={"handle": handle},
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
    "BotHandleConflictError",
    "BotProjectForbiddenError",
    "BotServiceError",
    "InvalidBotCursorError",
    "InvalidBotHandleError",
]
