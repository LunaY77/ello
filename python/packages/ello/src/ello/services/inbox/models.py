# pyright: strict
"""统一收件箱 7 类待办（含高优 ToS 熔断告警）强类型载荷、判别联合决议与视图模型。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Annotated, Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue, model_validator

from ello.models import InboxKind, InboxState

type InboxResolutionOutcome = Literal["approved", "denied", "selected", "dismissed"]
type ResumeMode = Literal["inline", "durable_resume", "none"]
type RiskLevelLiteral = Literal["L0", "L1", "L2", "L3"]
type BrowserHandoffReason = Literal["passkey", "2fa", "captcha", "login", "payment", "permission", "other"]
type InboxDecidedVia = Literal["app", "desktop", "cli", "agent_cli", "connector", "api", "system"]

HIGH_RISK_INBOX_KINDS: frozenset[InboxKind] = frozenset({"cmd", "browser_write", "computer_foreground"})


class ResolveIdempotencySpec(BaseModel):
    """收件箱决议事务内幂等键上下文（与 `inbox_items` 更新在同一 DB UoW 内提交）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    idem_key: str = Field(min_length=1)
    method: str = "POST"
    route: str = Field(min_length=1)
    request_hash: str = Field(min_length=1)
    ttl_seconds: int = Field(default=86_400, ge=1)


class CmdInboxPayload(BaseModel):
    """`cmd` 工具/命令权限审批条目载荷（保留 `read_version` 供冷路径文件编辑乐观校验）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    tool: str = Field(min_length=1)
    command_or_args: dict[str, JsonValue] | str
    cwd: str | None = None
    risk_level: RiskLevelLiteral = "L2"
    read_version: str | None = None
    target_paths: tuple[str, ...] = ()
    reason: str | None = None


class ChoiceOption(BaseModel):
    """`choice` 决策卡的单个候选项（支持 `recommended` 推荐标与详细说明）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    label: str = Field(min_length=1)
    description: str | None = None
    recommended: bool = False


class ChoiceInboxPayload(BaseModel):
    """`choice` Agent 提问/人工决策卡条目载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    question: str = Field(min_length=1)
    multi_select: bool = False
    options: tuple[ChoiceOption, ...] = Field(min_length=1)
    allow_note: bool = True

    @model_validator(mode="after")
    def _ensure_unique_option_ids(self) -> Self:
        seen: set[str] = set()
        for opt in self.options:
            if opt.id in seen:
                raise ValueError(f"Duplicate choice option id '{opt.id}'")
            seen.add(opt.id)
        return self


class FailInboxPayload(BaseModel):
    """`fail` 异常与高优告警条目载荷（统一承接 Outbox/Workflow/Run 失败及 `tos_violation` 熔断告警）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    failure_source: Literal["outbox", "workflow", "run", "harness", "tos_violation"]
    ref_id: str = Field(min_length=1)
    connector_id: str | None = None
    harness_id: str | None = None
    error_code: str = Field(min_length=1)
    error_message: str = Field(min_length=1)
    retryable: bool = False
    priority: Literal["normal", "high", "critical"] = "normal"
    alert_type: Literal["generic", "tos_violation"] = "generic"


class MemoryCandidateInboxPayload(BaseModel):
    """`memory_candidate` 自我建模 `self/inferred/` 候选记忆晋升审批载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str = Field(min_length=1)
    topic_name: str = Field(min_length=1)
    proposed_diff: str = Field(min_length=1)
    source_session_id: str | None = None
    confidence: float = Field(ge=0.0, le=1.0)


def _reject_browser_page_id_mapping(data: object) -> object:
    """在校验前拒绝禁止字段 `browser_page_id`（A2 裁决强制使用 `browser_tab_id`）。"""
    if not isinstance(data, Mapping):
        return data
    mapping = cast(Mapping[object, object], data)
    if "browser_page_id" in mapping:
        raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).")
    return mapping


class BrowserHandoffInboxPayload(BaseModel):
    """`browser_handoff` 人工接力条目载荷；严格强制 `browser_tab_id`、拒绝 `browser_page_id`（A2 裁决）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    reason: BrowserHandoffReason
    browser_tab_id: str = Field(min_length=1)
    origin: str = Field(min_length=1)
    instruction: str = Field(min_length=1)

    @model_validator(mode="before")
    @classmethod
    def _reject_browser_page_id(cls, data: object) -> object:
        return _reject_browser_page_id_mapping(data)


class BrowserWriteInboxPayload(BaseModel):
    """`browser_write` 外站高影响写操作审批载荷；严格强制 `browser_tab_id`（A2 裁决）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    browser_tab_id: str = Field(min_length=1)
    origin: str = Field(min_length=1)
    action_summary: str = Field(min_length=1)
    target_selector: str | None = None
    action_args: dict[str, JsonValue] = Field(default_factory=dict)

    @model_validator(mode="before")
    @classmethod
    def _reject_browser_page_id(cls, data: object) -> object:
        return _reject_browser_page_id_mapping(data)


class ComputerForegroundInboxPayload(BaseModel):
    """`computer_foreground` 切前台窗口或系统快捷键授权审批载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    app_name: str = Field(min_length=1)
    bundle_id: str = Field(min_length=1)
    action_summary: str = Field(min_length=1)
    requires_foreground: bool = True
    action_args: dict[str, JsonValue] = Field(default_factory=dict)


