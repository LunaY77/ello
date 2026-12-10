# pyright: strict
"""集中式 FastAPI 依赖图：从 ``AppRuntime`` 派生全部资源、服务依赖与请求鉴权门禁。"""

from __future__ import annotations

from collections.abc import Callable
from typing import Annotated

from fastapi import Depends, Request

from ello.api.auth import (
    AuthDep,
    NotDrainingDep,
    StreamAuthDep,
    WriteNotDrainingDep,
    bearer_scheme,
    get_lifespan,
    get_runtime_or_none,
    require_auth,
    require_not_draining,
    require_stream_auth,
    require_write_not_draining,
)
from ello.api.deps_observability import (
    LangfuseScoresClientDep,
    ObservabilityEnvDep,
    OptionalDatabaseDep,
    OptionalHarnessRegistryDep,
    OptionalHostBridgeDep,
    OptionalPortScannerDep,
    OptionalRealtimeHubDep,
    RunTraceResolver,
    RunTraceResolverDep,
    ScoreAuditSink,
    ScoreAuditSinkDep,
    ScoreAuditStoreDep,
    SecretRedactorDep,
    TracingConfigDep,
    TracingExportHealthDep,
    get_langfuse_scores_client,
    get_observability_env,
    get_optional_database,
    get_optional_harness_registry,
    get_optional_host_bridge,
    get_optional_port_scanner,
    get_optional_realtime_hub,
    get_run_trace_resolver,
    get_score_audit_sink,
    get_score_audit_store,
    get_secret_redactor,
    get_tracing_config,
    get_tracing_export_health,
)
from ello.core.database import Database
from ello.core.errors import ServiceUnavailableError
from ello.core.lifespan import LifespanCoordinator
from ello.core.runtime import (
    DEFAULT_MAX_STREAM_TICKETS,
    DEFAULT_STREAM_TICKET_TTL_SEC,
    AppRuntime,
    StreamTicketStore,
)
from ello.core.settings import Settings
from ello.services.bootstrap import BootstrapService
from ello.services.bot_groups import BotGroupService
from ello.services.bots import BotRegistry
from ello.services.browser import BrowserService
from ello.services.connectors import ConnectorManager
from ello.services.harness import HarnessRegistry, SkillProbeService
from ello.services.host_bridge import HostBridge
from ello.services.inbox import InboxService
from ello.services.items import WorkItemService
from ello.services.memory import MemoryCoordinator
from ello.services.permissions import PermissionEngine
from ello.services.realtime import RealtimeHub
from ello.services.runs import RunScheduler
from ello.services.sessions import IdempotencyKeyRepository, SessionManager
from ello.services.settings import AppSettingsService
from ello.services.swarm import MailboxService, SwarmService
from ello.services.usage import UsageService
from ello.services.workflows import WorkflowEngine
from ello.services.workspace.comments import CodeCommentService
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.files import FileService
from ello.services.workspace.git import GitService
from ello.services.workspace.ports import PortScanner
from ello.services.workspace.pr import PrService
from ello.services.workspace.pty import PtyManager
from ello.services.workspace.search import SearchService


def _resolve[T](request: Request, attr: str, kind: type[T], pick: Callable[[AppRuntime], T]) -> T:
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return pick(runtime)
    direct = getattr(request.app.state, attr, None)
    if isinstance(direct, kind):
        return direct
    raise ServiceUnavailableError(f"{kind.__name__} is not configured on app.state.")


def _resolve_or_build[T](
    request: Request,
    attr: str,
    kind: type[T],
    pick: Callable[[AppRuntime], T],
    factory: Callable[[Database], T],
) -> T:
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return pick(runtime)
    direct = getattr(request.app.state, attr, None)
    if isinstance(direct, kind):
        return direct
    db = get_optional_database(request)
    if db is not None:
        created = factory(db)
        setattr(request.app.state, attr, created)
        return created
    raise ServiceUnavailableError(f"{kind.__name__} is not configured on app.state.")


def get_runtime(request: Request) -> AppRuntime:
    """取得挂载在应用状态上的 ``AppRuntime`` 组合根。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime
    raise ServiceUnavailableError("AppRuntime is not configured on app.state.")


def get_settings(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> Settings:
    """取得 Runtime 启动时加载的已校验应用配置。"""
    return runtime.settings


def get_database(request: Request) -> Database:
    """取得异步 SQLite WAL 数据库引擎。"""
    db = get_optional_database(request)
    if db is not None:
        return db
    raise ServiceUnavailableError("Database is not configured on app.state.")


def get_lifespan_coordinator(request: Request) -> LifespanCoordinator:
    """取得有序停机协调器。"""
    return _resolve(request, "lifespan", LifespanCoordinator, lambda rt: rt.lifespan)


def get_realtime_hub(request: Request) -> RealtimeHub:
    """取得全局与会话实时事件总线中心。"""
    return _resolve(request, "realtime_hub", RealtimeHub, lambda rt: rt.resources.realtime_hub)


def get_stream_tickets(request: Request) -> StreamTicketStore:
    """取得一次性 SSE/WebSocket 鉴权短票据存储。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.resources.stream_tickets
    existing = getattr(request.app.state, "stream_tickets", None)
    if isinstance(existing, StreamTicketStore):
        return existing
    created = StreamTicketStore()
    request.app.state.stream_tickets = created
    return created


