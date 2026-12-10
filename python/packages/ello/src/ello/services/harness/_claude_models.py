# pyright: strict
"""Claude Code 本机模型白名单探测辅助模块。

安全红线：
- 仅从 `~/.claude/settings.json`（或测试注入的 `settings_probe_path`）与白名单环境变量读取非敏感模型配置；
- 严禁读取、解析、缓存、日志打印或返回任何密钥、令牌、认证辅助命令或私有网关地址字段。
"""

from __future__ import annotations

import asyncio
import json
import os
from collections.abc import Mapping
from dataclasses import dataclass, field
from pathlib import Path
from typing import cast

from ello.core.logging import log

from ._claude_capabilities import (
    CapabilityOverlay,
    ModelDraft,
    build_schema,
    clean_non_empty_str,
    merge_overlay,
    parse_capabilities,
    parse_model_spec,
    register_candidate,
)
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


def _empty_str_map() -> dict[str, str]:
    return {}


@dataclass(frozen=True, slots=True)
class _PickerOption:
    model: str
    label: str | None = None


@dataclass(frozen=True, slots=True)
class _WhitelistedSettings:
    model: str | None = None
    available_models: tuple[str, ...] = ()
    picker_options: tuple[_PickerOption, ...] = ()
    env_models: Mapping[str, str] = field(default_factory=_empty_str_map)
    top_capabilities: object = None
    raw_capabilities: object = None


def _extract_str_list(raw: object) -> tuple[str, ...]:
    if not isinstance(raw, list):
        return ()
    result: list[str] = []
    for item in cast(list[object], raw):
        cleaned = clean_non_empty_str(item)
        if cleaned is not None:
            result.append(cleaned)
    return tuple(result)


def _parse_picker_option(item: object) -> _PickerOption | None:
    if isinstance(item, str):
        cleaned = clean_non_empty_str(item)
        return _PickerOption(model=cleaned) if cleaned is not None else None
    if not isinstance(item, Mapping):
        return None
    entry = cast(Mapping[str, object], item)
    model = clean_non_empty_str(entry.get("model")) or clean_non_empty_str(entry.get("id"))
    if model is None:
        return None
    label = (
        clean_non_empty_str(entry.get("label"))
        or clean_non_empty_str(entry.get("displayName"))
        or clean_non_empty_str(entry.get("display_name"))
    )
    return _PickerOption(model=model, label=label)


def _extract_picker_options(raw_picker: object) -> tuple[_PickerOption, ...]:
    """仅从 `modelPicker.options` 提取白名单字段（`model`/`id` 与可选 `label`），绝不读取描述或凭据。"""
    if not isinstance(raw_picker, Mapping):
        return ()
    raw_options = cast(Mapping[str, object], raw_picker).get("options")
    if not isinstance(raw_options, list):
        return ()
    options: list[_PickerOption] = []
    for item in cast(list[object], raw_options):
        parsed = _parse_picker_option(item)
        if parsed is not None:
            options.append(parsed)
    return tuple(options)


def _extract_whitelisted_env(raw_env: object) -> tuple[dict[str, str], object]:
    if not isinstance(raw_env, Mapping):
        return {}, None
    env_map = cast(Mapping[str, object], raw_env)
    env_models: dict[str, str] = {}
    for key in (_PRIMARY_ENV_MODEL_KEY, *_TIER_ENV_MODEL_KEYS):
        val = clean_non_empty_str(env_map.get(key))
        if val is not None:
            env_models[key] = val
    return env_models, env_map.get(_CAPABILITIES_ENV_KEY)


def _read_whitelisted_settings_sync(path: Path) -> _WhitelistedSettings:
    """只读提取 `settings.json` 白名单非敏感字段，绝不访问或记录任何凭据键。"""
    if not path.is_file():
        log.debug(
            "Claude settings.json 不存在，跳过本地模型探测",
            event_name="harness_claude_settings_missing",
            path=str(path),
        )
        return _WhitelistedSettings()
    try:
        raw_obj: object = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        log.warning(
            "读取 Claude settings.json 失败，将回退至内置模型列表",
            event_name="harness_claude_settings_read_failed",
            path=str(path),
            error_type=type(exc).__name__,
        )
        return _WhitelistedSettings()
    if not isinstance(raw_obj, Mapping):
        log.warning(
            "Claude settings.json 根节点非 JSON 对象", event_name="harness_claude_settings_non_object", path=str(path)
        )
        return _WhitelistedSettings()

    data = cast(Mapping[str, object], raw_obj)
    model = clean_non_empty_str(data.get("model"))
    available_models = _extract_str_list(data.get("availableModels"))
    picker_options = _extract_picker_options(data.get("modelPicker"))
    env_models, raw_capabilities = _extract_whitelisted_env(data.get("env"))
    return _WhitelistedSettings(
        model=model,
        available_models=available_models,
        picker_options=picker_options,
        env_models=env_models,
        top_capabilities=data.get("modelCapabilities"),
        raw_capabilities=raw_capabilities,
    )


