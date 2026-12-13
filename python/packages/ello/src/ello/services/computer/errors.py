# pyright: strict
"""Computer Use 控制面领域异常定义（统一继承 `ello.core.errors.DomainError`）。"""

from __future__ import annotations

from ello.core.errors import DomainError, DomainErrorCode


class ComputerServiceError(DomainError):
    """Computer Use 控制面领域异常基类。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code: str = "COMPUTER_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Computer Use service error."


class ComputerUseDisabledError(ComputerServiceError):
    """Computer Use 总开关默认关闭且尚未启用。"""

    code = DomainErrorCode.FORBIDDEN
    error_code = "COMPUTER_USE_DISABLED"
    http_status = 403
    retryable = False
    default_message = (
        "Computer Use is disabled by default. Enable it via `ello computer enable` or set ELLO_ALLOW_COMPUTER_USE=1."
    )


class ComputerL3BlockedError(ComputerServiceError):
    """命中 L3 绝对禁区（密码管理器、钥匙串或 OS 安全/TCC/Touch ID 弹窗），即便 `full_access` 也绝不放行。"""

    code = DomainErrorCode.HARD_BLOCKED_L3
    error_code = "HARD_BLOCKED_L3"
    http_status = 403
    retryable = False
    default_message = "Target application or OS security prompt is hard-blocked by L3 guardrail."


class ComputerDangerousHotkeyError(ComputerServiceError):
    """命中跨平台破坏性系统快捷键硬阻断表（如 `Cmd+Q` / `Cmd+Ctrl+Q` / `Alt+F4`）。"""

    code = DomainErrorCode.FORBIDDEN
    error_code = "COMPUTER_DANGEROUS_HOTKEY_BLOCKED"
    http_status = 403
    retryable = False
    default_message = "Destructive system shortcut is hard-blocked."


class ComputerVerificationFailedError(ComputerServiceError):
    """执行后读回校验发现矛盾（`contradicted`），拒绝伪造 `ok: true`。"""

    code = DomainErrorCode.CONFLICT
    error_code = "VERIFICATION_FAILED"
    http_status = 409
    retryable = False
    default_message = "Post-action verification contradicted the expected UI state."


class ComputerDriverRpcError(ComputerServiceError):
    """桌面端 MIT `cua-driver` 执行失败或返回非法载荷。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    error_code = "COMPUTER_DRIVER_ERROR"
    http_status = 502
    retryable = True
    default_message = "Desktop computer driver execution failed."


class ComputerSecretResolutionError(ComputerServiceError):
    """在执行边界解引用 `SecretRef` 失败（缺失解析器或密钥不存在）。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code = "SECRET_REF_RESOLUTION_FAILED"
    http_status = 400
    retryable = False
    default_message = "Failed to resolve secret reference at computer action boundary."


__all__ = [
    "ComputerDangerousHotkeyError",
    "ComputerDriverRpcError",
    "ComputerL3BlockedError",
    "ComputerSecretResolutionError",
    "ComputerServiceError",
    "ComputerUseDisabledError",
    "ComputerVerificationFailedError",
]
