# pyright: strict
"""W2-1 工作区基础设施共享原语：路径安全边界、异步子进程、Git 纯函数与 FastAPI 路由异常包装。"""

from __future__ import annotations

import asyncio
import contextlib
import hashlib
import json
import os
import re
import sys
from collections.abc import Callable, Coroutine, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Any, Literal, Protocol
from urllib.parse import urlsplit, urlunsplit

from fastapi import FastAPI, Request, Response
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute
from loguru import logger
from pydantic import JsonValue

from ello.api.errors import Fault
from ello.core.errors import DomainError, ServerDrainingError
from ello.db.uow import utc
from ello_agent.errors import ElloError

type GitProvider = Literal["github", "gitlab", "other"]

_SENSITIVE_ENV_PREFIXES: tuple[str, ...] = (
    "ELLO_API_TOKEN",
    "ELLO_SERVER_TOKEN",
    "ELLO_SECRET_",
    "OPENAI_API_KEY",
    "ANTHROPIC_API_KEY",
)

_SENSITIVE_ENV_SUFFIXES: tuple[str, ...] = (
    "_APP_SECRET",
    "_ENCRYPT_KEY",
    "_VERIFICATION_TOKEN",
    "_TENANT_ACCESS_TOKEN",
)

_TEST_PATH_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"(?:^|/)(?:__tests__|tests?|specs?|e2e)(?:/|$)", re.IGNORECASE),
    re.compile(r"(?:^|/)test_[^/]+\.py$", re.IGNORECASE),
    re.compile(r"(?:^|/)conftest\.py$", re.IGNORECASE),
    re.compile(r"_test\.(?:py|go|rs|ts|tsx|js|jsx|rb|c|cc|cpp|h|hpp)$", re.IGNORECASE),
    re.compile(r"\.(?:test|spec|stories)\.(?:ts|tsx|js|jsx|mjs|cjs|py|rb|swift|kt|java)$", re.IGNORECASE),
    re.compile(r"(?:Test|Tests|Spec|Specs)\.(?:java|kt|scala|swift|cs)$"),
)

_COAUTHOR_LINE_RE = re.compile(r"^\s*co-authored-by:\s*(.+?)\s*$", re.IGNORECASE)

_AGENT_COAUTHOR_RE = re.compile(
    r"(?:"
    r"noreply@anthropic\.com|"
    r"noreply@openai\.com|"
    r"copilot@github\.com|"
    r"noreply@ello|"
    r"@anthropic\.com|"
    r"@openai\.com|"
    r"@cursor\.com|"
    r"@cursor\.sh|"
    r"@windsurf\.|"
    r"@codeium\.|"
    r"@google\.com.*(?:gemini|jules|antigravity)|"
    r"\[bot\]|"
    r"\b(?:claude(?:\s+code)?|anthropic|codex|chatgpt|openai|gemini|antigravity|agy|"
    r"copilot|github\s+copilot|cursor(?:agent)?|windsurf|codeium|aider|cline|devin|"
    r"sweep|factory|jules|ello[\s-]?bot|ai[\s-]?assistant)\b|"
    r"(?:^|[<\s._-])(?:bot|agent)@"
    r")",
    re.IGNORECASE,
)

_REF_CONTROL_RE = re.compile(r"[\x00-\x1f\x7f\s]")
_SCP_REMOTE_RE = re.compile(r"^(?:[^@\s/:]+@)?(?P<host>[^:\s/]+):(?P<path>.+)$")


class WorkspaceError(ElloError):
    """工作区基础设施领域异常基类，携带稳定错误码、HTTP 状态码与结构化详情。"""

    error_code: str = "WORKSPACE_ERROR"
    http_status: int = 400
    retryable: bool = False
    default_message: str = "Workspace operation failed."

    def __init__(
        self,
        message: str | None = None,
        *,
        error_code: str | None = None,
        http_status: int | None = None,
        retryable: bool | None = None,
        details: Mapping[str, JsonValue] | None = None,
    ) -> None:
        payload: dict[str, JsonValue] = dict(details) if details is not None else {}
        super().__init__(message or self.default_message, data=payload)
        if error_code is not None:
            self.error_code = error_code
        if http_status is not None:
            self.http_status = http_status
        if retryable is not None:
            self.retryable = retryable
        self.details: dict[str, JsonValue] = payload

    def to_envelope(self) -> dict[str, Any]:
        """构造符合 Ello v2 协议约定的统一错误信封。"""
        return {
            "error": {
                "code": self.error_code,
                "message": self.message,
                "retryable": self.retryable,
                "details": dict(self.details),
            }
        }


