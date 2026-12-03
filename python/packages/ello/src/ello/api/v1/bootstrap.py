# pyright: strict
"""轻量首屏引导、健康检查与流式短票据路由（`/v1/bootstrap`、`/v1/health`、`/v1/auth/stream-ticket`）。"""

from __future__ import annotations

import os
from datetime import UTC, datetime
from typing import Literal

from fastapi import APIRouter, Depends
from sqlalchemy import func, select

from ello import __version__
from ello.api.deps import (
    DatabaseDep,
    OptionalDatabaseDep,
    OptionalHarnessRegistryDep,
    OptionalHostBridgeDep,
    OptionalLifespanDep,
    SettingsServiceDep,
    StreamTicketsDep,
    TracingConfigDep,
    TracingExportHealthDep,
    require_auth,
)
from ello.core.database import Database, utc
from ello.core.settings import TracingConfig
from ello.models import BotRow, ConnectorRow, InboxItemRow, ProjectRow, RunRow, SessionRow, WorktreeRow
from ello.models.enums import KanbanStatus, SleepState
from ello.schemas.bootstrap import (
    BootstrapBotSummary,
    BootstrapHarnessSummary,
    BootstrapObservabilitySummary,
    BootstrapProjectSummary,
    BootstrapResponse,
    BootstrapWorktreeSummary,
    HealthResponse,
    StreamTicketResponse,
)
from ello.services.harness import HarnessRegistry
from ello.services.realtime import ChangeEventRepository
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.services.runs import INCOMPLETE_RUN_STATUSES
from ello.tracing.health import TracingExportHealth
from ello.tracing.scores import langfuse_trace_url_template, sanitize_langfuse_base_url

_SENSITIVE_ENV_VARS: tuple[str, ...] = (
    "LANGFUSE_SECRET_KEY",
    "LANGFUSE_PUBLIC_KEY",
    "ELLO_RUN_TOKEN",
    "ELLO_API_TOKEN",
)


def _build_observability_summary(
    config: TracingConfig,
    health: TracingExportHealth,
) -> BootstrapObservabilitySummary:
    snap = health.snapshot()
    secrets: list[str] = [val for name in _SENSITIVE_ENV_VARS if (val := os.environ.get(name, ""))]
    if config.langfuse is not None:
        secrets.append(config.langfuse.public_key)
        lf_secret = os.environ.get(config.langfuse.secret_key_env, "")
        if lf_secret:
            secrets.append(lf_secret)
    redactor = SecretRedactor(InMemorySecretRegistry(secrets))

    raw_base = str(config.langfuse.base_url) if config.langfuse is not None else None
    sanitized_base = sanitize_langfuse_base_url(raw_base)
    if sanitized_base is not None:
        sanitized_base = redactor.redact_text(sanitized_base)
    trace_template = langfuse_trace_url_template(sanitized_base)
    langfuse_configured = config.exporter == "langfuse" and config.langfuse is not None

    return BootstrapObservabilitySummary(
        enabled=config.exporter != "none",
        exporter=config.exporter,
        content_policy=config.content,
        langfuse_configured=langfuse_configured,
        langfuse_base_url=sanitized_base,
        trace_url_template=trace_template,
        exported_spans=snap.exported_spans,
        failed_exports=snap.failed_exports,
    )


def _summarize_harnesses(registry: HarnessRegistry | None) -> tuple[BootstrapHarnessSummary, ...]:
    if registry is None:
        return ()
    cached = {item.harness_id: item for item in registry.cached_results()}
    summaries: list[BootstrapHarnessSummary] = []
    for hid in registry.registered_ids():
        probe = cached.get(hid)
        if probe is not None:
            summaries.append(
                BootstrapHarnessSummary(
                    harness_id=hid,
                    installed=probe.installed,
                    healthy=probe.healthy,
                    cli_version=probe.cli_version,
                    upgrade_available=probe.upgrade_available,
                    model_count=len(probe.models),
                )
            )
            continue
        summaries.append(
            BootstrapHarnessSummary(
                harness_id=hid,
                installed=hid == "native",
                healthy=hid == "native",
                cli_version=None,
                upgrade_available=False,
                model_count=0,
            )
        )
    return tuple(summaries)


