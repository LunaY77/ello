# pyright: strict
"""控制面公开 HTTP API 的强类型 Pydantic Request / Response / Error DTO 包。"""

from __future__ import annotations

from .common import ErrorDetail, ErrorResponse

__all__ = [
    "ErrorDetail",
    "ErrorResponse",
]
