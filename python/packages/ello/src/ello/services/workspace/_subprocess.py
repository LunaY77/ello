# pyright: strict
"""工作区子进程执行、Git 纯函数与游标编解码原语。"""

from __future__ import annotations

import asyncio
import base64
import contextlib
import os
import re
import shutil
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Literal, Protocol
from urllib.parse import urlsplit, urlunsplit

from ello.core.errors import InvalidRequestError
from ello.services.workspace._paths import (
    default_browse_roots,
    is_within_roots,
    normalize_allowed_roots,
    reject_null_bytes,
    resolve_browse_path_sync,
    resolve_contained_path_sync,
    validate_git_pathspec,
    validate_git_ref_arg,
    validate_single_name,
)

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

_SCP_REMOTE_RE = re.compile(r"^(?:[^@\s/:]+@)?(?P<host>[^:\s/]+):(?P<path>.+)$")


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


def _resolve_subprocess_binary(executable: str, env: Mapping[str, str]) -> str:
    """通过 `shutil.which` 预解析裸可执行文件名，兼容 Windows `.exe`/`.cmd`/`.bat` 解析。"""
    if not executable or "/" in executable or "\\" in executable:
        return executable
    search_path = env.get("PATH") or env.get("Path") or os.environ.get("PATH")
    resolved = shutil.which(executable, path=search_path)
    return resolved if resolved is not None else executable


async def run_subprocess(
    argv: Sequence[str],
    *,
    cwd: str | Path | None = None,
    env_extra: Mapping[str, str] | None = None,
    stdin_data: bytes | None = None,
    timeout: float = 30.0,
) -> CommandResult:
    """严格基于 `asyncio.create_subprocess_exec` 执行参数数组命令，带二进制预解析、超时与句柄清理。"""
    if not argv:
        raise ValueError("argv must not be empty")
    env = build_safe_subprocess_env(env_extra)
    resolved_exe = _resolve_subprocess_binary(argv[0], env)
    resolved_argv = (resolved_exe, *argv[1:])
    cwd_str = str(cwd) if cwd is not None else None
    proc = await asyncio.create_subprocess_exec(
        *resolved_argv,
        cwd=cwd_str,
        stdin=asyncio.subprocess.PIPE if stdin_data is not None else asyncio.subprocess.DEVNULL,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        env=env,
    )
    try:
        stdout, stderr = await asyncio.wait_for(proc.communicate(stdin_data), timeout=timeout)
    except (TimeoutError, asyncio.CancelledError):
        if proc.returncode is None:
            with contextlib.suppress(ProcessLookupError, OSError):
                proc.kill()
            with contextlib.suppress(OSError, ProcessLookupError, asyncio.CancelledError):
                await proc.wait()
        raise
    return CommandResult(
        returncode=proc.returncode if proc.returncode is not None else -1,
        stdout=stdout or b"",
        stderr=stderr or b"",
    )


def _format_utc_iso(dt: datetime) -> str:
    return dt.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def utc_iso_now() -> str:
    """返回当前 UTC 毫秒精度 ISO 8601 字符串。"""
    return _format_utc_iso(datetime.now(UTC))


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
    return _format_utc_iso(parsed)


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
    while kept and not kept[-1].strip():
        kept.pop()
    return ("\n".join(kept), stripped_count)


def classify_git_error(stderr: str) -> tuple[str, int, bool]:
    """将 Git 标准错误输出归类为结构化错误码、HTTP 状态码与是否可重试标记。"""
    lower = stderr.lower()
    auth_tokens = (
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
    if any(token in lower for token in auth_tokens):
        return ("GIT_AUTH_FAILED", 401, False)
    not_found_tokens = (
        "repository not found",
        "does not appear to be a git repository",
        "returned error: 404",
    )
    if any(token in lower for token in not_found_tokens):
        return ("GIT_REPO_NOT_FOUND", 404, False)
    net_tokens = (
        "could not resolve host",
        "unable to access",
        "connection refused",
        "network is unreachable",
        "failed to connect",
        "operation timed out",
        "timed out",
    )
    if any(token in lower for token in net_tokens):
        return ("GIT_NETWORK_ERROR", 502, True)
    if "conflict" in lower and ("merge" in lower or "automatic merge failed" in lower):
        return ("GIT_MERGE_CONFLICT", 409, False)
    return ("GIT_ERROR", 400, False)


def encode_cursor(*parts: object) -> str:
    """将有序键值元组编码为 URL 安全的 Base64 游标字符串。"""
    raw = "|".join(str(part) for part in parts).encode("utf-8")
    return base64.urlsafe_b64encode(raw).decode("ascii")


def decode_cursor_parts(cursor: str | None, count: int) -> list[str] | None:
    """严格解码 Base64 游标并校验字段数量，非法时抛出 400 InvalidRequestError。"""
    if not cursor:
        return None
    if len(cursor) > 512:
        raise InvalidRequestError("Invalid cursor")
    try:
        values = base64.b64decode(cursor, altchars=b"-_", validate=True).decode("utf-8").split("|")
    except (ValueError, UnicodeDecodeError) as exc:
        raise InvalidRequestError("Invalid cursor") from exc
    if len(values) != count:
        raise InvalidRequestError("Invalid cursor")
    return values


def decode_pair_cursor(cursor: str | None) -> tuple[str, str] | None:
    """解码 `(updated_at, id)` 双段游标。"""
    values = decode_cursor_parts(cursor, 2)
    if values is None:
        return None
    return (values[0], values[1])


__all__ = [
    "CommandResult",
    "GitProvider",
    "SubprocessRunner",
    "build_safe_subprocess_env",
    "classify_git_error",
    "decode_cursor_parts",
    "decode_pair_cursor",
    "default_browse_roots",
    "detect_git_provider",
    "encode_cursor",
    "is_test_file_path",
    "is_within_roots",
    "normalize_allowed_roots",
    "normalize_utc_iso",
    "redact_url_credentials",
    "reject_null_bytes",
    "resolve_browse_path_sync",
    "resolve_contained_path_sync",
    "run_subprocess",
    "strip_agent_coauthors",
    "utc_iso_now",
    "validate_git_pathspec",
    "validate_git_ref_arg",
    "validate_single_name",
]
