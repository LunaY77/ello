# pyright: strict
"""统一收件箱服务领域异常体系（严格映射至 400/404/409 标准错误信封）。"""

from __future__ import annotations

from typing import Any

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode


class InboxServiceError(DomainError):
    """收件箱领域异常基类，保持 `DomainError` 继承链并输出稳定细粒度错误码。"""

    code: DomainErrorCode = DomainErrorCode.REVISION_CONFLICT
    error_code: str = "INBOX_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Inbox operation failed."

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


class InboxAlreadyResolvedError(InboxServiceError):
    """目标收件箱条目已非 pending（已处理、已拒绝、已忽略或已过期）。"""

    error_code = "INBOX_ALREADY_RESOLVED"
    http_status = 409
    retryable = False
    default_message = "Inbox item has already been resolved or expired."

    def __init__(self, *, item_id: str, current_state: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Inbox item '{item_id}' is already in terminal state '{current_state}'.",
            details={"item_id": item_id, "current_state": current_state},
        )
        self.item_id = item_id
        self.current_state = current_state


class InboxHashMismatchError(InboxServiceError):
    """收件箱条目参数摘要 `args_hash` 校验不通过（防载荷篡改与 TOCTOU）。"""

    error_code = "INBOX_HASH_MISMATCH"
    http_status = 409
    retryable = False
    default_message = "Inbox item args_hash mismatch; payload may have been tampered with."

    def __init__(
        self,
        *,
        item_id: str,
        reason: str,
        expected_hash: str | None = None,
        actual_hash: str | None = None,
        message: str | None = None,
    ) -> None:
        details: dict[str, JsonValue] = {"item_id": item_id, "reason": reason}
        if expected_hash is not None:
            details["expected_args_hash"] = expected_hash
        if actual_hash is not None:
            details["actual_args_hash"] = actual_hash
        super().__init__(
            message or f"Inbox item '{item_id}' failed args_hash integrity verification ({reason}).",
            details=details,
        )
        self.item_id = item_id
        self.reason = reason


class InboxInvalidPayloadError(InboxServiceError):
    """创建收件箱条目时载荷不符合目标 kind 契约（如违背 `browser_tab_id` 命名规范）。"""

    error_code = "INBOX_INVALID_PAYLOAD"
    http_status = 400
    retryable = False
    default_message = "Invalid inbox item payload."


class InboxInvalidResolutionError(InboxServiceError):
    """提交的决议载荷与条目 kind 或候选项定义不匹配。"""

    error_code = "INBOX_INVALID_RESOLUTION"
    http_status = 400
    retryable = False
    default_message = "Invalid inbox item resolution."


__all__ = [
    "InboxAlreadyResolvedError",
    "InboxHashMismatchError",
    "InboxInvalidPayloadError",
    "InboxInvalidResolutionError",
    "InboxServiceError",
]
