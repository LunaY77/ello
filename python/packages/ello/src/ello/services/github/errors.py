# pyright: strict
"""GitHub 能力层与事件连接器领域异常定义。"""

from __future__ import annotations

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode


class GitHubValidationError(DomainError):
    """GitHub 仓库标识、PR 引用或配置参数非法。"""

    code = DomainErrorCode.VALIDATION_ERROR
    error_code = "GITHUB_VALIDATION_ERROR"
    http_status = 400
    retryable = False
    default_message = "Invalid GitHub parameter."


class GitHubAuthError(DomainError):
    """GitHub 认证失败、缺少登录态或 Token 权限不足。"""

    code = DomainErrorCode.UNAUTHORIZED
    error_code = "GITHUB_AUTH_ERROR"
    http_status = 401
    retryable = False
    default_message = "GitHub authentication is missing or invalid."


class GitHubWebhookSignatureError(DomainError):
    """GitHub Webhook `X-Hub-Signature-256` 验签失败或缺失。"""

    code = DomainErrorCode.UNAUTHORIZED
    error_code = "GITHUB_WEBHOOK_SIGNATURE_INVALID"
    http_status = 401
    retryable = False
    default_message = "Invalid or missing GitHub webhook signature."


class GitHubForbiddenOperationError(DomainError):
    """安全红线硬阻断：严禁自动合并 PR、直推/强推保护分支或篡改仓库权限。"""

    code = DomainErrorCode.FORBIDDEN
    error_code = "GITHUB_FORBIDDEN_OPERATION"
    http_status = 403
    retryable = False
    default_message = "Operation is hard-blocked by Ello GitHub safety guardrails."

    def __init__(
        self,
        message: str | None = None,
        *,
        operation: str,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        merged: dict[str, JsonValue] = {"operation": operation}
        if details:
            merged.update(details)
        super().__init__(message, details=merged)


class GitHubRateLimitError(DomainError):
    """GitHub API 触发主配额或二级限流熔断。"""

    code = DomainErrorCode.RATE_LIMITED
    error_code = "GITHUB_RATE_LIMITED"
    http_status = 429
    retryable = True
    default_message = "GitHub API rate limit exceeded."

    def __init__(
        self,
        message: str | None = None,
        *,
        retry_after_seconds: float | None = None,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        merged: dict[str, JsonValue] = {}
        if retry_after_seconds is not None:
            merged["retry_after_seconds"] = round(retry_after_seconds, 2)
        if details:
            merged.update(details)
        super().__init__(message, details=merged)


__all__ = [
    "GitHubAuthError",
    "GitHubForbiddenOperationError",
    "GitHubRateLimitError",
    "GitHubValidationError",
    "GitHubWebhookSignatureError",
]
