# pyright: strict
"""5 维作用域 Git Diff 引擎（uncommitted / branch / latest_turn / turn:{id} / commit:{sha}）。"""

from __future__ import annotations

import asyncio
import os

from sqlalchemy import select

from ello.core.errors import ResourceNotFoundError
from ello.models.session import SessionNodeRow, SessionRow
from ello.models.workspace import ProjectRow, WorktreeRow
from ello.services.workspace._subprocess import (
    is_test_file_path,
    resolve_contained_path_sync,
    validate_git_pathspec,
    validate_git_ref_arg,
)
from ello.services.workspace.errors import (
    GitCommandError,
    InvalidWorkspacePathError,
    PathAccessDeniedError,
)
from ello.services.workspace.git.diff_parser import (
    inspect_untracked_file_sync,
    parse_name_status_z,
    parse_numstat_z,
    parse_unified_diff_hunks,
)
from ello.services.workspace.git.models import (
    EMPTY_TREE_SHA,
    MAX_DIFF_FILE_BYTES,
    DiffFileEntry,
    DiffFileStatus,
    DiffHunk,
    GitDiffResult,
)
from ello.services.workspace.git.runner import GitCommandRunner


class GitDiffOps:
    """工作区 5 维作用域结构化 Diff 查询操作集。"""

    def __init__(self, ctx: GitCommandRunner) -> None:
        self._ctx = ctx

    async def get_diff(
        self,
        worktree_id: str,
        *,
        scope: str = "uncommitted",
        repo_path: str | None = None,
        base_ref: str | None = None,
        exclude_tests: bool = False,
        path: str | None = None,
        include_hunks: bool = False,
    ) -> GitDiffResult:
        """计算 5 维作用域 Diff（branch/uncommitted/latest_turn/turn:{id}/commit:{sha}），支持测试过滤与 2MB 截断。"""
        wt = await self._ctx.require_worktree_row(worktree_id)
        project = await self._ctx.require_project_row(wt.project_id)
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        filter_path = validate_git_pathspec(path, label="path") if path is not None else None
        want_hunks = include_hunks or (filter_path is not None)

        resolved_base, resolved_target, include_untracked, empty_result = await self._resolve_diff_scope(
            wt=wt,
            project=project,
            repo_dir=repo_dir,
            scope=scope,
            base_ref=base_ref,
        )
        if empty_result:
            return GitDiffResult(
                worktree_id=worktree_id,
                repo_path=norm_rel,
                scope=scope,
                base_ref=resolved_base,
                target_ref=resolved_target,
                exclude_tests=exclude_tests,
            )

        diff_refs = self._build_diff_ref_args(resolved_base, resolved_target)
        tracked_entries, excluded_tests = await self._collect_tracked_diff_entries(
            repo_dir=repo_dir,
            diff_refs=diff_refs,
            base_ref=resolved_base,
            target_ref=resolved_target,
            exclude_tests=exclude_tests,
            filter_path=filter_path,
            want_hunks=want_hunks,
        )

        untracked_entries: list[DiffFileEntry] = []
        if include_untracked:
            untracked_entries, untracked_excluded = await self._collect_untracked_diff_entries(
                repo_dir=repo_dir,
                exclude_tests=exclude_tests,
                filter_path=filter_path,
                want_hunks=want_hunks,
            )
            excluded_tests += untracked_excluded

        all_files = sorted([*tracked_entries, *untracked_entries], key=lambda f: f.path)
        return GitDiffResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            scope=scope,
            base_ref=resolved_base,
            target_ref=resolved_target,
            exclude_tests=exclude_tests,
            excluded_test_files=excluded_tests,
            total_files=len(all_files),
            total_added=sum(f.added for f in all_files),
            total_deleted=sum(f.deleted for f in all_files),
            files=all_files,
        )

    async def _resolve_diff_scope(
        self,
        *,
        wt: WorktreeRow,
        project: ProjectRow,
        repo_dir: str,
        scope: str,
        base_ref: str | None,
    ) -> tuple[str | None, str | None, bool, bool]:
        if scope == "uncommitted":
            has_head = (
                await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", "HEAD"], check=False)
            ).returncode == 0
            return ("HEAD" if has_head else EMPTY_TREE_SHA, None, True, False)
        if scope == "branch":
            return await self._resolve_branch_scope(wt, project, repo_dir, base_ref)
        if scope == "latest_turn":
            return await self._resolve_latest_turn_scope(wt.id)
        if scope.startswith("turn:"):
            return await self._resolve_turn_scope(wt.id, scope[5:])
        if scope.startswith("commit:"):
            return await self._resolve_commit_scope(repo_dir, scope[7:])
        raise InvalidWorkspacePathError(f"Unsupported diff scope: {scope}", details={"scope": scope})

    async def _resolve_branch_scope(
        self,
        wt: WorktreeRow,
        project: ProjectRow,
        repo_dir: str,
        base_ref: str | None,
    ) -> tuple[str | None, str | None, bool, bool]:
        if base_ref is not None:
            safe_base = validate_git_ref_arg(base_ref, label="base_ref")
            verify = await self._ctx.run_git(
                repo_dir, ["rev-parse", "--verify", f"{safe_base}^{{commit}}"], check=False
            )
            if verify.returncode != 0:
                raise GitCommandError(
                    f"Unknown base_ref: {safe_base}",
                    error_code="GIT_INVALID_REF",
                    http_status=400,
                    details={"base_ref": safe_base},
                )
            effective_base: str | None = safe_base
        else:
            effective_base = wt.base_branch or project.default_branch
            if effective_base is None:
                effective_base = await self._ctx.detect_default_branch(repo_dir)
        if effective_base is None:
            return (EMPTY_TREE_SHA, None, True, False)

        mb = await self._ctx.run_git(repo_dir, ["merge-base", effective_base, "HEAD"], check=False)
        if mb.returncode == 0 and mb.stdout_text.strip():
            return (mb.stdout_text.strip(), None, True, False)
        return (effective_base, None, True, False)

    async def _resolve_latest_turn_scope(self, worktree_id: str) -> tuple[str | None, str | None, bool, bool]:
        async with self._ctx.db.read_session() as session:
            stmt = (
                select(SessionNodeRow)
                .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                .where(
                    SessionRow.worktree_id == worktree_id,
                    SessionNodeRow.is_on_active_branch == 1,
                    SessionNodeRow.git_checkpoint_ref.is_not(None),
                )
                .order_by(SessionNodeRow.created_at.desc(), SessionNodeRow.seq.desc())
                .limit(1)
            )
            node = (await session.execute(stmt)).scalar_one_or_none()
        if node is None or not node.git_checkpoint_ref:
            return (None, None, False, True)
        return (node.git_checkpoint_ref, None, True, False)

    async def _resolve_turn_scope(self, worktree_id: str, turn_id: str) -> tuple[str | None, str | None, bool, bool]:
        cleaned = turn_id.strip()
        if not cleaned:
            raise InvalidWorkspacePathError("turn scope requires a non-empty turn/node ID.")
        async with self._ctx.db.read_session() as session:
            by_node = (
                select(SessionNodeRow)
                .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                .where(
                    SessionRow.worktree_id == worktree_id,
                    SessionNodeRow.node_id == cleaned,
                    SessionNodeRow.git_checkpoint_ref.is_not(None),
                )
                .limit(1)
            )
            node = (await session.execute(by_node)).scalar_one_or_none()
            matched_by_run = False
            if node is None:
                by_run = (
                    select(SessionNodeRow)
                    .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                    .where(
                        SessionRow.worktree_id == worktree_id,
                        SessionNodeRow.run_id == cleaned,
                        SessionNodeRow.git_checkpoint_ref.is_not(None),
                    )
                    .order_by(SessionNodeRow.seq.asc())
                    .limit(1)
                )
                node = (await session.execute(by_run)).scalar_one_or_none()
                matched_by_run = node is not None
            if node is None or not node.git_checkpoint_ref:
                raise ResourceNotFoundError(entity="turn_checkpoint", entity_id=cleaned)

            next_stmt = select(SessionNodeRow).where(
                SessionNodeRow.session_id == node.session_id,
                SessionNodeRow.is_on_active_branch == 1,
                SessionNodeRow.seq > node.seq,
                SessionNodeRow.git_checkpoint_ref.is_not(None),
            )
            if matched_by_run and node.run_id is not None:
                next_stmt = next_stmt.where(SessionNodeRow.run_id != node.run_id)
            next_node = (
                await session.execute(next_stmt.order_by(SessionNodeRow.seq.asc()).limit(1))
            ).scalar_one_or_none()

        if next_node is not None and next_node.git_checkpoint_ref:
            return (node.git_checkpoint_ref, next_node.git_checkpoint_ref, False, False)
        return (node.git_checkpoint_ref, None, True, False)

    async def _resolve_commit_scope(self, repo_dir: str, raw_sha: str) -> tuple[str | None, str | None, bool, bool]:
        safe_sha = validate_git_ref_arg(raw_sha, label="commit")
        verify = await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", f"{safe_sha}^{{commit}}"], check=False)
        if verify.returncode != 0:
            raise ResourceNotFoundError(entity="commit", entity_id=safe_sha)
        commit_sha = verify.stdout_text.strip()
        parent = await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", f"{commit_sha}^"], check=False)
        base_sha = parent.stdout_text.strip() if parent.returncode == 0 else EMPTY_TREE_SHA
        return (base_sha, commit_sha, False, False)

    @staticmethod
    def _build_diff_ref_args(base_ref: str | None, target_ref: str | None) -> list[str]:
        if base_ref is not None and target_ref is not None:
            return [base_ref, target_ref]
        if base_ref is not None:
            return [base_ref]
        return []

    async def _collect_tracked_diff_entries(
        self,
        *,
        repo_dir: str,
        diff_refs: list[str],
        base_ref: str | None,
        target_ref: str | None,
        exclude_tests: bool,
        filter_path: str | None,
        want_hunks: bool,
    ) -> tuple[list[DiffFileEntry], int]:
        path_tail = ["--", filter_path] if filter_path is not None else []
        numstat_res = await self._ctx.run_git(repo_dir, ["diff", "--numstat", "-z", *diff_refs, *path_tail])
        status_res = await self._ctx.run_git(repo_dir, ["diff", "--name-status", "-z", *diff_refs, *path_tail])

        numstats = parse_numstat_z(numstat_res.stdout)
        status_map = parse_name_status_z(status_res.stdout)

        excluded_tests = 0
        candidates: list[tuple[str, str | None, DiffFileStatus, int, int, bool, bool, int | None]] = []
        hunk_eligible_paths: list[str] = []

        for file_path, old_path, added, deleted, is_binary in numstats:
            if exclude_tests and is_test_file_path(file_path):
                excluded_tests += 1
                continue
            status, mapped_old = status_map.get(file_path, ("modified", old_path))
            final_old = old_path or mapped_old
            size_bytes = await self._probe_diff_file_size(
                repo_dir=repo_dir,
                file_path=file_path,
                status=status,
                base_ref=base_ref,
                target_ref=target_ref,
            )
            truncated = (size_bytes is not None) and (size_bytes > MAX_DIFF_FILE_BYTES)
            candidates.append((file_path, final_old, status, added, deleted, is_binary, truncated, size_bytes))
            if want_hunks and not is_binary and not truncated:
                hunk_eligible_paths.append(file_path)

        hunks_map: dict[str, tuple[list[DiffHunk], bool]] = {}
        if want_hunks and hunk_eligible_paths:
            patch_res = await self._ctx.run_git(
                repo_dir,
                ["diff", "--unified=3", "--no-ext-diff", "--no-color", *diff_refs, "--", *hunk_eligible_paths],
            )
            hunks_map = parse_unified_diff_hunks(patch_res.stdout_text)

        entries: list[DiffFileEntry] = []
        for file_path, final_old, status, added, deleted, is_binary, truncated, size_bytes in candidates:
            file_hunks, hunk_truncated = hunks_map.get(file_path, ([], False))
            entries.append(
                DiffFileEntry(
                    path=file_path,
                    old_path=final_old,
                    status=status,
                    added=added,
                    deleted=deleted,
                    is_binary=is_binary,
                    truncated=truncated or hunk_truncated,
                    size_bytes=size_bytes,
                    hunks=[] if (is_binary or truncated) else file_hunks,
                )
            )
        return (entries, excluded_tests)

    async def _probe_diff_file_size(
        self,
        *,
        repo_dir: str,
        file_path: str,
        status: DiffFileStatus,
        base_ref: str | None,
        target_ref: str | None,
    ) -> int | None:
        if status == "deleted":
            if base_ref is None or base_ref == EMPTY_TREE_SHA:
                return None
            res = await self._ctx.run_git(repo_dir, ["cat-file", "-s", f"{base_ref}:{file_path}"], check=False)
            return int(res.stdout_text.strip()) if res.returncode == 0 and res.stdout_text.strip().isdigit() else None
        if target_ref is not None:
            res = await self._ctx.run_git(repo_dir, ["cat-file", "-s", f"{target_ref}:{file_path}"], check=False)
            return int(res.stdout_text.strip()) if res.returncode == 0 and res.stdout_text.strip().isdigit() else None
        try:
            resolved = await asyncio.to_thread(resolve_contained_path_sync, repo_dir, file_path, label="path")
            return await asyncio.to_thread(os.path.getsize, resolved)
        except (OSError, PathAccessDeniedError, InvalidWorkspacePathError):
            return None

    async def _collect_untracked_diff_entries(
        self,
        *,
        repo_dir: str,
        exclude_tests: bool,
        filter_path: str | None,
        want_hunks: bool,
    ) -> tuple[list[DiffFileEntry], int]:
        ls_args = ["ls-files", "--others", "--exclude-standard", "-z"]
        if filter_path is not None:
            ls_args.extend(["--", filter_path])
        ls_res = await self._ctx.run_git(repo_dir, ls_args, check=False)
        if ls_res.returncode != 0:
            return ([], 0)
        paths = [p.decode("utf-8", errors="replace") for p in ls_res.stdout.split(b"\x00") if p]
        excluded_tests = 0
        entries: list[DiffFileEntry] = []
        for rel in paths:
            if exclude_tests and is_test_file_path(rel):
                excluded_tests += 1
                continue
            item = await asyncio.to_thread(inspect_untracked_file_sync, repo_dir, rel, include_hunks=want_hunks)
            if item is not None:
                entries.append(item)
        return (entries, excluded_tests)


__all__ = ["GitDiffOps"]