class InvalidWorkspacePathError(WorkspaceError):
    """路径包含空字节、非法越界或格式不合法。"""

    error_code = "INVALID_PATH"
    http_status = 400
    retryable = False
    default_message = "Invalid workspace path."


class PathAccessDeniedError(WorkspaceError):
    """路径或其符号链接真实目标超出允许的浏览或工作区边界。"""

    error_code = "PATH_ACCESS_DENIED"
    http_status = 403
    retryable = False
    default_message = "Path is outside allowed workspace roots."


class WorkspaceConflictError(WorkspaceError):
    """工作区实体冲突（重复注册、非法删除或状态不满足前置条件）。"""

    error_code = "WORKSPACE_CONFLICT"
    http_status = 409
    retryable = False
    default_message = "Workspace conflict."


class WorktreeDirtyError(WorkspaceConflictError):
    """目标 Worktree 存在未提交改动，未显式指定 force 时拒绝删除。"""

    error_code = "WORKTREE_DIRTY"
    http_status = 409
    retryable = False
    default_message = "Worktree has uncommitted changes; pass force=true to remove anyway."


class NotAGitRepositoryError(WorkspaceError):
    """目标路径不是有效的 Git 仓库。"""

    error_code = "NOT_A_GIT_REPO"
    http_status = 400
    retryable = False
    default_message = "Target directory is not a Git repository."


class GitCommandError(WorkspaceError):
    """Git 子进程执行失败。"""

    error_code = "GIT_ERROR"
    http_status = 400
    retryable = False
    default_message = "Git command failed."


class WorkspaceServiceUnavailableError(WorkspaceError):
    """请求依赖的工作区服务尚未注入到应用状态。"""

    error_code = "SERVICE_UNAVAILABLE"
    http_status = 503
    retryable = True
    default_message = "Workspace service is not configured."


@dataclass(frozen=True, slots=True)
class CommandResult:
    """异步子进程执行结果快照。"""

    returncode: int
    stdout: bytes
    stderr: bytes

    @property
    def stdout_text(self) -> str:
        """按 UTF-8（容错替换）解码的标准输出文本。"""
        return self.stdout.decode("utf-8", errors="replace")

    @property
    def stderr_text(self) -> str:
        """按 UTF-8（容错替换）解码的标准错误文本。"""
        return self.stderr.decode("utf-8", errors="replace")


class SubprocessRunner(Protocol):
    """可注入的异步子进程执行协议（严禁使用 shell=True）。"""

    async def __call__(
        self,
        argv: Sequence[str],
        *,
        cwd: str | Path | None = None,
        env_extra: Mapping[str, str] | None = None,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
    ) -> CommandResult: ...


def build_safe_subprocess_env(env_extra: Mapping[str, str] | None = None) -> dict[str, str]:
    """构造过滤敏感服务端凭据且禁止交互式提示的子进程环境变量。"""
    env: dict[str, str] = {}
    for key, value in os.environ.items():
        upper_key = key.upper()
        if any(upper_key.startswith(prefix) for prefix in _SENSITIVE_ENV_PREFIXES):
            continue
        if upper_key.endswith(_SENSITIVE_ENV_SUFFIXES):
            continue
        env[key] = value
    env["GIT_TERMINAL_PROMPT"] = "0"
    env["GIT_ASKPASS"] = ""
    env["GCM_INTERACTIVE"] = "never"
    env["GH_PROMPT_DISABLED"] = "1"
    env["LC_MESSAGES"] = "C"
    if env_extra:
        env.update(env_extra)
    return env


