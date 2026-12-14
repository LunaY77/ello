# pyright: strict
"""按真实来源 IP 滑动窗口限流器（供 `POST /v1/pairing/exchange` 防止配对码暴力破解）。"""

from __future__ import annotations

import threading
import time
from collections import OrderedDict, deque
from collections.abc import Callable

from ello.core.errors import RateLimitedError

DEFAULT_PAIRING_EXCHANGE_MAX_REQUESTS = 5
DEFAULT_PAIRING_EXCHANGE_WINDOW_SEC = 60.0
DEFAULT_MAX_TRACKED_CLIENTS = 4096


class PairingExchangeRateLimiter:
    """线程安全、有界容量的每 IP 滑动窗口限流器（默认 5 次 / 60 秒）。"""

    def __init__(
        self,
        *,
        max_requests: int = DEFAULT_PAIRING_EXCHANGE_MAX_REQUESTS,
        window_sec: float = DEFAULT_PAIRING_EXCHANGE_WINDOW_SEC,
        max_clients: int = DEFAULT_MAX_TRACKED_CLIENTS,
        monotonic: Callable[[], float] = time.monotonic,
    ) -> None:
        if max_requests < 1:
            raise ValueError("max_requests must be >= 1")
        if window_sec <= 0:
            raise ValueError("window_sec must be > 0")
        if max_clients < 1:
            raise ValueError("max_clients must be >= 1")
        self._max_requests = max_requests
        self._window_sec = float(window_sec)
        self._max_clients = max_clients
        self._monotonic = monotonic
        self._lock = threading.Lock()
        self._buckets: OrderedDict[str, deque[float]] = OrderedDict()

    @property
    def max_requests(self) -> int:
        """单窗口允许的最大请求次数。"""
        return self._max_requests

    @property
    def window_sec(self) -> float:
        """滑动窗口长度（秒）。"""
        return self._window_sec

    def _prune_bucket(self, bucket: deque[float], cutoff: float) -> None:
        while bucket and bucket[0] <= cutoff:
            bucket.popleft()

    def check_and_record(self, client_ip: str) -> None:
        """记录单次交换尝试；若该来源 IP 在窗口内已超限则抛出 `RateLimitedError`（HTTP 429）。"""
        key = client_ip.strip() or "unknown"
        now = self._monotonic()
        cutoff = now - self._window_sec
        with self._lock:
            bucket = self._buckets.get(key)
            if bucket is None:
                while len(self._buckets) >= self._max_clients:
                    self._buckets.popitem(last=False)
                bucket = deque[float]()
                self._buckets[key] = bucket
            else:
                self._buckets.move_to_end(key)
                self._prune_bucket(bucket, cutoff)

            if len(bucket) >= self._max_requests:
                retry_after_sec = max(0.0, self._window_sec - (now - bucket[0]))
                raise RateLimitedError(
                    "Too many pairing exchange attempts from this IP; retry later.",
                    details={"retry_after_ms": int(retry_after_sec * 1000) + 1},
                )
            bucket.append(now)

    def clear(self) -> None:
        """清空所有来源 IP 的限流记录。"""
        with self._lock:
            self._buckets.clear()


__all__ = [
    "DEFAULT_MAX_TRACKED_CLIENTS",
    "DEFAULT_PAIRING_EXCHANGE_MAX_REQUESTS",
    "DEFAULT_PAIRING_EXCHANGE_WINDOW_SEC",
    "PairingExchangeRateLimiter",
]
