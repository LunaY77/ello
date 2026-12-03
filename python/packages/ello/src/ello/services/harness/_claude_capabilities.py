# pyright: strict
"""Claude Code 模型规格解析、能力 DSL/JSON 解析与 ModelCapabilitySchema 构建器。"""

from __future__ import annotations

import json
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import cast

from ello.core.logging import log
from ello_agent.models.profile import ReasoningEffort

from .base import ModelCapabilitySchema, SlashCommandSpec

_EFFORT_ORDER: tuple[ReasoningEffort, ...] = ("none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra")
_EFFORT_SET: frozenset[str] = frozenset(_EFFORT_ORDER)
_TOKEN_TO_EFFORTS: Mapping[str, tuple[ReasoningEffort, ...]] = {
    "effort": ("low", "medium", "high"),
    "thinking": ("low", "medium", "high"),
    "reasoning": ("low", "medium", "high"),
    "none": ("none",),
    "minimal": ("minimal",),
    "minimal_effort": ("minimal",),
    "low": ("low",),
    "low_effort": ("low",),
    "medium": ("medium",),
    "medium_effort": ("medium",),
    "high": ("high",),
    "high_effort": ("high",),
    "xhigh": ("xhigh",),
    "xhigh_effort": ("xhigh",),
    "max": ("max",),
    "max_effort": ("max",),
    "ultra": ("ultra",),
    "ultra_effort": ("ultra",),
}

_CONTEXT_SUFFIX_RE = re.compile(r"\[(\d+(?:\.\d+)?)([kKmM])\]$")
_WHITESPACE_RE = re.compile(r"\s")


@dataclass(frozen=True, slots=True)
class ParsedModelSpec:
    """规范化解析后的 Claude 模型规格。"""

    base_id: str
    emitted_id: str
    context_window: int | None


@dataclass(slots=True)
class CapabilityOverlay:
    """从配置或环境变量解析的模型能力增量覆写。"""

    effort_levels: tuple[ReasoningEffort, ...] | None = None
    context_window: int | None = None
    fast: bool | None = None
    ultracode: bool | None = None
    supports_vision: bool | None = None
    display_name: str | None = None
    routing_group: str | None = None


@dataclass(slots=True)
class ModelDraft:
    """去重合并过程中的模型草稿条目。"""

    base_id: str
    emitted_id: str
    context_window: int | None = None
    fast_hint: bool = False


def clean_non_empty_str(raw: object) -> str | None:
    """清洗字符串并在非空时返回去空白结果。"""
    if not isinstance(raw, str):
        return None
    stripped = raw.strip()
    return stripped if stripped else None


def parse_model_spec(raw: str, *, strip_effort_tag: bool = False) -> ParsedModelSpec | None:
    """解析模型 ID、可选 `:effort` 标签与 `[1m]`/`[200k]` 上下文窗口后缀。"""
    cleaned = raw.strip()
    if not cleaned or _WHITESPACE_RE.search(cleaned):
        return None

    context_window: int | None = None
    ctx_suffix = ""
    without_ctx = cleaned
    match = _CONTEXT_SUFFIX_RE.search(cleaned)
    if match is not None:
        unit = match.group(2).lower()
        multiplier = 1_000_000 if unit == "m" else 1_000
        parsed_ctx = int(float(match.group(1)) * multiplier)
        if parsed_ctx > 0:
            context_window = parsed_ctx
        ctx_suffix = cleaned[match.start() :]
        without_ctx = cleaned[: match.start()].strip()

    if not without_ctx:
        return None

    base_id = without_ctx
    emitted_id = cleaned
    if ":" in without_ctx:
        head, tail = without_ctx.rsplit(":", 1)
        if head and tail.lower() in _EFFORT_SET:
            base_id = head
            if strip_effort_tag:
                emitted_id = f"{head}{ctx_suffix}"

    return ParsedModelSpec(base_id=base_id, emitted_id=emitted_id, context_window=context_window)


def _ordered_efforts(efforts: set[ReasoningEffort]) -> tuple[ReasoningEffort, ...]:
    return tuple(level for level in _EFFORT_ORDER if level in efforts)


def _parse_capability_tokens(tokens: Sequence[str]) -> CapabilityOverlay:
    overlay = CapabilityOverlay()
    efforts: set[ReasoningEffort] = set()
    for raw_tok in tokens:
        tok = raw_tok.strip().lower()
        if not tok:
            continue
        mapped_efforts = _TOKEN_TO_EFFORTS.get(tok)
        if mapped_efforts is not None:
            efforts.update(mapped_efforts)
        elif tok in {"fast", "fast_mode"}:
            overlay.fast = True
        elif tok in {"ultracode", "ultrathink"}:
            overlay.ultracode = True
        elif tok in {"vision", "image", "images"}:
            overlay.supports_vision = True
        elif tok in {"no_vision", "text_only"}:
            overlay.supports_vision = False
        elif tok in {"1m", "context_1m", "1m_context"}:
            overlay.context_window = 1_000_000

    if efforts:
        overlay.effort_levels = _ordered_efforts(efforts)
    return overlay


