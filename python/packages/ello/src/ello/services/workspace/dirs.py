# pyright: strict
"""安全本地目录浏览、异步 `git clone` 进度追踪与 `git init` 初始化服务。"""

from __future__ import annotations

import asyncio
import os
import re
import shutil
from collections import OrderedDict
from collections.abc import Sequence
from pathlib import Path

from pydantic import JsonValue

from ello.core.errors import DomainError, ResourceNotFoundError
from ello.core.logging import log
from ello.models.enums import generate_id
from ello.services.realtime import RealtimeHub
from ello.services.workspace._subprocess import (
    build_safe_subprocess_env,
    is_within_roots,
    normalize_allowed_roots,
    resolve_browse_path_sync,
    utc_iso_now,
    validate_git_ref_arg,
    validate_single_name,
)
from ello.services.workspace.dirs_models import (
    DEFAULT_CLONE_TIMEOUT_SEC,
    DEFAULT_GIT_DETECT_CONCURRENCY,
    DEFAULT_MAX_LIST_ENTRIES,
    DEFAULT_MAX_RETAINED_CLONE_JOBS,
    MAX_STDERR_TAIL_BYTES,
    CloneErrorReason,
    CloneJob,
    CloneJobStatus,
    DirectoryEntry,
    DirectoryListing,
    GitInitResult,
    OnClonedCallback,
    classify_clone_error,
    cleanup_clone_failure,
    derive_repo_name_from_url,
    exists_and_is_dir_sync,
    inspect_dir_entry_sync,
    parse_progress_line,
    prepare_init_dir_sync,
    run_git_init,
    scan_dir_candidates_sync,
    validate_clone_url_sync,
    write_init_files_sync,
)
from ello.services.workspace.errors import (
    InvalidWorkspacePathError,
    PathAccessDeniedError,
    WorkspaceConflictError,
    WorkspaceError,
)