type InboxPayload = (
    CmdInboxPayload
    | ChoiceInboxPayload
    | FailInboxPayload
    | MemoryCandidateInboxPayload
    | BrowserHandoffInboxPayload
    | BrowserWriteInboxPayload
    | ComputerForegroundInboxPayload
)


class CmdResolution(BaseModel):
    """`cmd` 条目决议载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["cmd"] = "cmd"
    decision: Literal["allow", "deny"]
    remember_scope: Literal["once", "session", "project"] = "once"
    note: str | None = None


class ChoiceResolution(BaseModel):
    """`choice` 条目决议载荷（支持单选/多选与补充备注，或主动取消忽略）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["choice"] = "choice"
    decision: Literal["selected", "dismissed"] = "selected"
    selected_option_ids: tuple[str, ...] = ()
    note: str | None = None


class FailResolution(BaseModel):
    """`fail` 条目决议载荷（支持重试、标记已处理或忽略归档）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["fail"] = "fail"
    action: Literal["retry", "mark_handled", "ignore"]
    note: str | None = None


class MemoryCandidateResolution(BaseModel):
    """`memory_candidate` 条目决议载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["memory_candidate"] = "memory_candidate"
    action: Literal["accept", "edit_accept", "reject"]
    edited_body: str | None = None
    note: str | None = None

    @model_validator(mode="after")
    def _validate_edit_accept(self) -> Self:
        if self.action == "edit_accept" and (not self.edited_body or not self.edited_body.strip()):
            raise ValueError("'edited_body' is required when action is 'edit_accept'.")
        return self


class BrowserHandoffResolution(BaseModel):
    """`browser_handoff` 人工接力完成/取消决议载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["browser_handoff"] = "browser_handoff"
    action: Literal["completed", "cancel"]
    note: str | None = None


class BrowserWriteResolution(BaseModel):
    """`browser_write` 外站写操作审批决议载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["browser_write"] = "browser_write"
    decision: Literal["allow", "deny"]
    note: str | None = None


class ComputerForegroundResolution(BaseModel):
    """`computer_foreground` 切前台授权决议载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    kind: Literal["computer_foreground"] = "computer_foreground"
    decision: Literal["allow", "deny"]
    note: str | None = None


type InboxResolution = Annotated[
    CmdResolution
    | ChoiceResolution
    | FailResolution
    | MemoryCandidateResolution
    | BrowserHandoffResolution
    | BrowserWriteResolution
    | ComputerForegroundResolution,
    Field(discriminator="kind"),
]


class InboxItemView(BaseModel):
    """统一收件箱条目的不可变只读领域视图。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    kind: InboxKind
    state: InboxState
    outcome: InboxResolutionOutcome | None = None
    bot_id: str
    session_id: str | None = None
    run_id: str | None = None
    call_id: str | None = None
    title: str
    summary: str = ""
    payload: dict[str, JsonValue]
    args_hash: str | None = None
    resolution: dict[str, JsonValue] | None = None
    decided_via: str | None = None
    expires_at: str | None = None
    revision: int
    created_at: str
    resolved_at: str | None = None


class InboxPage(BaseModel):
    """收件箱游标分页查询结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[InboxItemView, ...]
    next_cursor: tuple[str, str] | None = None
    has_more: bool = False


class InboxResolutionResult(BaseModel):
    """单次收件箱决议结果（同时包含最新视图、语义结果与热/冷恢复路径标识）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    item: InboxItemView
    outcome: InboxResolutionOutcome
    resolution: dict[str, JsonValue]
    resumed_via: ResumeMode


class DurableResumeEvent(BaseModel):
    """守护进程重启后冷路径决议触发的高优 `approval_resume` 续跑事件（优先级 90）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    trigger_kind: Literal["approval_resume"] = "approval_resume"
    priority: int = Field(default=90, ge=0)
    item_id: str = Field(min_length=1)
    kind: InboxKind
    state: InboxState
    outcome: InboxResolutionOutcome
    bot_id: str = Field(min_length=1)
    session_id: str | None = None
    run_id: str | None = None
    call_id: str | None = None
    args_hash: str = Field(min_length=1)
    payload: dict[str, JsonValue]
    resolution: dict[str, JsonValue]
    decided_via: str = Field(min_length=1)
    read_version: str | None = None


__all__ = [
    "HIGH_RISK_INBOX_KINDS",
    "BrowserHandoffInboxPayload",
    "BrowserHandoffReason",
    "BrowserHandoffResolution",
    "BrowserWriteInboxPayload",
    "BrowserWriteResolution",
    "ChoiceInboxPayload",
    "ChoiceOption",
    "ChoiceResolution",
    "CmdInboxPayload",
    "CmdResolution",
    "ComputerForegroundInboxPayload",
    "ComputerForegroundResolution",
    "DurableResumeEvent",
    "FailInboxPayload",
    "FailResolution",
    "InboxDecidedVia",
    "InboxItemView",
    "InboxPage",
    "InboxPayload",
    "InboxResolution",
    "InboxResolutionOutcome",
    "InboxResolutionResult",
    "MemoryCandidateInboxPayload",
    "MemoryCandidateResolution",
    "ResolveIdempotencySpec",
    "ResumeMode",
]
