"""Ello v2 控制面领域错误码、异常层级与统一错误信封。"""

from __future__ import annotations

from enum import StrEnum, unique
from typing import Any

from pydantic import JsonValue

from ello_agent.errors import ElloError


@unique
class DomainErrorCode(StrEnum):
    """Ello v2 控制面稳定领域错误码。"""

    REVISION_CONFLICT = "REVISION_CONFLICT"
    ETAG_CONFLICT = "ETAG_CONFLICT"
    BOT_PROJECT_FORBIDDEN = "BOT_PROJECT_FORBIDDEN"
    MODEL_UNAVAILABLE = "MODEL_UNAVAILABLE"
    TOS_VIOLATION = "TOS_VIOLATION"
    DESKTOP_HOST_UNAVAILABLE = "DESKTOP_HOST_UNAVAILABLE"
    HARD_BLOCKED_L3 = "HARD_BLOCKED_L3"
    IDEMPOTENCY_CONFLICT = "IDEMPOTENCY_CONFLICT"
    RUN_ACTIVE = "RUN_ACTIVE"
    SERVER_DRAINING = "SERVER_DRAINING"
    RESOURCE_NOT_FOUND = "RESOURCE_NOT_FOUND"
    INVALID_URI = "INVALID_URI"


class DomainError(ElloError):
    """Ello v2 控制面领域异常基类，携带 HTTP 状态码、可重试标记与结构化详情。"""

    code: DomainErrorCode = DomainErrorCode.RESOURCE_NOT_FOUND  # type: ignore[assignment]
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Domain error"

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
                "code": self.code.value,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class RevisionConflictError(DomainError):
    """乐观锁版本号冲突（expected_revision 与服务端最新版本不一致）。"""

    code = DomainErrorCode.REVISION_CONFLICT
    http_status = 409
    retryable = True
    default_message = "Resource was modified concurrently; refresh and retry."

    def __init__(
        self,
        *,
        entity: str,
        entity_id: str,
        expected_revision: int,
        current_revision: int,
        message: str | None = None,
    ) -> None:
        super().__init__(
            message
            or f"{entity} '{entity_id}' revision conflict: expected {expected_revision}, current {current_revision}.",
            details={
                "entity": entity,
                "entity_id": entity_id,
                "expected_revision": expected_revision,
                "current_revision": current_revision,
            },
        )
        self.entity = entity
        self.entity_id = entity_id
        self.expected_revision = expected_revision
        self.current_revision = current_revision


class EtagConflictError(DomainError):
    """文件 ETag 乐观锁冲突。"""

    code = DomainErrorCode.ETAG_CONFLICT
    http_status = 409
    retryable = True
    default_message = "File was modified concurrently; reload and retry."

    def __init__(
        self,
        *,
        path: str,
        expected_etag: str,
        current_etag: str,
        message: str | None = None,
    ) -> None:
        super().__init__(
            message or f"File '{path}' ETag conflict: expected {expected_etag}, current {current_etag}.",
            details={
                "path": path,
                "expected_etag": expected_etag,
                "current_etag": current_etag,
            },
        )


class BotProjectForbiddenError(DomainError):
    """目标 Bot 未获得访问该 Project 的授权。"""

    code = DomainErrorCode.BOT_PROJECT_FORBIDDEN
    http_status = 403
    retryable = False
    default_message = "Bot is not authorized to access this project."

    def __init__(self, *, bot_id: str, project_id: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Bot '{bot_id}' is not authorized to access project '{project_id}'.",
            details={"bot_id": bot_id, "project_id": project_id},
        )


class ModelUnavailableError(DomainError):
    """目标模型当前不可用或已失效，可携带备选降级模型建议。"""

    code = DomainErrorCode.MODEL_UNAVAILABLE
    http_status = 503
    retryable = True
    default_message = "Requested model is currently unavailable."

    def __init__(
        self,
        *,
        model: str,
        fallback_model: str | None = None,
        in_place_handoff_allowed: bool = True,
        message: str | None = None,
    ) -> None:
        details: dict[str, JsonValue] = {
            "model": model,
            "in_place_handoff_allowed": in_place_handoff_allowed,
        }
        if fallback_model is not None:
            details["fallback_model"] = fallback_model
        super().__init__(
            message or f"Model '{model}' is currently unavailable.",
            details=details,
        )


class TosViolationError(DomainError):
    """上游服务或合规策略触发服务条款熔断。"""

    code = DomainErrorCode.TOS_VIOLATION
    http_status = 403
    retryable = False
    default_message = "Operation blocked by provider terms-of-service policy."


class DesktopHostUnavailableError(DomainError):
    """当前无可用的桌面宿主连接（HostBridge 离线）。"""

    code = DomainErrorCode.DESKTOP_HOST_UNAVAILABLE
    http_status = 503
    retryable = True
    default_message = "No active desktop host bridge is available."


class HardBlockedL3Error(DomainError):
    """命中 L3 不可绕过安全红线（如密码管理器、钥匙串或沙箱逃逸）。"""

    code = DomainErrorCode.HARD_BLOCKED_L3
    http_status = 403
    retryable = False
    default_message = "Operation is hard-blocked by L3 security guardrail."


class IdempotencyConflictError(DomainError):
    """同一 Idempotency-Key 被复用于不同的方法、路由或请求体哈希。"""

    code = DomainErrorCode.IDEMPOTENCY_CONFLICT
    http_status = 409
    retryable = False
    default_message = "Idempotency-Key was reused with a different request payload."

    def __init__(self, *, idem_key: str, message: str | None = None) -> None:
        super().__init__(
            message or f"Idempotency-Key '{idem_key}' was reused with conflicting request parameters.",
            details={"idem_key": idem_key},
        )


class RunActiveError(DomainError):
    """目标会话已有活跃 Run，不允许并发执行冲突操作。"""

    code = DomainErrorCode.RUN_ACTIVE
    http_status = 409
    retryable = True
    default_message = "Session already has an active run."


class ServerDrainingError(DomainError):
    """服务正在有序停机排水，停止接入新请求与任务。"""

    code = DomainErrorCode.SERVER_DRAINING
    http_status = 503
    retryable = True
    default_message = "Server is draining and not accepting new work."


class ResourceNotFoundError(DomainError):
    """目标控制面实体不存在。"""

    code = DomainErrorCode.RESOURCE_NOT_FOUND
    http_status = 404
    retryable = False
    default_message = "Requested resource was not found."

    def __init__(self, *, entity: str, entity_id: str, message: str | None = None) -> None:
        super().__init__(
            message or f"{entity} '{entity_id}' was not found.",
            details={"entity": entity, "entity_id": entity_id},
        )


class InvalidUriError(DomainError):
    """不符合 Ello 复数集合规范的 `ello://` URI。"""

    code = DomainErrorCode.INVALID_URI
    http_status = 400
    retryable = False
    default_message = "Invalid ello:// resource URI."


__all__ = [
    "BotProjectForbiddenError",
    "DesktopHostUnavailableError",
    "DomainError",
    "DomainErrorCode",
    "EtagConflictError",
    "HardBlockedL3Error",
    "IdempotencyConflictError",
    "InvalidUriError",
    "ModelUnavailableError",
    "ResourceNotFoundError",
    "RevisionConflictError",
    "RunActiveError",
    "ServerDrainingError",
    "TosViolationError",
]