async def _load_bootstrap_entities(
    db: Database,
) -> tuple[tuple[BootstrapBotSummary, ...], tuple[BootstrapProjectSummary, ...], int]:
    async with db.read_session() as session:
        bots = list(
            (await session.execute(select(BotRow).where(BotRow.archived_at.is_(None)).order_by(BotRow.handle.asc())))
            .scalars()
            .all()
        )
        active_runs_rows = (
            await session.execute(
                select(RunRow.bot_id, func.count(RunRow.id))
                .where(RunRow.status.in_(INCOMPLETE_RUN_STATUSES))
                .group_by(RunRow.bot_id)
            )
        ).all()
        active_runs_by_bot = {str(bid): int(cnt) for bid, cnt in active_runs_rows}

        pending_inbox_rows = (
            await session.execute(
                select(InboxItemRow.bot_id, func.count(InboxItemRow.id))
                .where(InboxItemRow.state == "pending")
                .group_by(InboxItemRow.bot_id)
            )
        ).all()
        pending_inbox_by_bot: dict[str, int] = {}
        total_inbox_pending = 0
        for bid, cnt in pending_inbox_rows:
            count_int = int(cnt)
            total_inbox_pending += count_int
            pending_inbox_by_bot[str(bid)] = count_int

        unread_rows = (
            await session.execute(
                select(SessionRow.bot_id, func.count(SessionRow.id))
                .where(
                    SessionRow.archived_at.is_(None),
                    SessionRow.ephemeral.is_(False),
                    SessionRow.latest_seq > SessionRow.last_read_seq,
                )
                .group_by(SessionRow.bot_id)
            )
        ).all()
        unread_by_bot = {str(bid): int(cnt) for bid, cnt in unread_rows}

        projects = list((await session.execute(select(ProjectRow).order_by(ProjectRow.name.asc()))).scalars().all())
        worktrees = list(
            (
                await session.execute(
                    select(WorktreeRow).order_by(WorktreeRow.is_primary.desc(), WorktreeRow.branch.asc())
                )
            )
            .scalars()
            .all()
        )

    bot_summaries = tuple(
        BootstrapBotSummary(
            id=bot.id,
            handle=bot.handle,
            display_name=bot.display_name,
            role=bot.role,
            icon=bot.icon,
            color=bot.color,
            enabled=bool(bot.enabled),
            paused=bool(bot.paused),
            muted=bool(bot.muted),
            default_harness_id=bot.default_harness_id,
            default_model=bot.default_model or "",
            active_run_count=active_runs_by_bot.get(bot.id, 0),
            pending_inbox_count=pending_inbox_by_bot.get(bot.id, 0),
            unread_session_count=unread_by_bot.get(bot.id, 0),
            revision=bot.revision,
        )
        for bot in bots
    )

    worktrees_by_project: dict[str, list[BootstrapWorktreeSummary]] = {}
    for wt in worktrees:
        kanban: KanbanStatus = (
            wt.kanban_status if wt.kanban_status in ("todo", "in_progress", "in_review", "done") else "todo"
        )
        sleep: SleepState = "sleeping" if wt.sleep_state == "sleeping" else "active"
        worktrees_by_project.setdefault(wt.project_id, []).append(
            BootstrapWorktreeSummary(
                id=wt.id,
                project_id=wt.project_id,
                name=wt.display_name or wt.branch or wt.id,
                display_name=wt.display_name,
                emoji=wt.emoji,
                branch=wt.branch,
                path=wt.path,
                is_primary=bool(wt.is_primary),
                owner_bot_id=wt.owner_bot_id,
                kanban_status=kanban,
                sleep_state=sleep,
                revision=wt.revision,
            )
        )

    project_summaries = tuple(
        BootstrapProjectSummary(
            id=proj.id,
            name=proj.name,
            root_path=proj.root_path,
            is_git_repo=bool(proj.is_git_repo),
            default_branch=proj.default_branch or "",
            default_bot_id=proj.default_bot_id,
            revision=proj.revision,
            worktrees=tuple(worktrees_by_project.get(proj.id, ())),
        )
        for proj in projects
    )
    return bot_summaries, project_summaries, total_inbox_pending