async def run_subprocess(
    argv: Sequence[str],
    *,
    cwd: str | Path | None = None,
    env_extra: Mapping[str, str] | None = None,
    stdin_data: bytes | None = None,
    timeout: float = 30.0,
) -> CommandResult:
    """严格基于 `asyncio.create_subprocess_exec` 执行参数数组命令，带超时与取消清理。"""
    if not argv:
        raise ValueError("argv must not be empty")
    env = build_safe_subprocess_env(env_extra)
    cwd_str = str(cwd) if cwd is not None else None
    proc = await asyncio.create_subprocess_exec(
        *argv,
        cwd=cwd_str,
        stdin=asyncio.subprocess.PIPE if stdin_data is not None else asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        env=env,
    )
    try:
        stdout, stderr = await asyncio.wait_for(proc.communicate(stdin_data), timeout=timeout)
    except TimeoutError:
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(Exception):
            await proc.wait()
        raise
    except asyncio.CancelledError:
        with contextlib.suppress(ProcessLookupError):
            proc.kill()
        with contextlib.suppress(Exception):
            await proc.wait()
        raise
    return CommandResult(
        returncode=proc.returncode if proc.returncode is not None else -1,
        stdout=stdout or b"",
        stderr=stderr or b"",
    )


def utc_iso_now() -> str:
    """返回当前 UTC 毫秒精度 ISO 8601 字符串。"""
    return utc(datetime.now(UTC))


def normalize_utc_iso(raw: str | None) -> str:
    """将 ISO 8601 / RFC 3339 时间字符串规范化为 UTC 毫秒 ISO 8601。"""
    if not raw or not raw.strip():
        return utc_iso_now()
    text = raw.strip()
    if text.endswith("Z"):
        text = f"{text[:-1]}+00:00"
    try:
        parsed = datetime.fromisoformat(text)
    except ValueError:
        return utc_iso_now()
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=UTC)
    return utc(parsed.astimezone(UTC))


def default_browse_roots() -> tuple[str, ...]:
    """返回默认允许浏览的本机根目录集合（用户 `$HOME` 与系统挂载卷根目录）。"""
    roots: list[str] = []
    home_real = os.path.realpath(os.path.expanduser("~"))
    if home_real:
        roots.append(home_real)
    volume_candidates = ("/Volumes",) if sys.platform == "darwin" else ("/mnt", "/media")
    for candidate in volume_candidates:
        if os.path.isdir(candidate):
            real_candidate = os.path.realpath(candidate)
            if real_candidate not in roots:
                roots.append(real_candidate)
    return tuple(roots)


def normalize_allowed_roots(roots: Sequence[str | Path] | None) -> tuple[str, ...]:
    """将允许根目录列表规范化为去重后的 `realpath` 元组。"""
    if roots is None:
        return default_browse_roots()
    normalized: list[str] = []
    for root in roots:
        raw = str(root)
        reject_null_bytes(raw, label="allowed_browse_root")
        real = os.path.realpath(os.path.expanduser(raw))
        if real not in normalized:
            normalized.append(real)
    return tuple(normalized)


def is_within_roots(real_path: str, allowed_roots: Sequence[str]) -> bool:
    """判断规范化后的 `real_path` 是否严格位于任意一个允许根目录下。"""
    for root in allowed_roots:
        try:
            if os.path.commonpath([root, real_path]) == root:
                return True
        except ValueError:
            continue
    return False


def reject_null_bytes(raw: str, *, label: str = "path") -> None:
    """拒绝含 NUL 空字节的输入字符串。"""
    if "\x00" in raw:
        raise InvalidWorkspacePathError(
            f"Invalid {label}: null byte is forbidden.",
            details={"field": label},
        )


def validate_single_name(name: str, *, label: str = "name") -> str:
    """校验单个目录或分支片段名称（不含路径分隔符、空字节或 `.`/`..`）。"""
    reject_null_bytes(name, label=label)
    cleaned = name.strip()
    if not cleaned or cleaned in {".", ".."}:
        raise InvalidWorkspacePathError(
            f"Invalid {label}: must be a non-empty single path segment.",
            details={"field": label},
        )
    if "/" in cleaned or "\\" in cleaned:
        raise InvalidWorkspacePathError(
            f"Invalid {label}: path separators are not allowed.",
            details={"field": label},
        )
    if cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: leading hyphen is not allowed.",
            details={"field": label},
        )
    return cleaned


