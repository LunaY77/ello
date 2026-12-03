# pyright: strict
"""连接器运行时适配器监督器：负责热启停、探测、健康检查、状态写回与全局实时广播。"""

from __future__ import annotations

import asyncio
import contextlib
from dataclasses import dataclass
from typing import cast

from pydantic import JsonValue

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import ConnectorConnectionState, ConnectorRow, ConnectorTransportMode
from ello.services.realtime.global_bus import DeltaOp
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.redaction import SecretRedactor
from ello_agent.errors import ElloError

from .models import parse_config_json
from .protocol import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ConnectorAdapter,
    ConnectorConfig,
    ConnectorContext,
    InboundMessage,
    InboundSink,
    utc_now_iso,
)
from .repository import ConnectorRepository, ConnectorWhitelistRepository
from .secrets import SecretStore

_ADAPTER_ERRORS = (
    ElloError,
    RuntimeError,
    OSError,
    ValueError,
    TypeError,
    LookupError,
    TimeoutError,
)


@dataclass(slots=True)
class _SupervisedConnector:
    connector_id: str
    adapter: ConnectorAdapter
    task: asyncio.Task[None] | None = None


class ConnectorRuntimeSupervisor:
    """托管运行中适配器实例的启停、探针、健康快照与有序关闭。"""

    def __init__(
        self,
        *,
        adapters: AdapterRegistry,
        secrets: SecretStore,
        repo: ConnectorRepository,
        whitelist_repo: ConnectorWhitelistRepository,
        redactor: SecretRedactor,
        realtime: RealtimeHub | None = None,
        inbound_sink: InboundSink | None = None,
    ) -> None:
        self._adapters = adapters
        self._secrets = secrets
        self._repo = repo
        self._whitelist_repo = whitelist_repo
        self._redactor = redactor
        self._realtime = realtime
        self._inbound_sink = inbound_sink
        self._running: dict[str, _SupervisedConnector] = {}
        self._draining = False
        self._closed = False

    @property
    def active_count(self) -> int:
        """当前运行中的连接器实例数量。"""
        return len(self._running)

    @property
    def is_draining(self) -> bool:
        """监督器是否已进入排水状态。"""
        return self._draining

    def begin_draining(self) -> None:
        """标记连接器子系统进入排水态，停止接收新入站回调。"""
        self._draining = True

    def set_inbound_sink(self, sink: InboundSink) -> None:
        """绑定入站消息路由接收端。"""
        self._inbound_sink = sink

    def is_running(self, connector_id: str) -> bool:
        """判断指定连接器当前是否已热启动。"""
        return connector_id in self._running

    def get_adapter(self, connector_id: str) -> ConnectorAdapter | None:
        """返回运行中的适配器实例。"""
        entry = self._running.get(connector_id)
        return entry.adapter if entry is not None else None

    @staticmethod
    def to_adapter_config(row: ConnectorRow) -> ConnectorConfig:
        """将持久化行转换为传递给适配器的不可变配置快照。"""
        return ConnectorConfig(
            connector_id=row.id,
            kind=row.kind,
            name=row.name,
            enabled=bool(row.enabled),
            transport_mode=cast(ConnectorTransportMode | None, row.transport_mode),
            endpoint=row.endpoint,
            app_id=row.app_id,
            secret_ref=row.secret_ref,
            config=parse_config_json(row.config_json),
            default_bot_id=row.default_bot_id,
        )

    async def start_unlocked(self, row: ConnectorRow) -> None:
        """在调用方持锁前提下实例化并启动适配器，失败时写回 `error` 态并回收资源。"""
        adapter_cfg = self.to_adapter_config(row)
        adapter = self._adapters.create(adapter_cfg, self._secrets)
        await self.set_state(row.id, "connecting", None)

        async def _on_inbound(msg: InboundMessage) -> None:
            if self._draining or self._inbound_sink is None:
                return
            await self._inbound_sink.handle_inbound(msg)

        async def _on_state_change(state: ConnectorConnectionState, last_error: str | None) -> None:
            safe_err = self._redactor.redact_text(last_error) if last_error else None
            await self.set_state(row.id, state, safe_err)

        async def _is_peer_allowed(peer_id: str) -> bool:
            return await self._whitelist_repo.is_allowed(row.id, peer_id)

        ctx = ConnectorContext(
            connector_id=row.id,
            config=adapter_cfg,
            secrets=self._secrets,
            redactor=self._redactor,
            on_inbound=_on_inbound,
            on_state_change=_on_state_change,
            is_peer_allowed=_is_peer_allowed,
        )

        self._running[row.id] = _SupervisedConnector(connector_id=row.id, adapter=adapter)
        try:
            await adapter.connect(ctx)
        except _ADAPTER_ERRORS as exc:
            self._running.pop(row.id, None)
            safe_err = self._redactor.redact_text(f"{type(exc).__name__}: {exc}")
            with contextlib.suppress(*_ADAPTER_ERRORS):
                await adapter.disconnect()
            await self.set_state(row.id, "error", safe_err)
            log.error(
                "连接器启动失败",
                event_name="connector_start_failed",
                connector_id=row.id,
                kind=row.kind,
                error=safe_err,
            )
            return

        health = await adapter.health()
        safe_err = self._redactor.redact_text(health.last_error) if health.last_error else None
        await self.set_state(row.id, health.state, safe_err)
        log.info(
            "连接器已热启动",
            event_name="connector_started",
            connector_id=row.id,
            kind=row.kind,
            state=health.state,
        )

    async def stop_unlocked(self, connector_id: str, *, persist_state: bool = True) -> None:
        """在调用方持锁前提下停止适配器并按需写回 `disconnected`。"""
        entry = self._running.pop(connector_id, None)
        if entry is not None:
            if entry.task is not None and not entry.task.done():
                entry.task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await entry.task
            await entry.adapter.disconnect()
        if persist_state:
            await self.set_state(connector_id, "disconnected", None)
        log.info("连接器已停止", event_name="connector_stopped", connector_id=connector_id)

    async def probe(self, row: ConnectorRow) -> AdapterProbeResult:
        """对指定连接器执行非破坏性凭据与连通性自检。"""
        running = self._running.get(row.id)
        if running is not None:
            return await running.adapter.probe()
        adapter = self._adapters.create(self.to_adapter_config(row), self._secrets)
        try:
            return await adapter.probe()
        finally:
            await adapter.disconnect()

    async def health(self, row: ConnectorRow) -> AdapterHealth:
        """查询连接器当前实时健康状态。"""
        running = self._running.get(row.id)
        if running is not None:
            return await running.adapter.health()
        return AdapterHealth(
            state=cast(ConnectorConnectionState, row.connection_state),
            ready=False,
            detail="stopped",
            last_error=row.last_error,
            checked_at=utc_now_iso(),
        )

    async def close(self) -> None:
        """幂等关闭全部运行中适配器并回收资源。"""
        if self._closed:
            return
        self._closed = True
        self._draining = True
        connector_ids = list(self._running.keys())
        for cid in connector_ids:
            try:
                await self.stop_unlocked(cid, persist_state=False)
            except _ADAPTER_ERRORS:
                log.exception("关闭连接器异常", event_name="connector_close_failed", connector_id=cid)
        self._running.clear()
        log.info(
            "连接器监督器已完成全部资源回收",
            event_name="connectors_closed",
            count=len(connector_ids),
        )

    async def set_state(
        self,
        connector_id: str,
        state: ConnectorConnectionState,
        last_error: str | None,
    ) -> None:
        """持久化连接器连接状态并广播增量事件。"""
        try:
            updated = await self._repo.update_connection_state(
                connector_id,
                connection_state=state,
                last_error=last_error,
            )
        except ResourceNotFoundError:
            return
        self.broadcast_global(
            connector_id,
            "updated",
            revision=updated.revision,
            payload={"connection_state": state, "last_error": last_error},
        )

    def broadcast_global(
        self,
        connector_id: str,
        op: DeltaOp,
        *,
        revision: int | None = None,
        payload: dict[str, JsonValue] | None = None,
        scope: dict[str, str] | None = None,
    ) -> None:
        """向全局实时总线广播连接器实体变更。"""
        if self._realtime is None:
            return
        self._realtime.publish_global(
            "connector",
            connector_id,
            op,
            revision=revision,
            payload=payload,
            scope=scope,
        )


__all__ = ["ConnectorRuntimeSupervisor"]
