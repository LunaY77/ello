# pyright: strict
"""按 `(host, account)` 隔离的 GitHub REST 配额水位追踪与分级熔断器。"""

from __future__ import annotations

import time
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from datetime import UTC, datetime
from typing import Any, cast

from ello.core.logging import log

from .models import RateLimitSnapshot

DEFAULT_LOW_REMAINING_THRESHOLD = 50
DEGRADED_L1_BACKOFF_SEC = 120.0
DEFAULT_SECONDARY_LIMIT_BACKOFF_SEC = 60.0


@dataclass(slots=True)
class _RateBucket:
    host: str
    account: str
    limit: int = 5000
    remaining: int = 5000
    used: int = 0
    reset_epoch: float | None = None
    retry_after_epoch: float | None = None


def _epoch_to_iso(epoch: float | None) -> str | None:
    if epoch is None:
        return None
    return datetime.fromtimestamp(epoch, tz=UTC).isoformat(timespec="seconds").replace("+00:00", "Z")


def _parse_int_header(headers: Mapping[str, str], name: str) -> int | None:
    for key, val in headers.items():
        if key.lower() == name.lower():
            try:
                return int(val.strip())
            except ValueError:
                return None
    return None


class GitHubRateLimitTracker:
    """按 `(host, account)` 独立维护 GitHub Primary/Secondary Rate Limit 水位与熔断窗口。"""

    def __init__(
        self,
        *,
        low_remaining_threshold: int = DEFAULT_LOW_REMAINING_THRESHOLD,
        epoch_clock: Callable[[], float] = time.time,
    ) -> None:
        self._low_threshold = max(1, low_remaining_threshold)
        self._epoch_clock = epoch_clock
        self._buckets: dict[tuple[str, str], _RateBucket] = {}

    def _bucket(self, host: str, account: str) -> _RateBucket:
        key = (host.strip().lower() or "github.com", account.strip() or "default")
        bucket = self._buckets.get(key)
        if bucket is None:
            bucket = _RateBucket(host=key[0], account=key[1])
            self._buckets[key] = bucket
        return bucket

    def _apply_circuit_window(
        self,
        bucket: _RateBucket,
        *,
        status_code: int,
        retry_after: int | None,
    ) -> None:
        now = self._epoch_clock()
        if status_code not in {403, 429}:
            if bucket.retry_after_epoch is not None and now >= bucket.retry_after_epoch:
                bucket.retry_after_epoch = None
            return
        if retry_after is not None and retry_after > 0:
            bucket.retry_after_epoch = now + float(retry_after)
        elif bucket.remaining == 0 and bucket.reset_epoch is not None and bucket.reset_epoch > now:
            bucket.retry_after_epoch = bucket.reset_epoch
        elif status_code == 429:
            bucket.retry_after_epoch = now + DEFAULT_SECONDARY_LIMIT_BACKOFF_SEC
        log.warning(
            "GitHub 配额触发限流熔断窗口",
            event_name="github_rate_limit_circuit_open",
            host=bucket.host,
            account=bucket.account,
            status_code=status_code,
            remaining=bucket.remaining,
            retry_after_until=_epoch_to_iso(bucket.retry_after_epoch),
        )

    def update_from_headers(
        self,
        *,
        host: str,
        account: str,
        headers: Mapping[str, str],
        status_code: int = 200,
    ) -> RateLimitSnapshot:
        """依据 GitHub REST 响应头（含 403/429 的 `Retry-After` / `X-RateLimit-Reset`）刷新配额水位。"""
        bucket = self._bucket(host, account)
        limit = _parse_int_header(headers, "X-RateLimit-Limit")
        remaining = _parse_int_header(headers, "X-RateLimit-Remaining")
        used = _parse_int_header(headers, "X-RateLimit-Used")
        reset = _parse_int_header(headers, "X-RateLimit-Reset")
        retry_after = _parse_int_header(headers, "Retry-After")

        if limit is not None and limit >= 0:
            bucket.limit = limit
        if remaining is not None and remaining >= 0:
            bucket.remaining = remaining
        if used is not None and used >= 0:
            bucket.used = used
        elif limit is not None and remaining is not None:
            bucket.used = max(0, limit - remaining)
        if reset is not None and reset > 0:
            bucket.reset_epoch = float(reset)

        self._apply_circuit_window(bucket, status_code=status_code, retry_after=retry_after)
        return self.snapshot(host=bucket.host, account=bucket.account)

    def update_from_rate_limit_payload(
        self,
        *,
        host: str,
        account: str,
        payload: Mapping[str, object],
    ) -> RateLimitSnapshot:
        """从免配额接口 `GET /rate_limit` 返回体解析 `resources.core` 更新本地水位快照。"""
        bucket = self._bucket(host, account)
        resources_raw = payload.get("resources")
        resources = cast(Mapping[str, Any], resources_raw) if isinstance(resources_raw, Mapping) else None
        core_raw: object = resources.get("core") if resources is not None else payload.get("rate")
        if isinstance(core_raw, Mapping):
            core = cast(Mapping[str, Any], core_raw)
            limit = core.get("limit")
            remaining = core.get("remaining")
            used = core.get("used")
            reset = core.get("reset")
            if isinstance(limit, int) and limit >= 0:
                bucket.limit = limit
            if isinstance(remaining, int) and remaining >= 0:
                bucket.remaining = remaining
            if isinstance(used, int) and used >= 0:
                bucket.used = used
            if isinstance(reset, (int, float)) and reset > 0:
                bucket.reset_epoch = float(reset)
        return self.snapshot(host=bucket.host, account=bucket.account)

    def snapshot(self, *, host: str = "github.com", account: str = "default") -> RateLimitSnapshot:
        """读取指定 `(host, account)` 的不可变配额水位快照。"""
        bucket = self._bucket(host, account)
        now = self._epoch_clock()
        if bucket.retry_after_epoch is not None and now >= bucket.retry_after_epoch:
            bucket.retry_after_epoch = None
        degraded = bucket.remaining < self._low_threshold or bucket.retry_after_epoch is not None
        return RateLimitSnapshot(
            host=bucket.host,
            account=bucket.account,
            limit=bucket.limit,
            remaining=bucket.remaining,
            used=bucket.used,
            reset_at=_epoch_to_iso(bucket.reset_epoch),
            retry_after_until=_epoch_to_iso(bucket.retry_after_epoch),
            degraded=degraded,
        )

    def retry_after_seconds(self, *, host: str = "github.com", account: str = "default") -> float:
        """若当前处于 403/429 熔断窗口则返回剩余退避秒数，否则返回 `0.0`。"""
        bucket = self._bucket(host, account)
        if bucket.retry_after_epoch is None:
            return 0.0
        delta = bucket.retry_after_epoch - self._epoch_clock()
        if delta <= 0:
            bucket.retry_after_epoch = None
            return 0.0
        return delta

    def should_pause_l2(self, *, host: str = "github.com", account: str = "default") -> bool:
        """当 `core.remaining < 50` 或处于熔断窗口时返回 `True`，暂停 L2 轮询。"""
        snap = self.snapshot(host=host, account=account)
        return snap.degraded

    def recommended_l1_interval(
        self,
        *,
        base_interval_sec: float,
        host: str = "github.com",
        account: str = "default",
    ) -> float:
        """计算 L1 活跃监听在当前配额水位下的有效轮询周期（低水位退避至 120s 或遵守熔断窗口）。"""
        retry_s = self.retry_after_seconds(host=host, account=account)
        if retry_s > 0:
            return max(DEGRADED_L1_BACKOFF_SEC, retry_s)
        snap = self.snapshot(host=host, account=account)
        if snap.remaining < self._low_threshold:
            return max(base_interval_sec, DEGRADED_L1_BACKOFF_SEC)
        return base_interval_sec


__all__ = [
    "DEFAULT_LOW_REMAINING_THRESHOLD",
    "DEFAULT_SECONDARY_LIMIT_BACKOFF_SEC",
    "DEGRADED_L1_BACKOFF_SEC",
    "GitHubRateLimitTracker",
]