def resolve_browse_path_sync(raw_path: str | None, allowed_roots: Sequence[str]) -> str:
    """展开 `~` 并通过 `os.path.realpath` 规范化浏览路径，拒绝越界与符号链接逃逸。"""
    if not allowed_roots:
        raise PathAccessDeniedError("No browse roots are configured.")
    if raw_path is None or not raw_path.strip():
        home_real = os.path.realpath(os.path.expanduser("~"))
        candidate = home_real if is_within_roots(home_real, allowed_roots) else allowed_roots[0]
        return candidate

    reject_null_bytes(raw_path, label="path")
    stripped = raw_path.strip()
    if not (stripped.startswith("~") or os.path.isabs(stripped)):
        raise InvalidWorkspacePathError(
            "Browse path must be absolute or start with '~'.",
            details={"path": stripped},
        )

    expanded = os.path.expanduser(stripped)
    real = os.path.realpath(expanded)
    if not is_within_roots(real, allowed_roots):
        raise PathAccessDeniedError(
            "Requested path is outside allowed browse roots.",
            details={"path": stripped},
        )
    return real


def resolve_contained_path_sync(base_real: str, rel_path: str, *, label: str = "path") -> str:
    """将相对路径解析到 `base_real` 下并通过 `realpath` 严格阻断 `..` 与符号链接逃逸。"""
    reject_null_bytes(rel_path, label=label)
    cleaned = rel_path.strip()
    if not cleaned or cleaned == ".":
        return base_real
    if cleaned.startswith("/") or cleaned.startswith("\\") or os.path.isabs(cleaned):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: must be a relative path.",
            details={"field": label, "path": cleaned},
        )
    normalized_posix = cleaned.replace("\\", "/")
    parts = [part for part in normalized_posix.split("/") if part]
    if any(part == ".." for part in parts):
        raise PathAccessDeniedError(
            f"Path traversal is forbidden in {label}.",
            details={"field": label, "path": cleaned},
        )
    joined = os.path.join(base_real, *parts)
    resolved = os.path.realpath(joined)
    if not is_within_roots(resolved, (base_real,)):
        raise PathAccessDeniedError(
            f"Resolved {label} escapes workspace boundary via symlink.",
            details={"field": label, "path": cleaned},
        )
    return resolved


def validate_git_ref_arg(value: str, *, label: str = "ref") -> str:
    """校验 Git 引用/分支/SHA 参数，杜绝以 `-` 开头的命令行选项注入。"""
    reject_null_bytes(value, label=label)
    cleaned = value.strip()
    if not cleaned:
        raise InvalidWorkspacePathError(f"Invalid {label}: must not be empty.", details={"field": label})
    if cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: leading hyphen is forbidden.",
            details={"field": label},
        )
    if _REF_CONTROL_RE.search(cleaned):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: whitespace or control characters are forbidden.",
            details={"field": label},
        )
    if ".." in cleaned or "@{" in cleaned or cleaned.endswith("/") or cleaned.endswith(".lock"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: malformed git reference.",
            details={"field": label},
        )
    return cleaned


def validate_git_pathspec(path: str, *, label: str = "path") -> str:
    """校验用于 Git diff/stage/unstage 的仓库内相对路径参数。"""
    reject_null_bytes(path, label=label)
    cleaned = path.strip().replace("\\", "/")
    if not cleaned:
        raise InvalidWorkspacePathError(f"Invalid {label}: must not be empty.", details={"field": label})
    if cleaned.startswith("/") or cleaned.startswith("-"):
        raise InvalidWorkspacePathError(
            f"Invalid {label}: must be a relative path without leading hyphen.",
            details={"field": label, "path": cleaned},
        )
    parts = [p for p in cleaned.split("/") if p]
    if any(part in {".", ".."} for part in parts):
        raise PathAccessDeniedError(
            f"Path traversal is forbidden in {label}.",
            details={"field": label, "path": cleaned},
        )
    return "/".join(parts)


def redact_url_credentials(url: str) -> str:
    """剥离 HTTP(S)/SSH URL 中内嵌的 `user:password@` 凭据片段。"""
    stripped = url.strip()
    if "://" not in stripped:
        return stripped
    parsed = urlsplit(stripped)
    if parsed.username is None and parsed.password is None:
        return stripped
    hostname = parsed.hostname or ""
    if ":" in hostname and not hostname.startswith("["):
        hostname = f"[{hostname}]"
    netloc = f"{hostname}:{parsed.port}" if parsed.port is not None else hostname
    return urlunsplit((parsed.scheme, netloc, parsed.path, parsed.query, parsed.fragment))


