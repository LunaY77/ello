# pyright: strict
"""Git Remote 多协议解析与 OpenSSH `ssh -G` 别名无损展开（三态结果 + 有界缓存 + 并发去重）。"""

from __future__ import annotations

import asyncio
import re
import time
from collections import OrderedDict
from collections.abc import Callable
from dataclasses import dataclass
from typing import Literal
from urllib.parse import urlparse

from ello.core.logging import log

from ._subprocess import SubprocessRunner, run_subprocess
from .errors import GitHubValidationError
from .models import GitHubRemoteProtocol, GitHubRepoIdentity, RepoResolutionResult

DEFAULT_SSH_G_TIMEOUT_SEC = 5.0
SSH_ALIAS_SUCCESS_TTL_SEC = 60.0
SSH_ALIAS_FAILURE_TTL_SEC = 5.0
SSH_ALIAS_CACHE_MAX_ENTRIES = 256

# SCP 风格（兼容 git@host:o/r.git、org-12345@host:o/r.git 以及无用户前缀的 host:o/r.git）
_SCP_RE = re.compile(r"^(?:(?P<user>[A-Za-z0-9._-]+)@)?(?P<host>[A-Za-z0-9._-]+):(?P<path>[^/].+)$")
_SAFE_SSH_HOST_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$")
_STRICT_RFC_HOST_RE = re.compile(
    r"^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*(?::(?P<port>[1-9][0-9]{0,4}))?$"
)
_OWNER_REPO_SEGMENT_RE = re.compile(r"^[A-Za-z0-9._-]+$")
_GITHUB_URL_REF_RE = re.compile(
    r"^https?://(?P<host>[^/]+)/(?P<owner>[A-Za-z0-9._-]+)/(?P<repo>[A-Za-z0-9._-]+)/(?P<kind>pull|issues)/(?P<num>\d+)(?:[/?#].*)?$",
    re.IGNORECASE,
)
_GITHUB_SHORT_REF_RE = re.compile(
    r"^(?:(?P<host>[A-Za-z0-9._-]+(?::\d+)?)/)?(?P<owner>[A-Za-z0-9._-]+)/(?P<repo>[A-Za-z0-9._-]+)#(?P<num>\d+)$"
)


@dataclass(frozen=True, slots=True)
class ParsedRemoteUrl:
    """第一阶段纯语法解析产出的原始 Remote 字段（未展开 SSH 别名）。"""

    protocol: GitHubRemoteProtocol
    raw_host: str
    port: int | None
    owner: str
    repo: str
    remote_url: str


@dataclass(frozen=True, slots=True)
class _SshResolutionCacheEntry:
    resolved_host: str | None
    indeterminate: bool
    expires_at: float
    error: str | None = None


def _split_owner_repo(raw_path: str) -> tuple[str, str] | None:
    cleaned = raw_path.strip().lstrip("/").rstrip("/")
    if cleaned.endswith(".git"):
        cleaned = cleaned[:-4]
    parts = [seg for seg in cleaned.split("/") if seg]
    if len(parts) != 2:
        return None
    owner, repo = parts
    if not _OWNER_REPO_SEGMENT_RE.fullmatch(owner) or not _OWNER_REPO_SEGMENT_RE.fullmatch(repo):
        return None
    return owner, repo


def validate_github_host(host: str) -> str:
    """严格校验 GitHub 主机名符合 RFC 域名规范（禁止 `/`, `@`, `?`, `#`, 空白与控制字符），防 URL/SSRF 注入。"""
    cleaned = host.strip().lower()
    if not cleaned or len(cleaned) > 259:
        raise GitHubValidationError(f"Invalid GitHub host '{host}'.", details={"host": host[:120]})
    if any(ch in cleaned for ch in ("/", "@", "?", "#", "\\")) or any(
        ord(ch) <= 0x20 or ord(ch) == 0x7F for ch in cleaned
    ):
        raise GitHubValidationError(
            f"GitHub host '{host}' contains forbidden URL characters.",
            details={"host": host[:120]},
        )
    match = _STRICT_RFC_HOST_RE.fullmatch(cleaned)
    if match is None:
        raise GitHubValidationError(f"Invalid RFC hostname for GitHub host '{host}'.", details={"host": host[:120]})
    host_only = cleaned.split(":", 1)[0]
    if len(host_only) > 253:
        raise GitHubValidationError(f"GitHub hostname exceeds 253 characters: '{host}'.")
    port_str = match.group("port")
    if port_str is not None and int(port_str) > 65535:
        raise GitHubValidationError(f"Invalid TCP port in GitHub host '{host}'.", details={"host": host[:120]})
    return cleaned


