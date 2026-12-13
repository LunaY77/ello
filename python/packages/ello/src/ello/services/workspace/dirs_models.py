# pyright: strict
"""目录浏览、异步克隆与仓库初始化的领域模型、路径校验与文件系统同步辅助函数。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import re
import shutil
import stat
import time
from collections.abc import Awaitable, Callable
from typing import Literal
from urllib import request as _urllib_request
from urllib.parse import unquote, urlsplit

from pydantic import BaseModel, ConfigDict, Field

from ello.services.workspace._paths import (
    has_ntfs_ads_syntax,
    is_windows_drive_relative_path,
    is_windows_root_relative_path,
)
from ello.services.workspace._subprocess import (
    classify_git_error,
    is_within_roots,
    redact_url_credentials,
    reject_null_bytes,
    resolve_browse_path_sync,
    run_subprocess,
    validate_single_name,
)
from ello.services.workspace.errors import (
    GitCommandError,
    InvalidWorkspacePathError,
    PathAccessDeniedError,
    WorkspaceConflictError,
)

DEFAULT_MAX_LIST_ENTRIES = 500
DEFAULT_GIT_DETECT_CONCURRENCY = 32
DEFAULT_CLONE_TIMEOUT_SEC = 300.0
DEFAULT_MAX_RETAINED_CLONE_JOBS = 256
MAX_STDERR_TAIL_BYTES = 8192

_ALLOWED_CLONE_SCHEMES = frozenset({"https", "http", "ssh", "git", "file"})
_SCP_CLONE_URL_RE = re.compile(r"^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:[A-Za-z0-9._/~-]+$")
_CLONE_PROGRESS_RE = re.compile(
    r"(Counting objects|Compressing objects|Receiving objects|Resolving deltas|Updating files):\s+(\d{1,3})%",
    re.IGNORECASE,
)
_URL_CRED_RE = re.compile(r"(https?|ssh|git)://[^/\s@]+@", re.IGNORECASE)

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
    roots: list[str] = Field(default_factory=list[str])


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


def _is_entry_allowed_dir(
    entry: os.DirEntry[str],
    allowed_roots: tuple[str, ...],
    include_hidden: bool,
) -> tuple[str, str] | None:
    if not include_hidden and entry.name.startswith("."):
        return None
    try:
        if not entry.is_dir(follow_symlinks=True):
            return None
    except OSError:
        return None
    real_child = os.path.realpath(entry.path)
    if not is_within_roots(real_child, allowed_roots):
        return None
    return (entry.name, real_child)


def scan_dir_candidates_sync(
    real_dir: str,
    allowed_roots: tuple[str, ...],
    include_hidden: bool,
) -> list[tuple[str, str]]:
    """扫描目录直接子目录候选列表，过滤指向允许根目录外部的符号链接。"""
    try:
        with os.scandir(real_dir) as it:
            entries = list(it)
    except PermissionError as exc:
        raise PathAccessDeniedError(
            "Directory is not readable.",
            details={"path": real_dir},
        ) from exc
    candidates: list[tuple[str, str]] = []
    for entry in entries:
        matched = _is_entry_allowed_dir(entry, allowed_roots, include_hidden)
        if matched is not None:
            candidates.append(matched)
    candidates.sort(key=lambda item: (item[0].lower(), item[0]))
    return candidates


def _read_git_file_is_worktree(git_marker: str) -> bool:
    try:
        with open(git_marker, "rb") as fh:
            head = fh.read(256)
    except OSError:
        return False
    return head.lstrip().lower().startswith(b"gitdir:")


def _detect_git_marker(real_child: str) -> tuple[bool, bool]:
    git_marker = os.path.join(real_child, ".git")
    try:
        st = os.lstat(git_marker)
    except OSError:
        return (False, False)
    if stat.S_ISDIR(st.st_mode):
        return (True, False)
    if stat.S_ISREG(st.st_mode) and _read_git_file_is_worktree(git_marker):
        return (True, True)
    return (False, False)


def inspect_dir_entry_sync(name: str, real_child: str) -> DirectoryEntry:
    """检测单个子目录的可读性以及 `.git` 目录（普通仓库）或 `.git` 文件（Worktree/子模块）。"""
    readable = os.access(real_child, os.R_OK | os.X_OK)
    is_git_repo, is_git_worktree = _detect_git_marker(real_child) if readable else (False, False)
    return DirectoryEntry(
        name=name,
        path=real_child,
        is_git_repo=is_git_repo,
        is_git_worktree=is_git_worktree,
        readable=readable,
    )


def exists_and_is_dir_sync(path: str) -> tuple[bool, bool]:
    """同时检测目标路径是否存在及是否为目录。"""
    return (os.path.exists(path), os.path.isdir(path))


_url2pathname: Callable[[str], str] = _urllib_request.url2pathname  # pyright: ignore[reportDeprecated]


def _file_clone_url_to_local_path(raw_url: str) -> str:
    """将本机 `file://` 克隆地址严格单次解码为平台本地路径，拒绝非本地主机与畸形 UNC 拼接。

    设计说明：
    - `urllib.request.url2pathname` 内部已执行一次百分号解码，因此严禁预先对 `parsed.path` 调用 `unquote`，
      避免 `%2520` 被双重解码为 `' '` 或 `%252e%252e` 被双重解码为 `..`；
    - 拒绝非空且非 `localhost` 的远程主机（防止 Windows SMB 外连及 `file://server/C:/...` 拼接出 `\\\\serverC:\\...`）。
    """
    parsed = urlsplit(raw_url)
    if parsed.scheme.lower() != "file":
        raise InvalidWorkspacePathError(
            f"Unsupported file clone URL scheme: {parsed.scheme!r}",
            details={"field": "git_url"},
        )
    netloc = unquote(parsed.netloc)
    raw_path = parsed.path

    if os.name == "nt" and len(netloc) == 2 and netloc[1] == ":" and netloc[0].isalpha():
        local_path = _url2pathname(f"/{netloc}{raw_path}")
    else:
        if netloc and netloc.lower() != "localhost":
            raise PathAccessDeniedError(
                f"Remote host in file:// clone URL is forbidden: {netloc!r}",
                details={"field": "git_url"},
            )
        local_path = _url2pathname(raw_path)

    if "\x00" in local_path or is_windows_drive_relative_path(local_path) or is_windows_root_relative_path(local_path):
        raise PathAccessDeniedError(
            "Local file:// clone source resolves to an unsafe or non-absolute path.",
            details={"field": "git_url"},
        )
    if has_ntfs_ads_syntax(local_path):
        raise PathAccessDeniedError(
            "Local file:// clone source contains forbidden NTFS ADS syntax.",
            details={"field": "git_url"},
        )
    return local_path


def _validate_scheme_clone_url_sync(cleaned: str, allowed_roots: tuple[str, ...]) -> tuple[str, str]:
    parsed = urlsplit(cleaned)
    scheme = parsed.scheme.lower()
    if scheme not in _ALLOWED_CLONE_SCHEMES:
        raise InvalidWorkspacePathError(
            f"Unsupported git_url scheme: {scheme}.",
            details={"field": "git_url", "scheme": scheme},
        )
    if scheme == "file":
        local_real = os.path.realpath(_file_clone_url_to_local_path(cleaned))
        if not is_within_roots(local_real, allowed_roots):
            raise PathAccessDeniedError(
                "Local file:// clone source is outside allowed browse roots.",
                details={"field": "git_url"},
            )
        # 将实际执行 git clone 的 exec_url 绑定为经校验的 canonical local_real，杜绝 URL 编码差异绕过
        return (local_real, local_real)
    if not parsed.hostname:
        raise InvalidWorkspacePathError("git_url is missing a host.", details={"field": "git_url"})
    return (cleaned, redact_url_credentials(cleaned))


def validate_clone_url_sync(raw_url: str, allowed_roots: tuple[str, ...]) -> tuple[str, str]:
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


def derive_repo_name_from_url(git_url: str) -> str:
    """从 Git 仓库地址提取默认目标目录名（兼容 Windows 反斜杠路径）。"""
    trimmed = git_url.rstrip("/\\")
    if "://" in trimmed:
        path_part = urlsplit(trimmed).path.rstrip("/")
    elif ":" in trimmed and not os.path.isabs(trimmed):
        path_part = trimmed.rsplit(":", 1)[-1].rstrip("/\\")
    else:
        path_part = trimmed
    leaf = path_part.replace("\\", "/").rsplit("/", 1)[-1]
    if leaf.endswith(".git"):
        leaf = leaf[:-4]
    return validate_single_name(leaf, label="name")


def classify_clone_error(stderr_text: str) -> tuple[CloneErrorReason, str]:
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


def parse_progress_line(line: str) -> tuple[str, int] | None:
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


def prepare_init_dir_sync(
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


def write_init_files_sync(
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


async def run_git_init(target_real: str, safe_branch: str) -> None:
    """在指定目录执行 `git init` 并兼容不支持 `-b` 选项的旧版 Git。"""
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


def _rmtree_force_readonly(func: Callable[[str], object], path: str, _exc: BaseException) -> None:
    """Windows `.git/objects/pack` 等文件带只读属性时先解除只读位再重试删除。"""
    with contextlib.suppress(OSError):
        os.chmod(path, stat.S_IWRITE | stat.S_IREAD)
        func(path)


def _rmtree_with_retry_sync(target_path: str) -> None:
    """在 Windows 句柄释放短暂延迟下重试删除半成品克隆目录。"""
    for attempt in range(4):
        if not os.path.lexists(target_path):
            return
        try:
            shutil.rmtree(target_path, onexc=_rmtree_force_readonly)
        except OSError:
            if attempt < 3:
                time.sleep(0.05 * (attempt + 1))
                continue
        else:
            return


async def cleanup_clone_failure(
    proc: asyncio.subprocess.Process | None,
    target_path: str,
    owned_target: bool,
) -> None:
    """终止失败的克隆子进程并等待句柄释放后彻底清理半成品目录。"""
    if proc is not None and proc.returncode is None:
        with contextlib.suppress(ProcessLookupError, OSError):
            proc.kill()
        with contextlib.suppress(OSError, ProcessLookupError, asyncio.CancelledError):
            await proc.wait()
    if owned_target:
        await asyncio.to_thread(_rmtree_with_retry_sync, target_path)


__all__ = [
    "DEFAULT_CLONE_TIMEOUT_SEC",
    "DEFAULT_GIT_DETECT_CONCURRENCY",
    "DEFAULT_MAX_LIST_ENTRIES",
    "DEFAULT_MAX_RETAINED_CLONE_JOBS",
    "MAX_STDERR_TAIL_BYTES",
    "CloneErrorReason",
    "CloneJob",
    "CloneJobStatus",
    "DirectoryEntry",
    "DirectoryListing",
    "GitInitResult",
    "OnClonedCallback",
    "classify_clone_error",
    "cleanup_clone_failure",
    "derive_repo_name_from_url",
    "exists_and_is_dir_sync",
    "inspect_dir_entry_sync",
    "parse_progress_line",
    "prepare_init_dir_sync",
    "run_git_init",
    "scan_dir_candidates_sync",
    "validate_clone_url_sync",
    "write_init_files_sync",
]
