# pyright: strict
"""Claude Code 本机模型白名单探测与能力映射辅助模块。

安全红线：
- 仅从 `~/.claude/settings.json`（或测试注入的 `settings_probe_path`）与白名单环境变量读取非敏感模型配置；
- 严禁读取、解析、缓存、日志打印或返回任何密钥、令牌、认证辅助命令或私有网关地址字段。
"""

from __future__ import annotations

import asyncio
import json
import os
import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import cast

from loguru import logger

from ello_agent.models.profile import ReasoningEffort

from .base import ModelCapabilitySchema, SlashCommandSpec

_CAPABILITIES_ENV_KEY = "CLAUDE_CODE_MODEL_CAPABILITIES"
_PRIMARY_ENV_MODEL_KEY = "ANTHROPIC_MODEL"
_TIER_ENV_MODEL_KEYS: tuple[str, ...] = (
    "ANTHROPIC_DEFAULT_OPUS_MODEL",
    "ANTHROPIC_DEFAULT_SONNET_MODEL",
    "ANTHROPIC_DEFAULT_HAIKU_MODEL",
    "ANTHROPIC_DEFAULT_FABLE_MODEL",
    "ANTHROPIC_SMALL_FAST_MODEL",
)
_FAST_TIER_ENV_KEYS: frozenset[str] = frozenset({"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_SMALL_FAST_MODEL"})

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


def _empty_str_map() -> dict[str, str]:
    return {}


@dataclass(frozen=True, slots=True)
class _WhitelistedSettings:
    model: str | None = None
    available_models: tuple[str, ...] = ()
    env_models: Mapping[str, str] = field(default_factory=_empty_str_map)
    raw_capabilities: object = None


@dataclass(frozen=True, slots=True)
class _ParsedSpec:
    base_id: str
    emitted_id: str
    context_window: int | None


@dataclass(slots=True)
class _CapabilityOverlay:
    effort_levels: tuple[ReasoningEffort, ...] | None = None
    context_window: int | None = None
    fast: bool | None = None
    ultracode: bool | None = None
    supports_vision: bool | None = None
    display_name: str | None = None
    routing_group: str | None = None


@dataclass(slots=True)
class _ModelDraft:
    base_id: str
    emitted_id: str
    context_window: int | None = None
    fast_hint: bool = False


def _clean_non_empty_str(raw: object) -> str | None:
    if not isinstance(raw, str):
        return None
    stripped = raw.strip()
    return stripped if stripped else None


def _read_whitelisted_settings_sync(path: Path) -> _WhitelistedSettings:
    """只读提取 `settings.json` 白名单非敏感字段，绝不访问或记录任何凭据键。"""
    if not path.is_file():
        logger.debug("Claude settings file not found at path={}", path)
        return _WhitelistedSettings()
    try:
        raw_obj: object = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        logger.warning("Failed to read Claude settings path={}: {}", path, type(exc).__name__)
        return _WhitelistedSettings()
    if not isinstance(raw_obj, Mapping):
        logger.warning("Ignoring non-object Claude settings path={}", path)
        return _WhitelistedSettings()

    data = cast(Mapping[str, object], raw_obj)
    model = _clean_non_empty_str(data.get("model"))
    available_models = _extract_str_list(data.get("availableModels"))
    env_models, raw_capabilities = _extract_whitelisted_env(data.get("env"))
    return _WhitelistedSettings(
        model=model,
        available_models=available_models,
        env_models=env_models,
        raw_capabilities=raw_capabilities,
    )


def _extract_str_list(raw: object) -> tuple[str, ...]:
    if not isinstance(raw, list):
        return ()
    items = cast(list[object], raw)
    result: list[str] = []
    for item in items:
        cleaned = _clean_non_empty_str(item)
        if cleaned is not None:
            result.append(cleaned)
    return tuple(result)


def _extract_whitelisted_env(raw_env: object) -> tuple[dict[str, str], object]:
    if not isinstance(raw_env, Mapping):
        return {}, None
    env_map = cast(Mapping[str, object], raw_env)
    env_models: dict[str, str] = {}
    for key in (_PRIMARY_ENV_MODEL_KEY, *_TIER_ENV_MODEL_KEYS):
        val = _clean_non_empty_str(env_map.get(key))
        if val is not None:
            env_models[key] = val
    return env_models, env_map.get(_CAPABILITIES_ENV_KEY)


def _parse_model_spec(raw: str, *, strip_effort_tag: bool = False) -> _ParsedSpec | None:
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

    return _ParsedSpec(base_id=base_id, emitted_id=emitted_id, context_window=context_window)


def _ordered_efforts(efforts: set[ReasoningEffort]) -> tuple[ReasoningEffort, ...]:
    return tuple(level for level in _EFFORT_ORDER if level in efforts)