def build_github_api_base_url(host: str, *, scheme: Literal["https", "http"] = "https") -> str:
    """按严格校验后的主机名构造 GitHub REST API 根路径（`github.com` 走 `api.github.com`，GHE 走 `/api/v3`）。"""
    cleaned = validate_github_host(host)
    if cleaned == "github.com":
        return "https://api.github.com"
    return f"{scheme}://{cleaned}/api/v3"


_SCHEME_PROTOCOLS: dict[str, GitHubRemoteProtocol] = {
    "https": "https",
    "http": "http",
    "ssh": "ssh",
    "git+ssh": "git+ssh",
    "git": "git",
}


def _parse_url_with_scheme(cleaned: str) -> ParsedRemoteUrl | None:
    parsed = urlparse(cleaned)
    protocol = _SCHEME_PROTOCOLS.get(parsed.scheme.lower())
    hostname = (parsed.hostname or "").strip().lower()
    if protocol is None or not hostname:
        return None
    try:
        port = parsed.port
    except ValueError:
        return None
    owner_repo = _split_owner_repo(parsed.path)
    if owner_repo is None:
        return None
    effective_port = port if protocol in {"https", "http"} else None
    return ParsedRemoteUrl(
        protocol=protocol,
        raw_host=hostname,
        port=effective_port,
        owner=owner_repo[0],
        repo=owner_repo[1],
        remote_url=cleaned,
    )


def parse_remote_url(remote_url: str) -> ParsedRemoteUrl | None:
    """解析 SCP / `ssh://` / `git+ssh://` / `https://` / `http://` / `git://` 远程地址。"""
    cleaned = remote_url.strip()
    if not cleaned:
        return None
    if "://" in cleaned:
        return _parse_url_with_scheme(cleaned)
    scp = _SCP_RE.fullmatch(cleaned)
    if scp is None:
        return None
    owner_repo = _split_owner_repo(scp.group("path"))
    if owner_repo is None:
        return None
    return ParsedRemoteUrl(
        protocol="scp",
        raw_host=scp.group("host").strip().lower(),
        port=None,
        owner=owner_repo[0],
        repo=owner_repo[1],
        remote_url=cleaned,
    )


def parse_github_ref(
    ref: str,
    *,
    default_host: str = "github.com",
    default_kind: Literal["pr", "issue"] = "pr",
) -> tuple[str, str, str, Literal["pr", "issue"], int] | None:
    """将 `owner/repo#123` 或完整 GitHub PR/Issue URL 归一化为 `(host, owner, repo, kind, number)`。"""
    cleaned = ref.strip()
    if not cleaned:
        return None
    url_match = _GITHUB_URL_REF_RE.fullmatch(cleaned)
    if url_match is not None:
        kind: Literal["pr", "issue"] = "pr" if url_match.group("kind").lower() == "pull" else "issue"
        return (
            url_match.group("host").lower(),
            url_match.group("owner"),
            url_match.group("repo"),
            kind,
            int(url_match.group("num")),
        )
    short_match = _GITHUB_SHORT_REF_RE.fullmatch(cleaned)
    if short_match is not None:
        host = (short_match.group("host") or default_host).lower()
        return (
            host,
            short_match.group("owner"),
            short_match.group("repo"),
            default_kind,
            int(short_match.group("num")),
        )
    return None


