# pyright: strict
"""记忆与人格服务领域异常定义，统一继承 `DomainError`。"""

from __future__ import annotations

from ello.core.errors import DomainError, DomainErrorCode, EtagConflictError

ETagConflictError = EtagConflictError


class MemoryError(DomainError):
    """记忆与人格服务领域异常基类，由全局异常处理器映射为统一错误信封。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code: str = "MEMORY_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Memory service error."


class InvalidPathSegmentError(MemoryError):
    """路径段包含目录遍历、空字节或非法字符。"""

    error_code = "INVALID_PATH_SEGMENT"
    http_status = 400
    default_message = "Invalid identifier or path segment."


class SymlinkNotAllowedError(MemoryError):
    """目标路径或其父目录包含符号链接，拒绝读写。"""

    error_code = "SYMLINK_NOT_ALLOWED"
    http_status = 400
    default_message = "Symbolic links are not allowed in bot or project memory directories."


class InvalidMemoryTopicError(MemoryError):
    """记忆主题名称或字段不符合规范。"""

    error_code = "MEMORY_INVALID"
    http_status = 400
    default_message = "Invalid memory topic."


class TidyRunStateError(MemoryError):
    """记忆整理运行记录当前状态不允许执行该操作（例如已撤回或仍在运行）。"""

    code = DomainErrorCode.CONFLICT
    error_code = "TIDY_RUN_STATE_CONFLICT"
    http_status = 409
    retryable = False
    default_message = "Memory tidy run state does not allow this operation."


class SnapshotNotFoundError(MemoryError):
    """撤回记忆整理所需的快照目录或清单文件不存在。"""

    code = DomainErrorCode.CONFLICT
    error_code = "TIDY_SNAPSHOT_MISSING"
    http_status = 409
    retryable = False
    default_message = "Tidy snapshot files are missing and cannot be restored."


class InvalidMemoryCursorError(MemoryError):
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
    "MemoryError",
    "SnapshotNotFoundError",
    "SymlinkNotAllowedError",
    "TidyRunStateError",
]
