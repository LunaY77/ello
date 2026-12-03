# pyright: strict
"""SkillProbeService：动态扫描 Project / Personal / Bot / Plugin / Builtin 五类技能目录。

保留完整多行描述与 `/skill:<name>` 斜杠镜像，全部磁盘 IO 经 `asyncio.to_thread` 异步执行，
单个异常技能进入 `problems[]` 不中断列表。
"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.skills_builtin import BUILTIN_SKILLS_ROOT
from ello_agent.frontmatter import split_frontmatter
from ello_agent.skills.loader import MAX_SKILL_BYTES, SKILL_FILE, valid_skill_name

from .base import HarnessId

type SkillSource = Literal["project", "personal", "bot", "plugin", "builtin"]

# 合并同名技能的优先级（高优先级覆盖低优先级）：project > bot > personal > plugin > builtin
_SOURCE_PRIORITY: Mapping[SkillSource, int] = {
    "builtin": 0,
    "plugin": 1,
    "personal": 2,
    "bot": 3,
    "project": 4,
}


class SkillDescriptor(BaseModel):
    """对外下发的单个技能描述对象（支撑悬浮说明卡与 `/skill:<name>` 镜像）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str = Field(min_length=1)
    name: str = Field(min_length=1)
    description: str = Field(min_length=1)
    summary: str = Field(min_length=1)
    source: SkillSource
    slash_command: str = Field(min_length=1)
    path: str = Field(min_length=1)
    model_invocable: bool = True
    harness_ids: tuple[HarnessId, ...] = ("native", "claude", "codex", "agy")


class SkillScanProblem(BaseModel):
    """扫描期间遇到的无效 SKILL.md 诊断信息（非致命，便于用户修复）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str
    source: SkillSource
    message: str


class SkillProbeResult(BaseModel):
    """`SkillProbeService.scan()` 的完整聚合结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[SkillDescriptor, ...] = ()
    problems: tuple[SkillScanProblem, ...] = ()
    roots_scanned: tuple[str, ...] = ()


@dataclass(frozen=True)
class SkillRootSpec:
    """待扫描的单个技能根目录声明（含来源标签与适用的 Harness 范围）。"""

    path: Path
    source: SkillSource
    harness_ids: tuple[HarnessId, ...] = ("native", "claude", "codex", "agy")


def _extract_body_snippet(body: str) -> str:
    body_lines: list[str] = []
    for raw_line in body.splitlines():
        stripped = raw_line.strip()
        if not stripped:
            if body_lines:
                break
            continue
        if stripped.startswith("#"):
            continue
        body_lines.append(stripped)
        if len(body_lines) >= 3:
            break
    return "\n".join(body_lines)


def _extract_multiline_description(fields: Mapping[str, object], body: str) -> str:
    """保留 frontmatter 中的多行 `description`；若存在多段细节则保留换行供悬浮卡展示。"""
    raw_desc = fields.get("description")
    if not isinstance(raw_desc, str) or not raw_desc.strip():
        raise ValueError("missing or empty 'description' field")
    lines = [line.rstrip() for line in raw_desc.strip().splitlines()]
    normalized = "\n".join(lines).strip()

    extra_detail = fields.get("details")
    if isinstance(extra_detail, str) and extra_detail.strip():
        return f"{normalized}\n\n{extra_detail.strip()}"

    if "\n" not in normalized and body.strip():
        snippet = _extract_body_snippet(body)
        if snippet and snippet != normalized:
            return f"{normalized}\n{snippet}"
    return normalized


def _validate_skill_document(text: str, dir_name: str) -> tuple[str, str, bool]:
    fields, body = split_frontmatter(text)
    raw_name = fields.get("name")
    if not isinstance(raw_name, str) or not raw_name.strip():
        raise ValueError("missing required field 'name'")
    name = raw_name.strip()
    if name != dir_name:
        raise ValueError(f"name {name!r} does not match directory {dir_name!r}")
    if not valid_skill_name(name):
        raise ValueError(f"invalid skill name {name!r}")
    disabled = fields.get("disable-model-invocation", False)
    if not isinstance(disabled, bool):
        raise TypeError("disable-model-invocation must be boolean")
    description = _extract_multiline_description(fields, body)
    if not body.strip():
        raise ValueError("body is empty")
    return name, description, not disabled


