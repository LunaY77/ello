# pyright: strict
"""NativeHarness 模型目录探测：将 `config.toml` 档案或 `models.json` 清单映射为 `ModelCapabilitySchema`。"""

from __future__ import annotations

import asyncio
from pathlib import Path
from typing import cast, get_args

from ello.core.logging import log
from ello_agent.models import CatalogResolver, FileModelResolver, ModelResolver
from ello_agent.models.file_resolver import FileModel, ModelFile
from ello_agent.models.profile import ModelProfile, ReasoningEffort

from .base import ModelCapabilitySchema, SlashCommandSpec

DEFAULT_NATIVE_CONTEXT_WINDOW = 128_000
_EFFORT_ORDER: tuple[ReasoningEffort, ...] = ("none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra")
_VALID_EFFORTS: frozenset[str] = frozenset(get_args(ReasoningEffort))


def _infer_routing_group(model_name: str) -> str:
    if "/" in model_name:
        prefix = model_name.split("/", 1)[0].strip()
        if prefix:
            return prefix
    return "Native"


def _format_profile_display_name(profile_name: str, api_model: str) -> str:
    if api_model == profile_name:
        return profile_name
    return f"{profile_name} ({api_model})"


def _effort_levels_for_profile(profile: ModelProfile) -> tuple[ReasoningEffort, ...]:
    effort = profile.reasoning_effort
    if effort is None or effort == "none":
        return ()
    levels: set[ReasoningEffort] = {"low", "medium", "high", effort}
    return tuple(item for item in _EFFORT_ORDER if item in levels)


def _schema_from_profile(
    profile_name: str,
    profile: ModelProfile,
    *,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> ModelCapabilitySchema:
    return ModelCapabilitySchema(
        model_id=profile_name,
        display_name=_format_profile_display_name(profile_name, profile.api_model),
        routing_group=_infer_routing_group(profile.api_model),
        context_window=profile.context_window or DEFAULT_NATIVE_CONTEXT_WINDOW,
        available=True,
        effort_levels=_effort_levels_for_profile(profile),
        fast=any(tok in profile.api_model.lower() for tok in ("flash", "mini", "haiku", "fast")),
        ultracode=False,
        supports_vision=profile.image_input,
        provider_commands=provider_commands,
    )


def _discover_from_catalog(
    resolver: CatalogResolver,
    *,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> tuple[ModelCapabilitySchema, ...]:
    profiles = resolver.profiles
    if not profiles:
        return ()

    ordered_names: list[str] = []
    seen: set[str] = set()
    for role_key in ("primary", "auxiliary"):
        target = resolver.roles.get(role_key)
        if target and target in profiles and target not in seen:
            ordered_names.append(target)
            seen.add(target)
    for name in profiles:
        if name not in seen:
            ordered_names.append(name)
            seen.add(name)

    return tuple(
        _schema_from_profile(name, profiles[name], provider_commands=provider_commands) for name in ordered_names
    )


def _read_model_file_sync(path: Path) -> ModelFile | None:
    if not path.is_file():
        log.debug(
            "Native models.json 不存在，跳过文件模型探测",
            event_name="harness_native_models_file_missing",
            path=str(path),
        )
        return None
    try:
        raw = path.read_bytes()
        return ModelFile.model_validate_json(raw)
    except (OSError, ValueError) as exc:
        log.warning(
            "读取 Native models.json 失败，返回空模型列表",
            event_name="harness_native_models_file_read_failed",
            path=str(path),
            error_type=type(exc).__name__,
        )
        return None


def _schema_from_file_model(
    model: FileModel,
    *,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> ModelCapabilitySchema:
    efforts: tuple[ReasoningEffort, ...] = tuple(
        cast(ReasoningEffort, item) for item in model.efforts if item in _VALID_EFFORTS
    )
    return ModelCapabilitySchema(
        model_id=model.id,
        display_name=model.name or model.id,
        routing_group=_infer_routing_group(model.id),
        context_window=model.context if model.context > 0 else DEFAULT_NATIVE_CONTEXT_WINDOW,
        available=True,
        effort_levels=efforts,
        fast=any(tok in model.id.lower() for tok in ("flash", "mini", "haiku", "fast")),
        ultracode=False,
        supports_vision=model.images,
        provider_commands=provider_commands,
    )


async def _discover_from_file(
    path: Path,
    *,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> tuple[ModelCapabilitySchema, ...]:
    data = await asyncio.to_thread(_read_model_file_sync, path)
    if data is None or not data.models:
        return ()

    by_id: dict[str, FileModel] = {}
    for entry in data.models:
        by_id.setdefault(entry.id, entry)

    ordered: list[FileModel] = []
    seen: set[str] = set()
    if data.default in by_id:
        ordered.append(by_id[data.default])
        seen.add(data.default)
    for entry in data.models:
        if entry.id not in seen:
            ordered.append(entry)
            seen.add(entry.id)

    return tuple(_schema_from_file_model(entry, provider_commands=provider_commands) for entry in ordered)


def _extract_model_file_path(resolver: ModelResolver) -> Path | None:
    if isinstance(resolver, FileModelResolver):
        return resolver.path
    candidate = getattr(resolver, "path", None)
    return candidate if isinstance(candidate, Path) else None


async def discover_native_models(
    resolver: ModelResolver,
    *,
    provider_commands: tuple[SlashCommandSpec, ...],
) -> tuple[ModelCapabilitySchema, ...]:
    """从 `CatalogResolver`（`config.toml`）或文件解析器（`models.json`）动态探测 Native 模型目录。"""
    if isinstance(resolver, CatalogResolver):
        return _discover_from_catalog(resolver, provider_commands=provider_commands)
    file_path = _extract_model_file_path(resolver)
    if file_path is not None:
        return await _discover_from_file(file_path, provider_commands=provider_commands)
    return ()


__all__ = [
    "DEFAULT_NATIVE_CONTEXT_WINDOW",
    "discover_native_models",
]
