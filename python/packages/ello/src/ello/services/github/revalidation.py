# pyright: strict
"""基于 `ETag / If-None-Match` 的异步条件请求客户端：304 免配额缓存、LRU 淘汰与安全红线拦截。"""

from __future__ import annotations

import json
from collections import OrderedDict
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any, cast

import httpx

from ello.core.logging import log

from .errors import GitHubAuthError, GitHubRateLimitError
from .guards import assert_github_http_operation_allowed, normalize_github_http_path
from .identity import build_github_api_base_url
from .models import RateLimitSnapshot
from .rate_limit import GitHubRateLimitTracker

DEFAULT_ETAG_MAX_ENTRIES = 512
DEFAULT_ETAG_MAX_TOTAL_BYTES = 16 * 1024 * 1024
DEFAULT_ETAG_MAX_ENTRY_BYTES = 2 * 1024 * 1024
DEFAULT_HTTP_TIMEOUT_SEC = 15.0


@dataclass(frozen=True, slots=True)
class RevalidatedResponse:
    """条件请求结果：命中 `304 Not Modified` 时 `not_modified=True` 且 `spend=0`。"""

    status_code: int
    data: Any
    etag: str | None
    not_modified: bool
    spend: int
    rate_limit: RateLimitSnapshot


@dataclass(frozen=True, slots=True)
class _EtagCacheEntry:
    etag: str
    raw_bytes: bytes
    size_bytes: int


class BoundedEtagCache:
    """有界 LRU ETag 响应体缓存（上限 512 条 / 16 MB 总容量 / 单条 <= 2 MB）。"""

    def __init__(
        self,
        *,
        max_entries: int = DEFAULT_ETAG_MAX_ENTRIES,
        max_total_bytes: int = DEFAULT_ETAG_MAX_TOTAL_BYTES,
        max_entry_bytes: int = DEFAULT_ETAG_MAX_ENTRY_BYTES,
    ) -> None:
        self._max_entries = max(1, max_entries)
        self._max_total_bytes = max(1024, max_total_bytes)
        self._max_entry_bytes = max(256, max_entry_bytes)
        self._entries: OrderedDict[str, _EtagCacheEntry] = OrderedDict()
        self._total_bytes = 0

    @property
    def entry_count(self) -> int:
        """当前缓存条目数。"""
        return len(self._entries)

    @property
    def total_bytes(self) -> int:
        """当前缓存占用总字节数。"""
        return self._total_bytes

    def get(self, key: str) -> _EtagCacheEntry | None:
        """按缓存键读取条目并刷新 LRU 顺序。"""
        entry = self._entries.get(key)
        if entry is None:
            return None
        self._entries.move_to_end(key)
        return entry

    def put(self, key: str, *, etag: str, raw_bytes: bytes) -> bool:
        """写入 ETag 与原始 JSON 字节；单条超过 2 MB 时拒绝缓存并返回 `False`。"""
        size = len(raw_bytes)
        if size > self._max_entry_bytes:
            return False
        existing = self._entries.pop(key, None)
        if existing is not None:
            self._total_bytes -= existing.size_bytes

        while self._entries and (
            len(self._entries) >= self._max_entries or self._total_bytes + size > self._max_total_bytes
        ):
            _, evicted = self._entries.popitem(last=False)
            self._total_bytes -= evicted.size_bytes

        self._entries[key] = _EtagCacheEntry(etag=etag, raw_bytes=raw_bytes, size_bytes=size)
        self._total_bytes += size
        return True

    def clear(self) -> None:
        """清空全部缓存条目。"""
        self._entries.clear()
        self._total_bytes = 0


def _prepare_safe_endpoint(method: str, endpoint: str) -> str:
    """校验安全红线并返回规范化路径（保留查询串），确保发往网络的 URL 与守卫判定路径一致。"""
    assert_github_http_operation_allowed(method, endpoint)
    base, sep, query = endpoint.strip().partition("?")
    norm_path = normalize_github_http_path(base)
    return f"{norm_path}?{query}" if sep and query else norm_path


def build_etag_cache_key(*, host: str, account: str, endpoint: str) -> str:
    """构造规范 ETag 缓存键：`f"{host}:{account}:{endpoint}"`。"""
    norm_host = host.strip().lower() or "github.com"
    norm_acc = account.strip() or "default"
    norm_ep = endpoint.strip()
    if not norm_ep.startswith("/"):
        norm_ep = f"/{norm_ep}"
    return f"{norm_host}:{norm_acc}:{norm_ep}"


