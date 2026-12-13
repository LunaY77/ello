# pyright: strict
"""浏览器控制面领域异常定义（统一继承 `ello.core.errors.DomainError`）。"""

from __future__ import annotations

from ello.core.errors import DomainError, DomainErrorCode


class BrowserServiceError(DomainError):
    """浏览器控制面领域异常基类，遵循统一领域异常契约与错误信封。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code: str = "BROWSER_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Browser service error."


class TabOwnershipError(BrowserServiceError):
    """Bot 试图关闭非自身打开的或已固定的标签页，被 `PageLedger` 归属守卫拒绝。"""

    code = DomainErrorCode.FORBIDDEN
    error_code = "TAB_OWNERSHIP_FORBIDDEN"
    http_status = 403
    retryable = False
    default_message = "Actor is not allowed to close a browser tab it did not open."


class BrowserDriverError(BrowserServiceError):
    """`vercel-labs/agent-browser` CLI/CDP 底层调用失败或超时。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    error_code = "BROWSER_DRIVER_ERROR"
    http_status = 502
    retryable = True
    default_message = "Browser driver command execution failed."


class BrowserDriverUnavailableError(BrowserServiceError):
    """无头降级所需的外部 `agent-browser` 驱动二进制未安装或不可用（诚实返回 503，绝不抛出未捕获 500）。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    error_code = "BROWSER_DRIVER_UNAVAILABLE"
    http_status = 503
    retryable = True
    default_message = "Headless browser driver binary is unavailable on this host."


class ExpectUrlMismatchError(BrowserServiceError):
    """TOCTOU 防漂移校验失败：当前页面 URL 与调用方声明的 `expect_url` 不一致。"""

    code = DomainErrorCode.CONFLICT
    error_code = "BROWSER_EXPECTED_URL_MISMATCH"
    http_status = 409
    retryable = False
    default_message = "Current browser tab URL does not match expect_url."


class SecretResolutionError(BrowserServiceError):
    """在最终 `fill` 执行点解引用 `SecretRef` 失败（缺失解析器或凭据不存在）。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code = "SECRET_REF_RESOLUTION_FAILED"
    http_status = 400
    retryable = False
    default_message = "Failed to resolve secret reference at execution boundary."


class InvalidProfileIdError(BrowserServiceError):
    """Profile ID 含非法路径字符或不符合安全标识规范。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code = "INVALID_PROFILE_ID"
    http_status = 400
    retryable = False
    default_message = "Invalid browser profile identifier."


class BrowserHandoffActiveError(BrowserServiceError):
    """当前浏览器标签页处于人类接管控制权状态（或 `control_epoch` 已变更），拒绝 AI 执行动作。"""

    code = DomainErrorCode.CONFLICT
    error_code = "BROWSER_HANDOFF_ACTIVE"
    http_status = 409
    retryable = False
    default_message = "Browser tab is currently controlled by human handoff."


__all__ = [
    "BrowserDriverError",
    "BrowserDriverUnavailableError",
    "BrowserHandoffActiveError",
    "BrowserServiceError",
    "ExpectUrlMismatchError",
    "InvalidProfileIdError",
    "SecretResolutionError",
    "TabOwnershipError",
]
