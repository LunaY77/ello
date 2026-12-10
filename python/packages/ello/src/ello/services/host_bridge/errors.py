# pyright: strict
"""Desktop HostBridge 领域异常定义，统一继承控制面领域异常基类 `DomainError`。"""

from __future__ import annotations

from ello.core.errors import DomainError, DomainErrorCode


class DesktopHostUnavailableError(DomainError):
    """当前无可用的桌面宿主连接（HostBridge 离线）。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    error_code = "DESKTOP_HOST_UNAVAILABLE"
    http_status = 503
    retryable = True
    default_message = "No active desktop host bridge is available."


__all__ = ["DesktopHostUnavailableError"]
