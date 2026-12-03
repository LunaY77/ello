# pyright: strict
"""Git 状态解析（`--porcelain=v2`）、嵌套多仓发现与 Worktree 列表解析。"""

from __future__ import annotations

import asyncio
import os
from pathlib import Path
from typing import Any, cast

from ello.services.workspace._subprocess import (
    GitProvider,
    detect_git_provider,
    is_within_roots,
    redact_url_credentials,
    resolve_contained_path_sync,
)
from ello.services.workspace.git.models import (
    DEFAULT_SKIP_DIRS,
    GitFileStatus,
    GitStatusEntry,
    GitStatusResult,
    GitWorktreeListItem,
    NestedRepoInfo,
    ProjectInfo,
    decode_json_list_str,
    json_str_list,
    project_row_to_info,
)
from ello.services.workspace.git.runner import GitCommandRunner, detect_git_marker_sync


def _inspect_child_dir(
    entry: os.DirEntry[str],
    cur_rel: str,
    depth: int,
    root_real: str,
    skip_dirs: frozenset[str],
) -> tuple[str, str, int] | None:
    if entry.name in skip_dirs:
        return None
    try:
        if not entry.is_dir(follow_symlinks=True):
            return None
    except OSError:
        return None
    child_real = os.path.realpath(entry.path)
    if not is_within_roots(child_real, (root_real,)):
        return None
    child_rel = f"{cur_rel}/{entry.name}" if cur_rel else entry.name
    return (child_real, child_rel, depth + 1)


def _scan_child_dirs_sync(
    cur_real: str,
    cur_rel: str,
    depth: int,
    root_real: str,
    skip_dirs: frozenset[str],
) -> list[tuple[str, str, int]]:
    try:
        with os.scandir(cur_real) as it:
            entries = list(it)
    except OSError:
        return []
    children: list[tuple[str, str, int]] = []
    for entry in entries:
        matched = _inspect_child_dir(entry, cur_rel, depth, root_real, skip_dirs)
        if matched is not None:
            children.append(matched)
    children.sort(key=lambda item: item[1], reverse=True)
    return children


def discover_git_dirs_sync(
    root_real: str,
    *,
    skip_dirs: frozenset[str],
    max_depth: int,
    max_repos: int,
) -> list[tuple[str, str, bool]]:
    """递归扫描根目录下所有嵌套 Git 仓库，跳过噪声目录与逃逸符号链接。"""
    found: list[tuple[str, str, bool]] = []
    visited_inodes: set[tuple[int, int]] = set()
    stack: list[tuple[str, str, int]] = [(root_real, "", 0)]

    while stack and len(found) < max_repos:
        cur_real, cur_rel, depth = stack.pop()
        try:
            st = os.stat(cur_real)
        except OSError:
            continue
        inode_key = (st.st_dev, st.st_ino)
        if inode_key in visited_inodes:
            continue
        visited_inodes.add(inode_key)

        is_git, is_wt = detect_git_marker_sync(cur_real)
        if is_git:
            found.append((cur_rel, cur_real, is_wt))

        if depth < max_depth:
            stack.extend(_scan_child_dirs_sync(cur_real, cur_rel, depth, root_real, skip_dirs))

    found.sort(key=lambda item: item[0])
    return found


def _map_status_char(code: str) -> GitFileStatus:
    mapping: dict[str, GitFileStatus] = {
        "A": "added",
        "M": "modified",
        "D": "deleted",
        "R": "renamed",
        "C": "copied",
        "T": "typechanged",
        "U": "unmerged",
    }
    return mapping.get(code, "modified")


def _append_xy_entry(
    xy: str,
    path: str,
    orig_path: str | None,
    staged: list[GitStatusEntry],
    unstaged: list[GitStatusEntry],
) -> None:
    x_code = xy[:1] if len(xy) >= 1 else "."
    y_code = xy[1:2] if len(xy) >= 2 else "."
    if x_code != ".":
        staged.append(
            GitStatusEntry(
                path=path,
                orig_path=orig_path,
                status=_map_status_char(x_code),
                index_code=x_code,
                worktree_code=y_code,
            )
        )
    if y_code != ".":
        unstaged.append(
            GitStatusEntry(
                path=path,
                orig_path=orig_path,
                status=_map_status_char(y_code),
                index_code=x_code,
                worktree_code=y_code,
            )
        )