def _first_line_summary(description: str) -> str:
    for line in description.splitlines():
        stripped = line.strip()
        if stripped:
            return stripped
    return description.strip()


def _parse_skill_file(
    skill_path: Path,
    root_spec: SkillRootSpec,
) -> SkillDescriptor | SkillScanProblem:
    try:
        stat = skill_path.stat()
        if stat.st_size > MAX_SKILL_BYTES:
            return SkillScanProblem(
                path=str(skill_path),
                source=root_spec.source,
                message="SKILL.md exceeds 64 KiB",
            )
        text = skill_path.read_text(encoding="utf-8")
    except OSError as exc:
        return SkillScanProblem(path=str(skill_path), source=root_spec.source, message=str(exc))

    try:
        name, description, model_invocable = _validate_skill_document(text, skill_path.parent.name)
    except (ValueError, TypeError) as exc:
        return SkillScanProblem(path=str(skill_path), source=root_spec.source, message=str(exc))

    resolved_str = str(skill_path.resolve())
    return SkillDescriptor(
        id=f"{root_spec.source}:{name}",
        name=name,
        description=description,
        summary=_first_line_summary(description),
        source=root_spec.source,
        slash_command=f"/skill:{name}",
        path=resolved_str,
        model_invocable=model_invocable,
        harness_ids=root_spec.harness_ids,
    )


def _scan_root_sync(root_spec: SkillRootSpec) -> tuple[list[SkillDescriptor], list[SkillScanProblem]]:
    root = root_spec.path
    if not root.exists() or not root.is_dir():
        return [], []
    descriptors: list[SkillDescriptor] = []
    problems: list[SkillScanProblem] = []
    try:
        entries = sorted(root.iterdir(), key=lambda p: p.name)
    except OSError as exc:
        return [], [SkillScanProblem(path=str(root), source=root_spec.source, message=str(exc))]

    for child in entries:
        if child.name.startswith(".") or not child.is_dir():
            continue
        skill_file = child / SKILL_FILE
        if not skill_file.is_file():
            continue
        parsed = _parse_skill_file(skill_file, root_spec)
        if isinstance(parsed, SkillDescriptor):
            descriptors.append(parsed)
        else:
            problems.append(parsed)
    return descriptors, problems


def _build_default_roots(
    *,
    project_roots: Sequence[Path] = (),
    personal_roots: Sequence[Path] = (),
    bot_roots: Sequence[Path] = (),
    plugin_roots: Sequence[Path] = (),
    builtin_roots: Sequence[Path] = (),
) -> tuple[SkillRootSpec, ...]:
    return (
        *(SkillRootSpec(path=path, source="builtin") for path in builtin_roots),
        *(SkillRootSpec(path=path, source="plugin") for path in plugin_roots),
        *(SkillRootSpec(path=path, source="personal") for path in personal_roots),
        *(SkillRootSpec(path=path, source="bot") for path in bot_roots),
        *(SkillRootSpec(path=path, source="project") for path in project_roots),
    )


