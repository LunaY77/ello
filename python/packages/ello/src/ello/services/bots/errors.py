# pyright: strict
"""Ello v2 Bot 注册与生命周期服务领域异常定义。"""

from __future__ import annotations

from typing import Any

from pydantic import JsonValue

from ello_agent.errors import ElloError, ErrorCode


class BotServiceError(ElloError):
    """Bot 控制面服务领域异常基类，可直接序列化为 v2 统一错误信封。"""

    code = ErrorCode.INVALID_PARAMETER
    error_code: str = "BOT_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Bot service error."

    def __init__(
        self,
        message: str | None = None,
        *,
        details: dict[str, JsonValue] | None = None,
        retryable: bool | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        super().__init__(message or self.default_message, data=payload)
        self.details: dict[str, JsonValue] = payload
        if retryable is not None:
            self.retryable = retryable

    def to_envelope(self) -> dict[str, Any]:
        """构造符合 v2 协议约定的统一错误信封。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class InvalidBotHandleError(BotServiceError):
    """Bot 短名 `handle` 不符合规范正则 `^[a-z0-9][a-z0-9-]{1,23}$`。"""

    error_code = "INVALID_BOT_HANDLE"
    http_status = 400
    default_message = "Bot handle must match ^[a-z0-9][a-z0-9-]{1,23}$."


class BotHandleConflictError(BotServiceError):
    """目标 `handle` 已被其他 Bot 占用。"""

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
    """违反 D6 Bot 删除安全策略（例如硬删既未指定 `reassign_to_bot_id` 也未显式 `allow_orphan_archive=true`）。"""

    error_code = "BOT_DELETE_POLICY_VIOLATION"
    http_status = 400
    retryable = False
    default_message = "Hard deletion requires explicit reassign_to_bot_id or allow_orphan_archive=true."


class BotArchivedError(BotServiceError):
    """目标 Bot 已归档停用，无法执行该操作或作为硬删接管目标。"""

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
    "BotServiceError",
    "InvalidBotCursorError",
    "InvalidBotHandleError",
]
