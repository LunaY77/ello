# pyright: strict
"""公开 HTTP API 共享的错误信封与通用分页 Schema。"""

from __future__ import annotations

from typing import Any

from pydantic import BaseModel, ConfigDict, Field


class ErrorDetail(BaseModel):
    """统一错误载荷体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    code: str
    message: str
    retryable: bool = False
    details: dict[str, Any] = Field(default_factory=dict)


class ErrorResponse(BaseModel):
    """HTTP 错误响应外层结构。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    error: ErrorDetail


class CursorPage[T](BaseModel):
    """通用游标分页列表响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[T]
    next_cursor: str | None = None
    has_more: bool = False


__all__ = [
    "CursorPage",
    "ErrorDetail",
    "ErrorResponse",
]
