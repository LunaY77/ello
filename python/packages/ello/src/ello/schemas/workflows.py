# pyright: strict
"""工作流控制面 HTTP DTO（`/v1/workflows/*`）。"""

from __future__ import annotations

from ello.services.workflows import (
    CreateWorkflowInput,
    TriggerEventRequest,
    TriggerEventResponse,
    TriggerWorkflowRequest,
    TriggerWorkflowResponse,
    UpdateWorkflowInput,
    WorkflowPage,
    WorkflowRunPage,
    WorkflowView,
)

__all__ = [
    "CreateWorkflowInput",
    "TriggerEventRequest",
    "TriggerEventResponse",
    "TriggerWorkflowRequest",
    "TriggerWorkflowResponse",
    "UpdateWorkflowInput",
    "WorkflowPage",
    "WorkflowRunPage",
    "WorkflowView",
]
