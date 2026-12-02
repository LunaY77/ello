# pyright: strict
"""Ello v2 浏览器控制面领域异常定义（统一错误信封与安全错误码）。"""

from __future__ import annotations

from typing import Any

from pydantic import JsonValue

from ello_agent.errors import ElloError, ErrorCode


class BrowserServiceError(ElloError):
    """浏览器控制面领域异常基类，可直接序列化为 v2 统一错误信封。"""

    code = ErrorCode.INVALID_PARAMETER
    error_code: str = "BROWSER_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Browser service error."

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
        """构造符合 v2 协议约定的统一错误信封。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class TabOwnershipError(BrowserServiceError):
    """Bot 试图关闭非自身打开的或已固定的标签页，被 `PageLedger` 归属守卫拒绝。"""

    error_code = "TAB_OWNERSHIP_FORBIDDEN"
    http_status = 403
    retryable = False
    default_message = "Actor is not allowed to close a browser tab it did not open."


class BrowserDriverError(BrowserServiceError):
    """`vercel-labs/agent-browser` CLI/CDP 底层调用失败或超时。"""

    error_code = "BROWSER_DRIVER_ERROR"
    http_status = 502
    retryable = True
    default_message = "Browser driver command execution failed."


class ExpectUrlMismatchError(BrowserServiceError):
    """TOCTOU 防漂移校验失败：当前页面 URL 与调用方声明的 `expect_url` 不一致。"""

    error_code = "BROWSER_EXPECTED_URL_MISMATCH"
    http_status = 409
    retryable = False
    default_message = "Current browser tab URL does not match expect_url."


class SecretResolutionError(BrowserServiceError):
    """在最终 `fill` 执行点解引用 `SecretRef` 失败（缺失解析器或凭据不存在）。"""

    error_code = "SECRET_REF_RESOLUTION_FAILED"
    http_status = 400
    retryable = False
    default_message = "Failed to resolve secret reference at execution boundary."


class InvalidProfileIdError(BrowserServiceError):
    """Profile ID 含非法路径字符或不符合安全标识规范。"""

    error_code = "INVALID_PROFILE_ID"
    http_status = 400
    retryable = False
    default_message = "Invalid browser profile identifier."


__all__ = [
    "BrowserDriverError",
    "BrowserServiceError",
    "ExpectUrlMismatchError",
    "InvalidProfileIdError",
    "SecretResolutionError",
    "TabOwnershipError",
]
