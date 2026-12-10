# pyright: strict
"""轻量首屏引导、健康检查与流式短票据路由（`/v1/bootstrap`、`/v1/health`、`/v1/auth/stream-ticket`）。"""

from __future__ import annotations

from fastapi import APIRouter, Depends

from ello.api.deps import (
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
from ello.schemas.bootstrap import (
    BootstrapResponse,
    HealthResponse,
    StreamTicketResponse,
)

router = APIRouter(tags=["bootstrap"], dependencies=[Depends(require_auth)])


@router.get("/health", response_model=HealthResponse)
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
async def issue_stream_ticket(store: StreamTicketsDep) -> StreamTicketResponse:
    """签发 30 秒一次性 SSE/WebSocket 鉴权短票据（避免长期 Bearer Token 暴露于 URL）。"""
    ticket, expires_at = store.issue()
    return StreamTicketResponse(ticket=ticket, expires_at=expires_at, ttl_seconds=store.ttl_sec)


@router.get("/bootstrap", response_model=BootstrapResponse)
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
