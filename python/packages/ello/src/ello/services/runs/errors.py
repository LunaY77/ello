# pyright: strict
"""会话与运行调度领域异常，统一继承 `DomainError`。"""

from __future__ import annotations

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode


class SessionOperationError(DomainError):
    """会话/队列/回退操作违反业务不变量时抛出的结构化领域异常。"""

    code = DomainErrorCode.INVALID_REQUEST

    def __init__(
        self,
        error_code: str,
        message: str,
        *,
        http_status: int = 400,
        retryable: bool = False,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        super().__init__(
            message,
            code=error_code,
            http_status=http_status,
            details=details,
            retryable=retryable,
        )


__all__ = ["SessionOperationError"]