router = APIRouter(tags=["bootstrap"], dependencies=[Depends(require_auth)])


@router.get("/health", response_model=HealthResponse)
async def get_health(
    lifespan: OptionalLifespanDep,
    db: OptionalDatabaseDep,
    host_bridge: OptionalHostBridgeDep,
    tracing_config: TracingConfigDep,
    export_health: TracingExportHealthDep,
) -> HealthResponse:
    """返回控制面存活态、数据库可用性、连接器在线数、桌面 Host 与可观测状态。"""
    now_iso = utc(datetime.now(UTC))
    draining = lifespan is not None and lifespan.is_draining

    db_ok = False
    active_runs = 0
    connectors_connected = 0
    if db is not None:
        try:
            async with db.read_session() as session:
                active_runs = int(
                    (
                        await session.execute(
                            select(func.count(RunRow.id)).where(RunRow.status.in_(INCOMPLETE_RUN_STATUSES))
                        )
                    ).scalar_one()
                )
                connectors_connected = int(
                    (
                        await session.execute(
                            select(func.count(ConnectorRow.id)).where(ConnectorRow.connection_state == "connected")
                        )
                    ).scalar_one()
                )
            db_ok = True
        except Exception:  # noqa: BLE001  # 健康检查将数据库异常降级为 db_ok=False
            db_ok = False

    desktop_online = host_bridge is not None and len(host_bridge.registry.list_hosts()) > 0
    status_val: Literal["ok", "draining", "degraded"] = "draining" if draining else ("ok" if db_ok else "degraded")
    return HealthResponse(
        status=status_val,
        api_schema_version=2,
        version=__version__,
        server_time=now_iso,
        draining=draining,
        db_ok=db_ok,
        active_runs=active_runs,
        connectors_connected=connectors_connected,
        desktop_host_online=desktop_online,
        observability=_build_observability_summary(tracing_config, export_health),
    )


@router.post("/auth/stream-ticket", response_model=StreamTicketResponse)
async def issue_stream_ticket(store: StreamTicketsDep) -> StreamTicketResponse:
    """签发 30 秒一次性 SSE/WebSocket 鉴权短票据（避免长期 Bearer Token 暴露于 URL）。"""
    ticket, expires_at = store.issue()
    return StreamTicketResponse(ticket=ticket, expires_at=expires_at, ttl_seconds=store.ttl_sec)


@router.get("/bootstrap", response_model=BootstrapResponse)
async def get_bootstrap(
    db: DatabaseDep,
    settings_service: SettingsServiceDep,
    harness_registry: OptionalHarnessRegistryDep,
    tracing_config: TracingConfigDep,
    export_health: TracingExportHealthDep,
) -> BootstrapResponse:
    """超轻量首屏引导聚合：Bots/Projects/Worktrees 摘要、Inbox 计数、Settings、Harnesses 与 Observability 摘要。"""
    bots, projects, inbox_pending = await _load_bootstrap_entities(db)
    settings_view = await settings_service.get_settings()
    latest_seq = await ChangeEventRepository(db).latest_seq()
    return BootstrapResponse(
        api_schema_version=2,
        server_time=db.now(),
        latest_change_seq=latest_seq,
        bots=bots,
        projects=projects,
        inbox_pending_count=inbox_pending,
        settings=settings_view,
        harnesses=_summarize_harnesses(harness_registry),
        observability=_build_observability_summary(tracing_config, export_health),
    )


__all__ = ["router"]