def get_bot_registry(request: Request) -> BotRegistry:
    """取得 Bot 注册与生命周期服务。"""
    return _resolve(request, "bot_registry", BotRegistry, lambda rt: rt.modules.bot_registry)


def get_memory_coordinator(request: Request) -> MemoryCoordinator:
    """取得记忆与人格协调服务。"""
    return _resolve(request, "memory_coordinator", MemoryCoordinator, lambda rt: rt.modules.memory_coordinator)


def get_session_manager(request: Request) -> SessionManager:
    """取得会话编排与回退管理服务。"""
    return _resolve(request, "session_manager", SessionManager, lambda rt: rt.modules.session_manager)


def get_run_scheduler(request: Request) -> RunScheduler:
    """取得会话运行并发调度器。"""
    return _resolve(request, "scheduler", RunScheduler, lambda rt: rt.modules.scheduler)


def get_inbox_service(request: Request) -> InboxService:
    """取得统一收件箱与审批服务。"""
    return _resolve(request, "inbox_service", InboxService, lambda rt: rt.modules.inbox_service)


def get_idempotency_repo(request: Request) -> IdempotencyKeyRepository:
    """取得幂等键仓储（优先从 Runtime，未配置时回退已有服务的数据库构造）。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.resources.idempotency_repo
    existing = getattr(request.app.state, "idempotency_repo", None)
    if isinstance(existing, IdempotencyKeyRepository):
        return existing
    db = get_optional_database(request)
    if db is None:
        for attr in ("inbox_service", "git_service", "workflow_engine"):
            svc_db = getattr(getattr(request.app.state, attr, None), "db", None)
            if isinstance(svc_db, Database):
                db = svc_db
                break
    if db is not None:
        return IdempotencyKeyRepository(db)
    raise ServiceUnavailableError("IdempotencyKeyRepository is not configured on app.state.")


def get_permission_engine(request: Request) -> PermissionEngine:
    """取得工具权限评估引擎。"""
    return _resolve(request, "permission_engine", PermissionEngine, lambda rt: rt.registries.permission_engine)


def get_harness_registry(request: Request) -> HarnessRegistry:
    """取得执行 Harness 注册表。"""
    return _resolve(request, "harness_registry", HarnessRegistry, lambda rt: rt.registries.harness_registry)


def get_skill_probe_service(request: Request) -> SkillProbeService:
    """取得技能发现与探测服务。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.registries.skill_probe_service
    direct = getattr(request.app.state, "skill_probe_service", None)
    return direct if isinstance(direct, SkillProbeService) else SkillProbeService()


def get_directory_browser(request: Request) -> DirectoryBrowser:
    """取得安全目录浏览服务。"""
    return _resolve(request, "directory_browser", DirectoryBrowser, lambda rt: rt.modules.directory_browser)


def get_git_service(request: Request) -> GitService:
    """取得 Git 仓库与工作树服务。"""
    return _resolve(request, "git_service", GitService, lambda rt: rt.modules.git_service)


def get_pr_service(request: Request) -> PrService:
    """取得 Pull Request 辅助服务。"""
    return _resolve(request, "pr_service", PrService, lambda rt: rt.modules.pr_service)


def get_file_service(request: Request) -> FileService:
    """取得工作区文件读写服务。"""
    return _resolve_or_build(request, "file_service", FileService, lambda rt: rt.modules.file_service, FileService)


def get_search_service(request: Request) -> SearchService:
    """取得工作区代码搜索服务。"""
    return _resolve_or_build(
        request, "search_service", SearchService, lambda rt: rt.modules.search_service, SearchService
    )


def get_code_comment_service(request: Request) -> CodeCommentService:
    """取得代码评审批注服务。"""
    return _resolve_or_build(
        request,
        "code_comment_service",
        CodeCommentService,
        lambda rt: rt.modules.code_comment_service,
        lambda db: CodeCommentService(db, realtime_hub=get_optional_realtime_hub(request)),
    )


def get_pty_manager(request: Request) -> PtyManager:
    """取得交互式终端 PTY 管理器。"""
    return _resolve(request, "pty_manager", PtyManager, lambda rt: rt.modules.pty_manager)


