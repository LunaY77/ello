# pyright: strict
"""轻量 `GitService` 门面：将 Project / Worktree / Status / Diff / Mutation 操作统一编排暴露。"""

from __future__ import annotations

from collections.abc import Sequence
from pathlib import Path

from ello.core.database import Database
from ello.models.enums import KanbanStatus, WorktreeLeaseMode
from ello.models.workspace import WorktreeLeaseRow
from ello.services.realtime import RealtimeHub
from ello.services.workspace._subprocess import GitProvider, SubprocessRunner
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.git.diff import GitDiffOps
from ello.services.workspace.git.hunks import CommitDraftGenerator, GitHunkOps
from ello.services.workspace.git.models import (
    GitCheckpointRestoreResult,
    GitCheckpointResult,
    GitCommitMessageDraftResult,
    GitCommitResult,
    GitDiffResult,
    GitDiscardResult,
    GitMergeResult,
    GitPushResult,
    GitStatusResult,
    GitWorktreeListItem,
    HandoverHarnessPolicy,
    LinkedRef,
    MergeStrategy,
    NestedRepoInfo,
    OnWorktreeSleepCallback,
    ProjectInfo,
    WorktreeHandoverResult,
    WorktreeInfo,
)
from ello.services.workspace.git.operations import GitMutationOps
from ello.services.workspace.git.projects import GitProjectOps
from ello.services.workspace.git.runner import GitCommandRunner
from ello.services.workspace.git.status import GitStatusOps
from ello.services.workspace.git.worktree import GitWorktreeOps
from ello.services.workspace.repository import (
    UNSET,
    ProjectRepository,
    Unset,
    WorktreeRepository,
)


