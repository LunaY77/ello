# pyright: strict
"""安全本地目录浏览、异步 `git clone` 进度追踪与 `git init` 初始化服务（A9 合规：严禁提供 Open in 远程 RCE 接口）。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import re
import shutil
import stat
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Sequence
from pathlib import Path
from typing import Literal
from urllib.parse import unquote, urlsplit

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import DomainError, ResourceNotFoundError
from ello.db.v2_schema import generate_id
from ello.realtime import RealtimeHub

from ._common import (
    GitCommandError,
    InvalidWorkspacePathError,
    PathAccessDeniedError,
    WorkspaceConflictError,
    WorkspaceError,
    build_safe_subprocess_env,
    classify_git_error,
    is_within_roots,
    normalize_allowed_roots,
    redact_url_credentials,
    reject_null_bytes,
    resolve_browse_path_sync,
    run_subprocess,
    utc_iso_now,
    validate_git_ref_arg,
    validate_single_name,
)

DEFAULT_MAX_LIST_ENTRIES = 500
DEFAULT_GIT_DETECT_CONCURRENCY = 32
DEFAULT_CLONE_TIMEOUT_SEC = 300.0
DEFAULT_MAX_RETAINED_CLONE_JOBS = 256
_MAX_STDERR_TAIL_BYTES = 8192

_ALLOWED_CLONE_SCHEMES = frozenset({"https", "http", "ssh", "git", "file"})
_SCP_CLONE_URL_RE = re.compile(r"^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:[A-Za-z0-9._/~-]+$")
_CLONE_PROGRESS_RE = re.compile(
    r"(Counting objects|Compressing objects|Receiving objects|Resolving deltas|Updating files):\s+(\d{1,3})%",
    re.IGNORECASE,
)

type CloneErrorReason = Literal["auth_failed", "not_found", "network_error", "timeout", "clone_failed"]
type CloneJobStatus = Literal["queued", "running", "completed", "failed", "cancelled"]
type OnClonedCallback = Callable[[str, str, str | None], Awaitable[str | None]]


class DirectoryEntry(BaseModel):
    """单个本地目录项视图，标识是否为 Git 仓库或关联 Worktree。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1)
    path: str = Field(min_length=1)
    is_git_repo: bool
    is_git_worktree: bool
    readable: bool


class DirectoryListing(BaseModel):
    """安全目录列举响应，单次上限默认 500 项。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    parent: str | None = None
    entries: list[DirectoryEntry] = Field(default_factory=list[DirectoryEntry])
    truncated: bool = False


class CloneJob(BaseModel):
    """异步 `git clone` 作业状态快照（凭据已脱敏）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    job_id: str = Field(min_length=1)
    git_url: str = Field(min_length=1)
    target_path: str = Field(min_length=1)
    name: str = Field(min_length=1)
    default_bot_id: str | None = None
    status: CloneJobStatus
    stage: str = "queued"
    progress_pct: int | None = Field(default=None, ge=0, le=100)
    project_id: str | None = None
    error_code: CloneErrorReason | None = None
    error_message: str | None = None
    created_at: str = Field(min_length=1)
    updated_at: str = Field(min_length=1)