def _is_known_github_host(host: str, extra_github_hosts: frozenset[str]) -> bool:
    host_only = host.lower().split(":", 1)[0]
    if host_only == "github.com" or host_only.endswith(".ghe.com"):
        return True
    return host.lower() in extra_github_hosts or host_only in extra_github_hosts


def _extract_ssh_g_hostname(stdout: str) -> str | None:
    for line in stdout.splitlines():
        stripped = line.strip()
        if not stripped:
            continue
        parts = stripped.split(None, 1)
        if len(parts) == 2 and parts[0].lower() == "hostname":
            target = parts[1].strip().lower()
            if target:
                return target
    return None


class GitHubIdentityResolver:
    """两阶段 GitHub 仓库身份解析器：多协议 URL 解析 + OpenSSH `ssh -G -- <host>` 无损别名展开。"""

    def __init__(
        self,
        *,
        known_github_hosts: tuple[str, ...] = (),
        ssh_timeout_sec: float = DEFAULT_SSH_G_TIMEOUT_SEC,
        success_ttl_sec: float = SSH_ALIAS_SUCCESS_TTL_SEC,
        failure_ttl_sec: float = SSH_ALIAS_FAILURE_TTL_SEC,
        max_cache_entries: int = SSH_ALIAS_CACHE_MAX_ENTRIES,
        runner: SubprocessRunner | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._extra_hosts = frozenset(h.strip().lower() for h in known_github_hosts if h.strip())
        self._ssh_timeout_sec = ssh_timeout_sec
        self._success_ttl_sec = success_ttl_sec
        self._failure_ttl_sec = failure_ttl_sec
        self._max_cache_entries = max(1, max_cache_entries)
        self._runner: SubprocessRunner = runner or run_subprocess
        self._clock = clock
        self._cache: OrderedDict[str, _SshResolutionCacheEntry] = OrderedDict()
        self._inflight: dict[str, asyncio.Task[tuple[str | None, bool, str | None]]] = {}

    def clear_cache(self) -> None:
        """清空 SSH 别名解析缓存。"""
        self._cache.clear()

    def _read_cache(self, raw_host: str) -> _SshResolutionCacheEntry | None:
        entry = self._cache.get(raw_host)
        if entry is None:
            return None
        if self._clock() >= entry.expires_at:
            self._cache.pop(raw_host, None)
            return None
        self._cache.move_to_end(raw_host)
        return entry

    def _write_cache(self, raw_host: str, entry: _SshResolutionCacheEntry) -> None:
        self._cache[raw_host] = entry
        self._cache.move_to_end(raw_host)
        while len(self._cache) > self._max_cache_entries:
            self._cache.popitem(last=False)

    async def _probe_ssh_alias(self, cleaned: str) -> tuple[str | None, bool, str | None]:
        try:
            res = await self._runner(
                ["ssh", "-G", "--", cleaned],
                timeout=self._ssh_timeout_sec,
            )
        except FileNotFoundError:
            return self._cache_indeterminate(cleaned, "ssh_binary_not_found")
        except TimeoutError:
            log.warning(
                "OpenSSH 别名解析超时，返回 indeterminate",
                event_name="github_ssh_alias_timeout",
                raw_host=cleaned,
            )
            return self._cache_indeterminate(cleaned, "ssh_alias_resolution_timeout")
        except OSError as exc:
            return self._cache_indeterminate(cleaned, f"ssh_alias_os_error:{exc}")

        if res.returncode != 0:
            return self._cache_indeterminate(cleaned, f"ssh_g_exit_{res.returncode}")

        resolved = _extract_ssh_g_hostname(res.stdout_text) or cleaned
        self._write_cache(
            cleaned,
            _SshResolutionCacheEntry(
                resolved_host=resolved,
                indeterminate=False,
                expires_at=self._clock() + self._success_ttl_sec,
            ),
        )
        return resolved, False, None

    def _cache_indeterminate(self, cleaned: str, err: str) -> tuple[str | None, bool, str | None]:
        self._write_cache(
            cleaned,
            _SshResolutionCacheEntry(
                resolved_host=None,
                indeterminate=True,
                expires_at=self._clock() + self._failure_ttl_sec,
                error=err,
            ),
        )
        return None, True, err

    async def resolve_ssh_host_alias(self, raw_host: str) -> tuple[str | None, bool, str | None]:
        """执行 `ssh -G -- <raw_host>` 解析真实 `hostname`；返回 `(resolved_host, indeterminate, error)`。"""
        cleaned = raw_host.strip().lower()
        if not cleaned or not _SAFE_SSH_HOST_RE.fullmatch(cleaned):
            return None, False, "invalid_ssh_host"

        cached = self._read_cache(cleaned)
        if cached is not None:
            return cached.resolved_host, cached.indeterminate, cached.error

        existing_task = self._inflight.get(cleaned)
        if existing_task is not None:
            return await asyncio.shield(existing_task)

        task = asyncio.create_task(self._probe_ssh_alias(cleaned), name=f"ssh-alias:{cleaned}")
        self._inflight[cleaned] = task

        def _cleanup_inflight(finished: asyncio.Task[tuple[str | None, bool, str | None]]) -> None:
            if self._inflight.get(cleaned) is finished:
                self._inflight.pop(cleaned, None)
            if not finished.cancelled():
                _ = finished.exception()

        task.add_done_callback(_cleanup_inflight)
        return await asyncio.shield(task)

    async def resolve_remote(
        self,
        remote_url: str,
        *,
        extra_github_hosts: tuple[str, ...] = (),
    ) -> RepoResolutionResult:
        """将任意 Git Remote URL 无损解析为三态结果（绝不修改 `.git/config`）。"""
        parsed = parse_remote_url(remote_url)
        if parsed is None:
            return RepoResolutionResult(status="not_github", identity=None, error="unrecognized_remote_url")

        known_hosts = self._extra_hosts | frozenset(h.strip().lower() for h in extra_github_hosts if h.strip())
        host_with_port = f"{parsed.raw_host}:{parsed.port}" if parsed.port is not None else parsed.raw_host

        if _is_known_github_host(host_with_port, known_hosts):
            scheme: Literal["https", "http"] = "http" if parsed.protocol == "http" else "https"
            return RepoResolutionResult(
                status="github",
                identity=GitHubRepoIdentity(
                    host=host_with_port,
                    owner=parsed.owner,
                    repo=parsed.repo,
                    remote_url=parsed.remote_url,
                    raw_host=parsed.raw_host,
                    protocol=parsed.protocol,
                    api_base_url=build_github_api_base_url(host_with_port, scheme=scheme),
                    aliased=False,
                ),
            )

        # 非 GitHub 字面主机的 SSH / SCP 协议，通过 `ssh -G -- <raw_host>` 展开 ~/.ssh/config 别名
        if parsed.protocol in {"scp", "ssh", "git+ssh"}:
            resolved_host, indeterminate, err = await self.resolve_ssh_host_alias(parsed.raw_host)
            if indeterminate:
                return RepoResolutionResult(status="indeterminate", identity=None, error=err)
            if resolved_host is not None and _is_known_github_host(resolved_host, known_hosts):
                return RepoResolutionResult(
                    status="github",
                    identity=GitHubRepoIdentity(
                        host=resolved_host,
                        owner=parsed.owner,
                        repo=parsed.repo,
                        remote_url=parsed.remote_url,
                        raw_host=parsed.raw_host,
                        protocol=parsed.protocol,
                        api_base_url=build_github_api_base_url(resolved_host),
                        aliased=(resolved_host != parsed.raw_host),
                    ),
                )

        return RepoResolutionResult(status="not_github", identity=None)


__all__ = [
    "DEFAULT_SSH_G_TIMEOUT_SEC",
    "SSH_ALIAS_CACHE_MAX_ENTRIES",
    "SSH_ALIAS_FAILURE_TTL_SEC",
    "SSH_ALIAS_SUCCESS_TTL_SEC",
    "GitHubIdentityResolver",
    "ParsedRemoteUrl",
    "build_github_api_base_url",
    "parse_github_ref",
    "parse_remote_url",
    "validate_github_host",
]