class GitService:
    """Ello Project/Worktree 与 Git 研发基础设施服务门面（全异步子进程 + 零长事务）。"""

    def __init__(
        self,
        db: Database,
        *,
        browser: DirectoryBrowser | None = None,
        hub: RealtimeHub | None = None,
        worktrees_base_dir: str | Path | None = None,
        runner: SubprocessRunner | None = None,
        on_worktree_sleep: OnWorktreeSleepCallback | None = None,
        draft_generator: CommitDraftGenerator | None = None,
    ) -> None:
        self._db = db
        self._projects_repo = ProjectRepository(db)
        self._worktrees_repo = WorktreeRepository(db)
        self._ctx = GitCommandRunner(
            db,
            projects=self._projects_repo,
            worktrees=self._worktrees_repo,
            hub=hub,
            runner=runner,
        )
        self._status_ops = GitStatusOps(self._ctx)
        self._diff_ops = GitDiffOps(self._ctx)
        self._mutation_ops = GitMutationOps(self._ctx, self._status_ops)
        self._hunk_ops = GitHunkOps(
            self._ctx,
            self._status_ops,
            self._mutation_ops,
            draft_generator=draft_generator,
        )
        self._project_ops = GitProjectOps(self._ctx, self._status_ops, browser=browser)
        self._worktree_ops = GitWorktreeOps(
            self._ctx,
            worktrees_base_dir=Path(worktrees_base_dir) if worktrees_base_dir is not None else None,
            on_worktree_sleep=on_worktree_sleep,
        )

    @property
    def db(self) -> Database:
        """返回绑定的控制面数据库实例。"""
        return self._db

    async def discover_nested_repos(
        self,
        root_path: str | Path,
        *,
        max_depth: int = 8,
        max_repos: int = 200,
    ) -> list[NestedRepoInfo]:
        """递归发现项目目录树中的全部 Git 仓库。"""
        return await self._status_ops.discover_nested_repos(root_path, max_depth=max_depth, max_repos=max_repos)

    async def register_project(
        self,
        *,
        root_path: str,
        name: str | None = None,
        default_bot_id: str | None = None,
        host_id: str = "local",
    ) -> ProjectInfo:
        """注册本地目录为受管 Project 并原子创建主 Worktree。"""
        return await self._project_ops.register_project(
            root_path=root_path,
            name=name,
            default_bot_id=default_bot_id,
            host_id=host_id,
        )

    async def get_project(self, project_id: str) -> ProjectInfo:
        """查询单个受管 Project。"""
        return await self._project_ops.get_project(project_id)

    async def list_projects(
        self,
        *,
        include_archived: bool = False,
        cursor: str | None = None,
        limit: int = 50,
    ) -> tuple[list[ProjectInfo], str | None, bool]:
        """按游标分页列举受管 Project。"""
        return await self._project_ops.list_projects(include_archived=include_archived, cursor=cursor, limit=limit)

    async def update_project(
        self,
        project_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        default_bot_id: str | Unset | None = UNSET,
        default_branch: str | Unset | None = UNSET,
        archived_at: str | Unset | None = UNSET,
        gh_account_json: str | Unset | None = UNSET,
    ) -> ProjectInfo:
        """按乐观锁更新 Project 元数据。"""
        return await self._project_ops.update_project(
            project_id,
            expected_revision=expected_revision,
            name=name,
            default_bot_id=default_bot_id,
            default_branch=default_branch,
            archived_at=archived_at,
            gh_account_json=gh_account_json,
        )

    async def delete_project(self, project_id: str) -> None:
        """从控制面取消托管指定 Project。"""
        await self._project_ops.delete_project(project_id)

    async def list_project_repos(self, project_id: str) -> list[NestedRepoInfo]:
        """检查并返回 Project 根仓与嵌套子仓状态。"""
        return await self._status_ops.list_project_repos(project_id)

    async def rescan_project_repos(self, project_id: str) -> tuple[ProjectInfo, list[NestedRepoInfo]]:
        """重新扫描并持久化项目嵌套仓库清单。"""
        return await self._status_ops.rescan_project_repos(project_id)

    async def list_worktrees(
        self,
        project_id: str,
        *,
        hide_bot_workspaces: bool = False,
        cursor: str | None = None,
        limit: int = 50,
    ) -> tuple[list[WorktreeInfo], str | None, bool]:
        """按 Project 游标分页查询 Worktree 列表。"""
        return await self._worktree_ops.list_worktrees(
            project_id,
            hide_bot_workspaces=hide_bot_workspaces,
            cursor=cursor,
            limit=limit,
        )

    async def get_worktree(self, worktree_id: str) -> WorktreeInfo:
        """查询单个 Worktree 详情。"""
        return await self._worktree_ops.get_worktree(worktree_id)

    async def list_git_worktrees(self, project_id: str, *, repo_rel_path: str = "") -> list[GitWorktreeListItem]:
        """返回底层 Git Worktree 列表。"""
        return await self._worktree_ops.list_git_worktrees(project_id, repo_rel_path=repo_rel_path)

    async def prune_worktrees(self, project_id: str, *, repo_rel_path: str | None = None) -> list[str]:
        """执行 `git worktree prune`。"""
        return await self._worktree_ops.prune_worktrees(project_id, repo_rel_path=repo_rel_path)

    async def create_worktree(
        self,
        project_id: str,
        *,
        branch: str,
        base_branch: str | None = None,
        create_branch: bool = True,
        start_from_remote: bool = False,
        repo_rel_paths: Sequence[str] | None = None,
        display_name: str | None = None,
        emoji: str | None = None,
        owner_bot_id: str | None = None,
        parent_worktree_id: str | None = None,
    ) -> list[WorktreeInfo]:
        """单仓或多仓协调创建 Git Worktree。"""
        return await self._worktree_ops.create_worktree(
            project_id,
            branch=branch,
            base_branch=base_branch,
            create_branch=create_branch,
            start_from_remote=start_from_remote,
            repo_rel_paths=repo_rel_paths,
            display_name=display_name,
            emoji=emoji,
            owner_bot_id=owner_bot_id,
            parent_worktree_id=parent_worktree_id,
        )

    async def update_worktree(
        self,
        worktree_id: str,
        *,
        expected_revision: int,
        display_name: str | Unset | None = UNSET,
        emoji: str | Unset | None = UNSET,
        kanban_status: KanbanStatus | Unset = UNSET,
        notes_md: str | Unset = UNSET,
        pr_url: str | Unset | None = UNSET,
        linked_refs: Sequence[LinkedRef] | Unset = UNSET,
        parent_worktree_id: str | Unset | None = UNSET,
    ) -> WorktreeInfo:
        """按乐观锁更新 Worktree 元数据。"""
        return await self._worktree_ops.update_worktree(
            worktree_id,
            expected_revision=expected_revision,
            display_name=display_name,
            emoji=emoji,
            kanban_status=kanban_status,
            notes_md=notes_md,
            pr_url=pr_url,
            linked_refs=linked_refs,
            parent_worktree_id=parent_worktree_id,
        )

    async def delete_worktree(
        self,
        worktree_id: str,
        *,
        force: bool = False,
        delete_branch: bool = False,
    ) -> None:
        """移除非主 Git Worktree。"""
        await self._worktree_ops.delete_worktree(worktree_id, force=force, delete_branch=delete_branch)

    async def acquire_worktree_lease(
        self,
        worktree_id: str,
        *,
        holder_dispatch_id: str | None = None,
        holder_session_id: str | None = None,
        mode: WorktreeLeaseMode = "exclusive",
        expires_at: str | None = None,
    ) -> WorktreeLeaseRow:
        """申请 Worktree 排他/共享只读租约。"""
        return await self._worktree_ops.acquire_lease(
            worktree_id,
            holder_dispatch_id=holder_dispatch_id,
            holder_session_id=holder_session_id,
            mode=mode,
            expires_at=expires_at,
        )

    async def get_worktree_lease(self, worktree_id: str) -> WorktreeLeaseRow | None:
        """查询 Worktree 当前有效租约。"""
        return await self._worktree_ops.get_lease(worktree_id)

    async def list_worktree_leases(self, worktree_id: str) -> list[WorktreeLeaseRow]:
        """查询 Worktree 全部有效租约（支持多只读持有者）。"""
        return await self._worktree_ops.list_leases(worktree_id)

    async def get_worktree_leases_batch(self, worktree_ids: Sequence[str]) -> dict[str, list[WorktreeLeaseRow]]:
        """批量查询多个 Worktree 的有效租约（单次 `IN` 查询，消除 N+1）。"""
        return await self._worktree_ops.get_leases_for_worktrees(worktree_ids)

    async def release_worktree_lease(
        self,
        worktree_id: str,
        *,
        holder_dispatch_id: str | None = None,
        holder_session_id: str | None = None,
        force: bool = False,
    ) -> bool:
        """释放指定 Worktree 租约。"""
        return await self._worktree_ops.release_lease(
            worktree_id,
            holder_dispatch_id=holder_dispatch_id,
            holder_session_id=holder_session_id,
            force=force,
        )

    async def release_leases_for_dispatch(self, dispatch_id: str) -> int:
        """释放指定 Dispatch 持有的全部 Worktree 租约。"""
        return await self._worktree_ops.release_leases_for_dispatch(dispatch_id)

    async def sleep_worktree(self, worktree_id: str, *, expected_revision: int | None = None) -> WorktreeInfo:
        """休眠指定 Worktree。"""
        return await self._worktree_ops.sleep_worktree(worktree_id, expected_revision=expected_revision)

    async def wake_worktree(self, worktree_id: str, *, expected_revision: int | None = None) -> WorktreeInfo:
        """唤醒处于休眠态的 Worktree。"""
        return await self._worktree_ops.wake_worktree(worktree_id, expected_revision=expected_revision)

    async def handover_worktree(
        self,
        worktree_id: str,
        *,
        target_bot_id: str,
        instruction: str | None = None,
        harness_policy: HandoverHarnessPolicy = "keep_current",
        expected_revision: int | None = None,
    ) -> WorktreeHandoverResult:
        """零中断移交 Worktree 及其活跃会话至目标 Bot。"""
        return await self._worktree_ops.handover_worktree(
            worktree_id,
            target_bot_id=target_bot_id,
            instruction=instruction,
            harness_policy=harness_policy,
            expected_revision=expected_revision,
        )

    async def get_status(self, worktree_id: str, *, repo_path: str | None = None) -> GitStatusResult:
        """执行 `git status --porcelain=v2 --branch -z -uall` 并返回结构化状态。"""
        return await self._status_ops.get_status(worktree_id, repo_path=repo_path)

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
        """计算 5 维作用域 Diff。"""
        return await self._diff_ops.get_diff(
            worktree_id,
            scope=scope,
            repo_path=repo_path,
            base_ref=base_ref,
            exclude_tests=exclude_tests,
            path=path,
            include_hunks=include_hunks,
        )

    async def stage_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """暂存指定路径或全部改动。"""
        return await self._mutation_ops.stage_files(worktree_id, paths=paths, all_files=all_files, repo_path=repo_path)

    async def unstage_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """取消暂存指定路径或全部改动。"""
        return await self._mutation_ops.unstage_files(
            worktree_id,
            paths=paths,
            all_files=all_files,
            repo_path=repo_path,
        )

    async def commit(
        self,
        worktree_id: str,
        *,
        message: str,
        strip_agent_coauthors: bool = True,
        amend: bool = False,
        allow_empty: bool = False,
        repo_path: str | None = None,
    ) -> GitCommitResult:
        """执行 Git 提交（默认自动剥离 AI 署名行）。"""
        return await self._mutation_ops.commit(
            worktree_id,
            message=message,
            strip_agent_coauthors_flag=strip_agent_coauthors,
            amend=amend,
            allow_empty=allow_empty,
            repo_path=repo_path,
        )

    async def merge(
        self,
        worktree_id: str,
        *,
        source_branch: str,
        strategy: MergeStrategy = "merge",
        message: str | None = None,
        strip_agent_coauthors: bool = True,
        no_ff: bool = False,
        repo_path: str | None = None,
    ) -> GitMergeResult:
        """合并或 Squash 指定分支。"""
        return await self._mutation_ops.merge(
            worktree_id,
            source_branch=source_branch,
            strategy=strategy,
            message=message,
            strip_agent_coauthors_flag=strip_agent_coauthors,
            no_ff=no_ff,
            repo_path=repo_path,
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
        """显式触发 `git push`。"""
        return await self._mutation_ops.push(
            worktree_id,
            remote=remote,
            branch=branch,
            set_upstream=set_upstream,
            force_with_lease=force_with_lease,
            repo_path=repo_path,
        )

    async def create_checkpoint(
        self,
        worktree_id: str,
        *,
        message: str = "ello-checkpoint",
        repo_path: str | None = None,
    ) -> GitCheckpointResult:
        """生成非侵入轻量轮次快照。"""
        return await self._mutation_ops.create_checkpoint(worktree_id, message=message, repo_path=repo_path)

    async def restore_checkpoint(
        self,
        worktree_id: str,
        *,
        checkpoint_ref: str,
        create_backup: bool = True,
        clean_untracked: bool = False,
        repo_path: str | None = None,
    ) -> GitCheckpointRestoreResult:
        """将工作区精准回滚到指定 Checkpoint 快照。"""
        return await self._mutation_ops.restore_checkpoint(
            worktree_id,
            checkpoint_ref=checkpoint_ref,
            create_backup=create_backup,
            clean_untracked=clean_untracked,
            repo_path=repo_path,
        )

    async def stage_hunk(
        self,
        worktree_id: str,
        *,
        patch: str,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """校验补丁安全性后暂存单个 Hunk。"""
        return await self._hunk_ops.stage_hunk(worktree_id, patch=patch, repo_path=repo_path)

    async def unstage_hunk(
        self,
        worktree_id: str,
        *,
        patch: str,
        repo_path: str | None = None,
    ) -> GitStatusResult:
        """校验补丁安全性后取消暂存单个 Hunk。"""
        return await self._hunk_ops.unstage_hunk(worktree_id, patch=patch, repo_path=repo_path)

    async def discard_hunk(
        self,
        worktree_id: str,
        *,
        patch: str,
        repo_path: str | None = None,
    ) -> GitDiscardResult:
        """校验无活跃 Run 并创建备份 Checkpoint 后丢弃单个 Hunk。"""
        return await self._hunk_ops.discard_hunk(worktree_id, patch=patch, repo_path=repo_path)

    async def discard_files(
        self,
        worktree_id: str,
        *,
        paths: Sequence[str] | None = None,
        all_files: bool = False,
        include_untracked: bool = False,
        repo_path: str | None = None,
    ) -> GitDiscardResult:
        """校验无活跃 Run 并创建备份 Checkpoint 后丢弃指定或全部文件改动。"""
        return await self._hunk_ops.discard_files(
            worktree_id,
            paths=paths,
            all_files=all_files,
            include_untracked=include_untracked,
            repo_path=repo_path,
        )

    async def draft_commit_message(
        self,
        worktree_id: str,
        *,
        hint: str | None = None,
        repo_path: str | None = None,
    ) -> GitCommitMessageDraftResult:
        """仅生成 Conventional Commit 草稿（不执行提交，严格剥离 AI 署名行）。"""
        return await self._hunk_ops.draft_commit_message(worktree_id, hint=hint, repo_path=repo_path)

    async def get_worktree_repo_context(
        self,
        worktree_id: str,
        *,
        repo_path: str | None = None,
    ) -> tuple[str, str, str, str | None, GitProvider | None]:
        """查询 Worktree 对应仓库的 `(repo_dir, repo_rel, branch, remote_url, provider)`。"""
        return await self._status_ops.get_worktree_repo_context(worktree_id, repo_path=repo_path)


__all__ = ["GitService"]