def get_port_scanner(request: Request) -> PortScanner:
    """取得终端端口扫描服务。"""
    return _resolve(request, "port_scanner", PortScanner, lambda rt: rt.modules.port_scanner)


def get_connector_manager(request: Request) -> ConnectorManager:
    """取得外部连接器管理器。"""
    return _resolve(request, "connector_manager", ConnectorManager, lambda rt: rt.modules.connector_manager)


def get_workflow_engine(request: Request) -> WorkflowEngine:
    """取得工作流调度与执行引擎。"""
    return _resolve(request, "workflow_engine", WorkflowEngine, lambda rt: rt.modules.workflow_engine)


def get_host_bridge(request: Request) -> HostBridge:
    """取得桌面宿主执行桥接器。"""
    return _resolve(request, "host_bridge", HostBridge, lambda rt: rt.registries.host_bridge)


def get_browser_service(request: Request) -> BrowserService:
    """取得受控浏览器会话与操作服务。"""
    return _resolve(request, "browser_service", BrowserService, lambda rt: rt.modules.browser_service)


def get_swarm_service(request: Request) -> SwarmService:
    """取得原生 Swarm 任务编排服务。"""
    return _resolve(request, "swarm_service", SwarmService, lambda rt: rt.modules.swarm_service)


def get_mailbox_service(request: Request) -> MailboxService:
    """取得持久化 Bot 邮箱服务。"""
    return _resolve(request, "mailbox_service", MailboxService, lambda rt: rt.modules.mailbox_service)


def get_usage_service(request: Request) -> UsageService:
    """取得用量统计与并发配额视图服务。"""
    return _resolve(request, "usage_service", UsageService, lambda rt: rt.modules.usage_service)


def get_settings_service(request: Request) -> AppSettingsService:
    """取得持久化应用配置读写服务。"""
    return _resolve_or_build(
        request, "settings_service", AppSettingsService, lambda rt: rt.modules.settings_service, AppSettingsService
    )


def get_work_item_service(request: Request) -> WorkItemService:
    """取得跨 Bot 工作项控制面服务。"""
    return _resolve_or_build(
        request, "work_item_service", WorkItemService, lambda rt: rt.modules.work_item_service, WorkItemService
    )


def get_bootstrap_service(request: Request) -> BootstrapService:
    """取得首屏引导与健康检查聚合服务（支持无数据库降级探活）。"""
    runtime = get_runtime_or_none(request)
    if runtime is not None:
        return runtime.modules.bootstrap_service
    direct = getattr(request.app.state, "bootstrap_service", None)
    if isinstance(direct, BootstrapService):
        return direct
    return BootstrapService(get_optional_database(request))


def get_bot_group_service(request: Request) -> BotGroupService:
    """取得多 Bot 群聊控制面服务。"""
    return _resolve_or_build(
        request, "bot_group_service", BotGroupService, lambda rt: rt.modules.bot_group_service, BotGroupService
    )


RuntimeDep = Annotated[AppRuntime, Depends(get_runtime)]
SettingsDep = Annotated[Settings, Depends(get_settings)]
DatabaseDep = Annotated[Database, Depends(get_database)]
LifespanDep = Annotated[LifespanCoordinator, Depends(get_lifespan_coordinator)]
OptionalLifespanDep = Annotated[LifespanCoordinator | None, Depends(get_lifespan)]
RealtimeHubDep = Annotated[RealtimeHub, Depends(get_realtime_hub)]
StreamTicketsDep = Annotated[StreamTicketStore, Depends(get_stream_tickets)]
BotRegistryDep = Annotated[BotRegistry, Depends(get_bot_registry)]
MemoryCoordinatorDep = Annotated[MemoryCoordinator, Depends(get_memory_coordinator)]
SessionManagerDep = Annotated[SessionManager, Depends(get_session_manager)]
RunSchedulerDep = Annotated[RunScheduler, Depends(get_run_scheduler)]
InboxServiceDep = Annotated[InboxService, Depends(get_inbox_service)]
IdempotencyRepoDep = Annotated[IdempotencyKeyRepository, Depends(get_idempotency_repo)]
PermissionEngineDep = Annotated[PermissionEngine, Depends(get_permission_engine)]
HarnessRegistryDep = Annotated[HarnessRegistry, Depends(get_harness_registry)]
SkillProbeServiceDep = Annotated[SkillProbeService, Depends(get_skill_probe_service)]
DirectoryBrowserDep = Annotated[DirectoryBrowser, Depends(get_directory_browser)]
GitServiceDep = Annotated[GitService, Depends(get_git_service)]
PrServiceDep = Annotated[PrService, Depends(get_pr_service)]
FileServiceDep = Annotated[FileService, Depends(get_file_service)]
SearchServiceDep = Annotated[SearchService, Depends(get_search_service)]
CodeCommentServiceDep = Annotated[CodeCommentService, Depends(get_code_comment_service)]
PtyManagerDep = Annotated[PtyManager, Depends(get_pty_manager)]
PortScannerDep = Annotated[PortScanner, Depends(get_port_scanner)]
ConnectorManagerDep = Annotated[ConnectorManager, Depends(get_connector_manager)]
WorkflowEngineDep = Annotated[WorkflowEngine, Depends(get_workflow_engine)]
HostBridgeDep = Annotated[HostBridge, Depends(get_host_bridge)]
BrowserServiceDep = Annotated[BrowserService, Depends(get_browser_service)]
SwarmServiceDep = Annotated[SwarmService, Depends(get_swarm_service)]
MailboxServiceDep = Annotated[MailboxService, Depends(get_mailbox_service)]
UsageServiceDep = Annotated[UsageService, Depends(get_usage_service)]
SettingsServiceDep = Annotated[AppSettingsService, Depends(get_settings_service)]
WorkItemServiceDep = Annotated[WorkItemService, Depends(get_work_item_service)]
BootstrapServiceDep = Annotated[BootstrapService, Depends(get_bootstrap_service)]
BotGroupServiceDep = Annotated[BotGroupService, Depends(get_bot_group_service)]