def _parse_capability_tokens(tokens: Sequence[str]) -> _CapabilityOverlay:
    overlay = _CapabilityOverlay()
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
        if isinstance(raw, list):
            raw_list = cast(list[object], raw)
            parsed: set[ReasoningEffort] = set()
            for item in raw_list:
                if isinstance(item, str) and item.lower() in _EFFORT_SET:
                    parsed.add(cast(ReasoningEffort, item.lower()))
            if parsed:
                return _ordered_efforts(parsed)
    if _extract_bool(mapping, "thinking", "reasoning") is True:
        return ("low", "medium", "high")
    return None


def _parse_capability_mapping(mapping: Mapping[str, object]) -> _CapabilityOverlay:
    return _CapabilityOverlay(
        effort_levels=_extract_efforts_from_mapping(mapping),
        context_window=_extract_positive_int(mapping, "context_window", "contextWindow"),
        fast=_extract_bool(mapping, "fast", "fast_mode", "fastMode"),
        ultracode=_extract_bool(mapping, "ultracode", "ultrathink"),
        supports_vision=_extract_bool(mapping, "supports_vision", "supportsVision", "vision"),
        display_name=_clean_non_empty_str(mapping.get("display_name") or mapping.get("displayName")),
        routing_group=_clean_non_empty_str(mapping.get("routing_group") or mapping.get("routingGroup")),
    )


def _parse_capabilities_dict(raw_dict: Mapping[str, object]) -> dict[str, _CapabilityOverlay]:
    parsed: dict[str, _CapabilityOverlay] = {}
    for raw_key, raw_val in raw_dict.items():
        spec = _parse_model_spec(str(raw_key), strip_effort_tag=True)
        if spec is None:
            continue
        if isinstance(raw_val, Mapping):
            overlay = _parse_capability_mapping(cast(Mapping[str, object], raw_val))
        elif isinstance(raw_val, list):
            tokens = [item for item in cast(list[object], raw_val) if isinstance(item, str)]
            overlay = _parse_capability_tokens(tokens)
        elif isinstance(raw_val, str):
            overlay = _parse_capability_tokens(raw_val.split(","))
        else:
            continue
        if spec.context_window is not None and overlay.context_window is None:
            overlay.context_window = spec.context_window
        parsed[spec.base_id] = overlay
    return parsed


def _parse_capabilities_dsl(raw_text: str) -> dict[str, _CapabilityOverlay]:
    parsed: dict[str, _CapabilityOverlay] = {}
    for segment in raw_text.split(";"):
        entry = segment.strip()
        if not entry:
            continue
        left, sep, right = entry.partition("=")
        if not sep:
            logger.debug("Skipping malformed Claude capability segment (missing '=')")
            continue
        spec = _parse_model_spec(left, strip_effort_tag=True)
        if spec is None:
            continue
        overlay = _parse_capability_tokens(right.split(","))
        if spec.context_window is not None and overlay.context_window is None:
            overlay.context_window = spec.context_window
        parsed[spec.base_id] = overlay
    return parsed


def _parse_capabilities(raw: object) -> dict[str, _CapabilityOverlay]:
    if raw is None:
        return {}
    if isinstance(raw, Mapping):
        return _parse_capabilities_dict(cast(Mapping[str, object], raw))
    if not isinstance(raw, str):
        logger.warning("Ignoring unsupported CLAUDE_CODE_MODEL_CAPABILITIES type={}", type(raw).__name__)
        return {}
    stripped = raw.strip()
    if not stripped:
        return {}
    if stripped[0] in "{[":
        try:
            decoded: object = json.loads(stripped)
        except json.JSONDecodeError:
            logger.warning("Ignoring malformed JSON in CLAUDE_CODE_MODEL_CAPABILITIES")
            return {}
        if not isinstance(decoded, Mapping):
            logger.warning("Ignoring non-object JSON in CLAUDE_CODE_MODEL_CAPABILITIES")
            return {}
        return _parse_capabilities_dict(cast(Mapping[str, object], decoded))
    return _parse_capabilities_dsl(stripped)


def _merge_overlay(base: _CapabilityOverlay, override: _CapabilityOverlay) -> _CapabilityOverlay:
    return _CapabilityOverlay(
        effort_levels=override.effort_levels if override.effort_levels is not None else base.effort_levels,
        context_window=override.context_window if override.context_window is not None else base.context_window,
        fast=override.fast if override.fast is not None else base.fast,
        ultracode=override.ultracode if override.ultracode is not None else base.ultracode,
        supports_vision=override.supports_vision if override.supports_vision is not None else base.supports_vision,
        display_name=override.display_name if override.display_name is not None else base.display_name,
        routing_group=override.routing_group if override.routing_group is not None else base.routing_group,
    )