class DirectoryBrowser:
    """安全本机目录浏览、异步 `git clone` 与 `git init` 服务。"""

    def __init__(
        self,
        *,
        allowed_browse_roots: Sequence[str | Path] | None = None,
        max_entries: int = DEFAULT_MAX_LIST_ENTRIES,
        git_detect_concurrency: int = DEFAULT_GIT_DETECT_CONCURRENCY,
        clone_timeout_sec: float = DEFAULT_CLONE_TIMEOUT_SEC,
        max_retained_jobs: int = DEFAULT_MAX_RETAINED_CLONE_JOBS,
        hub: RealtimeHub | None = None,
    ) -> None:
        if max_entries < 1:
            raise ValueError("max_entries must be >= 1")
        if git_detect_concurrency < 1:
            raise ValueError("git_detect_concurrency must be >= 1")
        if clone_timeout_sec <= 0:
            raise ValueError("clone_timeout_sec must be > 0")
        if max_retained_jobs < 1:
            raise ValueError("max_retained_jobs must be >= 1")
        self._allowed_roots = normalize_allowed_roots(allowed_browse_roots)
        self._max_entries = max_entries
        self._git_detect_concurrency = git_detect_concurrency
        self._clone_timeout_sec = clone_timeout_sec
        self._max_retained_jobs = max_retained_jobs
        self._hub = hub
        self._jobs: OrderedDict[str, CloneJob] = OrderedDict()
        self._tasks: dict[str, asyncio.Task[None]] = {}
        self._pending_targets: set[str] = set()

    @property
    def allowed_roots(self) -> tuple[str, ...]:
        """当前生效的规范化允许浏览根目录集合。"""
        return self._allowed_roots

    @property
    def active_clone_count(self) -> int:
        """当前运行中的异步克隆任务数量。"""
        return len(self._tasks)

    async def normalize_dir_path(self, raw_path: str | None) -> str:
        """展开 `~` 与符号链接并校验路径存在、为目录且严格位于允许根目录下。"""
        real_path = await asyncio.to_thread(resolve_browse_path_sync, raw_path, self._allowed_roots)
        exists, is_dir = await asyncio.to_thread(exists_and_is_dir_sync, real_path)
        if not exists:
            raise ResourceNotFoundError(entity="directory", entity_id=real_path)
        if not is_dir:
            raise InvalidWorkspacePathError(
                "Target path is not a directory.",
                details={"path": real_path},
            )
        return real_path

    async def list_dirs(
        self,
        raw_path: str | None = None,
        *,
        include_hidden: bool = False,
        limit: int | None = None,
    ) -> DirectoryListing:
        """安全列举目标目录的直接子目录（上限 500 项），并发检测 `.git` 仓库与 Worktree。"""
        if limit is not None and limit < 1:
            raise InvalidWorkspacePathError("limit must be >= 1.", details={"field": "limit"})
        effective_limit = min(limit, self._max_entries) if limit is not None else self._max_entries
        real_path = await self.normalize_dir_path(raw_path)

        candidates = await asyncio.to_thread(
            scan_dir_candidates_sync,
            real_path,
            self._allowed_roots,
            include_hidden,
        )
        truncated = len(candidates) > effective_limit
        selected = candidates[:effective_limit]

        sem = asyncio.Semaphore(self._git_detect_concurrency)

        async def _inspect(entry_name: str, entry_real: str) -> DirectoryEntry:
            async with sem:
                return await asyncio.to_thread(inspect_dir_entry_sync, entry_name, entry_real)

        entries = list(await asyncio.gather(*(_inspect(n, p) for n, p in selected)))

        raw_parent = os.path.dirname(real_path)
        parent: str | None = (
            raw_parent if raw_parent != real_path and is_within_roots(raw_parent, self._allowed_roots) else None
        )
        return DirectoryListing(
            path=real_path,
            parent=parent,
            entries=entries,
            truncated=truncated,
            roots=list(self._navigable_roots()),
        )

    def _navigable_roots(self) -> tuple[str, ...]:
        """返回去重后的顶层可切换根目录列表（剔除已被更上层根目录包含的子根，如 `C:\\Users\\me` 归并至 `C:\\`）。"""
        top_roots: list[str] = []
        for idx, candidate in enumerate(self._allowed_roots):
            others = [other for j, other in enumerate(self._allowed_roots) if j != idx]
            if others and is_within_roots(candidate, others):
                continue
            top_roots.append(candidate)
        return tuple(top_roots) if top_roots else self._allowed_roots

    async def init_repository(
        self,
        *,
        parent_dir: str,
        name: str,
        default_branch: str = "main",
        create_gitignore: bool = False,
        gitignore_content: str | None = None,
        create_readme: bool = False,
        readme_content: str | None = None,
    ) -> GitInitResult:
        """在允许的父目录下创建新目录并执行 `git init`（可选生成 `.gitignore` 与 `README.md`）。"""
        parent_real = await self.normalize_dir_path(parent_dir)
        safe_name = validate_single_name(name, label="name")
        safe_branch = validate_git_ref_arg(default_branch, label="default_branch")
        target_real = await asyncio.to_thread(prepare_init_dir_sync, parent_real, safe_name, self._allowed_roots)

        try:
            await run_git_init(target_real, safe_branch)
            created_files = await asyncio.to_thread(
                write_init_files_sync,
                target_real,
                safe_name,
                create_gitignore,
                gitignore_content,
                create_readme,
                readme_content,
            )
        except Exception:
            await asyncio.to_thread(shutil.rmtree, target_real, True)
            raise

        return GitInitResult(
            path=target_real,
            name=safe_name,
            branch=safe_branch,
            created_files=created_files,
        )

    def _store_job(self, job: CloneJob) -> None:
        self._jobs[job.job_id] = job
        self._jobs.move_to_end(job.job_id)
        while len(self._jobs) > self._max_retained_jobs:
            evict_id, evict_job = next(iter(self._jobs.items()))
            if evict_id in self._tasks or evict_job.status in ("queued", "running"):
                break
            self._jobs.popitem(last=False)

    def _emit_clone_event(self, job: CloneJob, event_name: str) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        payload: dict[str, JsonValue] = {
            "job_id": job.job_id,
            "git_url": job.git_url,
            "target_path": job.target_path,
            "name": job.name,
            "status": job.status,
            "stage": job.stage,
            "progress_pct": job.progress_pct,
            "project_id": job.project_id,
            "error_code": job.error_code,
            "error_message": job.error_message,
        }
        scope: dict[str, str] = {"job_id": job.job_id}
        if job.project_id is not None:
            scope["project_id"] = job.project_id
        self._hub.publish_global(
            "project",
            job.project_id or job.job_id,
            "created" if event_name == "project.clone_completed" else "updated",
            event=event_name,
            payload=payload,
            scope=scope,
        )

    def get_clone_job(self, job_id: str) -> CloneJob | None:
        """按 `job_id` 查询异步克隆作业状态。"""
        return self._jobs.get(job_id)

    async def start_clone(
        self,
        *,
        git_url: str,
        parent_dir: str,
        name: str | None = None,
        default_bot_id: str | None = None,
        on_cloned: OnClonedCallback | None = None,
    ) -> CloneJob:
        """启动异步 `git clone` 后台作业（`GIT_TERMINAL_PROMPT=0`），通过 Global SSE 推送进度与鉴权错误。"""
        parent_real = await self.normalize_dir_path(parent_dir)
        exec_url, redacted_url = await asyncio.to_thread(validate_clone_url_sync, git_url, self._allowed_roots)
        safe_name = (
            validate_single_name(name, label="name") if name is not None else derive_repo_name_from_url(exec_url)
        )
        target_joined = os.path.join(parent_real, safe_name)

        if await asyncio.to_thread(os.path.lexists, target_joined):
            raise WorkspaceConflictError(
                f"Target clone directory already exists: {safe_name}",
                details={"path": target_joined},
            )
        target_real = await asyncio.to_thread(os.path.realpath, target_joined)
        if not is_within_roots(target_real, self._allowed_roots):
            raise PathAccessDeniedError(
                "Target clone path is outside allowed browse roots.",
                details={"path": target_joined},
            )
        if target_real in self._pending_targets:
            raise WorkspaceConflictError(
                f"Another clone job is already targeting: {safe_name}",
                details={"path": target_real},
            )

        now = utc_iso_now()
        job = CloneJob(
            job_id=generate_id("clone_"),
            git_url=redacted_url,
            target_path=target_real,
            name=safe_name,
            default_bot_id=default_bot_id,
            status="queued",
            stage="queued",
            progress_pct=0,
            created_at=now,
            updated_at=now,
        )
        self._store_job(job)
        self._pending_targets.add(target_real)

        task = asyncio.create_task(
            self._run_clone_task(
                job.job_id,
                exec_url,
                target_joined,
                target_real,
                safe_name,
                default_bot_id,
                on_cloned,
            ),
            name=f"workspace-clone:{job.job_id}",
        )
        self._tasks[job.job_id] = task
        task.add_done_callback(lambda _t, jid=job.job_id, treal=target_real: self._on_clone_task_done(jid, treal))
        return job

    def _on_clone_task_done(self, job_id: str, target_real: str) -> None:
        self._tasks.pop(job_id, None)
        self._pending_targets.discard(target_real)

    async def wait_clone_job(self, job_id: str, *, timeout: float | None = None) -> CloneJob:
        """等待指定克隆作业结束并返回终态快照。"""
        task = self._tasks.get(job_id)
        if task is not None:
            await asyncio.wait_for(asyncio.shield(task), timeout=timeout)
        job = self._jobs.get(job_id)
        if job is None:
            raise ResourceNotFoundError(entity="clone_job", entity_id=job_id)
        return job

    def _record_clone_failure(self, job_id: str, reason: CloneErrorReason, message: str) -> None:
        failed = self._jobs[job_id].model_copy(
            update={
                "status": "failed",
                "stage": "failed",
                "error_code": reason,
                "error_message": message,
                "updated_at": utc_iso_now(),
            }
        )
        self._store_job(failed)
        self._emit_clone_event(failed, "project.clone_failed")
        log.warning("异步 git clone 失败", event_name="workspace_clone_failed", job_id=job_id, reason=reason)

    def _report_progress_lines(
        self,
        job_id: str,
        raw_lines: Sequence[bytes],
        last_reported: tuple[str, int | None],
    ) -> tuple[str, int | None]:
        current = last_reported
        for raw_line in raw_lines:
            parsed = parse_progress_line(raw_line.decode("utf-8", errors="replace").strip())
            if parsed is None or parsed == current:
                continue
            current = parsed
            stage, pct = parsed
            updated = self._jobs[job_id].model_copy(
                update={"stage": stage, "progress_pct": pct, "updated_at": utc_iso_now()}
            )
            self._store_job(updated)
            self._emit_clone_event(updated, "project.clone_progress")
        return current

    async def _consume_clone_stderr(self, job_id: str, proc: asyncio.subprocess.Process) -> str:
        pipe = proc.stderr
        if pipe is None:
            return ""
        stderr_tail = bytearray()
        last_reported: tuple[str, int | None] = ("cloning", 0)
        buffer = b""
        while True:
            chunk = await pipe.read(1024)
            if not chunk:
                break
            stderr_tail.extend(chunk)
            if len(stderr_tail) > MAX_STDERR_TAIL_BYTES:
                del stderr_tail[: len(stderr_tail) - MAX_STDERR_TAIL_BYTES]
            parts = re.split(rb"[\r\n]+", buffer + chunk)
            buffer = parts[-1]
            last_reported = self._report_progress_lines(job_id, parts[:-1], last_reported)
        return bytes(stderr_tail).decode("utf-8", errors="replace")

    async def _finalize_clone_success(
        self,
        job_id: str,
        target_path: str,
        safe_name: str,
        default_bot_id: str | None,
        on_cloned: OnClonedCallback | None,
    ) -> None:
        real_cloned = await asyncio.to_thread(os.path.realpath, target_path)
        project_id: str | None = None
        if on_cloned is not None:
            reg_job = self._jobs[job_id].model_copy(
                update={"stage": "registering", "progress_pct": 95, "updated_at": utc_iso_now()}
            )
            self._store_job(reg_job)
            self._emit_clone_event(reg_job, "project.clone_progress")
            project_id = await on_cloned(real_cloned, safe_name, default_bot_id)
        completed = self._jobs[job_id].model_copy(
            update={
                "target_path": real_cloned,
                "status": "completed",
                "stage": "completed",
                "progress_pct": 100,
                "project_id": project_id,
                "updated_at": utc_iso_now(),
            }
        )
        self._store_job(completed)
        self._emit_clone_event(completed, "project.clone_completed")
        log.info("异步 git clone 完成", event_name="workspace_clone_completed", job_id=job_id, project_id=project_id)

    async def _run_clone_task(
        self,
        job_id: str,
        exec_url: str,
        target_path: str,
        _target_real: str,
        safe_name: str,
        default_bot_id: str | None,
        on_cloned: OnClonedCallback | None,
    ) -> None:
        running_job = self._jobs[job_id].model_copy(
            update={"status": "running", "stage": "cloning", "progress_pct": 0, "updated_at": utc_iso_now()}
        )
        self._store_job(running_job)
        self._emit_clone_event(running_job, "project.clone_progress")

        proc: asyncio.subprocess.Process | None = None
        owned_target = False
        try:
            if await asyncio.to_thread(os.path.lexists, target_path):
                self._record_clone_failure(job_id, "clone_failed", f"Target path already exists: {safe_name}")
                return
            git_bin = shutil.which("git") or "git"
            proc = await asyncio.create_subprocess_exec(
                git_bin,
                "clone",
                "--progress",
                "--",
                exec_url,
                target_path,
                stdin=asyncio.subprocess.DEVNULL,
                stdout=asyncio.subprocess.DEVNULL,
                stderr=asyncio.subprocess.PIPE,
                env=build_safe_subprocess_env(),
            )
            owned_target = True
            async with asyncio.timeout(self._clone_timeout_sec):
                stderr_text = await self._consume_clone_stderr(job_id, proc)
                returncode = await proc.wait()

            if returncode != 0:
                err_reason, err_msg = classify_clone_error(stderr_text)
                await cleanup_clone_failure(None, target_path, owned_target)
                self._record_clone_failure(job_id, err_reason, err_msg)
                return

            await self._finalize_clone_success(job_id, target_path, safe_name, default_bot_id, on_cloned)
        except TimeoutError:
            await cleanup_clone_failure(proc, target_path, owned_target)
            self._record_clone_failure(job_id, "timeout", f"Git clone timed out after {self._clone_timeout_sec:.0f}s.")
        except asyncio.CancelledError:
            await cleanup_clone_failure(proc, target_path, owned_target)
            cancelled = self._jobs[job_id].model_copy(
                update={
                    "status": "cancelled",
                    "stage": "cancelled",
                    "error_code": "clone_failed",
                    "error_message": "Clone job was cancelled.",
                    "updated_at": utc_iso_now(),
                }
            )
            self._store_job(cancelled)
            raise
        except (OSError, WorkspaceError, DomainError, RuntimeError, ValueError) as exc:
            await cleanup_clone_failure(proc, target_path, owned_target)
            self._record_clone_failure(job_id, "clone_failed", str(exc) or "Git clone failed.")

    async def aclose(self) -> None:
        """取消并等待全部活跃克隆后台任务，确保停机零游离 Task。"""
        tasks = list(self._tasks.values())
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)
        self._tasks.clear()


__all__ = [
    "DEFAULT_CLONE_TIMEOUT_SEC",
    "DEFAULT_GIT_DETECT_CONCURRENCY",
    "DEFAULT_MAX_LIST_ENTRIES",
    "DEFAULT_MAX_RETAINED_CLONE_JOBS",
    "CloneErrorReason",
    "CloneJob",
    "CloneJobStatus",
    "DirectoryBrowser",
    "DirectoryEntry",
    "DirectoryListing",
    "GitInitResult",
    "OnClonedCallback",
]