class SkillProbeService:
    """动态发现并合并 `Project / Personal / Bot / Plugin / Builtin` 五类技能的服务。"""

    def __init__(
        self,
        *,
        project_roots: Sequence[Path] = (),
        personal_roots: Sequence[Path] | None = None,
        bot_roots: Sequence[Path] = (),
        plugin_roots: Sequence[Path] = (),
        builtin_roots: Sequence[Path] | None = None,
        include_builtin: bool = True,
        extra_roots: Sequence[SkillRootSpec] = (),
    ) -> None:
        if personal_roots is None:
            home = Path.home()
            resolved_personal: tuple[Path, ...] = (
                home / ".ello" / "skills",
                home / ".agents" / "skills",
                home / ".gemini" / "config" / "skills",
            )
        else:
            resolved_personal = tuple(personal_roots)
        if include_builtin:
            resolved_builtin: tuple[Path, ...] = (
                (BUILTIN_SKILLS_ROOT,) if builtin_roots is None else tuple(builtin_roots)
            )
        else:
            resolved_builtin = ()
        self._base_roots: tuple[SkillRootSpec, ...] = (
            *_build_default_roots(
                project_roots=project_roots,
                personal_roots=resolved_personal,
                bot_roots=bot_roots,
                plugin_roots=plugin_roots,
                builtin_roots=resolved_builtin,
            ),
            *extra_roots,
        )

    def _effective_roots(
        self,
        *,
        harness_id: HarnessId | None = None,
        project_root: Path | None = None,
        bot_root: Path | None = None,
        source_filter: SkillSource | None = None,
    ) -> tuple[SkillRootSpec, ...]:
        roots = list(self._base_roots)
        if bot_root is not None:
            roots.append(SkillRootSpec(path=bot_root / "skills", source="bot"))
            roots.append(SkillRootSpec(path=bot_root, source="bot"))
        if project_root is not None:
            roots.append(SkillRootSpec(path=project_root / ".ello" / "skills", source="project"))
            roots.append(SkillRootSpec(path=project_root / ".agents" / "skills", source="project"))

        deduped: list[SkillRootSpec] = []
        seen: set[tuple[str, SkillSource]] = set()
        for spec in roots:
            if harness_id is not None and harness_id not in spec.harness_ids:
                continue
            if source_filter is not None and spec.source != source_filter:
                continue
            key = (str(spec.path.expanduser()), spec.source)
            if key in seen:
                continue
            seen.add(key)
            deduped.append(SkillRootSpec(path=spec.path.expanduser(), source=spec.source, harness_ids=spec.harness_ids))
        return tuple(deduped)

    async def scan(
        self,
        *,
        harness_id: HarnessId | None = None,
        project_root: Path | None = None,
        bot_root: Path | None = None,
        source: SkillSource | None = None,
        allowed_skills: Sequence[str] | None = None,
        query: str | None = None,
    ) -> SkillProbeResult:
        """异步扫描全部适用技能根目录，按优先级去重并支持名称/描述模糊筛选。"""
        roots = self._effective_roots(
            harness_id=harness_id,
            project_root=project_root,
            bot_root=bot_root,
            source_filter=source,
        )
        allowed = frozenset(allowed_skills) if allowed_skills is not None else None
        if allowed is not None and not allowed:
            return SkillProbeResult(items=(), problems=(), roots_scanned=tuple(str(r.path) for r in roots))

        scan_outputs = await asyncio.gather(*(asyncio.to_thread(_scan_root_sync, spec) for spec in roots))
        merged, problems = _merge_scan_outputs(scan_outputs, allowed=allowed)
        items = _filter_skill_items(sorted(merged.values(), key=lambda item: item.name), query=query)
        problems.sort(key=lambda prob: prob.path)
        return SkillProbeResult(
            items=tuple(items),
            problems=tuple(problems),
            roots_scanned=tuple(str(r.path) for r in roots),
        )


def _merge_scan_outputs(
    scan_outputs: Sequence[tuple[list[SkillDescriptor], list[SkillScanProblem]]],
    *,
    allowed: frozenset[str] | None,
) -> tuple[dict[str, SkillDescriptor], list[SkillScanProblem]]:
    merged: dict[str, SkillDescriptor] = {}
    problems: list[SkillScanProblem] = []
    for descriptors, root_problems in scan_outputs:
        problems.extend(root_problems)
        for desc in descriptors:
            if allowed is not None and desc.name not in allowed:
                continue
            existing = merged.get(desc.name)
            if existing is None or _SOURCE_PRIORITY[desc.source] >= _SOURCE_PRIORITY[existing.source]:
                merged[desc.name] = desc
    return merged, problems


def _filter_skill_items(items: list[SkillDescriptor], *, query: str | None) -> list[SkillDescriptor]:
    if not query or not query.strip():
        return items
    needle = query.strip().lower()
    return [
        item
        for item in items
        if needle in item.name.lower() or needle in item.description.lower() or needle in item.slash_command.lower()
    ]


__all__ = [
    "SkillDescriptor",
    "SkillProbeResult",
    "SkillProbeService",
    "SkillRootSpec",
    "SkillScanProblem",
    "SkillSource",
]
