# pyright: strict
"""轻量首屏引导、健康检查与流式短票据路由（`/v1/bootstrap`、`/v1/health`、`/v1/auth/stream-ticket`）。"""

from __future__ import annotations

import os
from collections.abc import Callable, Sequence
from datetime import UTC, datetime
from typing import Any, Literal

from fastapi import APIRouter, Depends, Request
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import func, select

from ello import __version__
from ello.core.lifespan import LifespanCoordinator
from ello.core.settings import ContentPolicy, TracingConfig
from ello.db.uow import utc
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, ConnectorRow, InboxItemRow, ProjectRow, RunRow, SessionRow, WorktreeRow
from ello.db.v2_schema import KanbanStatus, SleepState
from ello.harness.v2 import HarnessRegistry
from ello.host_bridge import HostBridge
from ello.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.realtime.session_bus import HarnessId
from ello.repositories.v2.runs import INCOMPLETE_RUN_STATUSES
from ello.repositories.v2.system import ChangeEventRepository
from ello.tracing.health import TracingExportHealth, get_process_export_health
from ello.tracing.scores import langfuse_trace_url_template, sanitize_langfuse_base_url

from ..deps import StreamTicketStore, require_auth
from ..errors import Fault
from .settings import AppSettingsService, AppSettingsView

_SENSITIVE_ENV_VARS: tuple[str, ...] = (
    "LANGFUSE_SECRET_KEY",
    "LANGFUSE_PUBLIC_KEY",
    "ELLO_RUN_TOKEN",
    "ELLO_API_TOKEN",
)


class BootstrapBotSummary(BaseModel):
    """首屏轻量 Bot 摘要（不含记忆正文或 `SOUL.md` 全文）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    handle: str
    display_name: str
    role: str
    icon: str
    color: str
    enabled: bool
    paused: bool
    muted: bool
    default_harness_id: str
    default_model: str
    active_run_count: int = Field(ge=0)
    pending_inbox_count: int = Field(ge=0)
    unread_session_count: int = Field(ge=0)
    revision: int = Field(ge=1)


class BootstrapWorktreeSummary(BaseModel):
    """首屏轻量 Worktree 摘要（不含源码树、Diff 或 PR 列表）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    project_id: str
    name: str
    display_name: str | None = None
    emoji: str | None = None
    branch: str
    path: str
    is_primary: bool
    owner_bot_id: str | None = None
    kanban_status: KanbanStatus
    sleep_state: SleepState
    revision: int = Field(ge=1)


class BootstrapProjectSummary(BaseModel):
    """首屏轻量 Project 摘要（附带其 Worktree 轻量摘要）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    name: str
    root_path: str
    is_git_repo: bool
    default_branch: str
    default_bot_id: str | None = None
    revision: int = Field(ge=1)
    worktrees: tuple[BootstrapWorktreeSummary, ...] = ()


class BootstrapHarnessSummary(BaseModel):
    """首屏轻量 Harness 摘要（读取注册表缓存，不阻塞启动子进程）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    harness_id: HarnessId
    installed: bool
    healthy: bool
    cli_version: str | None = None
    upgrade_available: bool = False
    model_count: int = Field(default=0, ge=0)


class BootstrapObservabilitySummary(BaseModel):
    """首屏脱敏可观测性摘要（Langfuse 启用态、脱敏端点、深链模板与导出计数）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    enabled: bool
    exporter: Literal["none", "file", "langfuse"]
    content_policy: ContentPolicy
    langfuse_configured: bool
    langfuse_base_url: str | None = None
    trace_url_template: str | None = None
    exported_spans: int = Field(default=0, ge=0)
    failed_exports: int = Field(default=0, ge=0)


class BootstrapResponse(BaseModel):
    """`GET /v1/bootstrap` 超轻量首屏引导响应（严禁夹带源码/Diff/PR/全量消息记录）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    api_schema_version: Literal[2] = 2
    server_time: str
    latest_change_seq: int = Field(ge=0)
    bots: tuple[BootstrapBotSummary, ...] = ()
    projects: tuple[BootstrapProjectSummary, ...] = ()
    inbox_pending_count: int = Field(default=0, ge=0)
    settings: AppSettingsView
    harnesses: tuple[BootstrapHarnessSummary, ...] = ()
    observability: BootstrapObservabilitySummary


class HealthV2Response(BaseModel):
    """`GET /v1/health` 控制面 v2 健康检查响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    status: Literal["ok", "draining", "degraded"]
    api_schema_version: Literal[2] = 2
    version: str
    server_time: str
    draining: bool
    db_ok: bool
    active_runs: int = Field(default=0, ge=0)
    connectors_connected: int = Field(default=0, ge=0)
    desktop_host_online: bool = False
    observability: BootstrapObservabilitySummary


class StreamTicketResponse(BaseModel):
    """`POST /v1/auth/stream-ticket` 30 秒一次性流票据响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ticket: str
    expires_at: str
    ttl_seconds: float = Field(gt=0)


def _resolve_db(request: Request) -> V2Database:
    db = getattr(request.app.state, "v2_db", None)
    if isinstance(db, V2Database):
        return db
    cp = getattr(request.app.state, "control_plane", None)
    cp_db = getattr(cp, "db", None)
    if isinstance(cp_db, V2Database):
        return cp_db
    raise Fault(503, "SERVICE_UNAVAILABLE", "V2Database is not configured on app.state.")


def _resolve_settings_service(request: Request, db: V2Database) -> AppSettingsService:
    svc = getattr(request.app.state, "settings_service", None)
    if isinstance(svc, AppSettingsService):
        return svc
    cp = getattr(request.app.state, "control_plane", None)
    cp_svc = getattr(cp, "settings_service", None)
    if isinstance(cp_svc, AppSettingsService):
        return cp_svc
    return AppSettingsService(db)