def detect_git_provider(remote_url: str | None) -> GitProvider | None:
    """从 Git 远端地址推断托管平台（`github` / `gitlab` / `other`）。"""
    if not remote_url or not remote_url.strip():
        return None
    cleaned = remote_url.strip()
    host = ""
    if "://" in cleaned:
        parsed = urlsplit(cleaned)
        if parsed.scheme == "file":
            return None
        host = (parsed.hostname or "").lower()
    else:
        scp_match = _SCP_REMOTE_RE.match(cleaned)
        if scp_match is None:
            return None
        host = scp_match.group("host").lower()
    if not host:
        return None
    if host == "github.com" or host.endswith(".github.com"):
        return "github"
    if host == "gitlab.com" or host.endswith(".gitlab.com") or host.startswith("gitlab."):
        return "gitlab"
    return "other"


def is_test_file_path(rel_path: str) -> bool:
    """判断相对路径是否属于常见测试/Story 文件路径（支撑 Diff `exclude_tests=true`）。"""
    normalized = rel_path.replace("\\", "/").lstrip("./")
    return any(pattern.search(normalized) is not None for pattern in _TEST_PATH_PATTERNS)


def strip_agent_coauthors(message: str) -> tuple[str, int]:
    """自动剥离提交/合并消息中的 AI `Co-Authored-By:` 署名行，保留人类协作者署名。"""
    lines = message.replace("\r\n", "\n").split("\n")
    kept: list[str] = []
    stripped_count = 0
    for line in lines:
        match = _COAUTHOR_LINE_RE.match(line)
        if match is not None and _AGENT_COAUTHOR_RE.search(match.group(1)) is not None:
            stripped_count += 1
            continue
        kept.append(line)
    # 清理剥离尾部署名后遗留的多余空行，保留正文原有段落结构。
    while kept and not kept[-1].strip():
        kept.pop()
    return ("\n".join(kept), stripped_count)


def classify_git_error(stderr: str) -> tuple[str, int, bool]:
    """将 Git 标准错误输出归类为结构化错误码、HTTP 状态码与是否可重试标记。"""
    lower = stderr.lower()
    if any(
        token in lower
        for token in (
            "authentication failed",
            "could not read username",
            "could not read password",
            "permission denied (publickey)",
            "terminal prompts disabled",
            "invalid credentials",
            "host key verification failed",
            "returned error: 401",
            "returned error: 403",
            "access denied",
        )
    ):
        return ("GIT_AUTH_FAILED", 401, False)
    if any(
        token in lower
        for token in (
            "repository not found",
            "does not appear to be a git repository",
            "returned error: 404",
        )
    ):
        return ("GIT_REPO_NOT_FOUND", 404, False)
    if any(
        token in lower
        for token in (
            "could not resolve host",
            "unable to access",
            "connection refused",
            "network is unreachable",
            "failed to connect",
            "operation timed out",
            "timed out",
        )
    ):
        return ("GIT_NETWORK_ERROR", 502, True)
    if "conflict" in lower and ("merge" in lower or "automatic merge failed" in lower):
        return ("GIT_MERGE_CONFLICT", 409, False)
    return ("GIT_ERROR", 400, False)


