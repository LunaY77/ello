# pyright: strict
"""WorkflowEngine 领域异常体系（严格映射至 400/409/422 标准错误信封）。"""

from __future__ import annotations

from typing import Any, Literal

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode

type ComplianceViolationKind = Literal["cadence_too_frequent", "parallel_overlap_forbidden"]


class WorkflowError(DomainError):
    """工作流引擎领域异常基类，保持 `DomainError` 继承链并输出稳定细粒度错误码。"""

    code: DomainErrorCode = DomainErrorCode.RESOURCE_NOT_FOUND
    error_code: str = "WORKFLOW_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Workflow operation failed."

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


class WorkflowScheduleError(WorkflowError):
    """Cron 表达式、间隔秒数、事件模式或 IANA 时区配置非法。"""

    error_code = "WORKFLOW_INVALID_SCHEDULE"
    http_status = 422
    retryable = False
    default_message = "Invalid workflow schedule or timezone configuration."


class WorkflowValidationError(WorkflowError):
    """工作流字段校验失败（如非法 precheck 命令或关联目标无效）。"""

    error_code = "WORKFLOW_VALIDATION_ERROR"
    http_status = 422
    retryable = False
    default_message = "Invalid workflow configuration."


class WorkflowComplianceError(WorkflowError):
    """个人订阅制外部 CLI Harness 触发防封号合规硬门禁（`11` 硬红线）。"""

    error_code = "WORKFLOW_CLI_COMPLIANCE_VIOLATION"
    http_status = 422
    retryable = False
    default_message = (
        "Personal-subscription CLI harness violates workflow anti-ban compliance guardrails; "
        "switch the bot to the official API-key 'native' harness."
    )

    def __init__(
        self,
        *,
        harness_id: str,
        auth_mode: str,
        violation: ComplianceViolationKind,
        message: str,
        min_interval_seconds: int | None = None,
        observed_interval_seconds: int | None = None,
        guidance: str | None = None,
    ) -> None:
        details: dict[str, JsonValue] = {
            "harness_id": harness_id,
            "auth_mode": auth_mode,
            "violation": violation,
            "recommended_harness": "native",
            "guidance": guidance
            or (
                "Switch the target bot to the official API-key 'native' harness for "
                "high-frequency (<15 min) or parallel 24/7 automation."
            ),
        }
        if min_interval_seconds is not None:
            details["min_interval_seconds"] = min_interval_seconds
        if observed_interval_seconds is not None:
            details["observed_interval_seconds"] = observed_interval_seconds
        super().__init__(message, details=details)
        self.harness_id = harness_id
        self.auth_mode = auth_mode
        self.violation = violation
        self.min_interval_seconds = min_interval_seconds
        self.observed_interval_seconds = observed_interval_seconds


class WorkflowOverlapSkippedError(WorkflowError):
    """工作流已有活跃执行且 `overlap_policy='skip'`，拒绝并发重复触发。"""

    error_code = "WORKFLOW_OVERLAP_SKIPPED"
    http_status = 409
    retryable = True
    default_message = "Workflow already has an active run and overlap_policy is 'skip'."

    def __init__(
        self,
        *,
        workflow_id: str,
        active_workflow_run_id: str | None = None,
        message: str | None = None,
    ) -> None:
        details: dict[str, JsonValue] = {"workflow_id": workflow_id}
        if active_workflow_run_id is not None:
            details["active_workflow_run_id"] = active_workflow_run_id
        super().__init__(
            message or f"Workflow '{workflow_id}' already has an active run; skipped by overlap_policy='skip'.",
            details=details,
        )
        self.workflow_id = workflow_id
        self.active_workflow_run_id = active_workflow_run_id


class WorkflowInvalidCursorError(WorkflowError):
    """工作流列表或运行历史分页游标非法。"""

    error_code = "WORKFLOW_INVALID_CURSOR"
    http_status = 400
    retryable = False
    default_message = "Invalid pagination cursor."


__all__ = [
    "ComplianceViolationKind",
    "WorkflowComplianceError",
    "WorkflowError",
    "WorkflowInvalidCursorError",
    "WorkflowOverlapSkippedError",
    "WorkflowScheduleError",
    "WorkflowValidationError",
]