def _extract_positive_int(mapping: Mapping[str, object], *keys: str) -> int | None:
    for key in keys:
        val = mapping.get(key)
        if isinstance(val, int) and not isinstance(val, bool) and val > 0:
            return val
    return None


def _extract_bool(mapping: Mapping[str, object], *keys: str) -> bool | None:
    for key in keys:
        val = mapping.get(key)
        if isinstance(val, bool):
            return val
    return None


def _extract_efforts_from_mapping(mapping: Mapping[str, object]) -> tuple[ReasoningEffort, ...] | None:
    for key in ("effort_levels", "effortLevels", "efforts"):
        raw = mapping.get(key)
        if not isinstance(raw, list):
            continue
        parsed = _collect_valid_efforts(cast(list[object], raw))
        if parsed:
            return _ordered_efforts(parsed)
    if _extract_bool(mapping, "thinking", "reasoning") is True:
        return ("low", "medium", "high")
    return None


def _collect_valid_efforts(raw_list: Sequence[object]) -> set[ReasoningEffort]:
    parsed: set[ReasoningEffort] = set()
    for item in raw_list:
        if isinstance(item, str) and item.lower() in _EFFORT_SET:
            parsed.add(cast(ReasoningEffort, item.lower()))
    return parsed


def _parse_capability_mapping(mapping: Mapping[str, object]) -> CapabilityOverlay:
    return CapabilityOverlay(
        effort_levels=_extract_efforts_from_mapping(mapping),
        context_window=_extract_positive_int(mapping, "context_window", "contextWindow"),
        fast=_extract_bool(mapping, "fast", "fast_mode", "fastMode"),
        ultracode=_extract_bool(mapping, "ultracode", "ultrathink"),
        supports_vision=_extract_bool(mapping, "supports_vision", "supportsVision", "vision"),
        display_name=clean_non_empty_str(mapping.get("display_name") or mapping.get("displayName")),
        routing_group=clean_non_empty_str(mapping.get("routing_group") or mapping.get("routingGroup")),
    )


def _parse_capabilities_dict(raw_dict: Mapping[str, object]) -> dict[str, CapabilityOverlay]:
    parsed: dict[str, CapabilityOverlay] = {}
    for raw_key, raw_val in raw_dict.items():
        spec = parse_model_spec(str(raw_key), strip_effort_tag=True)
        if spec is None:
            continue
        overlay = _parse_single_capability_value(raw_val)
        if overlay is None:
            continue
        if spec.context_window is not None and overlay.context_window is None:
            overlay.context_window = spec.context_window
        parsed[spec.base_id] = overlay
    return parsed


def _parse_single_capability_value(raw_val: object) -> CapabilityOverlay | None:
    if isinstance(raw_val, Mapping):
        return _parse_capability_mapping(cast(Mapping[str, object], raw_val))
    if isinstance(raw_val, list):
        tokens = [item for item in cast(list[object], raw_val) if isinstance(item, str)]
        return _parse_capability_tokens(tokens)
    if isinstance(raw_val, str):
        return _parse_capability_tokens(raw_val.split(","))
    return None


def _parse_capabilities_dsl(raw_text: str) -> dict[str, CapabilityOverlay]:
    parsed: dict[str, CapabilityOverlay] = {}
    for segment in raw_text.split(";"):
        entry = segment.strip()
        if not entry:
            continue
        left, sep, right = entry.partition("=")
        if not sep:
            log.debug("harness.claude.malformed_capability_segment")
            continue
        spec = parse_model_spec(left, strip_effort_tag=True)
        if spec is None:
            continue
        overlay = _parse_capability_tokens(right.split(","))
        if spec.context_window is not None and overlay.context_window is None:
            overlay.context_window = spec.context_window
        parsed[spec.base_id] = overlay
    return parsed


def parse_capabilities(raw: object) -> dict[str, CapabilityOverlay]:
    """解析 `CLAUDE_CODE_MODEL_CAPABILITIES`（支持 dict、JSON 字符串或分号分隔 DSL）。"""
    if raw is None:
        return {}
    if isinstance(raw, Mapping):
        return _parse_capabilities_dict(cast(Mapping[str, object], raw))
    if not isinstance(raw, str):
        log.warning("harness.claude.unsupported_capabilities_type", raw_type=type(raw).__name__)
        return {}
    stripped = raw.strip()
    if not stripped:
        return {}
    if stripped[0] in "{[":
        return _parse_json_capabilities(stripped)
    return _parse_capabilities_dsl(stripped)