def request_payload_hash(payload: Any) -> str:
    """计算请求体规范 JSON 的 SHA-256 摘要，用于 `Idempotency-Key` 参数一致性校验。"""
    encoded = jsonable_encoder(payload)
    canonical = json.dumps(encoded, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


def validation_error_response(exc: RequestValidationError) -> JSONResponse:
    """使用 `jsonable_encoder` 安全编码 Pydantic 校验错误（兼容 `@field_validator` `ValueError`），永不 500。"""
    encoded_errors = jsonable_encoder(exc.errors(), custom_encoder={BaseException: str})
    return JSONResponse(
        status_code=422,
        content={
            "error": {
                "code": "VALIDATION_ERROR",
                "message": "Request validation failed.",
                "retryable": False,
                "details": {"errors": encoded_errors},
            }
        },
    )


def fault_error_response(exc: Fault) -> JSONResponse:
    """将控制面 `Fault` 编码为 v2 统一错误信封。"""
    return JSONResponse(
        status_code=exc.status_code,
        content={
            "error": {
                "code": exc.code,
                "message": str(exc.detail),
                "retryable": exc.status_code >= 500,
                "details": dict(exc.details),
            }
        },
    )


class WorkspaceRoute(APIRoute):
    """工作区路由包装类：统一捕获领域异常、校验异常与鉴权异常，确保返回 v2 JSON 信封。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        """包装原始路由处理协程，将已知业务/校验异常映射为规范 HTTP 状态与错误信封。"""
        original_handler = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            if request.method not in ("GET", "HEAD", "OPTIONS"):
                lifespan = getattr(request.app.state, "lifespan", None)
                if lifespan is not None and bool(getattr(lifespan, "is_draining", False)):
                    err = ServerDrainingError()
                    return JSONResponse(status_code=err.http_status, content=err.to_envelope())
            try:
                return await original_handler(request)
            except RequestValidationError as exc:
                logger.warning("HTTP {} {} -> 422 VALIDATION_ERROR", request.method, request.url.path)
                return validation_error_response(exc)
            except DomainError as exc:
                logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.http_status, exc.code.value)
                return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())
            except WorkspaceError as exc:
                logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.http_status, exc.error_code)
                return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())
            except Fault as exc:
                logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.status_code, exc.code)
                return fault_error_response(exc)

        return _wrapped


def register_workspace_exception_handlers(app: FastAPI) -> None:
    """在 FastAPI 应用级注册工作区 v2 异常与 JSON 安全 422 校验处理器。"""

    async def _handle_validation(request: Request, exc: Exception) -> JSONResponse:
        if isinstance(exc, RequestValidationError):
            logger.warning("HTTP {} {} -> 422 VALIDATION_ERROR", request.method, request.url.path)
            return validation_error_response(exc)
        return JSONResponse(
            status_code=422,
            content={
                "error": {
                    "code": "VALIDATION_ERROR",
                    "message": "Request validation failed.",
                    "retryable": False,
                    "details": {},
                }
            },
        )

    async def _handle_domain(request: Request, exc: Exception) -> JSONResponse:
        if isinstance(exc, DomainError):
            logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.http_status, exc.code.value)
            return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())
        return JSONResponse(
            status_code=500,
            content={
                "error": {
                    "code": "INTERNAL_ERROR",
                    "message": "Internal server error.",
                    "retryable": False,
                    "details": {},
                }
            },
        )

    async def _handle_workspace(request: Request, exc: Exception) -> JSONResponse:
        if isinstance(exc, WorkspaceError):
            logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.http_status, exc.error_code)
            return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())
        return JSONResponse(
            status_code=500,
            content={
                "error": {
                    "code": "INTERNAL_ERROR",
                    "message": "Internal server error.",
                    "retryable": False,
                    "details": {},
                }
            },
        )

    async def _handle_fault(request: Request, exc: Exception) -> JSONResponse:
        if isinstance(exc, Fault):
            logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.status_code, exc.code)
            return fault_error_response(exc)
        return JSONResponse(
            status_code=500,
            content={
                "error": {
                    "code": "INTERNAL_ERROR",
                    "message": "Internal server error.",
                    "retryable": False,
                    "details": {},
                }
            },
        )

    app.add_exception_handler(RequestValidationError, _handle_validation)
    app.add_exception_handler(DomainError, _handle_domain)
    app.add_exception_handler(WorkspaceError, _handle_workspace)
    app.add_exception_handler(Fault, _handle_fault)


__all__ = [
    "CommandResult",
    "GitCommandError",
    "GitProvider",
    "InvalidWorkspacePathError",
    "NotAGitRepositoryError",
    "PathAccessDeniedError",
    "SubprocessRunner",
    "WorkspaceConflictError",
    "WorkspaceError",
    "WorkspaceRoute",
    "WorkspaceServiceUnavailableError",
    "WorktreeDirtyError",
    "build_safe_subprocess_env",
    "classify_git_error",
    "default_browse_roots",
    "detect_git_provider",
    "fault_error_response",
    "is_test_file_path",
    "is_within_roots",
    "normalize_allowed_roots",
    "normalize_utc_iso",
    "redact_url_credentials",
    "register_workspace_exception_handlers",
    "reject_null_bytes",
    "request_payload_hash",
    "resolve_browse_path_sync",
    "resolve_contained_path_sync",
    "run_subprocess",
    "strip_agent_coauthors",
    "utc_iso_now",
    "validate_git_pathspec",
    "validate_git_ref_arg",
    "validate_single_name",
    "validation_error_response",
]
