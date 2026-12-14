# pyright: strict
"""Desktop/Multi-node HostBridge 领域异常定义，统一继承控制面领域异常基类 `DomainError`。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import TYPE_CHECKING

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode

if TYPE_CHECKING:
    from .models import HostExecChunkParams


class DesktopHostUnavailableError(DomainError):
    """当前无可用的桌面/执行宿主连接（HostBridge 离线或能力不满足）。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    error_code = "DESKTOP_HOST_UNAVAILABLE"
    http_status = 503
    retryable = True
    default_message = "No active desktop host bridge is available."


class HostDisconnectedError(DesktopHostUnavailableError):
    """执行宿主在途 RPC / 跨机执行期间异常断连，返回结构化 `HOST_DISCONNECTED` 并保留已收部分输出。"""

    code = DomainErrorCode.SERVICE_UNAVAILABLE
    error_code = "HOST_DISCONNECTED"
    http_status = 503
    retryable = True
    default_message = "Execution host disconnected while operation was in flight."

    def __init__(
        self,
        message: str | None = None,
        *,
        host_id: str | None = None,
        call_id: str | None = None,
        method: str | None = None,
        partial_chunks: Sequence[HostExecChunkParams] = (),
        partial_stdout: str = "",
        partial_stderr: str = "",
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        merged_details: dict[str, JsonValue] = dict(details) if details is not None else {}
        if host_id is not None:
            merged_details.setdefault("host_id", host_id)
        if call_id is not None:
            merged_details.setdefault("call_id", call_id)
        if method is not None:
            merged_details.setdefault("method", method)
        if partial_chunks:
            merged_details["received_chunks"] = len(partial_chunks)
        if partial_stdout:
            merged_details["partial_stdout"] = partial_stdout
        if partial_stderr:
            merged_details["partial_stderr"] = partial_stderr
        super().__init__(
            message or self.default_message,
            code="HOST_DISCONNECTED",
            http_status=503,
            details=merged_details,
            retryable=True,
        )
        self.host_id = host_id
        self.call_id = call_id
        self.partial_chunks: tuple[HostExecChunkParams, ...] = tuple(partial_chunks)
        self.partial_stdout = partial_stdout
        self.partial_stderr = partial_stderr


__all__ = [
    "DesktopHostUnavailableError",
    "HostDisconnectedError",
]
