# pyright: strict
"""Swarm 协同与 Bot Mailbox 领域异常定义（对齐 v2 统一错误信封与 409 STALE_DISPATCH 契约）。"""

from __future__ import annotations

from typing import Any

from pydantic import JsonValue

from ello.core.errors import DomainError


class SwarmError(DomainError):
    """Swarm / Mailbox 领域异常基类。"""

    def __init__(
        self,
        error_code: str,
        message: str,
        *,
        http_status: int = 400,
        retryable: bool = False,
        details: dict[str, JsonValue] | None = None,
    ) -> None:
        super().__init__(message, details=details, retryable=retryable)
        self.error_code = error_code
        self.http_status = http_status

    def to_envelope(self) -> dict[str, Any]:
        """按 v2 统一错误信封格式输出错误详情。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class StaleDispatchError(SwarmError):
    """Worker 携带过期 `dispatch_id` 试图写回 `swarm_tasks` 时抛出的原子 Fencing 拒绝异常（HTTP 409）。"""

    def __init__(
        self,
        *,
        task_id: str,
        dispatch_id: str,
        active_dispatch_id: str | None,
        message: str | None = None,
    ) -> None:
        super().__init__(
            "STALE_DISPATCH",
            message
            or (
                f"Dispatch '{dispatch_id}' is stale for task '{task_id}' "
                f"(active_dispatch_id={active_dispatch_id!r}); result rejected."
            ),
            http_status=409,
            retryable=False,
            details={
                "task_id": task_id,
                "dispatch_id": dispatch_id,
                "active_dispatch_id": active_dispatch_id,
            },
        )
        self.task_id = task_id
        self.dispatch_id = dispatch_id
        self.active_dispatch_id = active_dispatch_id


class SwarmScopeError(SwarmError):
    """跨 Swarm 越权访问、身份冒充或越权操作任务/邮箱时抛出的安全异常（HTTP 403）。"""

    def __init__(self, message: str, *, details: dict[str, JsonValue] | None = None) -> None:
        super().__init__(
            "SWARM_SCOPE_FORBIDDEN",
            message,
            http_status=403,
            retryable=False,
            details=details,
        )


class SwarmTargetNotFoundError(SwarmError):
    """目标 Bot、会话、Swarm 任务或邮箱消息不存在（HTTP 404）。"""

    def __init__(self, *, entity: str, target: str, message: str | None = None) -> None:
        super().__init__(
            "SWARM_TARGET_NOT_FOUND",
            message or f"{entity} '{target}' was not found.",
            http_status=404,
            retryable=False,
            details={"entity": entity, "target": target},
        )


class SwarmInvalidStateError(SwarmError):
    """Swarm 任务或邮箱消息处于不允许当前转换的状态（HTTP 409）。"""

    def __init__(self, message: str, *, details: dict[str, JsonValue] | None = None) -> None:
        super().__init__(
            "SWARM_INVALID_STATE",
            message,
            http_status=409,
            retryable=False,
            details=details,
        )


__all__ = [
    "StaleDispatchError",
    "SwarmError",
    "SwarmInvalidStateError",
    "SwarmScopeError",
    "SwarmTargetNotFoundError",
]