__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "AuthDep",
    "BootstrapServiceDep",
    "BotGroupServiceDep",
    "BotRegistryDep",
    "BrowserServiceDep",
    "CodeCommentServiceDep",
    "ConnectorManagerDep",
    "DatabaseDep",
    "DirectoryBrowserDep",
    "FileServiceDep",
    "GitServiceDep",
    "HarnessRegistryDep",
    "HostBridgeDep",
    "IdempotencyRepoDep",
    "InboxServiceDep",
    "LangfuseScoresClientDep",
    "LifespanDep",
    "MailboxServiceDep",
    "MemoryCoordinatorDep",
    "NotDrainingDep",
    "ObservabilityEnvDep",
    "OptionalDatabaseDep",
    "OptionalHarnessRegistryDep",
    "OptionalHostBridgeDep",
    "OptionalLifespanDep",
    "OptionalPortScannerDep",
    "OptionalRealtimeHubDep",
    "PermissionEngineDep",
    "PortScannerDep",
    "PrServiceDep",
    "PtyManagerDep",
    "RealtimeHubDep",
    "RunSchedulerDep",
    "RunTraceResolver",
    "RunTraceResolverDep",
    "RuntimeDep",
    "ScoreAuditSink",
    "ScoreAuditSinkDep",
    "ScoreAuditStoreDep",
    "SearchServiceDep",
    "SecretRedactorDep",
    "SessionManagerDep",
    "SettingsDep",
    "SettingsServiceDep",
    "SkillProbeServiceDep",
    "StreamAuthDep",
    "StreamTicketStore",
    "StreamTicketsDep",
    "SwarmServiceDep",
    "TracingConfigDep",
    "TracingExportHealthDep",
    "UsageServiceDep",
    "WorkItemServiceDep",
    "WorkflowEngineDep",
    "WriteNotDrainingDep",
    "bearer_scheme",
    "get_bootstrap_service",
    "get_bot_group_service",
    "get_bot_registry",
    "get_browser_service",
    "get_code_comment_service",
    "get_connector_manager",
    "get_database",
    "get_directory_browser",
    "get_file_service",
    "get_git_service",
    "get_harness_registry",
    "get_host_bridge",
    "get_idempotency_repo",
    "get_inbox_service",
    "get_langfuse_scores_client",
    "get_lifespan",
    "get_lifespan_coordinator",
    "get_mailbox_service",
    "get_memory_coordinator",
    "get_observability_env",
    "get_optional_database",
    "get_optional_harness_registry",
    "get_optional_host_bridge",
    "get_optional_port_scanner",
    "get_optional_realtime_hub",
    "get_permission_engine",
    "get_port_scanner",
    "get_pr_service",
    "get_pty_manager",
    "get_realtime_hub",
    "get_run_scheduler",
    "get_run_trace_resolver",
    "get_runtime",
    "get_score_audit_sink",
    "get_score_audit_store",
    "get_search_service",
    "get_secret_redactor",
    "get_session_manager",
    "get_settings",
    "get_settings_service",
    "get_skill_probe_service",
    "get_stream_tickets",
    "get_swarm_service",
    "get_tracing_config",
    "get_tracing_export_health",
    "get_usage_service",
    "get_work_item_service",
    "get_workflow_engine",
    "require_auth",
    "require_not_draining",
    "require_stream_auth",
    "require_write_not_draining",
]
