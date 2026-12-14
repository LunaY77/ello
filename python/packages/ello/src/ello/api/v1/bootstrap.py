# pyright: strict
"""轻量首屏引导、健康检查与流式短票据路由（`/v1/bootstrap`、`/v1/health`、`/v1/auth/stream-ticket`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Query

from ello.api.auth import StreamChannel
from ello.api.deps import (
    AnyAuthDep,
    BootstrapServiceDep,
    OptionalHarnessRegistryDep,
    OptionalHostBridgeDep,
    OptionalLifespanDep,
    SettingsServiceDep,
    StreamTicketsDep,
    TracingConfigDep,
    TracingExportHealthDep,
    require_auth,
)
from ello.core.errors import ForbiddenError
from ello.schemas.bootstrap import (
    BootstrapResponse,
    HealthResponse,
    StreamTicketResponse,
)

router = APIRouter(tags=["bootstrap"])

_UI_STREAM_CHANNELS: frozenset[str] = frozenset({"events", "session", "terminal"})
_NODE_STREAM_CHANNELS: frozenset[str] = frozenset({"host_bridge"})


@router.get("/health", response_model=HealthResponse, dependencies=[Depends(require_auth)])
async def get_health(
    bootstrap_service: BootstrapServiceDep,
    lifespan: OptionalLifespanDep,
    host_bridge: OptionalHostBridgeDep,
    tracing_config: TracingConfigDep,
    export_health: TracingExportHealthDep,
) -> HealthResponse:
    """返回控制面存活态、数据库可用性、连接器在线数、桌面 Host 与可观测状态。"""
    return await bootstrap_service.get_health(
        lifespan=lifespan,
        host_bridge=host_bridge,
        tracing_config=tracing_config,
        export_health=export_health,
    )


@router.post("/auth/stream-ticket", response_model=StreamTicketResponse)
async def issue_stream_ticket(
    principal: AnyAuthDep,
    store: StreamTicketsDep,
    channel: Annotated[StreamChannel | None, Query()] = None,
) -> StreamTicketResponse:
    """签发 30 秒一次性 SSE/WebSocket 鉴权短票据，并按调用方角色绑定允许通道范围。"""
    if principal.role == "execution_node":
        if channel is not None and channel not in _NODE_STREAM_CHANNELS:
            raise ForbiddenError(
                f"Execution nodes can only request stream tickets for 'host_bridge', not '{channel}'.",
                details={"role": principal.role, "channel": channel},
            )
        allowed_channels: frozenset[str] | None = _NODE_STREAM_CHANNELS
    elif principal.role == "ui_client":
        if channel is not None and channel not in _UI_STREAM_CHANNELS:
            raise ForbiddenError(
                f"UI clients are not permitted to request stream tickets for '{channel}'.",
                details={"role": principal.role, "channel": channel},
            )
        allowed_channels = frozenset({channel}) if channel is not None else _UI_STREAM_CHANNELS
    else:
        allowed_channels = frozenset({channel}) if channel is not None else None

    ticket, expires_at = store.issue(
        allowed_channels=allowed_channels,
        device_id=principal.device_id,
        role=principal.role,
    )
    return StreamTicketResponse(ticket=ticket, expires_at=expires_at, ttl_seconds=store.ttl_sec)


@router.get("/bootstrap", response_model=BootstrapResponse, dependencies=[Depends(require_auth)])
async def get_bootstrap(
    bootstrap_service: BootstrapServiceDep,
    settings_service: SettingsServiceDep,
    harness_registry: OptionalHarnessRegistryDep,
    tracing_config: TracingConfigDep,
    export_health: TracingExportHealthDep,
) -> BootstrapResponse:
    """超轻量首屏引导聚合：Bots/Projects/Worktrees 摘要、Inbox 计数、Settings、Harnesses 与 Observability 摘要。"""
    return await bootstrap_service.get_bootstrap(
        settings_service=settings_service,
        harness_registry=harness_registry,
        tracing_config=tracing_config,
        export_health=export_health,
    )


__all__ = ["router"]
