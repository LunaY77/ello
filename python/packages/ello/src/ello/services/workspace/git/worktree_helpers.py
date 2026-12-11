# pyright: strict
"""Worktree 磁盘路径分配、目标仓库解析、洁净检查与 `git worktree add` 执行辅助原语。"""

from __future__ import annotations

import asyncio
import os
from collections.abc import Sequence
from pathlib import Path

from ello.models.workspace import ProjectRow
from ello.services.workspace.errors import (
    InvalidWorkspacePathError,
    NotAGitRepositoryError,
    WorktreeDirtyError,
)
from ello.services.workspace.git.models import (
    decode_json_list_str,
    json_str_list,
    slugify_segment,
)
from ello.services.workspace.git.runner import GitCommandRunner


def resolve_create_targets(project: ProjectRow, repo_rel_paths: Sequence[str] | None) -> list[str]:
    """解析待创建 Worktree 的仓库相对路径列表。"""
    if repo_rel_paths:
        seen: list[str] = []
        for raw in repo_rel_paths:
            norm = raw.strip().replace("\\", "/").strip("/")
            if norm not in seen:
                seen.append(norm)
        return seen
    if project.is_git_repo:
        return [""]
    nested = decode_json_list_str(project.nested_repos_json)
    if len(nested) == 1:
        return [nested[0]]
    if not nested:
        raise NotAGitRepositoryError(
            "Project has no Git repositories to create a worktree from.",
            details={"project_id": project.id},
        )
    raise InvalidWorkspacePathError(
        "Multi-repo project requires explicit repo_rel_paths.",
        details={"project_id": project.id, "available_repos": json_str_list(nested)},
    )


async def allocate_worktree_path(
    project: ProjectRow,
    repo_rel_path: str,
    branch: str,
    *,
    worktrees_base_dir: Path | None,
    retired_names: frozenset[str] = frozenset(),
) -> str:
    """为新 Worktree 分配不冲突且永久避让已删 basename 的磁盘目录路径。"""
    base_root = (
        worktrees_base_dir if worktrees_base_dir is not None else Path(project.root_path).parent / ".ello-worktrees"
    )
    branch_slug = slugify_segment(branch)
    repo_slug = slugify_segment(repo_rel_path) if repo_rel_path else "root"
    parent_dir = base_root / project.id
    await asyncio.to_thread(parent_dir.mkdir, parents=True, exist_ok=True)
    candidate = parent_dir / f"{branch_slug}-{repo_slug}"
    suffix = 1
    while candidate.name in retired_names or await asyncio.to_thread(os.path.lexists, str(candidate)):
        suffix += 1
        candidate = parent_dir / f"{branch_slug}-{repo_slug}-{suffix}"
    return str(candidate)


async def resolve_start_point(
    ctx: GitCommandRunner,
    repo_dir: str,
    *,
    base_branch: str | None,
    start_from_remote: bool,
) -> str | None:
    """解析新 Worktree 分支起点（支持 `origin/<base_branch>` 优先）。"""
    if base_branch is None:
        return None
    if start_from_remote and not base_branch.startswith("origin/"):
        remote_ref = f"origin/{base_branch}"
        check = await ctx.run_git(repo_dir, ["rev-parse", "--verify", remote_ref], check=False)
        if check.returncode == 0:
            return remote_ref
    return base_branch


async def git_worktree_add(
    ctx: GitCommandRunner,
    *,
    repo_dir: str,
    wt_path: str,
    branch: str,
    create_branch: bool,
    start_point: str | None,
) -> None:
    """执行底层 `git worktree add`。"""
    args = ["worktree", "add"]
    if create_branch:
        args.extend(["-b", branch, "--", wt_path])
        if start_point is not None:
            args.append(start_point)
    else:
        args.extend(["--", wt_path, branch])
    await ctx.run_git(repo_dir, args)


async def assert_worktree_clean(ctx: GitCommandRunner, worktree_id: str, wt_path: str) -> None:
    """检查目标 Worktree 无未提交改动，否则抛出 `WorktreeDirtyError`。"""
    status_res = await ctx.run_git(wt_path, ["status", "--porcelain"], check=False, timeout=15.0)
    dirty_lines = [line for line in status_res.stdout_text.splitlines() if line.strip()]
    if dirty_lines:
        raise WorktreeDirtyError(
            f"Worktree '{worktree_id}' has {len(dirty_lines)} uncommitted change(s); pass force=true to delete.",
            details={
                "worktree_id": worktree_id,
                "dirty_count": len(dirty_lines),
                "sample_entries": json_str_list(dirty_lines[:10]),
            },
        )


async def create_disk_worktrees(
    ctx: GitCommandRunner,
    project: ProjectRow,
    targets: Sequence[str],
    *,
    branch: str,
    base_branch: str | None,
    create_branch: bool,
    start_from_remote: bool,
    worktrees_base_dir: Path | None,
    retired_names: frozenset[str] = frozenset(),
) -> list[tuple[str, str, str, str | None]]:
    """按目标仓库清单在磁盘批量创建 Worktree，遇错回滚已创建的半成品。"""
    created_on_disk: list[tuple[str, str, str, str | None]] = []
    try:
        for rel_path in targets:
            repo_dir = await ctx.resolve_project_repo_dir(project, rel_path)
            async with ctx.repo_lock(repo_dir):
                wt_path = await allocate_worktree_path(
                    project,
                    rel_path,
                    branch,
                    worktrees_base_dir=worktrees_base_dir,
                    retired_names=retired_names,
                )
                start_point = await resolve_start_point(
                    ctx,
                    repo_dir,
                    base_branch=base_branch,
                    start_from_remote=start_from_remote,
                )
                await git_worktree_add(
                    ctx,
                    repo_dir=repo_dir,
                    wt_path=wt_path,
                    branch=branch,
                    create_branch=create_branch,
                    start_point=start_point,
                )
                real_wt_path = await asyncio.to_thread(os.path.realpath, wt_path)
                created_on_disk.append((rel_path, repo_dir, real_wt_path, start_point))
    except Exception:
        for _rel, repo_dir, real_wt_path, _sp in reversed(created_on_disk):
            async with ctx.repo_lock(repo_dir):
                await ctx.run_git(repo_dir, ["worktree", "remove", "--force", "--", real_wt_path], check=False)
                await ctx.run_git(repo_dir, ["worktree", "prune"], check=False)
        raise
    return created_on_disk


__all__ = [
    "allocate_worktree_path",
    "assert_worktree_clean",
    "create_disk_worktrees",
    "git_worktree_add",
    "resolve_create_targets",
    "resolve_start_point",
]
