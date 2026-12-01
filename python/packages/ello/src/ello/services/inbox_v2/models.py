# pyright: strict
"""统一收件箱 7 类待办（含高优 ToS 熔断告警）强类型载荷、判别联合决议与视图模型。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Annotated, Any, Literal, Self, cast

from pydantic import BaseModel, ConfigDict, Field, JsonValue, ValidationError, model_validator

from ello.db.v2_schema import InboxKind, InboxState

from .errors import InboxInvalidPayloadError, InboxInvalidResolutionError

type InboxResolutionOutcome = Literal["approved", "denied", "selected", "dismissed"]
type ResumeMode = Literal["inline", "durable_resume", "none"]
type RiskLevelLiteral = Literal["L0", "L1", "L2", "L3"]
type BrowserHandoffReason = Literal["passkey", "2fa", "captcha", "login", "payment", "permission", "other"]


# ==================== 1. 七类收件箱条目的强类型 Payload 模型 ====================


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
        if isinstance(data, Mapping):
            mapping = cast(Mapping[object, object], data)
            if "browser_page_id" in mapping:
                raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).")
            return mapping
        return data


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
        if isinstance(data, Mapping):
            mapping = cast(Mapping[object, object], data)
            if "browser_page_id" in mapping:
                raise ValueError("Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).")
            return mapping
        return data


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

_PAYLOAD_MODEL_BY_KIND: dict[InboxKind, type[BaseModel]] = {
    "cmd": CmdInboxPayload,
    "choice": ChoiceInboxPayload,
    "fail": FailInboxPayload,
    "memory_candidate": MemoryCandidateInboxPayload,
    "browser_handoff": BrowserHandoffInboxPayload,
    "browser_write": BrowserWriteInboxPayload,
    "computer_foreground": ComputerForegroundInboxPayload,
}


# ==================== 2. 七类判别联合 Resolution 模型 ====================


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

_RESOLUTION_MODEL_BY_KIND: dict[InboxKind, type[BaseModel]] = {
    "cmd": CmdResolution,
    "choice": ChoiceResolution,
    "fail": FailResolution,
    "memory_candidate": MemoryCandidateResolution,
    "browser_handoff": BrowserHandoffResolution,
    "browser_write": BrowserWriteResolution,
    "computer_foreground": ComputerForegroundResolution,
}


# ==================== 3. 服务视图、分页与冷路径续跑事件 ====================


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


# ==================== 4. 载荷与决议强类型校验辅助 ====================


def validate_inbox_payload(kind: InboxKind, raw: InboxPayload | Mapping[str, Any]) -> dict[str, JsonValue]:
    """按目标 `kind` 严格校验条目载荷（拒绝未知字段与禁止字段 `browser_page_id`）并返回规范 JSON 字典。"""
    model_cls = _PAYLOAD_MODEL_BY_KIND[kind]
    try:
        if isinstance(raw, BaseModel):
            if not isinstance(raw, model_cls):
                raise InboxInvalidPayloadError(
                    f"Payload model '{type(raw).__name__}' does not match inbox kind '{kind}'.",
                    details={"kind": kind, "model": type(raw).__name__},
                )
            validated = raw
        else:
            if kind in {"browser_handoff", "browser_write"} and "browser_page_id" in raw:
                raise InboxInvalidPayloadError(
                    "Use 'browser_tab_id' instead of forbidden 'browser_page_id' (decision A2).",
                    details={"kind": kind, "forbidden_field": "browser_page_id"},
                )
            validated = model_cls.model_validate(dict(raw))
    except ValidationError as exc:
        raise InboxInvalidPayloadError(
            f"Invalid payload for inbox kind '{kind}': {exc.errors(include_url=False)}",
            details={"kind": kind},
        ) from exc
    return cast(dict[str, JsonValue], validated.model_dump(mode="json"))


_SHORTHAND_MAP: dict[InboxKind, dict[str, dict[str, Any]]] = {
    "cmd": {
        "allow": {"decision": "allow"},
        "approved": {"decision": "allow"},
        "approve": {"decision": "allow"},
        "deny": {"decision": "deny"},
        "denied": {"decision": "deny"},
        "reject": {"decision": "deny"},
        "rejected": {"decision": "deny"},
    },
    "browser_write": {
        "allow": {"decision": "allow"},
        "approved": {"decision": "allow"},
        "approve": {"decision": "allow"},
        "deny": {"decision": "deny"},
        "denied": {"decision": "deny"},
        "reject": {"decision": "deny"},
        "rejected": {"decision": "deny"},
    },
    "computer_foreground": {
        "allow": {"decision": "allow"},
        "approved": {"decision": "allow"},
        "approve": {"decision": "allow"},
        "deny": {"decision": "deny"},
        "denied": {"decision": "deny"},
        "reject": {"decision": "deny"},
        "rejected": {"decision": "deny"},
    },
    "browser_handoff": {
        "completed": {"action": "completed"},
        "approved": {"action": "completed"},
        "approve": {"action": "completed"},
        "allow": {"action": "completed"},
        "cancel": {"action": "cancel"},
        "denied": {"action": "cancel"},
        "deny": {"action": "cancel"},
        "dismissed": {"action": "cancel"},
    },
    "fail": {
        "retry": {"action": "retry"},
        "mark_handled": {"action": "mark_handled"},
        "approved": {"action": "mark_handled"},
        "resolved": {"action": "mark_handled"},
        "ignore": {"action": "ignore"},
        "dismissed": {"action": "ignore"},
        "dismiss": {"action": "ignore"},
    },
    "memory_candidate": {
        "accept": {"action": "accept"},
        "approved": {"action": "accept"},
        "approve": {"action": "accept"},
        "reject": {"action": "reject"},
        "denied": {"action": "reject"},
        "deny": {"action": "reject"},
    },
    "choice": {
        "dismissed": {"decision": "dismissed", "selected_option_ids": ()},
        "dismiss": {"decision": "dismissed", "selected_option_ids": ()},
        "cancel": {"decision": "dismissed", "selected_option_ids": ()},
    },
}


def _coerce_shorthand_decision(kind: InboxKind, text: str, note: str | None) -> dict[str, Any]:
    lowered = text.strip().lower()
    template = _SHORTHAND_MAP[kind].get(lowered)
    if template is None:
        raise InboxInvalidResolutionError(
            f"Unsupported shorthand decision '{text}' for inbox kind '{kind}'.",
            details={"kind": kind, "decision": text},
        )
    return {"kind": kind, **template, "note": note}


def _validate_choice_against_payload(res: ChoiceResolution, stored_payload: Mapping[str, Any]) -> None:
    if res.decision == "dismissed":
        return
    if not res.selected_option_ids:
        raise InboxInvalidResolutionError(
            "At least one option must be selected when resolving a 'choice' item.",
            details={"kind": "choice"},
        )
    multi_select = bool(stored_payload.get("multi_select", False))
    if not multi_select and len(res.selected_option_ids) > 1:
        raise InboxInvalidResolutionError(
            "Multiple options selected for a single-select 'choice' item.",
            details={"kind": "choice", "selected_count": len(res.selected_option_ids)},
        )
    raw_options = stored_payload.get("options")
    valid_ids: set[str] = set()
    if isinstance(raw_options, list):
        for entry in cast(list[object], raw_options):
            if isinstance(entry, dict):
                opt_id = cast(dict[str, object], entry).get("id")
                if isinstance(opt_id, str):
                    valid_ids.add(opt_id)
    unknown = [opt_id for opt_id in res.selected_option_ids if opt_id not in valid_ids]
    if unknown:
        raise InboxInvalidResolutionError(
            f"Selected option id(s) not present in choice options: {unknown}",
            details={"kind": "choice", "unknown_option_ids": cast(JsonValue, unknown)},
        )
    if res.note and not bool(stored_payload.get("allow_note", True)):
        raise InboxInvalidResolutionError(
            "Notes are not permitted for this 'choice' item.",
            details={"kind": "choice"},
        )


def _map_state_and_outcome(validated: BaseModel) -> tuple[InboxState, InboxResolutionOutcome]:
    if isinstance(validated, (CmdResolution, BrowserWriteResolution, ComputerForegroundResolution)):
        return ("resolved", "approved") if validated.decision == "allow" else ("rejected", "denied")
    if isinstance(validated, ChoiceResolution):
        return ("resolved", "selected") if validated.decision == "selected" else ("ignored", "dismissed")
    if isinstance(validated, FailResolution):
        return ("ignored", "dismissed") if validated.action == "ignore" else ("resolved", "approved")
    if isinstance(validated, MemoryCandidateResolution):
        return ("rejected", "denied") if validated.action == "reject" else ("resolved", "approved")
    if isinstance(validated, BrowserHandoffResolution):
        return ("resolved", "approved") if validated.action == "completed" else ("rejected", "denied")
    raise InboxInvalidResolutionError(f"Unsupported resolution model '{type(validated).__name__}'.")


def validate_and_normalize_resolution(
    kind: InboxKind,
    stored_payload: Mapping[str, Any],
    decision: InboxResolution | Mapping[str, Any] | str,
    *,
    note: str | None = None,
) -> tuple[InboxState, InboxResolutionOutcome, dict[str, JsonValue]]:
    """按条目 `kind` 与已存载荷严格校验决议，返回 `(db_state, outcome, resolution_dict)`。"""
    model_cls = _RESOLUTION_MODEL_BY_KIND[kind]
    try:
        if isinstance(decision, BaseModel):
            if not isinstance(decision, model_cls):
                raise InboxInvalidResolutionError(
                    f"Resolution kind '{getattr(decision, 'kind', type(decision).__name__)}' "
                    f"does not match inbox item kind '{kind}'.",
                    details={"expected_kind": kind},
                )
            raw_dict: dict[str, Any] = decision.model_dump(mode="python")
            if note is not None and raw_dict.get("note") is None:
                raw_dict["note"] = note
            validated = model_cls.model_validate(raw_dict)
        elif isinstance(decision, str):
            validated = model_cls.model_validate(_coerce_shorthand_decision(kind, decision, note))
        else:
            raw_map = dict(decision)
            if "kind" in raw_map and raw_map["kind"] != kind:
                raise InboxInvalidResolutionError(
                    f"Resolution kind '{raw_map['kind']}' does not match inbox item kind '{kind}'.",
                    details={"expected_kind": kind, "provided_kind": str(raw_map["kind"])},
                )
            raw_map.setdefault("kind", kind)
            if note is not None and raw_map.get("note") is None:
                raw_map["note"] = note
            validated = model_cls.model_validate(raw_map)
    except ValidationError as exc:
        raise InboxInvalidResolutionError(
            f"Invalid resolution for inbox kind '{kind}': {exc.errors(include_url=False)}",
            details={"kind": kind},
        ) from exc

    if isinstance(validated, ChoiceResolution):
        _validate_choice_against_payload(validated, stored_payload)

    state, outcome = _map_state_and_outcome(validated)
    dumped = cast(dict[str, JsonValue], validated.model_dump(mode="json"))
    dumped["outcome"] = outcome
    return state, outcome, dumped


__all__ = [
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
    "InboxItemView",
    "InboxPage",
    "InboxPayload",
    "InboxResolution",
    "InboxResolutionOutcome",
    "InboxResolutionResult",
    "MemoryCandidateInboxPayload",
    "MemoryCandidateResolution",
    "ResumeMode",
    "validate_and_normalize_resolution",
    "validate_inbox_payload",
]