class GitHubRevalidatingClient:
    """支持 `ETag / If-None-Match` 304 免配额与安全红线拦截的异步 GitHub REST 客户端。"""

    def __init__(
        self,
        *,
        rate_limits: GitHubRateLimitTracker | None = None,
        cache: BoundedEtagCache | None = None,
        transport: httpx.AsyncBaseTransport | None = None,
        timeout_sec: float = DEFAULT_HTTP_TIMEOUT_SEC,
    ) -> None:
        self._rate_limits = rate_limits or GitHubRateLimitTracker()
        self._cache = cache or BoundedEtagCache()
        self._transport = transport
        self._timeout_sec = timeout_sec
        self._client: httpx.AsyncClient | None = None

    @property
    def cache(self) -> BoundedEtagCache:
        """底层有界 ETag LRU 缓存实例。"""
        return self._cache

    @property
    def rate_limits(self) -> GitHubRateLimitTracker:
        """按 `(host, account)` 隔离的配额追踪器。"""
        return self._rate_limits

    def _get_client(self) -> httpx.AsyncClient:
        if self._client is None or self._client.is_closed:
            self._client = httpx.AsyncClient(
                transport=self._transport,
                timeout=self._timeout_sec,
                follow_redirects=True,
            )
        return self._client

    async def aclose(self) -> None:
        """优雅关闭底层异步 HTTP 连接池。"""
        if self._client is not None and not self._client.is_closed:
            await self._client.aclose()
        self._client = None

    def _build_headers(self, token: str, *, etag: str | None = None) -> dict[str, str]:
        headers = {
            "Authorization": f"Bearer {token}",
            "Accept": "application/vnd.github+json",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "Ello-GitHub-Connector/1.0",
        }
        if etag:
            headers["If-None-Match"] = etag
        return headers

    async def get_json(
        self,
        *,
        host: str = "github.com",
        account: str = "default",
        token: str,
        endpoint: str,
        bypass_cache: bool = False,
        enforce_circuit: bool = True,
    ) -> RevalidatedResponse:
        """发起带 `If-None-Match` 的条件 GET 请求；命中 304 直接回放缓存且记 `spend=0`。"""
        norm_endpoint = _prepare_safe_endpoint("GET", endpoint)

        if enforce_circuit:
            retry_s = self._rate_limits.retry_after_seconds(host=host, account=account)
            if retry_s > 0:
                raise GitHubRateLimitError(
                    f"GitHub API circuit breaker open for {host} ({account}); retry after {retry_s:.0f}s.",
                    retry_after_seconds=retry_s,
                    details={"host": host, "account": account},
                )

        cache_key = build_etag_cache_key(host=host, account=account, endpoint=norm_endpoint)
        cached = None if bypass_cache else self._cache.get(cache_key)
        headers = self._build_headers(token, etag=cached.etag if cached is not None else None)

        url = f"{build_github_api_base_url(host)}{norm_endpoint}"
        resp = await self._get_client().get(url, headers=headers)

        if resp.status_code == 304 and cached is not None:
            # HTTP 304 Not Modified 不扣减 Primary Rate Limit，spend = 0
            snap = self._rate_limits.snapshot(host=host, account=account)
            return RevalidatedResponse(
                status_code=304,
                data=json.loads(cached.raw_bytes.decode("utf-8")),
                etag=cached.etag,
                not_modified=True,
                spend=0,
                rate_limit=snap,
            )

        snap = self._rate_limits.update_from_headers(
            host=host,
            account=account,
            headers=resp.headers,
            status_code=resp.status_code,
        )

        if resp.status_code == 401:
            raise GitHubAuthError(
                f"GitHub API rejected credentials on {host} (HTTP 401).",
                details={"host": host, "endpoint": norm_endpoint},
            )

        if resp.status_code in {403, 429} and (
            snap.remaining == 0 or "retry-after" in {k.lower() for k in resp.headers} or resp.status_code == 429
        ):
            retry_s = self._rate_limits.retry_after_seconds(host=host, account=account)
            raise GitHubRateLimitError(
                f"GitHub API rate limited on {host} (HTTP {resp.status_code}).",
                retry_after_seconds=retry_s or None,
                details={"host": host, "endpoint": norm_endpoint, "status_code": resp.status_code},
            )

        resp.raise_for_status()
        raw_bytes = resp.content
        parsed = json.loads(raw_bytes.decode("utf-8"))
        resp_etag = resp.headers.get("ETag") or resp.headers.get("etag")
        if resp_etag:
            self._cache.put(cache_key, etag=resp_etag, raw_bytes=raw_bytes)

        return RevalidatedResponse(
            status_code=resp.status_code,
            data=parsed,
            etag=resp_etag,
            not_modified=False,
            spend=1,
            rate_limit=snap,
        )

    async def fetch_rate_limit(
        self,
        *,
        host: str = "github.com",
        account: str = "default",
        token: str,
    ) -> RateLimitSnapshot:
        """调用免配额接口 `GET /rate_limit` 查询实时水位（绝不消耗配额）。"""
        url = f"{build_github_api_base_url(host)}/rate_limit"
        resp = await self._get_client().get(url, headers=self._build_headers(token))
        if resp.status_code == 401:
            raise GitHubAuthError(f"GitHub API rejected credentials on {host} (HTTP 401).")
        resp.raise_for_status()
        raw_payload: object = resp.json()
        if isinstance(raw_payload, dict):
            return self._rate_limits.update_from_rate_limit_payload(
                host=host,
                account=account,
                payload=cast(Mapping[str, object], raw_payload),
            )
        return self._rate_limits.snapshot(host=host, account=account)

    async def fetch_authenticated_user(
        self,
        *,
        host: str = "github.com",
        account: str = "default",
        token: str,
    ) -> dict[str, Any]:
        """查询当前 Token 对应的 GitHub 用户元数据（含不可变数字 `id` 与 `login`）。"""
        res = await self.get_json(host=host, account=account, token=token, endpoint="/user")
        raw_user: object = res.data
        if isinstance(raw_user, dict):
            return cast(dict[str, Any], raw_user)
        return {}

    async def post_json(
        self,
        *,
        host: str = "github.com",
        account: str = "default",
        token: str,
        endpoint: str,
        body: Mapping[str, Any],
        method: str = "POST",
    ) -> dict[str, Any]:
        """执行受安全红线保护的写请求（强制经 `assert_github_http_operation_allowed` 拦截高危路径）。"""
        upper_method = method.strip().upper()
        norm_endpoint = _prepare_safe_endpoint(upper_method, endpoint)

        url = f"{build_github_api_base_url(host)}{norm_endpoint}"
        resp = await self._get_client().request(
            upper_method,
            url,
            headers=self._build_headers(token),
            json=dict(body),
        )
        self._rate_limits.update_from_headers(
            host=host,
            account=account,
            headers=resp.headers,
            status_code=resp.status_code,
        )
        if resp.status_code == 401:
            raise GitHubAuthError(f"GitHub API rejected credentials on {host} (HTTP 401).")
        resp.raise_for_status()
        if not resp.content:
            return {}
        raw_data: object = resp.json()
        return cast(dict[str, Any], raw_data) if isinstance(raw_data, dict) else {"data": raw_data}

    async def post_issue_comment(
        self,
        *,
        host: str = "github.com",
        account: str = "default",
        token: str,
        owner: str,
        repo: str,
        number: int,
        body: str,
    ) -> dict[str, Any]:
        """在指定 PR 或 Issue 下发表普通评论（低危允许操作）。"""
        log.info(
            "向 GitHub PR/Issue 发表评论",
            event_name="github_post_comment",
            host=host,
            repo=f"{owner}/{repo}",
            number=number,
        )
        return await self.post_json(
            host=host,
            account=account,
            token=token,
            endpoint=f"/repos/{owner}/{repo}/issues/{number}/comments",
            body={"body": body},
        )


__all__ = [
    "DEFAULT_ETAG_MAX_ENTRIES",
    "DEFAULT_ETAG_MAX_ENTRY_BYTES",
    "DEFAULT_ETAG_MAX_TOTAL_BYTES",
    "DEFAULT_HTTP_TIMEOUT_SEC",
    "BoundedEtagCache",
    "GitHubRevalidatingClient",
    "RevalidatedResponse",
    "build_etag_cache_key",
]
