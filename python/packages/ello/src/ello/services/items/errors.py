# pyright: strict
"""工作项域（`/v1/items` 与 `/internal/v1/items`）领域异常定义。"""

from __future__ import annotations

from collections.abc import Sequence
from enum import StrEnum, unique

from pydantic import JsonValue

from ello.core.errors import DomainError, DomainErrorCode


@unique
class ItemErrorCode(StrEnum):
    """工作项域稳定业务错误码。"""

    ITEM_TREE_DEPTH_EXCEEDED = "ITEM_TREE_DEPTH_EXCEEDED"
    ITEM_DEPENDENCY_CYCLE = "ITEM_DEPENDENCY_CYCLE"
    ITEM_HIERARCHY_CYCLE = "ITEM_HIERARCHY_CYCLE"
    WORK_ITEM_SCOPE_FORBIDDEN = "WORK_ITEM_SCOPE_FORBIDDEN"
    WORK_ITEM_GATE_FAILED = "WORK_ITEM_GATE_FAILED"
    WORK_ITEM_ILLEGAL_TRANSITION = "WORK_ITEM_ILLEGAL_TRANSITION"


class ItemTreeDepthExceededError(DomainError):
    """创建或重挂父节点导致父子树深度超过 `MAX_ITEM_TREE_DEPTH = 3`。"""

    code = DomainErrorCode.INVALID_REQUEST
    error_code = ItemErrorCode.ITEM_TREE_DEPTH_EXCEEDED.value
    http_status = 400
    retryable = False
    default_message = "Work item tree depth exceeds maximum limit (3)."

    def __init__(self, *, max_depth: int, actual_depth: int) -> None:
        super().__init__(
            f"Work item tree depth {actual_depth} exceeds maximum allowed depth {max_depth}.",
            details={"max_depth": max_depth, "actual_depth": actual_depth},
        )


class ItemHierarchyCycleError(DomainError):
    """更新 `parent_item_id` 将形成父子环。"""

    code = DomainErrorCode.CONFLICT
    error_code = ItemErrorCode.ITEM_HIERARCHY_CYCLE.value
    http_status = 409
    retryable = False
    default_message = "Parent assignment would create a work item hierarchy cycle."

    def __init__(self, *, item_id: str, parent_item_id: str) -> None:
        super().__init__(
            f"Setting parent '{parent_item_id}' on item '{item_id}' would create a hierarchy cycle.",
            details={"item_id": item_id, "parent_item_id": parent_item_id},
        )


class ItemDependencyCycleError(DomainError):
    """写入 `item_dependencies` 将形成自环或有向环。"""

    code = DomainErrorCode.CONFLICT
    error_code = ItemErrorCode.ITEM_DEPENDENCY_CYCLE.value
    http_status = 409
    retryable = False
    default_message = "Dependency edge would create a cycle."

    def __init__(self, *, cycle_path: Sequence[str]) -> None:
        path_list = list(cycle_path)
        cycle_json: list[JsonValue] = list(path_list)
        super().__init__(
            f"Adding dependency would create a cycle: {' -> '.join(path_list)}.",
            details={"cycle_path": cycle_json},
        )


class WorkItemScopeForbiddenError(DomainError):
    """内部 Bot 越权读写或变更不属于自身或同 Swarm 作用域的工作项。"""

    code = DomainErrorCode.FORBIDDEN
    error_code = ItemErrorCode.WORK_ITEM_SCOPE_FORBIDDEN.value
    http_status = 403
    retryable = False
    default_message = "Caller bot is not authorized to access this work item."

    def __init__(
        self,
        message: str | None = None,
        *,
        item_id: str | None = None,
        caller_bot_id: str | None = None,
    ) -> None:
        details: dict[str, str] = {}
        if item_id is not None:
            details["item_id"] = item_id
        if caller_bot_id is not None:
            details["caller_bot_id"] = caller_bot_id
        super().__init__(message or self.default_message, details=dict(details))


class WorkItemGateFailedError(DomainError):
    """工作项置 `done` 未通过控制面 5 项关单硬检（409）。"""

    code = DomainErrorCode.CONFLICT
    error_code = ItemErrorCode.WORK_ITEM_GATE_FAILED.value
    http_status = 409
    retryable = False
    default_message = "Work item cannot be marked done because closing gates failed."

    def __init__(self, *, item_id: str, failed_checks: Sequence[str]) -> None:
        checks_list: list[JsonValue] = list(failed_checks)
        super().__init__(
            f"Work item '{item_id}' failed closing gate(s): {'; '.join(failed_checks)}.",
            details={"item_id": item_id, "failed_checks": checks_list},
        )


class WorkItemIllegalTransitionError(DomainError):
    """工作项状态迁移不在 `LEGAL_WORK_ITEM_TRANSITIONS` 允许集合内。"""

    code = DomainErrorCode.CONFLICT
    error_code = ItemErrorCode.WORK_ITEM_ILLEGAL_TRANSITION.value
    http_status = 409
    retryable = False
    default_message = "Illegal work item status transition."

    def __init__(self, *, item_id: str, from_status: str, to_status: str) -> None:
        super().__init__(
            f"Illegal work item transition '{from_status}' -> '{to_status}' for '{item_id}'.",
            details={"item_id": item_id, "from_status": from_status, "to_status": to_status},
        )


__all__ = [
    "ItemDependencyCycleError",
    "ItemErrorCode",
    "ItemHierarchyCycleError",
    "ItemTreeDepthExceededError",
    "WorkItemGateFailedError",
    "WorkItemIllegalTransitionError",
    "WorkItemScopeForbiddenError",
]
