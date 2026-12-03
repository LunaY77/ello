# pyright: strict
"""工作区活跃监听 TCP 端口发现器：按 PTY 与后代进程树聚合 `lsof` 监听端口并提供 5s TTL 缓存。"""

from __future__ import annotations

import asyncio
import time
from collections.abc import Mapping, Sequence
from dataclasses import dataclass

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.workspace.ports_parser import (
    DEFAULT_PORT_CACHE_TTL_SEC,
    DEFAULT_PORT_SCAN_TIMEOUT_SEC,
    CommandOutput,
    CommandRunner,
    FallbackScanner,
    ListeningPort,
    MonotonicClockFn,
    PidTreeResolver,
    PortScanConfig,
    RawListeningSocket,
    WorktreePidProvider,
    build_port_url,
    chunk_pids,
    default_psutil_fallback,
    default_resolve_pid_tree,
    default_run_command,
    parse_lsof_output,
)
from ello.services.workspace.repository import WorktreeRepository

_MAX_CACHE_ENTRIES = 256
_MAX_LOCK_ENTRIES = 256


@dataclass(frozen=True, slots=True)
class _PortCacheEntry:
    expires_at: float
    items: tuple[ListeningPort, ...]


class PortScanner:
    """Worktree 级活跃监听 TCP 端口发现器，基于异步 `lsof`、跨平台降级与 5s TTL 缓存。"""

    def __init__(
        self,
        *,
        pid_providers: Sequence[WorktreePidProvider] = (),
        worktree_repo: WorktreeRepository | None = None,
        config: PortScanConfig | None = None,
        command_runner: CommandRunner | None = None,
        pid_tree_resolver: PidTreeResolver | None = None,
        fallback_scanner: FallbackScanner | None = None,
        monotonic_clock: MonotonicClockFn = time.monotonic,
    ) -> None:
        self._pid_providers: list[WorktreePidProvider] = list(pid_providers)
        self._worktree_repo = worktree_repo
        self._config = config or PortScanConfig()
        self._command_runner: CommandRunner = command_runner or default_run_command
        self._pid_tree_resolver: PidTreeResolver = pid_tree_resolver or default_resolve_pid_tree
        self._fallback_scanner: FallbackScanner = fallback_scanner or default_psutil_fallback
        self._monotonic = monotonic_clock

        self._cache: dict[str, _PortCacheEntry] = {}
        self._locks: dict[str, asyncio.Lock] = {}

    @property
    def config(self) -> PortScanConfig:
        """当前端口发现器配置。"""
        return self._config

    def add_pid_provider(self, provider: WorktreePidProvider) -> None:
        """注册额外的 Worktree 进程树来源（如 PtyManager 或 Dev Server 进程管理器）。"""
        self._pid_providers.append(provider)

    def invalidate(self, worktree_id: str | None = None) -> None:
        """失效单个 Worktree 或全部缓存条目。"""
        if worktree_id is None:
            self._cache.clear()
        else:
            self._cache.pop(worktree_id, None)

    def _get_lock(self, worktree_id: str) -> asyncio.Lock:
        lock = self._locks.get(worktree_id)
        if lock is not None:
            return lock
        if len(self._locks) >= _MAX_LOCK_ENTRIES:
            unlocked = [wid for wid, item in self._locks.items() if not item.locked()]
            for wid in unlocked[: len(unlocked) // 2 + 1]:
                self._locks.pop(wid, None)
        lock = asyncio.Lock()
        self._locks[worktree_id] = lock
        return lock

    def _prune_cache(self, now: float) -> None:
        if len(self._cache) < _MAX_CACHE_ENTRIES:
            return
        expired = [wid for wid, entry in self._cache.items() if entry.expires_at <= now]
        for wid in expired:
            self._cache.pop(wid, None)
        if len(self._cache) >= _MAX_CACHE_ENTRIES:
            oldest = sorted(self._cache.items(), key=lambda pair: pair[1].expires_at)
            for wid, _ in oldest[: len(oldest) // 2 + 1]:
                self._cache.pop(wid, None)

    def _collect_root_pids(self, worktree_id: str) -> list[tuple[str | None, int]]:
        roots: list[tuple[str | None, int]] = []
        seen: set[int] = set()
        for provider in self._pid_providers:
            for terminal_id, pid in provider.get_worktree_root_pids(worktree_id):
                if pid > 0 and pid not in seen:
                    seen.add(pid)
                    roots.append((terminal_id, pid))
        return roots

    async def _scan_with_lsof_or_fallback(self, pid_to_terminal: Mapping[int, str | None]) -> list[RawListeningSocket]:
        sorted_pids = sorted(pid_to_terminal)
        batches = chunk_pids(sorted_pids, self._config.pid_batch_size)
        raw_sockets: list[RawListeningSocket] = []

        for batch in batches:
            pid_csv = ",".join(str(pid) for pid in batch)
            argv = [
                self._config.lsof_binary,
                "-nP",
                "-iTCP",
                "-sTCP:LISTEN",
                "-a",
                "-p",
                pid_csv,
                "-F",
                "pcn",
            ]
            try:
                result = await self._command_runner(argv, self._config.command_timeout_sec)
            except (FileNotFoundError, PermissionError, OSError, TimeoutError) as exc:
                log.debug(
                    "lsof 端口扫描不可用，降级为 psutil 探测",
                    event_name="port_scan_lsof_fallback",
                    error=str(exc),
                )
                return await self._fallback_scanner(pid_to_terminal)

            if result.returncode == 0 or (result.returncode == 1 and result.stdout.strip()):
                raw_sockets.extend(parse_lsof_output(result.stdout))
            elif result.returncode == 1 and not result.stdout.strip():
                continue
            else:
                log.debug(
                    "lsof 退出异常，降级为 psutil 探测",
                    event_name="port_scan_lsof_nonzero",
                    returncode=result.returncode,
                    stderr=result.stderr,
                )
                return await self._fallback_scanner(pid_to_terminal)

        return raw_sockets

    def _build_listening_ports(
        self,
        worktree_id: str,
        raw_sockets: Sequence[RawListeningSocket],
        pid_to_terminal: Mapping[int, str | None],
    ) -> tuple[ListeningPort, ...]:
        dedup: dict[tuple[int, str, int], ListeningPort] = {}
        for item in raw_sockets:
            if item.pid not in pid_to_terminal:
                continue
            key = (item.pid, item.host, item.port)
            if key in dedup:
                continue
            dedup[key] = ListeningPort(
                port=item.port,
                host=item.host,
                pid=item.pid,
                process_name=item.process_name,
                url=build_port_url(item.host, item.port),
                worktree_id=worktree_id,
                terminal_id=pid_to_terminal[item.pid],
            )
        ordered = sorted(dedup.values(), key=lambda entry: (entry.port, entry.host, entry.pid))
        return tuple(ordered)

    def _read_fresh_cache(self, worktree_id: str) -> list[ListeningPort] | None:
        if self._config.cache_ttl_sec <= 0:
            return None
        cached = self._cache.get(worktree_id)
        if cached is not None and cached.expires_at > self._monotonic():
            return list(cached.items)
        return None

    async def scan_worktree(
        self,
        worktree_id: str,
        *,
        force_refresh: bool = False,
    ) -> list[ListeningPort]:
        """扫描指定 Worktree 进程树的活跃 TCP 监听端口，默认命中 5s TTL 缓存。"""
        if self._worktree_repo is not None:
            row = await self._worktree_repo.get(worktree_id)
            if row is None:
                raise ResourceNotFoundError(entity="worktree", entity_id=worktree_id)

        if not force_refresh:
            cached = self._read_fresh_cache(worktree_id)
            if cached is not None:
                return cached

        async with self._get_lock(worktree_id):
            if not force_refresh:
                cached = self._read_fresh_cache(worktree_id)
                if cached is not None:
                    return cached

            roots = self._collect_root_pids(worktree_id)
            pid_to_terminal = await self._pid_tree_resolver(roots)
            if not pid_to_terminal:
                items: tuple[ListeningPort, ...] = ()
            else:
                raw_sockets = await self._scan_with_lsof_or_fallback(pid_to_terminal)
                items = self._build_listening_ports(worktree_id, raw_sockets, pid_to_terminal)

            if self._config.cache_ttl_sec > 0:
                now = self._monotonic()
                self._prune_cache(now)
                self._cache[worktree_id] = _PortCacheEntry(
                    expires_at=now + self._config.cache_ttl_sec,
                    items=items,
                )
            return list(items)


__all__ = [
    "DEFAULT_PORT_CACHE_TTL_SEC",
    "DEFAULT_PORT_SCAN_TIMEOUT_SEC",
    "CommandOutput",
    "CommandRunner",
    "FallbackScanner",
    "ListeningPort",
    "MonotonicClockFn",
    "PidTreeResolver",
    "PortScanConfig",
    "PortScanner",
    "RawListeningSocket",
    "WorktreePidProvider",
    "build_port_url",
    "parse_lsof_output",
]
