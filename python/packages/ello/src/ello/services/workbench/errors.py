# pyright: strict
"""工作台控制协议、PGID 租约与内嵌视觉卡服务领域异常定义。"""

from __future__ import annotations

from pydantic import JsonValue

from ello.core.errors import DomainError


class WorkbenchError(DomainError):
    """工作台控制面统一领域异常基类。"""

    error_code: str = "WORKBENCH_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Workbench operation failed."

    def __init__(
        self,
        message: str | None = None,
        *,
        details: dict[str, JsonValue] | None = None,
        retryable: bool | None = None,
        http_status: int | None = None,
        error_code: str | None = None,
    ) -> None:
        super().__init__(
            message or self.default_message,
            code=error_code or self.error_code,
            http_status=http_status if http_status is not None else self.http_status,
            details=details,
            retryable=retryable if retryable is not None else self.retryable,
        )


class WorkbenchScopeForbiddenError(WorkbenchError):
    """跨 Bot / 跨 Session / 跨 Worktree 越权操作，Fail-Closed 返回 403。"""

    error_code = "WORKBENCH_SCOPE_FORBIDDEN"
    http_status = 403
    default_message = "Caller run token scope is not authorized to control this workbench resource."


class WorkbenchPathForbiddenError(WorkbenchError):
    """目标路径逃逸工作区或会话隔离目录（含符号链接穿透/TOCTOU 校验失败）。"""

    error_code = "WORKBENCH_PATH_FORBIDDEN"
    http_status = 403
    default_message = "Requested path escapes authorized workspace or session scratch boundary."


class WorkbenchProbeFailedError(WorkbenchError):
    """服务就绪探测失败（进程提前崩溃或端口/HTTP/正则探测超时），附带尾部 40 行日志。"""

    error_code = "WORKBENCH_PROBE_FAILED"
    http_status = 502
    retryable = True
    default_message = "Staged service failed readiness probe."


class VisualValidationError(WorkbenchError):
    """`::ello-visual` 裸文件名或图片路径校验失败。"""

    error_code = "VISUAL_INVALID_REQUEST"
    http_status = 400
    default_message = "Invalid visual filename or image path."


class VisualPayloadTooLargeError(WorkbenchError):
    """`::ello-visual` HTML 超过 512 KiB 或图片超过 8 MiB / 单页 16 MiB 预算上限。"""

    error_code = "VISUAL_PAYLOAD_TOO_LARGE"
    http_status = 413
    default_message = "Visual payload exceeds safety byte budget."


class VisualUnsupportedMediaError(WorkbenchError):
    """图片魔法字节嗅探未命中合法图片格式。"""

    error_code = "VISUAL_UNSUPPORTED_MEDIA"
    http_status = 415
    default_message = "File is not a supported image format."


__all__ = [
    "VisualPayloadTooLargeError",
    "VisualUnsupportedMediaError",
    "VisualValidationError",
    "WorkbenchError",
    "WorkbenchPathForbiddenError",
    "WorkbenchProbeFailedError",
    "WorkbenchScopeForbiddenError",
]
