# pyright: strict
"""无头浏览器持久化池（HeadlessBrowserPool）：隔离 `$ELLO_HOME/browser/profiles/<id>/` 与有序停机。"""

from __future__ import annotations

import asyncio
import re
import time
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path

from pydantic import BaseModel, ConfigDict, Field

from ello.core.lifespan import SUBSYSTEM_ORDER_HEADLESS_BROWSER, LifespanCoordinator
from ello.core.logging import log
from ello_agent.secrets import ResolvedSecret

from .driver import AgentBrowserDriver, DriverBatchStepOutput, DriverOutput
from .errors import InvalidProfileIdError
from .models import BrowserActionRequest

_SAFE_PROFILE_ID_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$")


class HeadlessBrowserPoolConfig(BaseModel):
    """无头浏览器池的不可变资源与并发治理配置。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    max_profiles: int = Field(default=16, ge=1)
    idle_ttl_sec: float = Field(default=600.0, gt=0)


@dataclass(slots=True)
class _ProfileLease:
    profile_id: str
    profile_dir: Path
    lock: asyncio.Lock
    last_used_mono: float


def validate_profile_dir_id(profile_id: str) -> str:
    """严格校验 `profile_id` 不含路径穿越字符，确保目录隔离在 `$ELLO_HOME/browser/profiles/` 内。"""
    cleaned = profile_id.strip()
    if not _SAFE_PROFILE_ID_RE.match(cleaned):
        raise InvalidProfileIdError(
            f"Profile id {profile_id!r} contains forbidden characters.",
            details={"profile_id": profile_id},
        )
    return cleaned


class HeadlessBrowserPool:
    """桌面离线或定时工作流场景下的同构无头浏览器池，复用 `AgentBrowserDriver` 与持久化 Profile 目录。"""

    def __init__(
        self,
        *,
        ello_home: Path,
        driver: AgentBrowserDriver,
        config: HeadlessBrowserPoolConfig | None = None,
        monotonic_clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self._ello_home = ello_home
        self._profiles_root = ello_home / "browser" / "profiles"
        self._driver = driver
        self._config = config or HeadlessBrowserPoolConfig()
        self._monotonic = monotonic_clock
        self._leases: dict[str, _ProfileLease] = {}
        self._closed = False

    @property
    def profiles_root(self) -> Path:
        """持久化无头 Profile 根目录（`$ELLO_HOME/browser/profiles`）。"""
        return self._profiles_root

    @property
    def active_profile_count(self) -> int:
        """当前池中活跃租约数。"""
        return len(self._leases)

    @property
    def is_closed(self) -> bool:
        """无头池是否已关闭。"""
        return self._closed

    def register_with_lifespan(self, lifespan: LifespanCoordinator) -> None:
        """向 `LifespanCoordinator` 注册 `SUBSYSTEM_ORDER_HEADLESS_BROWSER` 有序停机钩子。"""
        lifespan.register_subsystem("headless_browser_pool", self.close, order=SUBSYSTEM_ORDER_HEADLESS_BROWSER)

    def profile_dir_for(self, profile_id: str) -> Path:
        """计算并返回指定 Profile 的安全隔离磁盘路径（不自动创建）。"""
        safe_id = validate_profile_dir_id(profile_id)
        return self._profiles_root / safe_id

    async def ensure_profile_dir(self, profile_id: str) -> Path:
        """异步创建并返回隔离的持久化 Profile 目录。"""
        target = self.profile_dir_for(profile_id)
        await asyncio.to_thread(target.mkdir, parents=True, exist_ok=True)
        return target

    async def _acquire_lease(self, profile_id: str) -> _ProfileLease:
        if self._closed:
            raise RuntimeError("HeadlessBrowserPool is closed")
        safe_id = validate_profile_dir_id(profile_id)
        existing = self._leases.get(safe_id)
        if existing is not None:
            existing.last_used_mono = self._monotonic()
            return existing

        self._evict_idle_leases()
        if len(self._leases) >= self._config.max_profiles:
            self._evict_oldest_unlocked()

        profile_dir = await self.ensure_profile_dir(safe_id)
        if self._closed:
            raise RuntimeError("HeadlessBrowserPool is closed")

        now = self._monotonic()
        new_lease = _ProfileLease(
            profile_id=safe_id,
            profile_dir=profile_dir,
            lock=asyncio.Lock(),
            last_used_mono=now,
        )
        lease = self._leases.setdefault(safe_id, new_lease)
        lease.last_used_mono = now
        if lease is new_lease:
            log.debug(
                "HeadlessBrowserPool 已初始化隔离 Profile 目录",
                event_name="headless_profile_initialized",
                profile_id=safe_id,
                profile_dir=str(profile_dir),
            )
        return lease

    def _evict_idle_leases(self) -> int:
        now = self._monotonic()
        stale = [
            pid
            for pid, lease in self._leases.items()
            if not lease.lock.locked() and (now - lease.last_used_mono) >= self._config.idle_ttl_sec
        ]
        for pid in stale:
            self._leases.pop(pid, None)
        return len(stale)

    def _evict_oldest_unlocked(self) -> None:
        unlocked = [lease for lease in self._leases.values() if not lease.lock.locked()]
        if not unlocked:
            return
        oldest = min(unlocked, key=lambda item: item.last_used_mono)
        self._leases.pop(oldest.profile_id, None)

    async def execute_action(
        self,
        profile_id: str,
        req: BrowserActionRequest,
        *,
        resolved_secret: ResolvedSecret | None = None,
    ) -> DriverOutput:
        """在指定隔离 Profile 目录上串行执行单步无头 `agent-browser` 动作。"""
        lease = await self._acquire_lease(profile_id)
        async with lease.lock:
            lease.last_used_mono = self._monotonic()
            return await self._driver.execute_action(
                req,
                profile_dir=lease.profile_dir,
                headless=True,
                resolved_secret=resolved_secret,
            )

    async def execute_batch(
        self,
        profile_id: str,
        steps: Sequence[BrowserActionRequest],
        *,
        bail: bool = True,
        expect_url: str | None = None,
        resolved_secrets: Mapping[int, ResolvedSecret] | None = None,
    ) -> list[DriverBatchStepOutput]:
        """在指定隔离 Profile 目录上串行执行 `browser_batch` 合批动作。"""
        lease = await self._acquire_lease(profile_id)
        async with lease.lock:
            lease.last_used_mono = self._monotonic()
            return await self._driver.execute_batch(
                steps,
                bail=bail,
                expect_url=expect_url,
                profile_dir=lease.profile_dir,
                headless=True,
                resolved_secrets=resolved_secrets,
            )

    async def execute_snapshot(
        self,
        profile_id: str,
        *,
        delta: bool = True,
        interactive_only: bool = True,
        compact: bool = True,
        selector: str | None = None,
        timeout_sec: float | None = None,
    ) -> DriverOutput:
        """在指定隔离 Profile 目录上获取无头页面快照。"""
        lease = await self._acquire_lease(profile_id)
        async with lease.lock:
            lease.last_used_mono = self._monotonic()
            return await self._driver.execute_snapshot(
                profile_dir=lease.profile_dir,
                headless=True,
                delta=delta,
                interactive_only=interactive_only,
                compact=compact,
                selector=selector,
                timeout_sec=timeout_sec,
            )

    async def release_profile(self, profile_id: str) -> None:
        """释放指定 Profile 的内存租约（保留磁盘持久化状态以供后续复用）。"""
        safe_id = validate_profile_dir_id(profile_id)
        self._leases.pop(safe_id, None)

    async def close(self) -> None:
        """有序停机：释放全部租约并按进程组优雅关闭底层 `AgentBrowserDriver` 子进程。"""
        if self._closed:
            return
        self._closed = True
        count = len(self._leases)
        self._leases.clear()
        await self._driver.close()
        log.info(
            "HeadlessBrowserPool 已关闭并回收活跃 Profile 租约",
            event_name="headless_browser_pool_closed",
            released_leases=count,
        )


__all__ = [
    "HeadlessBrowserPool",
    "HeadlessBrowserPoolConfig",
    "validate_profile_dir_id",
]