class GitInitResult(BaseModel):
    """本地目录 `git init` 初始化结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    path: str = Field(min_length=1)
    name: str = Field(min_length=1)
    branch: str = Field(min_length=1)
    created_files: list[str] = Field(default_factory=list)


def _scan_dir_candidates_sync(
    real_dir: str,
    allowed_roots: tuple[str, ...],
    include_hidden: bool,
) -> list[tuple[str, str]]:
    """扫描目录直接子目录候选列表，过滤指向允许根目录外部的符号链接。"""
    candidates: list[tuple[str, str]] = []
    try:
        with os.scandir(real_dir) as it:
            for entry in it:
                name = entry.name
                if not include_hidden and name.startswith("."):
                    continue
                try:
                    if not entry.is_dir(follow_symlinks=True):
                        continue
                except OSError:
                    continue
                real_child = os.path.realpath(entry.path)
                if not is_within_roots(real_child, allowed_roots):
                    continue
                candidates.append((name, real_child))
    except PermissionError as exc:
        raise PathAccessDeniedError(
            "Directory is not readable.",
            details={"path": real_dir},
        ) from exc
    candidates.sort(key=lambda item: (item[0].lower(), item[0]))
    return candidates


def _inspect_dir_entry_sync(name: str, real_child: str) -> DirectoryEntry:
    """检测单个子目录的可读性以及 `.git` 目录（普通仓库）或 `.git` 文件（Worktree/子模块）。"""
    readable = os.access(real_child, os.R_OK | os.X_OK)
    is_git_repo = False
    is_git_worktree = False
    if readable:
        git_marker = os.path.join(real_child, ".git")
        try:
            st = os.lstat(git_marker)
        except OSError:
            st = None
        if st is not None:
            if stat.S_ISDIR(st.st_mode):
                is_git_repo = True
            elif stat.S_ISREG(st.st_mode):
                try:
                    with open(git_marker, "rb") as fh:
                        head = fh.read(256)
                    if head.lstrip().lower().startswith(b"gitdir:"):
                        is_git_repo = True
                        is_git_worktree = True
                except OSError:
                    pass
    return DirectoryEntry(
        name=name,
        path=real_child,
        is_git_repo=is_git_repo,
        is_git_worktree=is_git_worktree,
        readable=readable,
    )


def _exists_and_is_dir_sync(path: str) -> tuple[bool, bool]:
    return (os.path.exists(path), os.path.isdir(path))


def _validate_scheme_clone_url_sync(cleaned: str, allowed_roots: tuple[str, ...]) -> tuple[str, str]:
    parsed = urlsplit(cleaned)
    scheme = parsed.scheme.lower()
    if scheme not in _ALLOWED_CLONE_SCHEMES:
        raise InvalidWorkspacePathError(
            f"Unsupported git_url scheme: {scheme}.",
            details={"field": "git_url", "scheme": scheme},
        )
    if scheme == "file":
        local_raw = unquote(parsed.path)
        local_real = os.path.realpath(local_raw)
        if not is_within_roots(local_real, allowed_roots):
            raise PathAccessDeniedError(
                "Local file:// clone source is outside allowed browse roots.",
                details={"field": "git_url"},
            )
        return (cleaned, local_real)
    if not parsed.hostname:
        raise InvalidWorkspacePathError("git_url is missing a host.", details={"field": "git_url"})
    return (cleaned, redact_url_credentials(cleaned))


def _validate_clone_url_sync(raw_url: str, allowed_roots: tuple[str, ...]) -> tuple[str, str]:
    """校验克隆源地址，拒绝 `-` 参数注入与 `ext::`/`fd::` 协议；本地源须受 `allowed_roots` 约束。"""
    reject_null_bytes(raw_url, label="git_url")
    cleaned = raw_url.strip()
    if cleaned.lower().startswith(("ext::", "fd::")):
        raise PathAccessDeniedError(
            "Unsupported or unsafe Git transport protocol.",
            details={"field": "git_url"},
        )
    if not cleaned or any(ch.isspace() for ch in cleaned) or cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            "git_url must be non-empty without whitespace or leading '-'.",
            details={"field": "git_url"},
        )
    if "://" in cleaned:
        return _validate_scheme_clone_url_sync(cleaned, allowed_roots)
    if _SCP_CLONE_URL_RE.match(cleaned):
        return (cleaned, cleaned)
    if cleaned.startswith("~") or os.path.isabs(cleaned):
        local_real = resolve_browse_path_sync(cleaned, allowed_roots)
        return (local_real, local_real)
    raise InvalidWorkspacePathError(
        "Unsupported git_url format.",
        details={"field": "git_url"},
    )


def _derive_repo_name_from_url(git_url: str) -> str:
    """从 Git 仓库地址提取默认目标目录名。"""
    trimmed = git_url.rstrip("/")
    if "://" in trimmed:
        path_part = urlsplit(trimmed).path.rstrip("/")
    elif ":" in trimmed and not os.path.isabs(trimmed):
        path_part = trimmed.rsplit(":", 1)[-1].rstrip("/")
    else:
        path_part = trimmed
    leaf = path_part.rsplit("/", 1)[-1]
    if leaf.endswith(".git"):
        leaf = leaf[:-4]
    return validate_single_name(leaf, label="name")


_URL_CRED_RE = re.compile(r"(https?|ssh|git)://[^/\s@]+@", re.IGNORECASE)


def _classify_clone_error(stderr_text: str) -> tuple[CloneErrorReason, str]:
    """将 `git clone` 失败输出分类为前端可消费的稳定错误码与安全错误摘要。"""
    code, _, _ = classify_git_error(stderr_text)
    lines = [line.strip() for line in stderr_text.replace("\r", "\n").splitlines() if line.strip()]
    summary = lines[-1] if lines else "Git clone failed."
    summary = _URL_CRED_RE.sub(r"\1://", summary)
    if len(summary) > 300:
        summary = f"{summary[:297]}..."
    if code == "GIT_AUTH_FAILED":
        return ("auth_failed", summary)
    if code == "GIT_REPO_NOT_FOUND":
        return ("not_found", summary)
    if code == "GIT_NETWORK_ERROR":
        return ("network_error", summary)
    return ("clone_failed", summary)


def _parse_progress_line(line: str) -> tuple[str, int] | None:
    """解析 Git stderr 进度行，返回 `(stage, percentage)`。"""
    match = _CLONE_PROGRESS_RE.search(line)
    if match is None:
        return None
    raw_stage = match.group(1).lower()
    pct = min(100, max(0, int(match.group(2))))
    stage_map = {
        "counting objects": "counting",
        "compressing objects": "compressing",
        "receiving objects": "receiving",
        "resolving deltas": "resolving",
        "updating files": "updating",
    }
    return (stage_map.get(raw_stage, "cloning"), pct)


def _prepare_init_dir_sync(
    parent_real: str,
    safe_name: str,
    allowed_roots: tuple[str, ...],
) -> str:
    """校验并创建 `git init` 目标目录。"""
    target_joined = os.path.join(parent_real, safe_name)
    if os.path.lexists(target_joined):
        raise WorkspaceConflictError(
            f"Target directory already exists: {safe_name}",
            details={"path": target_joined},
        )
    target_real = os.path.realpath(target_joined)
    if not is_within_roots(target_real, allowed_roots):
        raise PathAccessDeniedError(
            "Target directory is outside allowed browse roots.",
            details={"path": target_joined},
        )
    os.mkdir(target_joined)
    return os.path.realpath(target_joined)


def _write_init_files_sync(
    target_dir: str,
    name: str,
    create_gitignore: bool,
    gitignore_content: str | None,
    create_readme: bool,
    readme_content: str | None,
) -> list[str]:
    """按需写入初始 `.gitignore` 与 `README.md` 文件。"""
    created: list[str] = []
    if create_gitignore:
        gitignore_path = os.path.join(target_dir, ".gitignore")
        body = (
            gitignore_content
            if gitignore_content is not None
            else "__pycache__/\n.venv/\nnode_modules/\ndist/\nbuild/\n.env\n.DS_Store\n"
        )
        with open(gitignore_path, "w", encoding="utf-8") as fh:
            fh.write(body)
        created.append(".gitignore")
    if create_readme:
        readme_path = os.path.join(target_dir, "README.md")
        body = readme_content if readme_content is not None else f"# {name}\n"
        with open(readme_path, "w", encoding="utf-8") as fh:
            fh.write(body)
        created.append("README.md")
    return created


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
        exists, is_dir = await asyncio.to_thread(_exists_and_is_dir_sync, real_path)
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
            _scan_dir_candidates_sync,
            real_path,
            self._allowed_roots,
            include_hidden,
        )
        truncated = len(candidates) > effective_limit
        selected = candidates[:effective_limit]

        sem = asyncio.Semaphore(self._git_detect_concurrency)

        async def _inspect(entry_name: str, entry_real: str) -> DirectoryEntry:
            async with sem:
                return await asyncio.to_thread(_inspect_dir_entry_sync, entry_name, entry_real)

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
        )

    async def _run_git_init(self, target_real: str, safe_branch: str) -> None:
        result = await run_subprocess(["git", "init", "-b", safe_branch], cwd=target_real, timeout=30.0)
        if result.returncode == 0:
            return
        fallback = await run_subprocess(["git", "init"], cwd=target_real, timeout=30.0)
        if fallback.returncode != 0:
            raise GitCommandError(
                fallback.stderr_text.strip() or "git init failed.",
                details={"stderr": fallback.stderr_text.strip()},
            )
        await run_subprocess(
            ["git", "symbolic-ref", "HEAD", f"refs/heads/{safe_branch}"],
            cwd=target_real,
            timeout=15.0,
        )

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
        target_real = await asyncio.to_thread(_prepare_init_dir_sync, parent_real, safe_name, self._allowed_roots)

        try:
            await self._run_git_init(target_real, safe_branch)
            created_files = await asyncio.to_thread(
                _write_init_files_sync,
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
        exec_url, redacted_url = await asyncio.to_thread(_validate_clone_url_sync, git_url, self._allowed_roots)
        safe_name = (
            validate_single_name(name, label="name") if name is not None else _derive_repo_name_from_url(exec_url)
        )
        target_joined = os.path.join(parent_real, safe_name)

        exists = await asyncio.to_thread(os.path.lexists, target_joined)
        if exists:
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
                job.job_id, exec_url, target_joined, target_real, safe_name, default_bot_id, on_cloned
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

    async def _terminate_proc(self, proc: asyncio.subprocess.Process | None) -> None:
        if proc is None or proc.returncode is not None:
            return
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(OSError):
            await proc.wait()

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
        logger.warning("异步 git clone 失败 job_id={} reason={}", job_id, reason)

    async def _consume_clone_stderr(self, job_id: str, proc: asyncio.subprocess.Process) -> str:
        stderr_tail = bytearray()
        last_reported: tuple[str, int | None] = ("cloning", 0)
        pipe = proc.stderr
        if pipe is None:
            return ""
        buffer = b""
        while True:
            chunk = await pipe.read(1024)
            if not chunk:
                break
            stderr_tail.extend(chunk)
            if len(stderr_tail) > _MAX_STDERR_TAIL_BYTES:
                del stderr_tail[: len(stderr_tail) - _MAX_STDERR_TAIL_BYTES]
            buffer += chunk
            parts = re.split(rb"[\r\n]+", buffer)
            buffer = parts[-1]
            for raw_line in parts[:-1]:
                text_line = raw_line.decode("utf-8", errors="replace").strip()
                parsed = _parse_progress_line(text_line)
                if parsed is not None and parsed != last_reported:
                    stage, pct = parsed
                    last_reported = (stage, pct)
                    updated = self._jobs[job_id].model_copy(
                        update={"stage": stage, "progress_pct": pct, "updated_at": utc_iso_now()}
                    )
                    self._store_job(updated)
                    self._emit_clone_event(updated, "project.clone_progress")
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
        logger.info("异步 git clone 完成 job_id={} project_id={}", job_id, project_id)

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
        existed_before = await asyncio.to_thread(os.path.lexists, target_path)
        owned_target = False
        try:
            if existed_before:
                self._record_clone_failure(job_id, "clone_failed", f"Target path already exists: {safe_name}")
                return
            proc = await asyncio.create_subprocess_exec(
                "git",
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
                err_reason, err_msg = _classify_clone_error(stderr_text)
                if owned_target:
                    await asyncio.to_thread(shutil.rmtree, target_path, True)
                self._record_clone_failure(job_id, err_reason, err_msg)
                return

            await self._finalize_clone_success(job_id, target_path, safe_name, default_bot_id, on_cloned)
        except TimeoutError:
            await self._terminate_proc(proc)
            if owned_target:
                await asyncio.to_thread(shutil.rmtree, target_path, True)
            self._record_clone_failure(job_id, "timeout", f"Git clone timed out after {self._clone_timeout_sec:.0f}s.")
        except asyncio.CancelledError:
            await self._terminate_proc(proc)
            if owned_target:
                await asyncio.to_thread(shutil.rmtree, target_path, True)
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
            await self._terminate_proc(proc)
            if owned_target:
                await asyncio.to_thread(shutil.rmtree, target_path, True)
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
