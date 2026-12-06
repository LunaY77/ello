# pyright: strict
"""Git 域共享执行上下文：子进程命令封装、仓库定位、实体守卫与全局事件推送。"""

from __future__ import annotations

import asyncio
import os
import stat
from collections.abc import Sequence
from pathlib import Path
from typing import Literal
from weakref import WeakValueDictionary

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.models.bot import BotRow
from ello.models.workspace import ProjectRow, WorktreeRow
from ello.services.realtime import RealtimeHub
from ello.services.workspace._subprocess import (
    CommandResult,
    SubprocessRunner,
    classify_git_error,
    detect_git_provider,
    redact_url_credentials,
    resolve_contained_path_sync,
    run_subprocess,
)
from ello.services.workspace.errors import (
    GitCommandError,
    NotAGitRepositoryError,
    WorkspaceConflictError,
)
from ello.services.workspace.git.models import NestedRepoInfo
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository


def _read_git_file_is_worktree(marker: str) -> bool:
    try:
        with open(marker, "rb") as fh:
            head = fh.read(256)
    except OSError:
        return False
    return head.lstrip().lower().startswith(b"gitdir:")


def detect_git_marker_sync(dir_path: str) -> tuple[bool, bool]:
    """判断目录是否含 `.git` 目录或 `gitdir:` 文件，返回 `(is_git_repo, is_worktree)`。"""
    marker = os.path.join(dir_path, ".git")
    try:
        st = os.lstat(marker)
    except OSError:
        return (False, False)
    if stat.S_ISDIR(st.st_mode):
        return (True, False)
    if stat.S_ISREG(st.st_mode) and _read_git_file_is_worktree(marker):
        return (True, True)
    return (False, False)