def _collect_process_env(environ: Mapping[str, str] | None) -> tuple[dict[str, str], object]:
    source = os.environ if environ is None else environ
    env_models: dict[str, str] = {}
    for key in (_PRIMARY_ENV_MODEL_KEY, *_TIER_ENV_MODEL_KEYS):
        val = clean_non_empty_str(source.get(key))
        if val is not None:
            env_models[key] = val
    return env_models, source.get(_CAPABILITIES_ENV_KEY)


def _merge_capability_layers(*raw_layers: object) -> dict[str, CapabilityOverlay]:
    merged: dict[str, CapabilityOverlay] = {}
    for raw_layer in raw_layers:
        for base_id, overlay in parse_capabilities(raw_layer).items():
            prev = merged.get(base_id)
            merged[base_id] = merge_overlay(prev, overlay) if prev is not None else overlay
    return merged


def _collect_picker_labels(picker_options: tuple[_PickerOption, ...]) -> dict[str, str]:
    labels: dict[str, str] = {}
    for opt in picker_options:
        if opt.label is None:
            continue
        spec = parse_model_spec(opt.model, strip_effort_tag=False)
        if spec is not None and spec.base_id not in labels:
            labels[spec.base_id] = opt.label
    return labels


def _collect_drafts(
    *,
    settings: _WhitelistedSettings,
    proc_env_models: Mapping[str, str],
    caps_by_base: Mapping[str, CapabilityOverlay],
) -> dict[str, ModelDraft]:
    drafts: dict[str, ModelDraft] = {}

    # 1. 最高优先级：进程 ANTHROPIC_MODEL > settings.model > settings.env.ANTHROPIC_MODEL
    primary_candidates = (
        proc_env_models.get(_PRIMARY_ENV_MODEL_KEY),
        settings.model,
        settings.env_models.get(_PRIMARY_ENV_MODEL_KEY),
    )
    for candidate in primary_candidates:
        if candidate is not None:
            register_candidate(drafts, candidate, strip_effort_tag=False)

    # 2. settings.availableModels
    for candidate in settings.available_models:
        register_candidate(drafts, candidate, strip_effort_tag=False)

    # 3. settings.modelPicker.options
    for opt in settings.picker_options:
        register_candidate(drafts, opt.model, strip_effort_tag=False)

    # 4. 进程环境变量与 settings.env 的分层默认模型（进程环境优先）
    for env_source in (proc_env_models, settings.env_models):
        _register_tier_models(drafts, env_source)

    # 5. 顶层 modelCapabilities 与 CLAUDE_CODE_MODEL_CAPABILITIES 声明的全部模型
    for base_id in caps_by_base:
        register_candidate(drafts, base_id, strip_effort_tag=True)

    return drafts


def _register_tier_models(drafts: dict[str, ModelDraft], env_source: Mapping[str, str]) -> None:
    for key in _TIER_ENV_MODEL_KEYS:
        val = env_source.get(key)
        if val is not None:
            register_candidate(drafts, val, strip_effort_tag=True, fast_hint=key in _FAST_TIER_ENV_KEYS)


def _overlay_with_picker_label(
    overlay: CapabilityOverlay | None,
    picker_label: str | None,
) -> CapabilityOverlay | None:
    if picker_label is None:
        return overlay
    base = CapabilityOverlay(display_name=picker_label)
    return merge_overlay(base, overlay) if overlay is not None else base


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

    caps_by_base = _merge_capability_layers(
        settings.top_capabilities,
        settings.raw_capabilities,
        proc_raw_caps,
    )
    picker_labels = _collect_picker_labels(settings.picker_options)

    drafts = _collect_drafts(settings=settings, proc_env_models=proc_env_models, caps_by_base=caps_by_base)
    if not drafts:
        return fallback_models

    known_defaults = {model.model_id: model for model in fallback_models}
    return tuple(
        build_schema(
            draft,
            _overlay_with_picker_label(caps_by_base.get(draft.base_id), picker_labels.get(draft.base_id)),
            known_defaults=known_defaults,
            default_context_window=default_context_window,
            provider_commands=provider_commands,
        )
        for draft in drafts.values()
    )


__all__ = ["probe_claude_models"]