def _parse_json_capabilities(stripped: str) -> dict[str, CapabilityOverlay]:
    try:
        decoded: object = json.loads(stripped)
    except json.JSONDecodeError:
        log.warning("harness.claude.malformed_capabilities_json")
        return {}
    if not isinstance(decoded, Mapping):
        log.warning("harness.claude.non_object_capabilities_json")
        return {}
    return _parse_capabilities_dict(cast(Mapping[str, object], decoded))


def merge_overlay(base: CapabilityOverlay, override: CapabilityOverlay) -> CapabilityOverlay:
    """合并基础能力与更高优先级覆盖项。"""
    return CapabilityOverlay(
        effort_levels=override.effort_levels if override.effort_levels is not None else base.effort_levels,
        context_window=override.context_window if override.context_window is not None else base.context_window,
        fast=override.fast if override.fast is not None else base.fast,
        ultracode=override.ultracode if override.ultracode is not None else base.ultracode,
        supports_vision=override.supports_vision if override.supports_vision is not None else base.supports_vision,
        display_name=override.display_name if override.display_name is not None else base.display_name,
        routing_group=override.routing_group if override.routing_group is not None else base.routing_group,
    )


def register_candidate(
    drafts: dict[str, ModelDraft],
    raw_model: str,
    *,
    strip_effort_tag: bool,
    fast_hint: bool = False,
) -> None:
    """按 base_id 去重登记候选模型草稿。"""
    spec = parse_model_spec(raw_model, strip_effort_tag=strip_effort_tag)
    if spec is None:
        return
    existing = drafts.get(spec.base_id)
    if existing is None:
        drafts[spec.base_id] = ModelDraft(
            base_id=spec.base_id,
            emitted_id=spec.emitted_id,
            context_window=spec.context_window,
            fast_hint=fast_hint,
        )
        return
    if existing.context_window is None and spec.context_window is not None:
        existing.context_window = spec.context_window
    if fast_hint:
        existing.fast_hint = True


def _infer_routing_group(base_id: str) -> str:
    if "/" in base_id:
        prefix = base_id.split("/", 1)[0].strip()
        if prefix:
            return prefix
    lower = base_id.lower()
    if "opus" in lower:
        return "Opus"
    if "sonnet" in lower:
        return "Sonnet"
    if "haiku" in lower:
        return "Haiku"
    if "fable" in lower:
        return "Fable"
    return "Claude"


def _format_display_name(emitted_id: str, base_id: str) -> str:
    if "/" in base_id:
        provider, model_part = base_id.split("/", 1)
        return f"{model_part} ({provider})"
    return emitted_id


def build_schema(
    draft: ModelDraft,
    overlay: CapabilityOverlay | None,
    *,
    known_defaults: Mapping[str, ModelCapabilitySchema],
    default_context_window: int,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> ModelCapabilitySchema:
    """将模型草稿、能力覆写与内置默认知识合并为最终 `ModelCapabilitySchema`。"""
    known = known_defaults.get(draft.base_id)
    ov = overlay or CapabilityOverlay()
    lower = draft.base_id.lower()

    effort_levels = ov.effort_levels if ov.effort_levels is not None else (known.effort_levels if known else ())
    context_window = (
        ov.context_window
        or draft.context_window
        or (known.context_window if known is not None else default_context_window)
    )
    inferred_fast = draft.fast_hint or any(tok in lower for tok in ("haiku", "flash", "mini"))
    default_fast = known.fast if known is not None else inferred_fast
    fast = ov.fast if ov.fast is not None else default_fast
    default_ultracode = known.ultracode if known is not None else ("max" in effort_levels and "opus" in lower)
    ultracode = ov.ultracode if ov.ultracode is not None else default_ultracode
    supports_vision = (
        ov.supports_vision if ov.supports_vision is not None else (known.supports_vision if known is not None else True)
    )
    display_name = ov.display_name or (
        known.display_name if known is not None else _format_display_name(draft.emitted_id, draft.base_id)
    )
    routing_group = ov.routing_group or (
        known.routing_group if known is not None else _infer_routing_group(draft.base_id)
    )
    pricing = known.pricing_per_mtok_usd if known is not None else None

    return ModelCapabilitySchema(
        model_id=draft.emitted_id,
        display_name=display_name,
        routing_group=routing_group,
        context_window=context_window,
        available=True,
        effort_levels=effort_levels,
        fast=fast,
        ultracode=ultracode,
        supports_vision=supports_vision,
        pricing_per_mtok_usd=pricing,
        provider_commands=provider_commands,
    )


__all__ = [
    "CapabilityOverlay",
    "ModelDraft",
    "ParsedModelSpec",
    "build_schema",
    "clean_non_empty_str",
    "merge_overlay",
    "parse_capabilities",
    "parse_model_spec",
    "register_candidate",
]
