# pyright: strict
"""全引擎统一「Bot 身份与协作上下文包」构造器。

为四大执行 Harness（`native` / `claude` / `codex` / `agy`）统一组装：
1. `SOUL.md` 身份人设正文；
2. `MEMORY.md` 长期记忆索引；
3. 当前 Bot 绑定的项目名称与所有关联 Worktree 的真实磁盘路径（单主 Worktree 时自动直达 `cwd`）；
4. 当前 Bot 已启用的 `allowed_skills`（解析 `BUILTIN_SKILLS_ROOT` 等技能目录，提供路径与操作说明）；
5. 同环境可协作的其他活跃 Bot 名称与角色通讯录。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import shutil
import subprocess
import sys
from collections.abc import Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import cast

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import BotRow, ProjectRow, WorktreeRow
from ello.services.bots import BotProjectRepository, BotRepository, BotToolsConfig
from ello.services.harness.skills import SkillDescriptor, SkillProbeService
from ello.services.memory import MemoryCoordinator
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository

_MAX_MEMORY_INDEX_CHARS = 6_000
_MAX_SINGLE_SKILL_INLINE_CHARS = 4_000
_MAX_TOTAL_SKILLS_INLINE_CHARS = 12_000
_KNOWN_SKILL_SOURCE_PREFIXES: frozenset[str] = frozenset({"builtin", "project", "personal", "bot", "plugin"})


@dataclass(frozen=True, slots=True)
class BoundProjectSummary:
    """Bot 绑定的单个项目及其 Worktree 磁盘路径摘要。"""

    project_id: str
    project_name: str
    root_path: str
    worktrees: tuple[WorktreeRow, ...]


@dataclass(frozen=True, slots=True)
class BotExecutionContextPack:
    """全引擎统一注入的 Bot 身份、工作区与协作上下文包。"""

    system_prompt: str
    effective_cwd: Path
    roots: tuple[Path, ...]
    allowed_skills: tuple[str, ...]
    project_id: str | None
    tools_config: BotToolsConfig = field(default_factory=BotToolsConfig)
    skill_mount_root: Path | None = None


def _normalize_skill_entry(raw: str) -> str:
    trimmed = raw.strip()
    if ":" in trimmed:
        prefix, rest = trimmed.split(":", 1)
        if prefix.strip().lower() in _KNOWN_SKILL_SOURCE_PREFIXES and rest.strip():
            return rest.strip()
    return trimmed


def parse_allowed_skills(raw_json: str | None) -> tuple[str, ...]:
    """安全解析 `bot.allowed_skills_json` 为去重有序的纯技能名元组（兼容剥离 `builtin:` 等历史前缀）。"""
    if not raw_json:
        return ()
    try:
        loaded: object = json.loads(raw_json)
    except ValueError:
        return ()
    if not isinstance(loaded, list):
        return ()
    names = [
        _normalize_skill_entry(item)
        for item in cast(list[object], loaded)
        if isinstance(item, str) and _normalize_skill_entry(item)
    ]
    return tuple(dict.fromkeys(names))


def parse_bot_tools_config(raw_json: str | None) -> BotToolsConfig:
    """安全解析 `bot.tools_config_json` 为强类型 `BotToolsConfig`（缺省或损坏时回退安全默认值）。"""
    if not raw_json:
        return BotToolsConfig()
    try:
        loaded: object = json.loads(raw_json)
        if isinstance(loaded, dict):
            return BotToolsConfig.model_validate(loaded)
    except Exception:  # noqa: BLE001
        return BotToolsConfig()
    return BotToolsConfig()


_WINERROR_PRIVILEGE_NOT_HELD = 1314
_CREATE_NO_WINDOW: int = int(getattr(subprocess, "CREATE_NO_WINDOW", 0x08000000))


def _is_link_or_junction(path: Path) -> bool:
    """判断路径是否为符号链接或 Windows NTFS 目录联接（Junction）。"""
    return path.is_symlink() or (sys.platform == "win32" and path.is_junction())


def _remove_skill_mount_entry(existing: Path) -> None:
    """安全移除旧技能挂载项：软链/Junction 仅摘除链接本身，绝不跟随删除源技能目录。"""
    if existing.is_symlink() or existing.is_file():
        existing.unlink(missing_ok=True)
    elif sys.platform == "win32" and existing.is_junction():
        with contextlib.suppress(OSError):
            os.rmdir(existing)
    elif existing.is_dir():
        shutil.rmtree(existing, ignore_errors=True)


def _mount_skill_directory(target_dir: Path, link_path: Path) -> None:
    """将源技能目录挂载到 `link_path`（POSIX 软链；Windows 无特权时自动回退 NTFS Junction 或目录复制）。"""
    try:
        os.symlink(target_dir, link_path, target_is_directory=True)
    except OSError as exc:
        if sys.platform != "win32" or getattr(exc, "winerror", None) != _WINERROR_PRIVILEGE_NOT_HELD:
            raise
    else:
        return
    comspec = os.environ.get("COMSPEC", "cmd.exe")
    res = subprocess.run(  # noqa: S603 — 仅在 Windows 缺少软链特权时调用内置 cmd mklink /J 挂载本机技能目录
        [comspec, "/d", "/c", "mklink", "/J", str(link_path), str(target_dir)],
        capture_output=True,
        text=True,
        check=False,
        creationflags=_CREATE_NO_WINDOW,
    )
    if res.returncode != 0:
        shutil.copytree(target_dir, link_path)


def _sync_single_skill_mount_dir(mount_dir: Path, desired_targets: dict[str, Path]) -> None:
    mount_dir.mkdir(parents=True, exist_ok=True)
    for existing in list(mount_dir.iterdir()):
        target_dir = desired_targets.get(existing.name)
        if target_dir is not None and _is_link_or_junction(existing):
            with contextlib.suppress(OSError):
                if existing.resolve() == target_dir:
                    continue
        _remove_skill_mount_entry(existing)
    for skill_name, target_dir in desired_targets.items():
        link_path = mount_dir / skill_name
        if not link_path.exists() and not _is_link_or_junction(link_path):
            _mount_skill_directory(target_dir, link_path)


def reconcile_bot_skill_mount_sync(
    skill_mount_root: Path,
    skills: Sequence[SkillDescriptor],
) -> tuple[SkillDescriptor, ...]:
    """幂等对账单 Bot 专属 `skill_mount/{skills,.agents/skills,.claude/skills}` 软链并清理取消勾选的残留项。"""
    desired_targets = {
        item.name: source_dir
        for item in skills
        if ((source_dir := Path(item.path).resolve().parent) / "SKILL.md").is_file()
    }
    for sub_rel in ("skills", ".agents/skills", ".claude/skills"):
        _sync_single_skill_mount_dir(skill_mount_root / sub_rel, desired_targets)

    agents_skills_dir = skill_mount_root / ".agents" / "skills"
    return tuple(
        item.model_copy(update={"path": str(mounted_file)})
        if item.name in desired_targets and (mounted_file := agents_skills_dir / item.name / "SKILL.md").is_file()
        else item
        for item in skills
    )


def _read_text_file_sync(path: Path, *, max_chars: int) -> str:
    """同步读取 UTF-8 文本并按字符上限截断（供 `asyncio.to_thread` 调用）。"""
    if not path.is_file():
        return ""
    try:
        content = path.read_text(encoding="utf-8").strip()
    except OSError:
        return ""
    if len(content) <= max_chars:
        return content
    return content[:max_chars].rstrip() + "\n… [truncated]"


def _select_home_default_cwd(
    *,
    requested_cwd: Path,
    default_bot_workspace: Path,
    explicit_worktree_id: str | None,
    bound_projects: Sequence[BoundProjectSummary],
) -> tuple[Path, str | None]:
    """当 Home Session 未显式指定 worktree 且 Bot 仅绑定 1 个主项目时，直达该主 Worktree 路径。"""
    if explicit_worktree_id is not None or requested_cwd != default_bot_workspace:
        return requested_cwd, None
    if len(bound_projects) != 1:
        return requested_cwd, None

    only_project = bound_projects[0]
    primary_wt = next((wt for wt in only_project.worktrees if wt.is_primary), None)
    chosen_wt = primary_wt or (only_project.worktrees[0] if len(only_project.worktrees) == 1 else None)
    candidate_raw = chosen_wt.path if chosen_wt is not None else only_project.root_path
    if not candidate_raw:
        return requested_cwd, only_project.project_id
    candidate = Path(candidate_raw).resolve()
    if candidate.is_dir():
        return candidate, only_project.project_id
    return requested_cwd, only_project.project_id


class BotContextPackBuilder:
    """集中构造对四大 Harness 100% 生效的 Bot 身份、Skills、Worktree 与团队上下文包。"""

    def __init__(
        self,
        *,
        home: Path,
        memory_coordinator: MemoryCoordinator,
        bots: BotRepository,
        bot_projects: BotProjectRepository,
        projects: ProjectRepository,
        worktrees: WorktreeRepository,
        skill_probe_service: SkillProbeService | None = None,
    ) -> None:
        self._home = home
        self._memory = memory_coordinator
        self._bots = bots
        self._bot_projects = bot_projects
        self._projects = projects
        self._worktrees = worktrees
        self._skill_probe = skill_probe_service or SkillProbeService(
            personal_roots=(home / "skills",),
            include_builtin=True,
        )

    async def build(
        self,
        *,
        bot_id: str,
        bot: BotRow | None,
        run_id: str,
        requested_cwd: str,
        explicit_worktree_id: str | None,
    ) -> BotExecutionContextPack:
        """收集 SOUL/MEMORY/Skills/Worktree/团队名录并构造统一上下文包。"""
        cwd_path = await asyncio.to_thread(lambda: Path(requested_cwd).resolve())
        bot_root = await asyncio.to_thread(lambda: (self._home / "bots" / bot_id).resolve())
        default_workspace = await asyncio.to_thread(lambda: (bot_root / "workspace").resolve())
        skill_mount_root = await asyncio.to_thread(lambda: (bot_root / "skill_mount").resolve())
        tools_config = parse_bot_tools_config(bot.tools_config_json if bot is not None else None)

        bound_projects = await self._load_bound_projects(bot_id)
        effective_cwd, inferred_project_id = await asyncio.to_thread(
            _select_home_default_cwd,
            requested_cwd=cwd_path,
            default_bot_workspace=default_workspace,
            explicit_worktree_id=explicit_worktree_id,
            bound_projects=bound_projects,
        )
        await asyncio.to_thread(effective_cwd.mkdir, parents=True, exist_ok=True)

        raw_allowed_skills = parse_allowed_skills(bot.allowed_skills_json if bot is not None else None)
        allowed_skills = (
            tuple(name for name in raw_allowed_skills if name != "ello-browser")
            if not tools_config.browser
            else raw_allowed_skills
        )
        discovered_skills = await self._resolve_enabled_skills(
            bot_root=bot_root,
            effective_cwd=effective_cwd,
            allowed_skills=allowed_skills,
        )
        resolved_skills = await asyncio.to_thread(
            reconcile_bot_skill_mount_sync,
            skill_mount_root,
            discovered_skills,
        )

        roots, resolved_project_id = await self._collect_roots(
            effective_cwd=effective_cwd,
            bot_root=bot_root,
            skill_mount_root=skill_mount_root,
            explicit_worktree_id=explicit_worktree_id,
            inferred_project_id=inferred_project_id,
            bound_projects=bound_projects,
        )

        soul_prompt = await self._read_soul(bot_id, run_id=run_id)
        memory_index = await self._read_memory_index(bot_id, bot_root=bot_root)
        peers = await self._load_peer_bots(current_bot_id=bot_id)

        system_prompt = await self._render_system_prompt(
            bot=bot,
            bot_id=bot_id,
            soul_prompt=soul_prompt,
            memory_index=memory_index,
            effective_cwd=effective_cwd,
            bound_projects=bound_projects,
            skills=resolved_skills,
            peers=peers,
        )
        return BotExecutionContextPack(
            system_prompt=system_prompt,
            effective_cwd=effective_cwd,
            roots=roots,
            allowed_skills=allowed_skills,
            project_id=resolved_project_id,
            tools_config=tools_config,
            skill_mount_root=skill_mount_root,
        )

    async def _load_bound_projects(self, bot_id: str) -> list[BoundProjectSummary]:
        grants = await self._bot_projects.list_projects_for_bot(bot_id)
        summaries: list[BoundProjectSummary] = []
        for grant in grants:
            project: ProjectRow | None = await self._projects.get(grant.project_id)
            if project is None or project.archived_at is not None:
                continue
            wts = await self._worktrees.list_by_project(project.id, limit=50)
            summaries.append(
                BoundProjectSummary(
                    project_id=project.id,
                    project_name=project.name,
                    root_path=project.root_path,
                    worktrees=tuple(wts),
                )
            )
        return summaries

    async def _collect_roots(
        self,
        *,
        effective_cwd: Path,
        bot_root: Path,
        skill_mount_root: Path,
        explicit_worktree_id: str | None,
        inferred_project_id: str | None,
        bound_projects: Sequence[BoundProjectSummary],
    ) -> tuple[tuple[Path, ...], str | None]:
        roots: list[Path] = [effective_cwd, bot_root, skill_mount_root]
        project_id: str | None = inferred_project_id

        if explicit_worktree_id is not None:
            wt = await self._worktrees.get(explicit_worktree_id)
            if wt is not None:
                project_id = wt.project_id
                proj_mem = await asyncio.to_thread((self._home / "projects" / project_id / "memory").resolve)
                roots.append(proj_mem)

        for proj in bound_projects:
            proj_mem = await asyncio.to_thread((self._home / "projects" / proj.project_id / "memory").resolve)
            roots.append(proj_mem)
            for wt in proj.worktrees:
                if wt.path:
                    wt_path = await asyncio.to_thread(Path(wt.path).resolve)
                    if await asyncio.to_thread(wt_path.is_dir):
                        roots.append(wt_path)

        return tuple(dict.fromkeys(roots)), project_id

    async def _read_soul(self, bot_id: str, *, run_id: str) -> str:
        try:
            soul_doc = await self._memory.read_soul(bot_id)
            return soul_doc.content.strip()
        except (ResourceNotFoundError, FileNotFoundError):
            return ""
        except Exception as exc:  # noqa: BLE001  # SOUL 读取异常降级为空提示词并告警
            log.warning(
                "读取 Bot SOUL.md 失败，已降级为空提示词",
                event_name="harness_soul_read_failed",
                bot_id=bot_id,
                run_id=run_id,
                error=str(exc),
            )
            return ""

    async def _read_memory_index(self, bot_id: str, *, bot_root: Path) -> str:
        candidates = (bot_root / "MEMORY.md", bot_root / "memory" / "MEMORY.md")
        for candidate in candidates:
            content = await asyncio.to_thread(_read_text_file_sync, candidate, max_chars=_MAX_MEMORY_INDEX_CHARS)
            if content:
                return content
        return ""

    async def _resolve_enabled_skills(
        self,
        *,
        bot_root: Path,
        effective_cwd: Path,
        allowed_skills: tuple[str, ...],
    ) -> tuple[SkillDescriptor, ...]:
        if not allowed_skills:
            return ()
        probe_res = await self._skill_probe.scan(
            project_root=effective_cwd,
            bot_root=bot_root,
        )
        by_name = {item.name: item for item in probe_res.items}
        matched: list[SkillDescriptor] = []
        for skill_name in allowed_skills:
            descriptor = by_name.get(skill_name)
            if descriptor is not None:
                matched.append(descriptor)
        return tuple(matched)

    async def _load_peer_bots(self, *, current_bot_id: str) -> list[BotRow]:
        all_bots = await self._bots.list(include_archived=False, include_paused=False, limit=100)
        return [row for row in all_bots if row.id != current_bot_id and row.enabled]

    async def _render_system_prompt(
        self,
        *,
        bot: BotRow | None,
        bot_id: str,
        soul_prompt: str,
        memory_index: str,
        effective_cwd: Path,
        bound_projects: Sequence[BoundProjectSummary],
        skills: Sequence[SkillDescriptor],
        peers: Sequence[BotRow],
    ) -> str:
        sections: list[str] = []
        identity_header = self._render_identity_section(bot=bot, bot_id=bot_id, soul_prompt=soul_prompt)
        if identity_header:
            sections.append(identity_header)

        workspace_section = self._render_workspace_section(effective_cwd=effective_cwd, bound_projects=bound_projects)
        if workspace_section:
            sections.append(workspace_section)

        if memory_index:
            sections.append(f"## Memory Index (MEMORY.md)\n\n{memory_index}")

        skills_section = await self._render_skills_section(skills)
        if skills_section:
            sections.append(skills_section)

        peers_section = self._render_peers_section(peers)
        if peers_section:
            sections.append(peers_section)

        return "\n\n".join(sections).strip()

    def _render_identity_section(self, *, bot: BotRow | None, bot_id: str, soul_prompt: str) -> str:
        lines: list[str] = ["## Bot Identity"]
        if bot is not None:
            role_suffix = f" — {bot.role}" if bot.role else ""
            lines.append(f"- Name: {bot.name}{role_suffix} (id=`{bot.id}`)")
        else:
            lines.append(f"- Bot ID: `{bot_id}`")
        if soul_prompt:
            lines.append("")
            lines.append("### SOUL.md")
            lines.append(soul_prompt)
        return "\n".join(lines)

    def _render_workspace_section(
        self,
        *,
        effective_cwd: Path,
        bound_projects: Sequence[BoundProjectSummary],
    ) -> str:
        lines: list[str] = [
            "## Workspace & Bound Projects",
            f"- Current working directory (`cwd`): `{effective_cwd}`",
        ]
        if not bound_projects:
            return "\n".join(lines)
        lines.append("- Bound projects and worktrees:")
        for proj in bound_projects:
            lines.append(f"  - Project `{proj.project_name}` (id=`{proj.project_id}`, root=`{proj.root_path}`)")
            for wt in proj.worktrees:
                primary_tag = " [primary]" if wt.is_primary else ""
                branch_tag = f" branch=`{wt.branch}`" if wt.branch else ""
                lines.append(f"    - Worktree `{wt.id}`{primary_tag}:{branch_tag} path=`{wt.path}`")
        return "\n".join(lines)

    async def _render_skills_section(self, skills: Sequence[SkillDescriptor]) -> str:
        if not skills:
            return ""
        lines: list[str] = ["## Enabled Skills"]
        remaining_budget = _MAX_TOTAL_SKILLS_INLINE_CHARS
        for skill in skills:
            lines.append(f"- `{skill.name}` ({skill.source}): {skill.summary} (`{skill.path}`)")
            if skill.source == "builtin" and remaining_budget > 0:
                limit = min(_MAX_SINGLE_SKILL_INLINE_CHARS, remaining_budget)
                raw_doc = await asyncio.to_thread(_read_text_file_sync, Path(skill.path), max_chars=limit)
                if raw_doc:
                    remaining_budget -= len(raw_doc)
                    lines.append("")
                    lines.append(f"### Skill: {skill.name}")
                    lines.append(raw_doc)
        return "\n".join(lines)

    def _render_peers_section(self, peers: Sequence[BotRow]) -> str:
        lines: list[str] = [
            "## Collaborating Bots (Team Directory)",
            (
                'You can delegate tasks via `ello swarm spawn --to "<Bot Name>" --work-item "<item_id>"`, '
                "create delegated child items via "
                '`ello items create --parent "<parent_id>" --owner "<Bot Name>" --title "<title>" --json`, '
                'message teammates via `ello mail send --to "<Bot Name>"`, '
                "or propose a new specialist bot for user confirmation via "
                '`ello bot create --offer --name "<Bot Name>" --role "<Role>" --json`.'
            ),
        ]
        for peer in peers:
            role_text = f" — {peer.role}" if peer.role else ""
            lines.append(f"- {peer.name} (id=`{peer.id}`, harness=`{peer.default_harness_id}`){role_text}")
        return "\n".join(lines)


__all__ = [
    "BotContextPackBuilder",
    "BotExecutionContextPack",
    "BoundProjectSummary",
    "parse_allowed_skills",
    "parse_bot_tools_config",
    "reconcile_bot_skill_mount_sync",
]
