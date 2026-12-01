# pyright: strict
"""Ello v2 记忆与人格服务领域异常定义。"""

from __future__ import annotations

from typing import Any

from pydantic import JsonValue

from ello.core.errors import EtagConflictError
from ello_agent.errors import ElloError, ErrorCode

ETagConflictError = EtagConflictError


class MemoryV2Error(ElloError):
    """v2 记忆与人格服务异常基类，直接映射为统一 v2 错误信封。"""

    code = ErrorCode.INVALID_PARAMETER
    error_code: str = "MEMORY_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Memory service error."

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
        """构造符合 v2 控制面契约的统一错误信封。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class InvalidPathSegmentError(MemoryV2Error):
    """路径段包含目录遍历、空字节或非法字符。"""

    error_code = "INVALID_PATH_SEGMENT"
    http_status = 400
    default_message = "Invalid identifier or path segment."


class SymlinkNotAllowedError(MemoryV2Error):
    """目标路径或其父目录包含符号链接，拒绝读写。"""

    error_code = "SYMLINK_NOT_ALLOWED"
    http_status = 400
    default_message = "Symbolic links are not allowed in bot or project memory directories."


class InvalidMemoryTopicError(MemoryV2Error):
    """记忆主题名称或字段不符合规范。"""

    code = ErrorCode.MEMORY_INVALID
    error_code = "MEMORY_INVALID"
    http_status = 400
    default_message = "Invalid memory topic."


class TidyRunStateError(MemoryV2Error):
    """记忆整理运行记录当前状态不允许执行该操作（例如已撤回或仍在运行）。"""

    code = ErrorCode.MEMORY_CONFLICT
    error_code = "TIDY_RUN_STATE_CONFLICT"
    http_status = 409
    retryable = False
    default_message = "Memory tidy run state does not allow this operation."


class SnapshotNotFoundError(MemoryV2Error):
    """撤回记忆整理所需的快照目录或清单文件不存在。"""

    code = ErrorCode.MEMORY_CONFLICT
    error_code = "TIDY_SNAPSHOT_MISSING"
    http_status = 409
    retryable = False
    default_message = "Tidy snapshot files are missing and cannot be restored."


class InvalidMemoryCursorError(MemoryV2Error):
    """分页游标格式非法。"""

    error_code = "INVALID_CURSOR"
    http_status = 400
    default_message = "Invalid pagination cursor."


__all__ = [
    "ETagConflictError",
    "EtagConflictError",
    "InvalidMemoryCursorError",
    "InvalidMemoryTopicError",
    "InvalidPathSegmentError",
    "MemoryV2Error",
    "SnapshotNotFoundError",
    "SymlinkNotAllowedError",
    "TidyRunStateError",
]
