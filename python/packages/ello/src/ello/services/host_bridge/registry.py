# pyright: strict
"""桌面宿主注册表（ExecutionHostRegistry）：维护在线 Electron 宿主能力、CDP 租约与心跳存活态。"""

from __future__ import annotations

import time
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, datetime

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.services.realtime.global_bus import DeltaOp
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.ws import ManagedWebSocket

from .models import (
    DesktopHostInfo,
    HostBridgeConfig,
    HostCapability,
    HostHeartbeatParams,
    HostRegisterParams,
)

type ClockFn = Callable[[], datetime]
type MonotonicClockFn = Callable[[], float]


def _utc_now_iso(clock: ClockFn | None) -> str:
    """生成 UTC 毫秒精度 ISO 8601 时间戳。"""
    now = clock() if clock is not None else datetime.now(UTC)
    if now.tzinfo is None:
        now = now.replace(tzinfo=UTC)
    return now.astimezone(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


@dataclass(slots=True)
class _HostEntry:
    info: DesktopHostInfo
    connection: ManagedWebSocket
    last_heartbeat_mono: float


class ExecutionHostRegistry:
    """跟踪经 `WS /v1/hosts/bridge` 接入的在线桌面宿主，按心跳 TTL 与连接态判定存活。"""

    def __init__(
        self,
        *,
        config: HostBridgeConfig | None = None,
        hub: RealtimeHub | None = None,
        clock: ClockFn | None = None,
        monotonic_clock: MonotonicClockFn = time.monotonic,
    ) -> None:
        self._config = config or HostBridgeConfig()
        self._hub = hub
        self._clock = clock
        self._monotonic = monotonic_clock
        self._entries: dict[str, _HostEntry] = {}
        self._conn_to_host: dict[str, str] = {}

    @property
    def config(self) -> HostBridgeConfig:
        """当前注册表关联的 HostBridge 配置。"""
        return self._config

    @property
    def host_count(self) -> int:
        """当前已登记且活跃的桌面宿主数量。"""
        return sum(1 for entry in self._entries.values() if self._entry_is_alive(entry))

    def _entry_is_alive(self, entry: _HostEntry) -> bool:
        if entry.connection.is_closed:
            return False
        elapsed = self._monotonic() - entry.last_heartbeat_mono
        return elapsed <= self._config.heartbeat_timeout_sec

    def _publish_host_event(self, info: DesktopHostInfo, op: DeltaOp) -> None:
        if self._hub is None or self._hub.is_closed:
            return
        self._hub.publish_global(
            "host_bridge",
            info.host_id,
            op,
            payload={
                "host_id": info.host_id,
                "connection_id": info.connection_id,
                "capabilities": list(info.capabilities),
                "has_cdp_ws_url": info.cdp_ws_url is not None,
                "healthy": info.healthy,
            },
            event=f"host_bridge.{op}",
        )

    def register(self, params: HostRegisterParams, connection: ManagedWebSocket) -> DesktopHostInfo:
        """注册或刷新桌面宿主及其能力集与 CDP 租约元数据。"""
        self.prune_stale()
        existing = self._entries.get(params.host_id)
        if existing is None and len(self._entries) >= self._config.max_hosts:
            raise ValueError(f"Desktop host registry capacity reached ({self._config.max_hosts}).")

        if existing is not None:
            self._conn_to_host.pop(existing.connection.connection_id, None)

        prev_host_id = self._conn_to_host.get(connection.connection_id)
        if prev_host_id is not None and prev_host_id != params.host_id:
            self._entries.pop(prev_host_id, None)

        now_iso = _utc_now_iso(self._clock)
        now_mono = self._monotonic()
        deduped_caps = tuple(dict.fromkeys(params.capabilities))
        effective_cdp = params.effective_cdp_ws_url
        info = DesktopHostInfo(
            host_id=params.host_id,
            connection_id=connection.connection_id,
            capabilities=deduped_caps,
            cdp_ws_url=effective_cdp,
            lease=params.lease,
            connected_at=now_iso,
            last_heartbeat_at=now_iso,
            healthy=True,
        )
        self._entries[params.host_id] = _HostEntry(
            info=info,
            connection=connection,
            last_heartbeat_mono=now_mono,
        )
        self._conn_to_host[connection.connection_id] = params.host_id
        self._publish_host_event(info, "created" if existing is None else "updated")
        log.info(
            "桌面宿主已注册",
            event_name="host_bridge_registered",
            host_id=info.host_id,
            connection_id=info.connection_id,
            capabilities=list(info.capabilities),
        )
        return info

    def heartbeat(self, params: HostHeartbeatParams) -> DesktopHostInfo:
        """刷新已注册宿主的保活时间戳，并按需更新能力集与 CDP 租约。"""
        entry = self._entries.get(params.host_id)
        if entry is None:
            raise ResourceNotFoundError(entity="desktop_host", entity_id=params.host_id)

        now_iso = _utc_now_iso(self._clock)
        now_mono = self._monotonic()
        updated_caps = (
            tuple(dict.fromkeys(params.capabilities))
            if params.capabilities is not None and len(params.capabilities) > 0
            else entry.info.capabilities
        )
        updated_lease = params.lease if params.lease is not None else entry.info.lease
        updated_cdp = params.cdp_ws_url or (
            params.lease.cdp_ws_url if params.lease is not None and params.lease.cdp_ws_url else entry.info.cdp_ws_url
        )
        updated_info = DesktopHostInfo(
            host_id=entry.info.host_id,
            connection_id=entry.info.connection_id,
            capabilities=updated_caps,
            cdp_ws_url=updated_cdp,
            lease=updated_lease,
            connected_at=entry.info.connected_at,
            last_heartbeat_at=now_iso,
            healthy=not entry.connection.is_closed,
        )
        entry.info = updated_info
        entry.last_heartbeat_mono = now_mono
        return updated_info

    def unregister(self, host_id: str) -> DesktopHostInfo | None:
        """按 `host_id` 注销桌面宿主。"""
        entry = self._entries.pop(host_id, None)
        if entry is None:
            return None
        self._conn_to_host.pop(entry.connection.connection_id, None)
        offline_info = entry.info.model_copy(update={"healthy": False})
        self._publish_host_event(offline_info, "deleted")
        log.info(
            "桌面宿主已注销",
            event_name="host_bridge_unregistered",
            host_id=host_id,
            connection_id=entry.connection.connection_id,
        )
        return offline_info

    def unregister_by_connection(self, connection_id: str) -> DesktopHostInfo | None:
        """当底层 WebSocket 断开时按 `connection_id` 自动清理对应桌面宿主。"""
        host_id = self._conn_to_host.pop(connection_id, None)
        if host_id is None:
            return None
        return self.unregister(host_id)

    def is_alive(self, host_id: str) -> bool:
        """判断指定桌面宿主是否在线且心跳未超时。"""
        entry = self._entries.get(host_id)
        if entry is None:
            return False
        return self._entry_is_alive(entry)

    def prune_stale(self) -> list[DesktopHostInfo]:
        """清理连接已关闭或心跳超时的陈旧宿主条目。"""
        stale_ids = [hid for hid, entry in self._entries.items() if not self._entry_is_alive(entry)]
        removed: list[DesktopHostInfo] = []
        for hid in stale_ids:
            info = self.unregister(hid)
            if info is not None:
                removed.append(info)
        return removed

    def get(self, host_id: str, *, include_stale: bool = False) -> DesktopHostInfo | None:
        """查询单个桌面宿主状态；默认仅返回存活宿主。"""
        entry = self._entries.get(host_id)
        if entry is None:
            return None
        alive = self._entry_is_alive(entry)
        if not alive and not include_stale:
            return None
        return entry.info if alive else entry.info.model_copy(update={"healthy": False})

    def get_connection(self, host_id: str) -> ManagedWebSocket | None:
        """返回存活桌面宿主绑定的 `ManagedWebSocket`；离线或超时返回 None。"""
        entry = self._entries.get(host_id)
        if entry is None or not self._entry_is_alive(entry):
            return None
        return entry.connection

    def list_hosts(
        self,
        *,
        capability: HostCapability | None = None,
        only_alive: bool = True,
    ) -> list[DesktopHostInfo]:
        """按最近心跳时间倒序列举桌面宿主，支持按能力与存活态过滤。"""
        items: list[tuple[float, DesktopHostInfo]] = []
        for entry in self._entries.values():
            alive = self._entry_is_alive(entry)
            if only_alive and not alive:
                continue
            info = entry.info if alive else entry.info.model_copy(update={"healthy": False})
            if capability is not None and not info.has_capability(capability):
                continue
            items.append((entry.last_heartbeat_mono, info))
        items.sort(key=lambda pair: pair[0], reverse=True)
        return [info for _, info in items]

    def find_capable_host(
        self,
        capability: HostCapability,
        *,
        preferred_host_id: str | None = None,
    ) -> tuple[DesktopHostInfo, ManagedWebSocket] | None:
        """挑选具备指定能力的存活桌面宿主（优先匹配 `preferred_host_id`，其次取最近心跳者）。"""
        if preferred_host_id is not None:
            preferred = self._entries.get(preferred_host_id)
            if preferred is not None and self._entry_is_alive(preferred) and preferred.info.has_capability(capability):
                return preferred.info, preferred.connection

        candidates = [
            (entry.last_heartbeat_mono, entry.info, entry.connection)
            for entry in self._entries.values()
            if self._entry_is_alive(entry) and entry.info.has_capability(capability)
        ]
        if not candidates:
            return None
        candidates.sort(key=lambda item: item[0], reverse=True)
        _, best_info, best_conn = candidates[0]
        return best_info, best_conn

    def clear(self) -> None:
        """清空所有宿主记录（用于有序停机清理）。"""
        self._entries.clear()
        self._conn_to_host.clear()


__all__ = ["ExecutionHostRegistry"]
