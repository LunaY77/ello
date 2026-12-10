# pyright: strict
"""统一收件箱控制面 HTTP DTO（`/v1/inbox/*`）。"""

from __future__ import annotations

from typing import Annotated, Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.models.enums import InboxKind, InboxState
from ello.services.inbox import (
    BrowserHandoffResolution,
    BrowserWriteResolution,
    ChoiceResolution,
    CmdResolution,
    ComputerForegroundResolution,
    FailResolution,
    InboxDecidedVia,
    InboxItemView,
    InboxResolution,
    InboxResolutionOutcome,
    MemoryCandidateResolution,
    ResumeMode,
)


class InboxListResponse(BaseModel):
    """统一收件箱游标分页列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[InboxItemView]
    next_cursor: str | None = None
    has_more: bool = False


class InboxResolveResponse(BaseModel):
    """提交人工决议后的标准化响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    item: InboxItemView
    outcome: InboxResolutionOutcome
    resolution: dict[str, JsonValue]
    resumed_via: ResumeMode


class _ResolveRequestBase(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_args_hash: str | None = Field(default=None, min_length=1)
    expected_revision: int | None = Field(default=None, ge=1)
    decided_via: InboxDecidedVia = "app"
    note: str | None = None


class CmdResolveRequest(_ResolveRequestBase):
    """`cmd` 命令/工具权限审批决议入参。"""

    kind: Literal["cmd"]
    decision: Literal["allow", "deny"]
    remember_scope: Literal["once", "session", "project"] = "once"


class ChoiceResolveRequest(_ResolveRequestBase):
    """`choice` 决策卡决议入参。"""

    kind: Literal["choice"]
    decision: Literal["selected", "dismissed"] = "selected"
    selected_option_ids: tuple[str, ...] = ()


class FailResolveRequest(_ResolveRequestBase):
    """`fail` 异常与高优告警处理决议入参。"""

    kind: Literal["fail"]
    action: Literal["retry", "mark_handled", "ignore"]


class MemoryCandidateResolveRequest(_ResolveRequestBase):
    """`memory_candidate` 候选记忆晋升审批决议入参。"""

    kind: Literal["memory_candidate"]
    action: Literal["accept", "edit_accept", "reject"]
    edited_body: str | None = None


class BrowserHandoffResolveRequest(_ResolveRequestBase):
    """`browser_handoff` 人工接力决议入参。"""

    kind: Literal["browser_handoff"]
    action: Literal["completed", "cancel"]


class BrowserWriteResolveRequest(_ResolveRequestBase):
    """`browser_write` 外站高影响写操作审批决议入参。"""

    kind: Literal["browser_write"]
    decision: Literal["allow", "deny"]


class ComputerForegroundResolveRequest(_ResolveRequestBase):
    """`computer_foreground` 切前台授权审批决议入参。"""

    kind: Literal["computer_foreground"]
    decision: Literal["allow", "deny"]


type InboxResolveRequest = Annotated[
    CmdResolveRequest
    | ChoiceResolveRequest
    | FailResolveRequest
    | MemoryCandidateResolveRequest
    | BrowserHandoffResolveRequest
    | BrowserWriteResolveRequest
    | ComputerForegroundResolveRequest,
    Field(discriminator="kind"),
]


def to_domain_resolution(payload: InboxResolveRequest) -> InboxResolution:
    """将 HTTP 判别联合决议入参转换为领域 `InboxResolution`。"""
    if isinstance(payload, CmdResolveRequest):
        return CmdResolution(
            decision=payload.decision,
            remember_scope=payload.remember_scope,
            note=payload.note,
        )
    if isinstance(payload, ChoiceResolveRequest):
        return ChoiceResolution(
            decision=payload.decision,
            selected_option_ids=payload.selected_option_ids,
            note=payload.note,
        )
    if isinstance(payload, FailResolveRequest):
        return FailResolution(action=payload.action, note=payload.note)
    if isinstance(payload, MemoryCandidateResolveRequest):
        return MemoryCandidateResolution(
            action=payload.action,
            edited_body=payload.edited_body,
            note=payload.note,
        )
    if isinstance(payload, BrowserHandoffResolveRequest):
        return BrowserHandoffResolution(action=payload.action, note=payload.note)
    if isinstance(payload, BrowserWriteResolveRequest):
        return BrowserWriteResolution(decision=payload.decision, note=payload.note)
    return ComputerForegroundResolution(decision=payload.decision, note=payload.note)


__all__ = [
    "BrowserHandoffResolveRequest",
    "BrowserWriteResolveRequest",
    "ChoiceResolveRequest",
    "CmdResolveRequest",
    "ComputerForegroundResolveRequest",
    "FailResolveRequest",
    "InboxItemView",
    "InboxKind",
    "InboxListResponse",
    "InboxResolveRequest",
    "InboxResolveResponse",
    "InboxState",
    "MemoryCandidateResolveRequest",
    "to_domain_resolution",
]
