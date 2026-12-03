# pyright: strict
"""统一收件箱载荷与决议的强类型校验、简写决策映射与状态归一辅助。"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Any, cast

from pydantic import BaseModel, JsonValue, ValidationError

from ello.models import InboxKind, InboxState

from .errors import InboxInvalidPayloadError, InboxInvalidResolutionError
from .models import (
    BrowserHandoffInboxPayload,
    BrowserHandoffResolution,
    BrowserWriteInboxPayload,
    BrowserWriteResolution,
    ChoiceInboxPayload,
    ChoiceResolution,
    CmdInboxPayload,
    CmdResolution,
    ComputerForegroundInboxPayload,
    ComputerForegroundResolution,
    FailInboxPayload,
    FailResolution,
    InboxPayload,
    InboxResolution,
    InboxResolutionOutcome,
    MemoryCandidateInboxPayload,
    MemoryCandidateResolution,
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

_RESOLUTION_MODEL_BY_KIND: dict[InboxKind, type[BaseModel]] = {
    "cmd": CmdResolution,
    "choice": ChoiceResolution,
    "fail": FailResolution,
    "memory_candidate": MemoryCandidateResolution,
    "browser_handoff": BrowserHandoffResolution,
    "browser_write": BrowserWriteResolution,
    "computer_foreground": ComputerForegroundResolution,
}

_ALLOW_DENY_SHORTHAND: dict[str, dict[str, Any]] = {
    "allow": {"decision": "allow"},
    "approved": {"decision": "allow"},
    "approve": {"decision": "allow"},
    "deny": {"decision": "deny"},
    "denied": {"decision": "deny"},
    "reject": {"decision": "deny"},
    "rejected": {"decision": "deny"},
}

_SHORTHAND_MAP: dict[InboxKind, dict[str, dict[str, Any]]] = {
    "cmd": _ALLOW_DENY_SHORTHAND,
    "browser_write": _ALLOW_DENY_SHORTHAND,
    "computer_foreground": _ALLOW_DENY_SHORTHAND,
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


def _coerce_shorthand_decision(kind: InboxKind, text: str, note: str | None) -> dict[str, Any]:
    """将文本简写决策（如 `allow` / `deny`）映射为目标 kind 的标准决议字典。"""
    lowered = text.strip().lower()
    template = _SHORTHAND_MAP[kind].get(lowered)
    if template is None:
        raise InboxInvalidResolutionError(
            f"Unsupported shorthand decision '{text}' for inbox kind '{kind}'.",
            details={"kind": kind, "decision": text},
        )
    return {"kind": kind, **template, "note": note}


def _extract_valid_option_ids(stored_payload: Mapping[str, Any]) -> set[str]:
    """从已存 `choice` 载荷提取合法候选项 ID 集合。"""
    raw_options = stored_payload.get("options")
    if not isinstance(raw_options, list):
        return set()
    valid_ids: set[str] = set()
    for entry in cast(list[object], raw_options):
        if not isinstance(entry, dict):
            continue
        opt_id = cast(dict[str, object], entry).get("id")
        if isinstance(opt_id, str):
            valid_ids.add(opt_id)
    return valid_ids


def _validate_choice_against_payload(res: ChoiceResolution, stored_payload: Mapping[str, Any]) -> None:
    """结合已存 `choice` 载荷校验单选/多选约束、候选项存在性与备注许可。"""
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
    valid_ids = _extract_valid_option_ids(stored_payload)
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
    """将已校验的决议模型映射为持久化 `InboxState` 与统一语义 `InboxResolutionOutcome`。"""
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


def _coerce_resolution_input(
    kind: InboxKind,
    model_cls: type[BaseModel],
    decision: InboxResolution | Mapping[str, Any] | str,
    note: str | None,
) -> BaseModel:
    """将模型、简写字符串或原始字典统一校验为目标决议模型。"""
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
        return model_cls.model_validate(raw_dict)
    if isinstance(decision, str):
        return model_cls.model_validate(_coerce_shorthand_decision(kind, decision, note))
    raw_map = dict(decision)
    if "kind" in raw_map and raw_map["kind"] != kind:
        raise InboxInvalidResolutionError(
            f"Resolution kind '{raw_map['kind']}' does not match inbox item kind '{kind}'.",
            details={"expected_kind": kind, "provided_kind": str(raw_map["kind"])},
        )
    raw_map.setdefault("kind", kind)
    if note is not None and raw_map.get("note") is None:
        raw_map["note"] = note
    return model_cls.model_validate(raw_map)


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
        validated = _coerce_resolution_input(kind, model_cls, decision, note)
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
    "validate_and_normalize_resolution",
    "validate_inbox_payload",
]
