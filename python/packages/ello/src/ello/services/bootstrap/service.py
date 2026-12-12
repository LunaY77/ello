# pyright: strict
"""首屏引导聚合与健康检查服务：下沉路由层 SQL 统计与环境变量读取，保持 HTTP 路由纯粹。"""

from __future__ import annotations

import os
from collections.abc import Mapping
from datetime import UTC, datetime
from typing import Literal

from sqlalchemy import func, select

from ello import __version__
from ello.core.database import Database, utc
from ello.core.errors import ServiceUnavailableError
from ello.core.lifespan import LifespanCoordinator
from ello.core.logging import log
from ello.core.settings import TracingConfig
from ello.models import (
    BotFolderRow,
    BotRow,
    ChangeEventRow,
    ConnectorRow,
    InboxItemRow,
    ProjectRow,
    RunRow,
    SessionRow,
    WorktreeRow,
)
from ello.models.enums import KanbanStatus, SleepState
from ello.schemas.bootstrap import (
    BootstrapBotSummary,
    BootstrapHarnessSummary,
    BootstrapObservabilitySummary,
    BootstrapProjectSummary,
    BootstrapResponse,
    BootstrapWorktreeSummary,
    HealthResponse,
)
from ello.services.bot_folders import BotFolderView
from ello.services.harness import HarnessRegistry
from ello.services.host_bridge import HostBridge
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.services.runs import INCOMPLETE_RUN_STATUSES
from ello.services.settings import AppSettingsService
from ello.tracing.health import TracingExportHealth
from ello.tracing.scores import langfuse_trace_url_template, sanitize_langfuse_base_url

_SENSITIVE_ENV_VARS: tuple[str, ...] = (
    "LANGFUSE_SECRET_KEY",
    "LANGFUSE_PUBLIC_KEY",
    "ELLO_RUN_TOKEN",
    "ELLO_API_TOKEN",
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


def _build_bot_summaries(
    bots: list[BotRow],
    active_runs_by_bot: dict[str, int],
    pending_inbox_by_bot: dict[str, int],
    unread_by_bot: dict[str, int],
) -> tuple[BootstrapBotSummary, ...]:
    return tuple(
        BootstrapBotSummary(
            id=bot.id,
            name=bot.name,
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
            folder_id=bot.folder_id,
            folder_position=bot.folder_position,
            revision=bot.revision,
        )
        for bot in bots
    )


def _build_project_summaries(
    projects: list[ProjectRow],
    worktrees: list[WorktreeRow],
) -> tuple[BootstrapProjectSummary, ...]:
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
    return tuple(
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


class BootstrapService:
    """集中承载 `/v1/health` 与 `/v1/bootstrap` 的数据库只读聚合与可观测脱敏逻辑。"""

    def __init__(
        self,
        db: Database | None,
        *,
        environ: Mapping[str, str] | None = None,
    ) -> None:
        self._db = db
        self._environ = environ

    def build_observability_summary(
        self,
        config: TracingConfig,
        health: TracingExportHealth,
    ) -> BootstrapObservabilitySummary:
        """构造已脱敏的 Tracing/Langfuse 可观测摘要，屏蔽环境变量与 URL 中的敏感凭据。"""
        env = self._environ if self._environ is not None else os.environ
        snap = health.snapshot()
        secrets: list[str] = [val for name in _SENSITIVE_ENV_VARS if (val := env.get(name, ""))]
        if config.langfuse is not None:
            secrets.append(config.langfuse.public_key)
            lf_secret = env.get(config.langfuse.secret_key_env, "")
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

    async def _load_entities(
        self,
        db: Database,
    ) -> tuple[
        tuple[BootstrapBotSummary, ...],
        tuple[BotFolderView, ...],
        tuple[BootstrapProjectSummary, ...],
        int,
        int,
    ]:
        # 在单次只读会话内批量拉取首屏聚合与最新变更序号，避免多次建连并保证摘要与 latest_seq 快照一致
        async with db.read_session() as session:
            bots = list(
                (
                    await session.execute(
                        select(BotRow)
                        .where(BotRow.archived_at.is_(None))
                        .order_by(BotRow.name_key.asc(), BotRow.id.asc())
                    )
                )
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
            folder_rows = list(
                (
                    await session.execute(
                        select(BotFolderRow).order_by(
                            BotFolderRow.position.asc(),
                            BotFolderRow.created_at.asc(),
                            BotFolderRow.id.asc(),
                        )
                    )
                )
                .scalars()
                .all()
            )
            latest_seq = int(
                (await session.execute(select(func.coalesce(func.max(ChangeEventRow.seq), 0)))).scalar_one()
            )

        bot_summaries = _build_bot_summaries(bots, active_runs_by_bot, pending_inbox_by_bot, unread_by_bot)
        bot_folders = tuple(
            BotFolderView(
                id=folder.id,
                name=folder.name,
                position=folder.position,
                revision=folder.revision,
                created_at=folder.created_at,
                updated_at=folder.updated_at,
            )
            for folder in folder_rows
        )
        project_summaries = _build_project_summaries(projects, worktrees)
        return bot_summaries, bot_folders, project_summaries, total_inbox_pending, latest_seq

    async def get_health(
        self,
        *,
        lifespan: LifespanCoordinator | None,
        host_bridge: HostBridge | None,
        tracing_config: TracingConfig,
        export_health: TracingExportHealth,
    ) -> HealthResponse:
        """聚合控制面存活态、数据库探活、活跃 Run 数、在线连接器数与可观测摘要。"""
        now_iso = utc(datetime.now(UTC))
        draining = lifespan is not None and lifespan.is_draining

        db_ok = False
        active_runs = 0
        connectors_connected = 0
        if self._db is not None:
            try:
                async with self._db.read_session() as session:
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
            except Exception as exc:  # noqa: BLE001  # 健康检查需将数据库异常平稳降级为 db_ok=False
                log.warning(
                    "健康检查数据库探活失败，已降级为 degraded",
                    event_name="bootstrap_health_db_probe_failed",
                    error=str(exc),
                )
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
            observability=self.build_observability_summary(tracing_config, export_health),
        )

    async def get_bootstrap(
        self,
        *,
        settings_service: AppSettingsService,
        harness_registry: HarnessRegistry | None,
        tracing_config: TracingConfig,
        export_health: TracingExportHealth,
    ) -> BootstrapResponse:
        """构建首屏轻量引导聚合快照（仅摘要与计数，绝不夹带大对象）。"""
        if self._db is None:
            raise ServiceUnavailableError("Database is not configured on app.state.")
        bots, bot_folders, projects, inbox_pending, latest_seq = await self._load_entities(self._db)
        settings_view = await settings_service.get_settings()
        if harness_registry is not None and "native" in harness_registry.registered_ids():
            cached_ids = {item.harness_id for item in harness_registry.cached_results()}
            if "native" not in cached_ids:
                await harness_registry.probe_one("native", publish=False)
        return BootstrapResponse(
            api_schema_version=2,
            server_time=self._db.now(),
            latest_change_seq=latest_seq,
            bots=bots,
            bot_folders=bot_folders,
            projects=projects,
            inbox_pending_count=inbox_pending,
            settings=settings_view,
            harnesses=_summarize_harnesses(harness_registry),
            observability=self.build_observability_summary(tracing_config, export_health),
        )


__all__ = ["BootstrapService"]
