# pyright: strict
"""会话与运行调度领域异常，复用 v2 统一错误信封结构。"""

from __future__ import annotations

from typing import Any

from pydantic import JsonValue

from ello.core.errors import DomainError


class SessionOperationError(DomainError):
    """会话/队列/回退操作违反业务不变量时抛出的结构化领域异常。"""

    def __init__(
        self,
        error_code: str,
        message: str,
        *,
        http_status: int = 400,
        retryable: bool = False,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        super().__init__(message, details=details, retryable=retryable)
        self.error_code = error_code
        self.http_status = http_status

    def to_envelope(self) -> dict[str, Any]:
        """按 v2 统一错误信封序列化业务异常。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


__all__ = ["SessionOperationError"]
