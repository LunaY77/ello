# pyright: strict
"""首屏引导、健康检查与流式短票据 HTTP DTO（`/v1/bootstrap`、`/v1/health`、`/v1/auth/stream-ticket`）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.core.settings import ContentPolicy
from ello.models.enums import KanbanStatus, SleepState
from ello.schemas.settings import AppSettingsView
from ello.services.bot_folders import BotFolderView
from ello.services.realtime.session_bus import HarnessId


class BootstrapBotSummary(BaseModel):
    """首屏轻量 Bot 摘要（不含记忆正文或 `SOUL.md` 全文）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    id: str
    name: str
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
    folder_id: str | None = None
    folder_position: int = Field(default=0, ge=0)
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
    bot_folders: tuple[BotFolderView, ...] = ()
    projects: tuple[BootstrapProjectSummary, ...] = ()
    inbox_pending_count: int = Field(default=0, ge=0)
    settings: AppSettingsView
    harnesses: tuple[BootstrapHarnessSummary, ...] = ()
    observability: BootstrapObservabilitySummary


class HealthResponse(BaseModel):
    """`GET /v1/health` 控制面健康检查响应。"""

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


__all__ = [
    "BootstrapBotSummary",
    "BootstrapHarnessSummary",
    "BootstrapObservabilitySummary",
    "BootstrapProjectSummary",
    "BootstrapResponse",
    "BootstrapWorktreeSummary",
    "HealthResponse",
    "StreamTicketResponse",
]
