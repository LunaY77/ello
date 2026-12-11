# pyright: strict
"""Harness 领域结构化异常层级（全部统一继承 `ello.core.errors.DomainError`）。"""

from __future__ import annotations

from enum import StrEnum, unique
from typing import Any

from pydantic import JsonValue

from ello.core.errors import (
    DomainError,
    DomainErrorCode,
    HardBlockedL3Error,
    ModelUnavailableError,
    TosViolationError,
)
from ello.services.realtime import HarnessId


@unique
class HarnessErrorCode(StrEnum):
    """外部与原生 Harness 结构化错误码。"""

    HARNESS_AUTH_REQUIRED = "HARNESS_AUTH_REQUIRED"
    HARNESS_QUOTA_EXCEEDED = "HARNESS_QUOTA_EXCEEDED"
    HARNESS_TOS_SUSPENDED = "HARNESS_TOS_SUSPENDED"
    HARNESS_PROCESS_ERROR = "HARNESS_PROCESS_ERROR"
    HARNESS_FULL_ACCESS_FORBIDDEN = "HARNESS_FULL_ACCESS_FORBIDDEN"


class HarnessError(DomainError):
    """Harness 执行期结构化领域异常基类。"""

    harness_code: HarnessErrorCode = HarnessErrorCode.HARNESS_PROCESS_ERROR
    http_status: int = 502
    retryable: bool = False
    default_message: str = "Harness execution failed."

    def __init__(
        self,
        message: str | None = None,
        *,
        harness: HarnessId | None = None,
        details: dict[str, JsonValue] | None = None,
        retryable: bool | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        if harness is not None:
            payload.setdefault("harness", harness)
        payload["harness_error_code"] = self.harness_code.value
        super().__init__(message or self.default_message, details=payload, retryable=retryable)

    @property
    def public_code(self) -> str:
        """返回 Harness 细粒度稳定错误码，避免被父类默认 `INTERNAL_ERROR` 掩盖。"""
        if self.error_code:
            return self.error_code
        return self.harness_code.value

    def to_envelope(self) -> dict[str, Any]:
        """构造使用 Harness 细粒度错误码的统一错误信封。"""
        return {
            "error": {
                "code": self.harness_code.value,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class HarnessAuthRequiredError(HarnessError):
    """外部 CLI 尚未登录或 OAuth/API 凭证失效（401 / -32000 / UNAUTHENTICATED）。"""

    harness_code = HarnessErrorCode.HARNESS_AUTH_REQUIRED
    http_status = 401
    retryable = False
    default_message = "Harness authentication required; sign in with the official CLI."


class HarnessQuotaExceededError(HarnessError):
    """上游限流或配额耗尽（429 / RESOURCE_EXHAUSTED），可触发退避或建议 fallback_model。"""

    harness_code = HarnessErrorCode.HARNESS_QUOTA_EXCEEDED
    http_status = 429
    retryable = True
    default_message = "Harness quota exceeded or rate limited."

    def __init__(
        self,
        message: str | None = None,
        *,
        harness: HarnessId | None = None,
        retry_after_seconds: float | None = None,
        fallback_model: str | None = None,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        if retry_after_seconds is not None:
            payload["retry_after_seconds"] = retry_after_seconds
        if fallback_model is not None:
            payload["fallback_model"] = fallback_model
        super().__init__(message, harness=harness, details=payload, retryable=True)


class HarnessProcessError(HarnessError):
    """外部 Harness 子进程启动失败、异常退出或协议损坏。"""

    harness_code = HarnessErrorCode.HARNESS_PROCESS_ERROR
    http_status = 502
    retryable = False
    default_message = "Harness subprocess terminated unexpectedly."


class HarnessFullAccessForbiddenError(HarnessError):
    """宿主安全基线未开启 `allow_full_access`，拒绝提权至 `full_access`。"""

    code = DomainErrorCode.FORBIDDEN
    harness_code = HarnessErrorCode.HARNESS_FULL_ACCESS_FORBIDDEN
    http_status = 403
    retryable = False
    default_message = (
        "full_access permission mode is disabled by host security baseline. "
        "Enable it in config.toml by setting `[security] allow_full_access = true` "
        "(or set ELLO_SECURITY__ALLOW_FULL_ACCESS=true)."
    )


__all__ = [
    "HardBlockedL3Error",
    "HarnessAuthRequiredError",
    "HarnessError",
    "HarnessErrorCode",
    "HarnessFullAccessForbiddenError",
    "HarnessProcessError",
    "HarnessQuotaExceededError",
    "ModelUnavailableError",
    "TosViolationError",
]
