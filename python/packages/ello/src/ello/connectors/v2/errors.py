# pyright: strict
"""Ello v2 可插拔连接器领域错误体系与投递异常定义。"""

from __future__ import annotations

from typing import Any, Literal

from pydantic import JsonValue

from ello.core.errors import (
    DomainError,
    DomainErrorCode,
    HardBlockedL3Error,
    TosViolationError,
)


class ConnectorError(DomainError):
    """连接器领域异常基类，保持 `DomainError` 继承链并输出稳定细粒度错误码。"""

    code: DomainErrorCode = DomainErrorCode.RESOURCE_NOT_FOUND
    error_code: str = "CONNECTOR_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Connector operation failed."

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


class ConnectorAdapterNotFoundError(ConnectorError):
    """请求的连接器适配器类别未在注册表中注册。"""

    error_code = "CONNECTOR_ADAPTER_NOT_REGISTERED"
    http_status = 400
    retryable = False
    default_message = "Connector adapter kind is not registered."

    def __init__(self, *, kind: str, available_kinds: tuple[str, ...] = (), message: str | None = None) -> None:
        super().__init__(
            message or f"Connector adapter kind '{kind}' is not registered.",
            details={"kind": kind, "available_kinds": list(available_kinds)},
        )
        self.kind = kind


class ConnectorInvalidConfigError(ConnectorError):
    """连接器配置、白名单成员或参数校验不通过。"""

    error_code = "CONNECTOR_INVALID_CONFIG"
    http_status = 400
    retryable = False
    default_message = "Connector configuration is invalid."


class ConnectorSecretError(ConnectorError):
    """连接器密钥引用非法、缺失或无法从密钥存储中解析。"""

    error_code = "CONNECTOR_SECRET_ERROR"
    http_status = 400
    retryable = False
    default_message = "Connector secret reference is invalid or unavailable."


class ConnectorStateError(ConnectorError):
    """连接器当前状态不允许执行目标生命周期操作。"""

    error_code = "CONNECTOR_STATE_ERROR"
    http_status = 409
    retryable = True
    default_message = "Connector is not in a valid state for this operation."


class ConnectorComplianceError(TosViolationError):
    """个人订阅制外部 CLI 引擎接入连接器时触发的合规与防封号硬门禁错误。"""

    def __init__(
        self,
        *,
        bot_id: str,
        harness_id: str,
        reason: str,
        who_can_ask: str | None = None,
        peer_kind: str | None = None,
        message: str | None = None,
    ) -> None:
        details: dict[str, JsonValue] = {
            "bot_id": bot_id,
            "harness_id": harness_id,
            "reason": reason,
            "required_who_can_ask": "owner_only",
            "recommended_harness": "native",
        }
        if who_can_ask is not None:
            details["who_can_ask"] = who_can_ask
        if peer_kind is not None:
            details["peer_kind"] = peer_kind
        default_msg = (
            f"Personal-subscription CLI harness '{harness_id}' on bot '{bot_id}' is strictly locked to "
            "who_can_ask='owner_only' (single-owner DM) to prevent provider ToS account suspension "
            "(sharing/pooling individual entitlements across multiple users). "
            "Switch this bot to the official API-key 'native' harness (or isolated API-key/enterprise mode) "
            "before opening connector routing to multi-user or public peers."
        )
        super().__init__(message or default_msg, details=details)
        self.bot_id = bot_id
        self.harness_id = harness_id
        self.reason = reason


class ConnectorPermissionEscalationError(HardBlockedL3Error):
    """入站外部消息尝试将权限档位提权至 `full_access` 时触发的 L3 硬阻断错误。"""

    def __init__(self, *, connector_id: str, peer_id: str, requested_mode: str) -> None:
        super().__init__(
            "Inbound connector messages are forbidden from escalating session permission_mode_override "
            f"to '{requested_mode}'.",
            details={
                "connector_id": connector_id,
                "peer_id": peer_id,
                "requested_permission_mode": requested_mode,
            },
        )
        self.connector_id = connector_id
        self.peer_id = peer_id
        self.requested_mode = requested_mode


class DeliveryError(Exception):
    """连接器出站投递失败异常，明确区分可判定拒绝与结果不确定的发送失败。"""

    def __init__(
        self,
        outcome: Literal["rejected", "unknown"],
        *,
        retryable: bool = True,
        error_code: str = "DELIVERY_FAILED",
        message: str = "",
    ) -> None:
        super().__init__(message or outcome)
        self.outcome: Literal["rejected", "unknown"] = outcome
        self.retryable = retryable
        self.error_code = error_code
        self.message = message or f"Connector delivery {outcome}"


__all__ = [
    "ConnectorAdapterNotFoundError",
    "ConnectorComplianceError",
    "ConnectorError",
    "ConnectorInvalidConfigError",
    "ConnectorPermissionEscalationError",
    "ConnectorSecretError",
    "ConnectorStateError",
    "DeliveryError",
]
