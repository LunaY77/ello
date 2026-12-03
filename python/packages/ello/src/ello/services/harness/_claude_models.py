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
class _WhitelistedSettings:
    model: str | None = None
    available_models: tuple[str, ...] = ()
    env_models: Mapping[str, str] = field(default_factory=_empty_str_map)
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
        log.debug("harness.claude.settings_missing", path=str(path))
        return _WhitelistedSettings()
    try:
        raw_obj: object = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        log.warning("harness.claude.settings_read_failed", path=str(path), error_type=type(exc).__name__)
        return _WhitelistedSettings()
    if not isinstance(raw_obj, Mapping):
        log.warning("harness.claude.settings_non_object", path=str(path))
        return _WhitelistedSettings()

    data = cast(Mapping[str, object], raw_obj)
    model = clean_non_empty_str(data.get("model"))
    available_models = _extract_str_list(data.get("availableModels"))
    env_models, raw_capabilities = _extract_whitelisted_env(data.get("env"))
    return _WhitelistedSettings(
        model=model,
        available_models=available_models,
        env_models=env_models,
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

    # 3. 进程环境变量与 settings.env 的分层默认模型（进程环境优先）
    for env_source in (proc_env_models, settings.env_models):
        _register_tier_models(drafts, env_source)

    # 4. CLAUDE_CODE_MODEL_CAPABILITIES 声明的全部模型
    for base_id in caps_by_base:
        register_candidate(drafts, base_id, strip_effort_tag=True)

    return drafts


def _register_tier_models(drafts: dict[str, ModelDraft], env_source: Mapping[str, str]) -> None:
    for key in _TIER_ENV_MODEL_KEYS:
        val = env_source.get(key)
        if val is not None:
            register_candidate(drafts, val, strip_effort_tag=True, fast_hint=key in _FAST_TIER_ENV_KEYS)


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

    caps_by_base = parse_capabilities(settings.raw_capabilities)
    for base_id, proc_overlay in parse_capabilities(proc_raw_caps).items():
        prev = caps_by_base.get(base_id)
        caps_by_base[base_id] = merge_overlay(prev, proc_overlay) if prev is not None else proc_overlay

    drafts = _collect_drafts(settings=settings, proc_env_models=proc_env_models, caps_by_base=caps_by_base)
    if not drafts:
        return fallback_models

    known_defaults = {model.model_id: model for model in fallback_models}
    return tuple(
        build_schema(
            draft,
            caps_by_base.get(draft.base_id),
            known_defaults=known_defaults,
            default_context_window=default_context_window,
            provider_commands=provider_commands,
        )
        for draft in drafts.values()
    )


__all__ = ["probe_claude_models"]