def _apply_branch_header(line: str, meta: dict[str, Any]) -> None:
    if line.startswith("# branch.oid "):
        val = line[len("# branch.oid ") :].strip()
        meta["head_oid"] = None if val == "(initial)" else val
    elif line.startswith("# branch.head "):
        val = line[len("# branch.head ") :].strip()
        meta["branch"] = "" if val == "(detached)" else val
    elif line.startswith("# branch.upstream "):
        meta["upstream"] = line[len("# branch.upstream ") :].strip() or None
    elif line.startswith("# branch.ab "):
        ab_parts = line[len("# branch.ab ") :].split()
        if len(ab_parts) >= 2:
            meta["ahead"] = abs(int(ab_parts[0]))
            meta["behind"] = abs(int(ab_parts[1]))


def _handle_porcelain_v2_entry(
    line: str,
    tokens: list[bytes],
    idx: int,
    staged: list[GitStatusEntry],
    unstaged: list[GitStatusEntry],
    untracked: list[str],
    conflicted: list[GitStatusEntry],
) -> int:
    """解析单条 Git `--porcelain=v2` 变更记录（保留原名对应 Git CLI 协议）。"""
    if line.startswith("? "):
        untracked.append(line[2:])
    elif line.startswith("1 "):
        parts = line.split(" ", 8)
        if len(parts) >= 9:
            _append_xy_entry(parts[1], parts[8], None, staged, unstaged)
    elif line.startswith("2 "):
        parts = line.split(" ", 9)
        orig_path = tokens[idx].decode("utf-8", errors="replace") if idx < len(tokens) else None
        idx += 1
        if len(parts) >= 10:
            _append_xy_entry(parts[1], parts[9], orig_path, staged, unstaged)
    elif line.startswith("u "):
        parts = line.split(" ", 10)
        if len(parts) >= 11:
            xy = parts[1]
            conflicted.append(
                GitStatusEntry(path=parts[10], status="unmerged", index_code=xy[:1], worktree_code=xy[1:2])
            )
    return idx


def _parse_porcelain_v2_z(
    raw: bytes,
    *,
    worktree_id: str,
    repo_path: str,
) -> GitStatusResult:
    """解析 `git status --porcelain=v2 --branch -z -uall` 原始输出（保留原名对应 Git CLI 协议）。"""
    tokens = raw.split(b"\x00")
    meta: dict[str, Any] = {"branch": "", "head_oid": None, "upstream": None, "ahead": 0, "behind": 0}
    staged: list[GitStatusEntry] = []
    unstaged: list[GitStatusEntry] = []
    untracked: list[str] = []
    conflicted: list[GitStatusEntry] = []

    idx = 0
    while idx < len(tokens):
        token_bytes = tokens[idx]
        idx += 1
        if not token_bytes:
            continue
        line = token_bytes.decode("utf-8", errors="replace")
        if line.startswith("# "):
            _apply_branch_header(line, meta)
        else:
            idx = _handle_porcelain_v2_entry(line, tokens, idx, staged, unstaged, untracked, conflicted)

    return GitStatusResult(
        worktree_id=worktree_id,
        repo_path=repo_path,
        branch=str(meta["branch"]),
        head_oid=cast(str | None, meta["head_oid"]),
        upstream=cast(str | None, meta["upstream"]),
        ahead=int(meta["ahead"]),
        behind=int(meta["behind"]),
        is_clean=not (staged or unstaged or untracked or conflicted),
        staged=staged,
        unstaged=unstaged,
        untracked=untracked,
        conflicted=conflicted,
    )


def _apply_worktree_porcelain_line(cur: dict[str, Any], line: str) -> None:
    if line.startswith("worktree "):
        cur["path"] = line[len("worktree ") :].strip()
    elif line.startswith("HEAD "):
        cur["head"] = line[len("HEAD ") :].strip()
    elif line.startswith("branch "):
        cur["branch"] = line[len("branch ") :].strip().removeprefix("refs/heads/")
    elif line == "bare":
        cur["is_bare"] = True
    elif line == "detached":
        cur["is_detached"] = True
    elif line.startswith("locked"):
        cur["is_locked"] = True
    elif line.startswith("prunable"):
        cur["is_prunable"] = True


def parse_worktree_porcelain(output: str) -> list[GitWorktreeListItem]:
    """解析 `git worktree list --porcelain` 输出为结构化列表。"""
    items: list[GitWorktreeListItem] = []
    cur: dict[str, Any] = {}
    for line in output.splitlines():
        if not line.strip():
            if "path" in cur:
                items.append(GitWorktreeListItem(**cur))
                cur = {}
            continue
        _apply_worktree_porcelain_line(cur, line)
    if "path" in cur:
        items.append(GitWorktreeListItem(**cur))
    return items


