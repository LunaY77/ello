# pyright: strict
"""工作区领域统一异常层级，全部继承控制面唯一领域异常基类 `DomainError`。"""

from __future__ import annotations

from collections.abc import Mapping

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode, EtagConflictError

ETagConflictError = EtagConflictError


class WorkspaceError(DomainError):
    """工作区基础设施领域异常基类，携带稳定错误码、HTTP 状态码与结构化详情。"""

    error_code: str = "WORKSPACE_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Workspace operation failed."

    def __init__(
        self,
        message: str | None = None,
        *,
        error_code: str | None = None,
        http_status: int | None = None,
        retryable: bool | None = None,
        details: Mapping[str, JsonValue] | None = None,
    ) -> None:
        resolved_code = error_code or self.error_code
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        super().__init__(
            message or self.default_message,
            code=resolved_code,
            http_status=http_status,
            details=payload,
            retryable=retryable,
        )


WorkspaceDomainError = WorkspaceError


class InvalidWorkspacePathError(WorkspaceError):
    """路径包含空字节、非法越界、反斜杠或格式不合法。"""

    error_code = "INVALID_PATH"
    http_status = 400
    retryable = False
    default_message = "Invalid workspace path."

    def __init__(
        self,
        message: str | None = None,
        *,
        path: str | None = None,
        reason: str | None = None,
        error_code: str | None = None,
        http_status: int | None = None,
        retryable: bool | None = None,
        details: Mapping[str, JsonValue] | None = None,
    ) -> None:
        merged_details: dict[str, JsonValue] = dict(details) if details is not None else {}
        resolved_code = error_code
        resolved_message = message
        if path is not None or reason is not None:
            if path is not None:
                merged_details.setdefault("path", path)
            if reason is not None:
                merged_details.setdefault("reason", reason)
            if resolved_code is None:
                resolved_code = "INVALID_WORKSPACE_PATH"
            if resolved_message is None and path is not None and reason is not None:
                resolved_message = f"Invalid workspace path '{path}': {reason}"
            elif resolved_message is None and reason is not None:
                resolved_message = reason
        super().__init__(
            resolved_message,
            error_code=resolved_code,
            http_status=http_status,
            retryable=retryable,
            details=merged_details,
        )


class PathAccessDeniedError(WorkspaceError):
    """路径或其符号链接真实目标超出允许的浏览或工作区边界。"""

    error_code = "PATH_ACCESS_DENIED"
    http_status = 403
    retryable = False
    default_message = "Path is outside allowed workspace roots."


class WorkspaceConflictError(WorkspaceError):
    """工作区实体冲突（重复注册、非法删除或状态不满足前置条件）。"""

    error_code = "WORKSPACE_CONFLICT"
    http_status = 409
    retryable = False
    default_message = "Workspace conflict."


class WorktreeDirtyError(WorkspaceConflictError):
    """目标 Worktree 存在未提交改动，未显式指定 force 时拒绝删除。"""

    error_code = "WORKTREE_DIRTY"
    http_status = 409
    retryable = False
    default_message = "Worktree has uncommitted changes; pass force=true to remove anyway."


class NotAGitRepositoryError(WorkspaceError):
    """目标路径不是有效的 Git 仓库。"""

    error_code = "NOT_A_GIT_REPO"
    http_status = 400
    retryable = False
    default_message = "Target directory is not a Git repository."


class GitCommandError(WorkspaceError):
    """Git 子进程执行失败。"""

    error_code = "GIT_ERROR"
    http_status = 400
    retryable = False
    default_message = "Git command failed."


class DiffStaleError(WorkspaceError):
    """补丁在 `git apply --check` 阶段无法干净应用，说明工作区或暂存区 Diff 已过期。"""

    code = DomainErrorCode.CONFLICT
    error_code = "DIFF_STALE"
    http_status = 409
    retryable = False
    default_message = "Patch no longer applies cleanly; refresh diff and retry."


class WorkspaceServiceUnavailableError(WorkspaceError):
    """请求依赖的工作区服务尚未注入到应用状态。"""

    error_code = "SERVICE_UNAVAILABLE"
    http_status = 503
    retryable = True
    default_message = "Workspace service is not configured."


class WorkspacePathKindError(WorkspaceError):
    """目标路径类型不匹配（例如以文件方式读取目录或以目录方式列举文件）。"""

    error_code = "INVALID_PATH_KIND"
    http_status = 400
    retryable = False
    default_message = "Target workspace path has an unexpected file type."

    def __init__(self, *, path: str, expected: str, actual: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Workspace path '{path}' expected {expected}, got {actual}.",
            details={"path": path, "expected": expected, "actual": actual},
        )


class FileTooLargeError(WorkspaceError):
    """文件体积超过单文件整读/整写上限（默认 2MB）。"""

    error_code = "FILE_TOO_LARGE"
    http_status = 413
    retryable = False
    default_message = "File exceeds the maximum allowed size for whole-file operations."

    def __init__(self, *, path: str, size_bytes: int, max_bytes: int, message: str | None = None) -> None:
        super().__init__(
            message or f"File '{path}' is {size_bytes} bytes, exceeding limit of {max_bytes} bytes.",
            details={"path": path, "size_bytes": size_bytes, "max_bytes": max_bytes},
        )


class SearchTimeoutError(WorkspaceError):
    """工作区搜索超时错误。"""

    error_code = "SEARCH_TIMEOUT"
    http_status = 504
    retryable = True
    default_message = "Workspace search timed out."

    def __init__(self, *, timeout_seconds: float, message: str | None = None) -> None:
        super().__init__(
            message or f"Workspace search timed out after {timeout_seconds:.1f}s.",
            details={"timeout_seconds": timeout_seconds},
        )


class InvalidSearchQueryError(WorkspaceError):
    """搜索查询参数非法（如超限 limit 或包含非法控制字符）。"""

    error_code = "INVALID_SEARCH_QUERY"
    http_status = 400
    retryable = False
    default_message = "Invalid workspace search parameters."

    def __init__(self, *, reason: str, message: str | None = None) -> None:
        super().__init__(message or reason, details={"reason": reason})


class InvalidCodeCommentError(WorkspaceError):
    """代码批注请求参数或状态校验失败。"""

    error_code = "INVALID_CODE_COMMENT"
    http_status = 400
    retryable = False
    default_message = "Invalid code comment request."

    def __init__(self, *, reason: str, message: str | None = None) -> None:
        super().__init__(message or reason, details={"reason": reason})


__all__ = [
    "DiffStaleError",
    "ETagConflictError",
    "FileTooLargeError",
    "GitCommandError",
    "InvalidCodeCommentError",
    "InvalidSearchQueryError",
    "InvalidWorkspacePathError",
    "NotAGitRepositoryError",
    "PathAccessDeniedError",
    "SearchTimeoutError",
    "WorkspaceConflictError",
    "WorkspaceDomainError",
    "WorkspaceError",
    "WorkspacePathKindError",
    "WorkspaceServiceUnavailableError",
    "WorktreeDirtyError",
]