def _resolve_harness_registry(request: Request) -> HarnessRegistry | None:
    reg = getattr(request.app.state, "harness_registry", None)
    if isinstance(reg, HarnessRegistry):
        return reg
    cp = getattr(request.app.state, "control_plane", None)
    cp_reg = getattr(cp, "harness_registry", None)
    return cp_reg if isinstance(cp_reg, HarnessRegistry) else None


def _resolve_tracing_config(request: Request) -> TracingConfig:
    direct = getattr(request.app.state, "tracing_config", None)
    if isinstance(direct, TracingConfig):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cfg = getattr(cp, "config", None)
    tracing_cfg = getattr(cfg, "tracing", None)
    if isinstance(tracing_cfg, TracingConfig):
        return tracing_cfg
    return TracingConfig()


def _resolve_export_health(request: Request) -> TracingExportHealth:
    direct = getattr(request.app.state, "tracing_export_health", None)
    if isinstance(direct, TracingExportHealth):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    tracing = getattr(cp, "tracing", None)
    nested = getattr(tracing, "export_health", None)
    if isinstance(nested, TracingExportHealth):
        return nested
    return get_process_export_health()


def _build_observability_summary(request: Request) -> BootstrapObservabilitySummary:
    config = _resolve_tracing_config(request)
    health = _resolve_export_health(request)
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
        else:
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
    db: V2Database,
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
        wt_name = wt.display_name or wt.branch or wt.id
        worktrees_by_project.setdefault(wt.project_id, []).append(
            BootstrapWorktreeSummary(
                id=wt.id,
                project_id=wt.project_id,
                name=wt_name,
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


def create_bootstrap_router(
    *,
    prefix: str = "",
    dependencies: Sequence[Any] | None = None,
    clock: Callable[[], datetime] | None = None,
) -> APIRouter:
    """构造轻量首屏引导、健康检查与流式短票据 FastAPI 路由。"""
    effective_deps = list(dependencies) if dependencies is not None else []
    api_router = APIRouter(prefix=prefix, tags=["bootstrap"], dependencies=effective_deps)

    @api_router.get("/health", response_model=HealthV2Response)
    async def get_health(request: Request) -> HealthV2Response:
        """返回 v2 控制面存活态、数据库可用性、连接器在线数、桌面 Host 与可观测状态。"""
        now_iso = utc(clock()) if clock is not None else utc(datetime.now(UTC))
        lifespan = getattr(request.app.state, "lifespan", None)
        draining = isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining

        db_ok = False
        active_runs = 0
        connectors_connected = 0
        db = getattr(request.app.state, "v2_db", None)
        if isinstance(db, V2Database):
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

        desktop_online = False
        host_bridge = getattr(request.app.state, "host_bridge", None)
        if isinstance(host_bridge, HostBridge):
            desktop_online = len(host_bridge.registry.list_hosts()) > 0

        status_val: Literal["ok", "draining", "degraded"] = "draining" if draining else ("ok" if db_ok else "degraded")
        return HealthV2Response(
            status=status_val,
            api_schema_version=2,
            version=__version__,
            server_time=now_iso,
            draining=draining,
            db_ok=db_ok,
            active_runs=active_runs,
            connectors_connected=connectors_connected,
            desktop_host_online=desktop_online,
            observability=_build_observability_summary(request),
        )

    @api_router.post("/auth/stream-ticket", response_model=StreamTicketResponse)
    async def issue_stream_ticket(request: Request) -> StreamTicketResponse:
        """签发 30 秒一次性 SSE/WebSocket 鉴权短票据（避免长期 Bearer Token 暴露于 URL）。"""
        store = getattr(request.app.state, "stream_tickets", None)
        if not isinstance(store, StreamTicketStore):
            store = StreamTicketStore()
            request.app.state.stream_tickets = store
        ticket, expires_at = store.issue()
        return StreamTicketResponse(ticket=ticket, expires_at=expires_at, ttl_seconds=store.ttl_sec)

    @api_router.get("/bootstrap", response_model=BootstrapResponse)
    async def get_bootstrap(request: Request) -> BootstrapResponse:
        """超轻量首屏引导聚合：Bots/Projects/Worktrees 摘要、Inbox 计数、Settings、Harnesses 与 Observability 摘要。"""
        db = _resolve_db(request)
        now_iso = utc(clock()) if clock is not None else db.now()
        bots, projects, inbox_pending = await _load_bootstrap_entities(db)
        settings_view = await _resolve_settings_service(request, db).get_settings()
        latest_seq = await ChangeEventRepository(db).latest_seq()
        harnesses = _summarize_harnesses(_resolve_harness_registry(request))
        observability = _build_observability_summary(request)

        return BootstrapResponse(
            api_schema_version=2,
            server_time=now_iso,
            latest_change_seq=latest_seq,
            bots=bots,
            projects=projects,
            inbox_pending_count=inbox_pending,
            settings=settings_view,
            harnesses=harnesses,
            observability=observability,
        )

    return api_router


router = create_bootstrap_router(dependencies=[Depends(require_auth)])

__all__ = [
    "BootstrapBotSummary",
    "BootstrapHarnessSummary",
    "BootstrapObservabilitySummary",
    "BootstrapProjectSummary",
    "BootstrapResponse",
    "BootstrapWorktreeSummary",
    "HealthV2Response",
    "StreamTicketResponse",
    "create_bootstrap_router",
    "router",
]
