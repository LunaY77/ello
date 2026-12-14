# pyright: strict
"""执行宿主注册表（ExecutionHostRegistry）：维护在线桌面/无头节点能力、租约代际 `lease_epoch` 与心跳存活态。"""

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
    """跟踪经 `WS /v1/hosts/bridge` 接入的在线执行宿主，基于单调 `lease_epoch` 与 45s 心跳 TTL 保障一致性。"""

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
        # 单调递增的租约代际记录（跨重连持久化于注册表生命周期内，严防旧连接延迟包误杀新连接）
        self._host_epochs: dict[str, int] = {}

    @property
    def config(self) -> HostBridgeConfig:
        """当前注册表关联的 HostBridge 配置。"""
        return self._config

    @property
    def host_count(self) -> int:
        """当前已登记且活跃的执行宿主数量。"""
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
                "display_name": info.display_name,
                "device_id": info.device_id,
                "connection_id": info.connection_id,
                "capabilities": list(info.capabilities),
                "node_kind": info.node_kind,
                "os": info.os,
                "arch": info.arch,
                "transport": info.transport,
                "active_jobs": info.active_jobs,
                "lease_epoch": info.lease_epoch,
                "has_cdp_ws_url": info.cdp_ws_url is not None,
                "healthy": info.healthy,
            },
            event=f"host_bridge.{op}",
        )

    def current_lease_epoch(self, host_id: str) -> int | None:
        """返回指定宿主当前活跃租约代际；未在线时返回 None。"""
        entry = self._entries.get(host_id)
        if entry is None or not self._entry_is_alive(entry):
            return None
        return entry.info.lease_epoch

    def is_current_lease(
        self,
        host_id: str,
        *,
        lease_epoch: int | None = None,
        connection_id: str | None = None,
    ) -> bool:
        """核验给定 `lease_epoch` 与 `connection_id` 是否仍为目标宿主的当前活跃租约。"""
        entry = self._entries.get(host_id)
        if entry is None or not self._entry_is_alive(entry):
            return False
        if connection_id is not None and entry.connection.connection_id != connection_id:
            return False
        return not (lease_epoch is not None and entry.info.lease_epoch != lease_epoch)

    def is_connection_stale(self, connection_id: str) -> bool:
        """检查绑定在指定连接上的宿主是否已超过心跳超时阈值。"""
        host_id = self._conn_to_host.get(connection_id)
        if host_id is None:
            return False
        entry = self._entries.get(host_id)
        if entry is None or entry.connection.connection_id != connection_id:
            return False
        return not self._entry_is_alive(entry)

    def register(self, params: HostRegisterParams, connection: ManagedWebSocket) -> DesktopHostInfo:
        """注册或刷新执行宿主并签发单调递增 `lease_epoch`；禁止不同 `device_id` 劫持在线 `host_id`。"""
        self.prune_stale()
        existing = self._entries.get(params.host_id)
        if existing is None and len(self._entries) >= self._config.max_hosts:
            raise ValueError(f"Desktop host registry capacity reached ({self._config.max_hosts}).")

        if (
            existing is not None
            and self._entry_is_alive(existing)
            and existing.info.device_id is not None
            and connection.device_id is not None
            and existing.info.device_id != connection.device_id
        ):
            raise ValueError(f"Host '{params.host_id}' is already owned by another active device.")

        if existing is not None:
            self._conn_to_host.pop(existing.connection.connection_id, None)

        prev_host_id = self._conn_to_host.get(connection.connection_id)
        if prev_host_id is not None and prev_host_id != params.host_id:
            self._entries.pop(prev_host_id, None)

        now_iso = _utc_now_iso(self._clock)
        now_mono = self._monotonic()
        deduped_caps = tuple(dict.fromkeys(params.capabilities))
        effective_cdp = params.effective_cdp_ws_url
        next_epoch = self._host_epochs.get(params.host_id, 0) + 1
        self._host_epochs[params.host_id] = next_epoch

        info = DesktopHostInfo(
            host_id=params.host_id,
            connection_id=connection.connection_id,
            capabilities=deduped_caps,
            cdp_ws_url=effective_cdp,
            lease=params.lease,
            connected_at=now_iso,
            last_heartbeat_at=now_iso,
            healthy=True,
            display_name=params.display_name or params.host_id,
            device_id=connection.device_id,
            node_kind=params.node_kind,
            os=params.effective_os,
            arch=params.arch,
            transport=params.transport,
            active_jobs=0,
            lease_epoch=next_epoch,
        )
        self._entries[params.host_id] = _HostEntry(
            info=info,
            connection=connection,
            last_heartbeat_mono=now_mono,
        )
        self._conn_to_host[connection.connection_id] = params.host_id
        self._publish_host_event(info, "created" if existing is None else "updated")
        log.info(
            "执行宿主已注册",
            event_name="host_bridge_registered",
            host_id=info.host_id,
            connection_id=info.connection_id,
            device_id=info.device_id,
            node_kind=info.node_kind,
            lease_epoch=info.lease_epoch,
            capabilities=list(info.capabilities),
        )
        return info

    def heartbeat(
        self,
        params: HostHeartbeatParams,
        *,
        connection_id: str | None = None,
    ) -> DesktopHostInfo | None:
        """刷新已注册宿主的保活时间戳；若 `lease_epoch` 或 `connection_id` 已过期则静默丢弃并返回 None。"""
        entry = self._entries.get(params.host_id)
        if entry is None:
            raise ResourceNotFoundError(entity="desktop_host", entity_id=params.host_id)

        if connection_id is not None and entry.connection.connection_id != connection_id:
            log.debug(
                "丢弃过期连接的 host.heartbeat",
                event_name="host_bridge_stale_heartbeat_dropped",
                host_id=params.host_id,
                stale_connection_id=connection_id,
                active_connection_id=entry.connection.connection_id,
            )
            return None

        if params.lease_epoch is not None and params.lease_epoch != entry.info.lease_epoch:
            log.debug(
                "丢弃过期 lease_epoch 的 host.heartbeat",
                event_name="host_bridge_stale_heartbeat_dropped",
                host_id=params.host_id,
                presented_lease_epoch=params.lease_epoch,
                active_lease_epoch=entry.info.lease_epoch,
            )
            return None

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
        updated_jobs = params.active_jobs if params.active_jobs is not None else entry.info.active_jobs
        updated_info = entry.info.model_copy(
            update={
                "capabilities": updated_caps,
                "cdp_ws_url": updated_cdp,
                "lease": updated_lease,
                "last_heartbeat_at": now_iso,
                "healthy": not entry.connection.is_closed,
                "active_jobs": updated_jobs,
            }
        )
        entry.info = updated_info
        entry.last_heartbeat_mono = now_mono
        return updated_info

    def adjust_active_jobs(
        self,
        host_id: str,
        delta: int,
        *,
        lease_epoch: int | None = None,
    ) -> int | None:
        """增减指定在线宿主的活跃在途任务数（受 `lease_epoch` 保护，防止旧代际污染新连接计数）。"""
        entry = self._entries.get(host_id)
        if entry is None:
            return None
        if lease_epoch is not None and entry.info.lease_epoch != lease_epoch:
            return None
        next_count = max(0, entry.info.active_jobs + delta)
        entry.info = entry.info.model_copy(update={"active_jobs": next_count})
        return next_count

    def unregister(
        self,
        host_id: str,
        *,
        lease_epoch: int | None = None,
        connection_id: str | None = None,
    ) -> DesktopHostInfo | None:
        """按 `host_id` 注销宿主；若传入的 `lease_epoch` 或 `connection_id` 已过期则丢弃，严禁误杀新连接。"""
        entry = self._entries.get(host_id)
        if entry is None:
            return None
        if connection_id is not None and entry.connection.connection_id != connection_id:
            log.debug(
                "丢弃过期连接的 host.unregister",
                event_name="host_bridge_stale_unregister_dropped",
                host_id=host_id,
                stale_connection_id=connection_id,
                active_connection_id=entry.connection.connection_id,
            )
            return None
        if lease_epoch is not None and lease_epoch != entry.info.lease_epoch:
            log.debug(
                "丢弃过期 lease_epoch 的 host.unregister",
                event_name="host_bridge_stale_unregister_dropped",
                host_id=host_id,
                presented_lease_epoch=lease_epoch,
                active_lease_epoch=entry.info.lease_epoch,
            )
            return None

        self._entries.pop(host_id, None)
        if self._conn_to_host.get(entry.connection.connection_id) == host_id:
            self._conn_to_host.pop(entry.connection.connection_id, None)
        offline_info = entry.info.model_copy(update={"healthy": False})
        self._publish_host_event(offline_info, "deleted")
        log.info(
            "执行宿主已注销",
            event_name="host_bridge_unregistered",
            host_id=host_id,
            connection_id=entry.connection.connection_id,
            lease_epoch=entry.info.lease_epoch,
        )
        return offline_info

    def unregister_by_connection(self, connection_id: str) -> DesktopHostInfo | None:
        """当底层 WebSocket 断开时按 `connection_id` 精准清理宿主；若该宿主已被新连接接管则绝不误删。"""
        host_id = self._conn_to_host.pop(connection_id, None)
        if host_id is None:
            return None
        return self.unregister(host_id, connection_id=connection_id)

    def is_alive(self, host_id: str) -> bool:
        """判断指定执行宿主是否在线且心跳未超时。"""
        entry = self._entries.get(host_id)
        if entry is None:
            return False
        return self._entry_is_alive(entry)

    def prune_stale(self) -> list[DesktopHostInfo]:
        """清理连接已关闭或超过 45s 心跳超时的陈旧宿主条目，并逐一广播 `host_bridge.deleted`。"""
        stale_pairs = [
            (hid, entry.info.lease_epoch, entry.connection.connection_id)
            for hid, entry in list(self._entries.items())
            if not self._entry_is_alive(entry)
        ]
        removed: list[DesktopHostInfo] = []
        for hid, epoch, conn_id in stale_pairs:
            info = self.unregister(hid, lease_epoch=epoch, connection_id=conn_id)
            if info is not None:
                removed.append(info)
        return removed

    def get(self, host_id: str, *, include_stale: bool = False) -> DesktopHostInfo | None:
        """查询单个执行宿主状态；默认仅返回存活宿主。"""
        entry = self._entries.get(host_id)
        if entry is None:
            return None
        alive = self._entry_is_alive(entry)
        if not alive and not include_stale:
            return None
        return entry.info if alive else entry.info.model_copy(update={"healthy": False})

    def get_connection(self, host_id: str) -> ManagedWebSocket | None:
        """返回存活执行宿主绑定的 `ManagedWebSocket`；离线或超时返回 None。"""
        entry = self._entries.get(host_id)
        if entry is None or not self._entry_is_alive(entry):
            return None
        return entry.connection

    def get_host_for_connection(self, connection_id: str) -> DesktopHostInfo | None:
        """按 `connection_id` 反查当前绑定的存活宿主信息。"""
        host_id = self._conn_to_host.get(connection_id)
        if host_id is None:
            return None
        entry = self._entries.get(host_id)
        if entry is None or entry.connection.connection_id != connection_id:
            return None
        return entry.info

    def list_hosts(
        self,
        *,
        capability: HostCapability | None = None,
        only_alive: bool = True,
    ) -> list[DesktopHostInfo]:
        """按最近心跳时间倒序列举执行宿主，支持按能力与存活态过滤。"""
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
        strict_preferred: bool = False,
    ) -> tuple[DesktopHostInfo, ManagedWebSocket] | None:
        """挑选具备指定能力的存活执行宿主；`strict_preferred=True` 时仅允许匹配指定的 `preferred_host_id`。"""
        if preferred_host_id is not None:
            preferred = self._entries.get(preferred_host_id)
            if preferred is not None and self._entry_is_alive(preferred) and preferred.info.has_capability(capability):
                return preferred.info, preferred.connection
            if strict_preferred:
                return None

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
        """清空所有活跃宿主记录（用于有序停机清理）。"""
        self._entries.clear()
        self._conn_to_host.clear()


__all__ = ["ExecutionHostRegistry"]