def _register_candidate(
    drafts: dict[str, _ModelDraft],
    raw_model: str,
    *,
    strip_effort_tag: bool,
    fast_hint: bool = False,
) -> None:
    spec = _parse_model_spec(raw_model, strip_effort_tag=strip_effort_tag)
    if spec is None:
        return
    existing = drafts.get(spec.base_id)
    if existing is None:
        drafts[spec.base_id] = _ModelDraft(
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


def _build_schema(
    draft: _ModelDraft,
    overlay: _CapabilityOverlay | None,
    *,
    known_defaults: Mapping[str, ModelCapabilitySchema],
    default_context_window: int,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> ModelCapabilitySchema:
    known = known_defaults.get(draft.base_id)
    ov = overlay or _CapabilityOverlay()
    lower = draft.base_id.lower()

    effort_levels = ov.effort_levels if ov.effort_levels is not None else (known.effort_levels if known else ())
    context_window = (
        ov.context_window
        or draft.context_window
        or (known.context_window if known is not None else default_context_window)
    )
    fast = (
        ov.fast
        if ov.fast is not None
        else (
            known.fast
            if known is not None
            else (draft.fast_hint or any(tok in lower for tok in ("haiku", "flash", "mini")))
        )
    )
    ultracode = (
        ov.ultracode
        if ov.ultracode is not None
        else (known.ultracode if known is not None else ("max" in effort_levels and "opus" in lower))
    )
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


def _collect_process_env(environ: Mapping[str, str] | None) -> tuple[dict[str, str], object]:
    source = os.environ if environ is None else environ
    env_models: dict[str, str] = {}
    for key in (_PRIMARY_ENV_MODEL_KEY, *_TIER_ENV_MODEL_KEYS):
        val = _clean_non_empty_str(source.get(key))
        if val is not None:
            env_models[key] = val
    return env_models, source.get(_CAPABILITIES_ENV_KEY)


def _collect_drafts(
    *,
    settings: _WhitelistedSettings,
    proc_env_models: Mapping[str, str],
    caps_by_base: Mapping[str, _CapabilityOverlay],
) -> dict[str, _ModelDraft]:
    drafts: dict[str, _ModelDraft] = {}

    # 1. 最高优先级：进程 ANTHROPIC_MODEL > settings.model > settings.env.ANTHROPIC_MODEL
    primary_candidates = (
        proc_env_models.get(_PRIMARY_ENV_MODEL_KEY),
        settings.model,
        settings.env_models.get(_PRIMARY_ENV_MODEL_KEY),
    )
    for candidate in primary_candidates:
        if candidate is not None:
            _register_candidate(drafts, candidate, strip_effort_tag=False)

    # 2. settings.availableModels
    for candidate in settings.available_models:
        _register_candidate(drafts, candidate, strip_effort_tag=False)

    # 3. 进程环境变量与 settings.env 的分层默认模型（进程环境优先）
    for env_source in (proc_env_models, settings.env_models):
        for key in _TIER_ENV_MODEL_KEYS:
            val = env_source.get(key)
            if val is not None:
                _register_candidate(drafts, val, strip_effort_tag=True, fast_hint=key in _FAST_TIER_ENV_KEYS)

    # 4. CLAUDE_CODE_MODEL_CAPABILITIES 声明的全部模型
    for base_id in caps_by_base:
        _register_candidate(drafts, base_id, strip_effort_tag=True)

    return drafts


async def probe_claude_models(
    *,
    settings_path: Path,
    environ: Mapping[str, str] | None,
    fallback_models: tuple[ModelCapabilitySchema, ...],
    default_context_window: int,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> tuple[ModelCapabilitySchema, ...]:
    """异步探测本机 Claude Code 白名单模型配置并映射为 `ModelCapabilitySchema` 列表。"""
    settings = await asyncio.to_thread(_read_whitelisted_settings_sync, settings_path)
    proc_env_models, proc_raw_caps = _collect_process_env(environ)

    caps_by_base = _parse_capabilities(settings.raw_capabilities)
    for base_id, proc_overlay in _parse_capabilities(proc_raw_caps).items():
        prev = caps_by_base.get(base_id)
        caps_by_base[base_id] = _merge_overlay(prev, proc_overlay) if prev is not None else proc_overlay

    drafts = _collect_drafts(settings=settings, proc_env_models=proc_env_models, caps_by_base=caps_by_base)
    if not drafts:
        return fallback_models

    known_defaults = {model.model_id: model for model in fallback_models}
    return tuple(
        _build_schema(
            draft,
            caps_by_base.get(draft.base_id),
            known_defaults=known_defaults,
            default_context_window=default_context_window,
            provider_commands=provider_commands,
        )
        for draft in drafts.values()
    )


__all__ = ["probe_claude_models"]
