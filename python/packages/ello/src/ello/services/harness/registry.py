# pyright: strict
"""HarnessRegistry：四大 Harness 适配器注册表、并发探测缓存与熔断器健康聚合。"""

from __future__ import annotations

import asyncio
from collections.abc import Iterable, Sequence

from ello.core.errors import ResourceNotFoundError
from ello.services.realtime import RealtimeHub

from .base import (
    HARNESS_IDS,
    HarnessAdapter,
    HarnessId,
    HarnessProbeResult,
)

CANONICAL_HARNESS_ORDER: tuple[HarnessId, ...] = ("native", "claude", "codex", "agy")


class HarnessRegistry:
    """统一管理 `native`/`claude`/`codex`/`agy` 适配器及其探测缓存。"""

    def __init__(
        self,
        adapters: Iterable[HarnessAdapter] = (),
        *,
        realtime_hub: RealtimeHub | None = None,
    ) -> None:
        self._adapters: dict[HarnessId, HarnessAdapter] = {}
        self._cache: dict[HarnessId, HarnessProbeResult] = {}
        self._lock = asyncio.Lock()
        self._hub = realtime_hub
        for adapter in adapters:
            self.register(adapter)

    def register(self, adapter: HarnessAdapter) -> None:
        """注册或替换一个 Harness 适配器，并失效其旧探测缓存。"""
        if adapter.id not in HARNESS_IDS:
            raise ValueError(f"Unsupported harness_id: {adapter.id!r}")
        self._adapters[adapter.id] = adapter
        self._cache.pop(adapter.id, None)

    def registered_ids(self) -> tuple[HarnessId, ...]:
        """按规范顺序返回已注册的 Harness ID 列表。"""
        return tuple(hid for hid in CANONICAL_HARNESS_ORDER if hid in self._adapters)

    def get(self, harness_id: HarnessId) -> HarnessAdapter:
        """按 ID 获取已注册的 Harness 适配器；未注册时抛出 `ResourceNotFoundError`。"""
        adapter = self._adapters.get(harness_id)
        if adapter is None:
            raise ResourceNotFoundError(entity="harness", entity_id=harness_id)
        return adapter

    async def probe_one(
        self, harness_id: HarnessId, *, force: bool = False, publish: bool = True
    ) -> HarnessProbeResult:
        """探测单个 Harness；`force=False` 时优先复用缓存结果，`publish=False` 可静默预热缓存。"""
        adapter = self.get(harness_id)
        if not force and harness_id in self._cache:
            return self._cache[harness_id]
        result = await adapter.probe()
        self._cache[harness_id] = result
        if publish:
            self._publish_probe_delta(result)
        return result

    async def probe_all(
        self,
        *,
        harness_ids: Sequence[HarnessId] | None = None,
        force: bool = False,
    ) -> tuple[HarnessProbeResult, ...]:
        """并发探测全部（或指定子集）已注册 Harness 并返回有序结果。"""
        targets: tuple[HarnessId, ...] = tuple(harness_ids) if harness_ids is not None else self.registered_ids()
        for hid in targets:
            self.get(hid)
        async with self._lock:
            to_probe: list[HarnessId] = [hid for hid in targets if force or hid not in self._cache]
            if to_probe:
                probed = await asyncio.gather(*(self._adapters[hid].probe() for hid in to_probe))
                for result in probed:
                    self._cache[result.harness_id] = result
                    self._publish_probe_delta(result)
            return tuple(self._cache[hid] for hid in targets)

    def cached_results(self) -> tuple[HarnessProbeResult, ...]:
        """返回当前已缓存的探测结果快照（不触发子进程调用）。"""
        return tuple(self._cache[hid] for hid in CANONICAL_HARNESS_ORDER if hid in self._cache)

    def _publish_probe_delta(self, result: HarnessProbeResult) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        self._hub.publish_global(
            "harness",
            result.harness_id,
            "updated",
            payload={
                "harness_id": result.harness_id,
                "installed": result.installed,
                "healthy": result.healthy,
                "cli_version": result.cli_version,
                "circuit_breaker_state": result.circuit_breaker.state,
            },
        )

    async def aclose(self) -> None:
        """释放持有连接池等异步资源的已注册适配器。"""
        for adapter in self._adapters.values():
            closer = getattr(adapter, "aclose", None)
            if callable(closer):
                maybe_coro = closer()
                if asyncio.iscoroutine(maybe_coro):
                    await maybe_coro


__all__ = [
    "CANONICAL_HARNESS_ORDER",
    "HarnessRegistry",
]
