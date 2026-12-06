# pyright: strict
"""Git 写操作与轮次快照引擎：stage / unstage / commit / merge / push 与 D4 Checkpoint。"""

from __future__ import annotations

from collections.abc import Sequence

from ello.core.errors import ResourceNotFoundError
from ello.services.workspace._subprocess import (
    CommandResult,
    classify_git_error,
    strip_agent_coauthors,
    utc_iso_now,
    validate_git_pathspec,
    validate_git_ref_arg,
)
from ello.services.workspace.errors import GitCommandError, InvalidWorkspacePathError
from ello.services.workspace.git.models import (
    GitCheckpointRestoreResult,
    GitCheckpointResult,
    GitCommitResult,
    GitMergeResult,
    GitPushResult,
    GitStatusResult,
    MergeStrategy,
    json_str_list,
)
from ello.services.workspace.git.runner import GitCommandRunner
from ello.services.workspace.git.status import GitStatusOps


class GitMutationOps:
    """Git 暂存、提交、合并、推送与非侵入 Checkpoint 快照/恢复操作集。"""

    def __init__(self, ctx: GitCommandRunner, status_ops: GitStatusOps) -> None:
        self._ctx = ctx
        self._status = status_ops

    async def stage_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """暂存指定路径或全部改动。"""
        repo_dir, _ = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        async with self._ctx.repo_lock(repo_dir):
            if all_files:
                await self._ctx.run_git(repo_dir, ["add", "-A"])
            else:
                if not paths:
                    raise InvalidWorkspacePathError("paths must not be empty when all_files=false.")
                safe_paths = [validate_git_pathspec(p, label="paths") for p in paths]
                await self._ctx.run_git(repo_dir, ["add", "--", *safe_paths])
        return await self._status.get_status(worktree_id, repo_path=repo_path)

    async def unstage_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """取消暂存指定路径或全部改动。"""
        repo_dir, _ = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        async with self._ctx.repo_lock(repo_dir):
            has_head = (
                await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", "HEAD"], check=False)
            ).returncode == 0
            if all_files:
                if has_head:
                    await self._ctx.run_git(repo_dir, ["reset", "HEAD"])
                else:
                    await self._ctx.run_git(repo_dir, ["rm", "--cached", "-r", "--quiet", "--", "."], check=False)
            else:
                if not paths:
                    raise InvalidWorkspacePathError("paths must not be empty when all_files=false.")
                safe_paths = [validate_git_pathspec(p, label="paths") for p in paths]
                if has_head:
                    await self._ctx.run_git(repo_dir, ["reset", "HEAD", "--", *safe_paths])
                else:
                    await self._ctx.run_git(repo_dir, ["rm", "--cached", "--quiet", "--", *safe_paths])
        return await self._status.get_status(worktree_id, repo_path=repo_path)

    async def commit(
        self,
        worktree_id: str,
        *,
        message: str,
        strip_agent_coauthors_flag: bool = True,
        amend: bool = False,
        allow_empty: bool = False,
        repo_path: str | None = None,
    ) -> GitCommitResult:
        """执行 Git 提交，默认自动剥离 AI `Co-Authored-By:` 署名行并保留人类协作者。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        final_message = message
        stripped_count = 0
        if strip_agent_coauthors_flag:
            final_message, stripped_count = strip_agent_coauthors(message)
        if not final_message.strip():
            raise InvalidWorkspacePathError("Commit message must not be empty.")

        args = ["commit", "-F", "-"]
        if amend:
            args.append("--amend")
        if allow_empty:
            args.append("--allow-empty")
        async with self._ctx.repo_lock(repo_dir):
            await self._ctx.run_git(repo_dir, args, stdin_data=final_message.encode("utf-8"))
            sha = (await self._ctx.run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
            short_sha = (await self._ctx.run_git(repo_dir, ["rev-parse", "--short", "HEAD"])).stdout_text.strip()
            branch_res = await self._ctx.run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"], check=False)
            branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""

        self._ctx.emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "commit", "commit_sha": sha, "branch": branch},
            scope={"worktree_id": worktree_id},
        )
        return GitCommitResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            commit_sha=sha,
            short_sha=short_sha,
            branch=branch,
            message=final_message,
            stripped_coauthors_count=stripped_count,
        )

    async def merge(
        self,
        worktree_id: str,
        *,
        source_branch: str,
        strategy: MergeStrategy = "merge",
        message: str | None = None,
        strip_agent_coauthors_flag: bool = True,
        no_ff: bool = False,
        repo_path: str | None = None,
    ) -> GitMergeResult:
        """合并或 Squash 指定分支，默认自动剥离 AI `Co-Authored-By:` 署名行。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        safe_source = validate_git_ref_arg(source_branch, label="source_branch")
        async with self._ctx.repo_lock(repo_dir):
            branch_res = await self._ctx.run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"], check=False)
            target_branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""

            if strategy == "ff_only":
                await self._ctx.run_git(repo_dir, ["merge", "--ff-only", "--", safe_source])
                sha = (await self._ctx.run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
                return GitMergeResult(
                    worktree_id=worktree_id,
                    repo_path=norm_rel,
                    commit_sha=sha,
                    source_branch=safe_source,
                    target_branch=target_branch,
                    strategy=strategy,
                    fast_forward=True,
                    stripped_coauthors_count=0,
                )

            if strategy == "squash":
                return await self._merge_squash(
                    worktree_id=worktree_id,
                    repo_dir=repo_dir,
                    norm_rel=norm_rel,
                    safe_source=safe_source,
                    target_branch=target_branch,
                    message=message,
                    strip_coauthors=strip_agent_coauthors_flag,
                )

            return await self._merge_regular(
                worktree_id=worktree_id,
                repo_dir=repo_dir,
                norm_rel=norm_rel,
                safe_source=safe_source,
                target_branch=target_branch,
                message=message,
                strip_coauthors=strip_agent_coauthors_flag,
                no_ff=no_ff,
            )

    async def push(
        self,
        worktree_id: str,
        *,
        remote: str = "origin",
        branch: str | None = None,
        set_upstream: bool = False,
        force_with_lease: bool = False,
        repo_path: str | None = None,
    ) -> GitPushResult:
        """显式触发 `git push`（永不自动调用，禁用交互式凭据弹窗）。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        safe_remote = validate_git_ref_arg(remote, label="remote")
        if branch is not None:
            safe_branch = validate_git_ref_arg(branch, label="branch")
        else:
            sym = await self._ctx.run_git(repo_dir, ["symbolic-ref", "--short", "HEAD"])
            safe_branch = sym.stdout_text.strip()

        args = ["push"]
        if set_upstream:
            args.append("--set-upstream")
        if force_with_lease:
            args.append("--force-with-lease")
        args.extend(["--", safe_remote, safe_branch])
        async with self._ctx.repo_lock(repo_dir):
            res = await self._ctx.run_git(repo_dir, args, timeout=60.0)
        return GitPushResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            remote=safe_remote,
            branch=safe_branch,
            output=(res.stdout_text + res.stderr_text).strip(),
        )

    async def create_checkpoint_unlocked(
        self,
        worktree_id: str,
        *,
        repo_dir: str,
        norm_rel: str,
        message: str = "ello-checkpoint",
    ) -> GitCheckpointResult:
        """在调用方已持有 `repo_lock(repo_dir)` 的前提下创建非侵入轻量快照。"""
        head_res = await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", "HEAD"], check=False)
        if head_res.returncode != 0:
            raise GitCommandError(
                "Cannot create checkpoint in a repository with no commits yet.",
                error_code="GIT_UNBORN_HEAD",
                http_status=400,
            )
        head_oid = head_res.stdout_text.strip()

        identity_args = await self._checkpoint_identity_args(repo_dir)
        stash_res = await self._ctx.run_git(repo_dir, [*identity_args, "stash", "create", message])
        stash_oid = stash_res.stdout_text.strip()
        has_local_changes = bool(stash_oid)
        checkpoint_ref = stash_oid if has_local_changes else head_oid

        await self._ctx.run_git(
            repo_dir,
            ["update-ref", f"refs/ello/checkpoints/{checkpoint_ref}", checkpoint_ref],
            check=False,
        )
        return GitCheckpointResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            checkpoint_ref=checkpoint_ref,
            head_oid=head_oid,
            has_local_changes=has_local_changes,
            created_at=utc_iso_now(),
        )

    async def create_checkpoint(
        self,
        worktree_id: str,
        *,
        message: str = "ello-checkpoint",
        repo_path: str | None = None,
    ) -> GitCheckpointResult:
        """通过 `git stash create` 生成非侵入轻量快照，不污染用户分支历史与 stash 列表。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        async with self._ctx.repo_lock(repo_dir):
            return await self.create_checkpoint_unlocked(
                worktree_id,
                repo_dir=repo_dir,
                norm_rel=norm_rel,
                message=message,
            )

    async def restore_checkpoint(
        self,
        worktree_id: str,
        *,
        checkpoint_ref: str,
        create_backup: bool = True,
        clean_untracked: bool = False,
        repo_path: str | None = None,
    ) -> GitCheckpointRestoreResult:
        """将工作区精准回滚到指定 Checkpoint 快照（支持 D4 `revert_files=true` 且自动留存回滚前备份）。"""
        repo_dir, norm_rel = await self._ctx.resolve_worktree_repo_dir(worktree_id, repo_path)
        safe_ref = validate_git_ref_arg(checkpoint_ref, label="checkpoint_ref")
        async with self._ctx.repo_lock(repo_dir):
            verify = await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", f"{safe_ref}^{{commit}}"], check=False)
            if verify.returncode != 0:
                raise ResourceNotFoundError(entity="git_checkpoint", entity_id=safe_ref)
            resolved_ref = verify.stdout_text.strip()

            backup_ref: str | None = None
            if create_backup:
                backup = await self.create_checkpoint_unlocked(
                    worktree_id,
                    repo_dir=repo_dir,
                    norm_rel=norm_rel,
                    message="ello-pre-restore",
                )
                backup_ref = backup.checkpoint_ref

            await self._ctx.run_git(repo_dir, ["read-tree", "--reset", "-u", f"{resolved_ref}^{{tree}}"])

            index_tree = await self._resolve_stash_index_tree(repo_dir, resolved_ref)
            if index_tree is not None:
                await self._ctx.run_git(repo_dir, ["read-tree", index_tree])
            else:
                await self._ctx.run_git(repo_dir, ["read-tree", "HEAD"])

            if clean_untracked:
                await self._ctx.run_git(repo_dir, ["clean", "-fd"])

        self._ctx.emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "checkpoint_restored", "restored_ref": resolved_ref},
            scope={"worktree_id": worktree_id},
        )
        return GitCheckpointRestoreResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            restored_ref=resolved_ref,
            backup_checkpoint_ref=backup_ref,
            restored_at=utc_iso_now(),
        )

    async def _checkpoint_identity_args(self, repo_dir: str) -> list[str]:
        args: list[str] = []
        name_res = await self._ctx.run_git(repo_dir, ["config", "--get", "user.name"], check=False, timeout=10.0)
        if name_res.returncode != 0 or not name_res.stdout_text.strip():
            args.extend(["-c", "user.name=Ello Checkpoint"])
        email_res = await self._ctx.run_git(repo_dir, ["config", "--get", "user.email"], check=False, timeout=10.0)
        if email_res.returncode != 0 or not email_res.stdout_text.strip():
            args.extend(["-c", "user.email=checkpoint@ello.local"])
        return args

    async def _resolve_stash_index_tree(self, repo_dir: str, resolved_ref: str) -> str | None:
        parent2 = await self._ctx.run_git(repo_dir, ["rev-parse", "--verify", f"{resolved_ref}^2"], check=False)
        if parent2.returncode != 0:
            return None
        subject_res = await self._ctx.run_git(repo_dir, ["log", "-1", "--format=%s", f"{resolved_ref}^2"], check=False)
        if subject_res.returncode != 0 or not subject_res.stdout_text.strip().startswith("index on "):
            return None
        tree_res = await self._ctx.run_git(
            repo_dir, ["rev-parse", "--verify", f"{resolved_ref}^2^{{tree}}"], check=False
        )
        return tree_res.stdout_text.strip() if tree_res.returncode == 0 else None

    async def _raise_if_merge_conflict(self, repo_dir: str, res: CommandResult) -> None:
        if res.returncode == 0:
            return
        conflicted_res = await self._ctx.run_git(repo_dir, ["diff", "--name-only", "--diff-filter=U"], check=False)
        conflicted = [line.strip() for line in conflicted_res.stdout_text.splitlines() if line.strip()]
        if conflicted:
            raise GitCommandError(
                f"Merge conflict in {len(conflicted)} file(s).",
                error_code="GIT_MERGE_CONFLICT",
                http_status=409,
                details={"conflicted_files": json_str_list(conflicted)},
            )
        stderr = (res.stderr_text or res.stdout_text).strip()
        code, status, retryable = classify_git_error(stderr)
        raise GitCommandError(stderr or "git merge failed.", error_code=code, http_status=status, retryable=retryable)

    async def _merge_squash(
        self,
        *,
        worktree_id: str,
        repo_dir: str,
        norm_rel: str,
        safe_source: str,
        target_branch: str,
        message: str | None,
        strip_coauthors: bool,
    ) -> GitMergeResult:
        res = await self._ctx.run_git(repo_dir, ["merge", "--squash", "--", safe_source], check=False)
        await self._raise_if_merge_conflict(repo_dir, res)

        raw_msg = message
        if raw_msg is None:
            squash_msg = await self._ctx.read_git_file(repo_dir, "SQUASH_MSG")
            raw_msg = squash_msg or f"Squash merge branch '{safe_source}'"
        final_msg = raw_msg
        stripped_count = 0
        if strip_coauthors:
            final_msg, stripped_count = strip_agent_coauthors(raw_msg)
        if not final_msg.strip():
            final_msg = f"Squash merge branch '{safe_source}'"

        await self._ctx.run_git(repo_dir, ["commit", "-F", "-"], stdin_data=final_msg.encode("utf-8"))
        sha = (await self._ctx.run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        self._ctx.emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "merge", "strategy": "squash", "commit_sha": sha},
            scope={"worktree_id": worktree_id},
        )
        return GitMergeResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            commit_sha=sha,
            source_branch=safe_source,
            target_branch=target_branch,
            strategy="squash",
            fast_forward=False,
            stripped_coauthors_count=stripped_count,
        )

    async def _merge_regular(
        self,
        *,
        worktree_id: str,
        repo_dir: str,
        norm_rel: str,
        safe_source: str,
        target_branch: str,
        message: str | None,
        strip_coauthors: bool,
        no_ff: bool,
    ) -> GitMergeResult:
        head_before = (await self._ctx.run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        force_commit = no_ff or (message is not None)
        args = ["merge", "--no-commit"]
        if force_commit:
            args.append("--no-ff")
        args.extend(["--", safe_source])
        res = await self._ctx.run_git(repo_dir, args, check=False)
        await self._raise_if_merge_conflict(repo_dir, res)

        merge_head = await self._ctx.read_git_file(repo_dir, "MERGE_HEAD")
        if merge_head is None:
            sha = (await self._ctx.run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
            return GitMergeResult(
                worktree_id=worktree_id,
                repo_path=norm_rel,
                commit_sha=sha,
                source_branch=safe_source,
                target_branch=target_branch,
                strategy="merge",
                fast_forward=(sha != head_before),
                stripped_coauthors_count=0,
            )

        raw_msg = message if message is not None else (await self._ctx.read_git_file(repo_dir, "MERGE_MSG"))
        if raw_msg is None or not raw_msg.strip():
            raw_msg = f"Merge branch '{safe_source}'"
        final_msg = raw_msg
        stripped_count = 0
        if strip_coauthors:
            final_msg, stripped_count = strip_agent_coauthors(raw_msg)
        if not final_msg.strip():
            final_msg = f"Merge branch '{safe_source}'"

        await self._ctx.run_git(repo_dir, ["commit", "-F", "-"], stdin_data=final_msg.encode("utf-8"))
        sha = (await self._ctx.run_git(repo_dir, ["rev-parse", "HEAD"])).stdout_text.strip()
        self._ctx.emit_global(
            "git",
            worktree_id,
            "updated",
            payload={"action": "merge", "strategy": "merge", "commit_sha": sha},
            scope={"worktree_id": worktree_id},
        )
        return GitMergeResult(
            worktree_id=worktree_id,
            repo_path=norm_rel,
            commit_sha=sha,
            source_branch=safe_source,
            target_branch=target_branch,
            strategy="merge",
            fast_forward=False,
            stripped_coauthors_count=stripped_count,
        )


__all__ = ["GitMutationOps"]