class GitCommandRunner:
    """Git 域各子模块共享的底层上下文（DB、仓储、Git CLI 执行器与事件总线）。"""

    def __init__(
        self,
        db: Database,
        *,
        projects: ProjectRepository,
        worktrees: WorktreeRepository,
        hub: RealtimeHub | None = None,
        runner: SubprocessRunner | None = None,
    ) -> None:
        self.db = db
        self.projects = projects
        self.worktrees = worktrees
        self.hub = hub
        self.runner: SubprocessRunner = runner or run_subprocess
        self._repo_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()

    def repo_lock(self, repo_dir: str | Path) -> asyncio.Lock:
        """返回按规范化 `repo_dir` 隔离的异步写锁，串行化同一仓库的全部 Git 写操作。"""
        key = os.path.realpath(str(repo_dir))
        lock = self._repo_locks.get(key)
        if lock is None:
            lock = asyncio.Lock()
            self._repo_locks[key] = lock
        return lock

    async def run_git(
        self,
        cwd: str | Path,
        args: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
        check: bool = True,
    ) -> CommandResult:
        """统一执行无 shell 注入的异步 Git CLI 子进程并分类错误码。"""
        argv = ["git", "-c", "core.quotepath=false", *args]
        try:
            result = await self.runner(argv, cwd=cwd, stdin_data=stdin_data, timeout=timeout)
        except TimeoutError as exc:
            raise GitCommandError(
                f"Git command timed out after {timeout:.0f}s.",
                error_code="GIT_TIMEOUT",
                http_status=504,
                retryable=True,
                details={"command": args[0] if args else "git"},
            ) from exc
        if check and result.returncode != 0:
            stderr = result.stderr_text.strip()
            code, status, retryable = classify_git_error(stderr)
            raise GitCommandError(
                stderr or f"git {' '.join(args[:2])} failed with exit code {result.returncode}.",
                error_code=code,
                http_status=status,
                retryable=retryable,
                details={"returncode": result.returncode, "stderr": stderr},
            )
        return result

    def emit_global(
        self,
        entity: str,
        entity_id: str,
        op: Literal["created", "updated", "deleted"],
        *,
        revision: int | None = None,
        payload: dict[str, JsonValue] | None = None,
        scope: dict[str, str] | None = None,
        event: str = "entity.changed",
    ) -> None:
        """向全局实时总线广播工作区实体增量变更。"""
        if self.hub is None or self.hub.is_closed:
            return
        self.hub.publish_global(
            entity,
            entity_id,
            op,
            revision=revision,
            payload=payload,
            scope=scope,
            event=event,
        )

    async def detect_default_branch(self, repo_real: str, *, fallback_branch: str | None = None) -> str | None:
        """探测仓库默认分支（优先 `origin/HEAD`，其次 `main`/`master`）。"""
        sym = await self.run_git(
            repo_real,
            ["symbolic-ref", "--short", "refs/remotes/origin/HEAD"],
            check=False,
            timeout=10.0,
        )
        if sym.returncode == 0:
            raw = sym.stdout_text.strip()
            if raw.startswith("origin/"):
                return raw[len("origin/") :]
            if raw:
                return raw
        for candidate in ("main", "master"):
            check_ref = await self.run_git(
                repo_real,
                ["rev-parse", "--verify", f"refs/heads/{candidate}"],
                check=False,
                timeout=10.0,
            )
            if check_ref.returncode == 0:
                return candidate
        return fallback_branch

    async def inspect_repo(self, rel_path: str, repo_real: str, is_worktree: bool) -> NestedRepoInfo:
        """探测单个仓库的当前分支、默认分支、脱敏远端地址、托管平台与脏状态。"""
        branch_res = await self.run_git(repo_real, ["symbolic-ref", "--short", "HEAD"], check=False, timeout=10.0)
        branch = branch_res.stdout_text.strip() if branch_res.returncode == 0 else ""
        if not branch:
            short_res = await self.run_git(repo_real, ["rev-parse", "--short", "HEAD"], check=False, timeout=10.0)
            branch = short_res.stdout_text.strip() if short_res.returncode == 0 else ""

        default_branch = await self.detect_default_branch(repo_real, fallback_branch=branch or None)
        remote_res = await self.run_git(repo_real, ["remote", "get-url", "origin"], check=False, timeout=10.0)
        raw_remote = remote_res.stdout_text.strip() if remote_res.returncode == 0 else ""
        remote_url = redact_url_credentials(raw_remote) if raw_remote else None
        provider = detect_git_provider(remote_url)

        dirty_res = await self.run_git(repo_real, ["status", "--porcelain"], check=False, timeout=10.0)
        is_dirty = dirty_res.returncode == 0 and bool(dirty_res.stdout_text.strip())

        return NestedRepoInfo(
            rel_path=rel_path,
            path=repo_real,
            branch=branch,
            default_branch=default_branch,
            remote_url=remote_url,
            git_provider=provider,
            is_dirty=is_dirty,
            is_worktree=is_worktree,
        )

    async def require_project_row(self, project_id: str) -> ProjectRow:
        """查询并断言目标 Project 存在。"""
        row = await self.projects.get(project_id)
        if row is None:
            raise ResourceNotFoundError(entity="project", entity_id=project_id)
        return row

    async def require_worktree_row(self, worktree_id: str) -> WorktreeRow:
        """查询并断言目标 Worktree 存在。"""
        row = await self.worktrees.get(worktree_id)
        if row is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)
        return row

    async def require_active_bot(self, bot_id: str) -> BotRow:
        """查询并断言目标 Bot 存在且未归档。"""
        async with self.db.read_session() as session:
            bot = await session.get(BotRow, bot_id)
        if bot is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        if bot.archived_at is not None:
            raise WorkspaceConflictError(
                f"Target bot '{bot_id}' is archived.",
                details={"bot_id": bot_id},
            )
        return bot

    async def resolve_project_repo_dir(self, project: ProjectRow, repo_rel_path: str) -> str:
        """在 Project 根目录下定位并校验子仓绝对路径。"""
        target = await asyncio.to_thread(
            resolve_contained_path_sync,
            project.root_path,
            repo_rel_path,
            label="repo_path",
        )
        is_git, _ = await asyncio.to_thread(detect_git_marker_sync, target)
        if not is_git:
            raise NotAGitRepositoryError(
                f"Directory is not a Git repository: {repo_rel_path or '.'}",
                details={"repo_path": repo_rel_path},
            )
        return target

    async def resolve_worktree_repo_dir(self, worktree_id: str, repo_path: str | None) -> tuple[str, str]:
        """在 Worktree 目录下定位目标仓库并返回 `(repo_dir, normalized_rel_path)`。"""
        wt = await self.require_worktree_row(worktree_id)
        rel = "" if repo_path is None else repo_path.strip().replace("\\", "/").strip("/")
        target = (
            await asyncio.to_thread(resolve_contained_path_sync, wt.path, rel, label="repo_path") if rel else wt.path
        )
        is_git, _ = await asyncio.to_thread(detect_git_marker_sync, target)
        if not is_git:
            raise NotAGitRepositoryError(
                f"Worktree path is not a Git repository: {rel or '.'}",
                details={"worktree_id": worktree_id, "repo_path": rel},
            )
        return (target, rel)

    async def read_git_file(self, repo_dir: str, filename: str) -> str | None:
        """读取仓库 `.git` 目录下的内部状态文件（如 `MERGE_HEAD`/`MERGE_MSG`/`SQUASH_MSG`）。"""
        git_dir_res = await self.run_git(repo_dir, ["rev-parse", "--git-dir"], check=False)
        if git_dir_res.returncode != 0:
            return None
        git_dir_raw = git_dir_res.stdout_text.strip()
        git_dir = git_dir_raw if os.path.isabs(git_dir_raw) else os.path.join(repo_dir, git_dir_raw)
        target = os.path.join(git_dir, filename)

        def _read() -> str | None:
            if not os.path.isfile(target):
                return None
            with open(target, encoding="utf-8", errors="replace") as fh:
                return fh.read()

        return await asyncio.to_thread(_read)


__all__ = ["GitCommandRunner", "detect_git_marker_sync"]