class GitStatusOps:
    """Git 仓库状态查询、嵌套多仓扫描与 Worktree 上下文探测操作集。"""

    def __init__(self, ctx: GitCommandRunner) -> None:
        self._ctx = ctx

    async def discover_nested_repos(
        self,
        root_path: str | Path,
        *,
        max_depth: int = 8,
        max_repos: int = 200,
    ) -> list[NestedRepoInfo]:
        """递归发现项目目录树中的全部 Git 仓库（自动跳过噪声目录与逃逸符号链接）。"""
        root_real = await asyncio.to_thread(os.path.realpath, str(root_path))
        candidates = await asyncio.to_thread(
            discover_git_dirs_sync,
            root_real,
            skip_dirs=DEFAULT_SKIP_DIRS,
            max_depth=max_depth,
            max_repos=max_repos,
        )
        sem = asyncio.Semaphore(16)

        async def _probe(rel: str, path: str, is_wt: bool) -> NestedRepoInfo:
            async with sem:
                return await self._ctx.inspect_repo(rel, path, is_wt)

        return list(await asyncio.gather(*(_probe(rel, path, is_wt) for rel, path, is_wt in candidates)))

    async def list_project_repos(self, project_id: str) -> list[NestedRepoInfo]:
        """检查并返回 Project 根仓与已发现嵌套子仓的实时分支、远端与脏状态。"""
        project = await self._ctx.require_project_row(project_id)
        rel_paths: list[str] = []
        if project.is_git_repo:
            rel_paths.append("")
        rel_paths.extend(decode_json_list_str(project.nested_repos_json))
        if not rel_paths:
            return await self.discover_nested_repos(project.root_path)

        sem = asyncio.Semaphore(16)

        async def _probe_rel(rel: str) -> NestedRepoInfo | None:
            async with sem:
                target = await asyncio.to_thread(resolve_contained_path_sync, project.root_path, rel, label="repo_path")
                is_git, is_wt = await asyncio.to_thread(detect_git_marker_sync, target)
                if not is_git:
                    return None
                return await self._ctx.inspect_repo(rel, target, is_wt)

        probed = await asyncio.gather(*(_probe_rel(rel) for rel in rel_paths))
        return [item for item in probed if item is not None]

    async def rescan_project_repos(self, project_id: str) -> tuple[ProjectInfo, list[NestedRepoInfo]]:
        """重新递归扫描项目目录树中的全部嵌套 Git 仓库并持久化 `projects.nested_repos_json`。"""
        project = await self._ctx.require_project_row(project_id)
        discovered = await self.discover_nested_repos(project.root_path)
        root_repo = next((repo for repo in discovered if repo.rel_path == ""), None)
        nested_rel_paths = [repo.rel_path for repo in discovered if repo.rel_path != ""]

        updated = await self._ctx.projects.update(
            project_id,
            expected_revision=project.revision,
            is_git_repo=root_repo is not None,
            nested_repos=nested_rel_paths,
            default_branch=root_repo.default_branch if root_repo is not None else None,
            repo_remote=root_repo.remote_url if root_repo is not None else None,
            git_provider=root_repo.git_provider if root_repo is not None else None,
        )
        info = project_row_to_info(updated)
        self._ctx.emit_global(
            "project",
            info.id,
            "updated",
            revision=info.revision,
            payload={"nested_repos": json_str_list(info.nested_repos)},
            scope={"project_id": info.id},
        )
        return (info, discovered)

    async def get_status(self, worktree_id: str, *, repo_path: str | None = None) -> GitStatusResult:
        """执行 `git status --porcelain=v2 --branch -z -uall` 并返回结构化状态。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        res = await self._ctx.run_git(repo_dir, ["status", "--porcelain=v2", "--branch", "-z", "-uall"])
        return _parse_porcelain_v2_z(res.stdout, worktree_id=worktree_id, repo_path=norm_rel)

    async def get_worktree_repo_context(
        self,
        worktree_id: str,
        *,
        repo_path: str | None = None,
    ) -> tuple[str, str, str, str | None, GitProvider | None]:
        """供 `PrService` 等协作服务查询 Worktree 对应仓库的 `(repo_dir, repo_rel, branch, remote_url, provider)`。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        branch_res = await self._ctx.run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"], check=False, timeout=10.0)
        branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""
        remote_res = await self._ctx.run_git(repo_dir, ["remote", "get-url", "origin"], check=False, timeout=10.0)
        raw_remote = remote_res.stdout_text.strip() if remote_res.returncode == 0 else ""
        remote_url = redact_url_credentials(raw_remote) if raw_remote else None
        provider = detect_git_provider(remote_url)
        return (repo_dir, norm_rel, branch, remote_url, provider)


__all__ = [
    "GitStatusOps",
    "_handle_porcelain_v2_entry",
    "_parse_porcelain_v2_z",
    "discover_git_dirs_sync",
    "parse_worktree_porcelain",
]
