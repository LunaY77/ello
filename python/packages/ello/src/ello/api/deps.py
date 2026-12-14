# pyright: strict
"""集中式 FastAPI 依赖图：经单一泛型提取器 ``from_runtime`` 从 ``app.state.runtime`` 派生全部依赖。"""

from __future__ import annotations

from collections.abc import Callable
from typing import Annotated

from fastapi import Depends, Request

from ello.api.auth import (
    AnyAuthDep,
    AuthDep,
    AuthPrincipalDep,
    NodeAuthDep,
    NotDrainingDep,
    OptionalAuthPrincipalDep,
    StreamAuthDep,
    WriteNotDrainingDep,
    bearer_scheme,
    get_auth_principal,
    get_lifespan,
    get_optional_auth_principal,
    get_real_client_ip,
    get_runtime,
    get_runtime_or_none,
    require_any_auth,
    require_auth,
    require_node_auth,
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
    from_runtime_optional,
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
from ello.api.runtime_protocol import RuntimeProtocol
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.core.settings import Settings
from ello.core.tickets import (
    DEFAULT_MAX_STREAM_TICKETS,
    DEFAULT_STREAM_TICKET_TTL_SEC,
    StreamTicketStore,
)
from ello.services.auth import DeviceAuthService
from ello.services.bootstrap import BootstrapService
from ello.services.bot_folders import BotFolderService
from ello.services.bots import BotRegistry
from ello.services.browser import BrowserService
from ello.services.connectors import ConnectorManager
from ello.services.github import GitHubService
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
from ello.services.workbench import WorkbenchStageService
from ello.services.workflows import WorkflowEngine
from ello.services.workspace.comments import CodeCommentService
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.files import FileService
from ello.services.workspace.git import GitService
from ello.services.workspace.ports import PortScanner
from ello.services.workspace.pr import PrService
from ello.services.workspace.pty import PtyManager
from ello.services.workspace.search import SearchService


def from_runtime[T](selector: Callable[[RuntimeProtocol], T]) -> Callable[[Request], T]:
    """生成 FastAPI 依赖提取器：严格从 ``app.state.runtime`` 读取，缺失时直接抛出 ``RuntimeError``。"""

    def _extract(request: Request) -> T:
        return selector(get_runtime(request))

    return _extract


get_settings = from_runtime(lambda rt: rt.settings)
get_database = from_runtime(lambda rt: rt.resources.database)
get_lifespan_coordinator = from_runtime(lambda rt: rt.lifespan)
get_realtime_hub = from_runtime(lambda rt: rt.resources.realtime_hub)
get_stream_tickets = from_runtime(lambda rt: rt.resources.stream_tickets)
get_idempotency_repo = from_runtime(lambda rt: rt.resources.idempotency_repo)
get_permission_engine = from_runtime(lambda rt: rt.registries.permission_engine)
get_harness_registry = from_runtime(lambda rt: rt.registries.harness_registry)
get_skill_probe_service = from_runtime(lambda rt: rt.registries.skill_probe_service)
get_host_bridge = from_runtime(lambda rt: rt.registries.host_bridge)
get_bot_registry = from_runtime(lambda rt: rt.modules.bot_registry)
get_bot_folder_service = from_runtime(lambda rt: rt.modules.bot_folder_service)
get_memory_coordinator = from_runtime(lambda rt: rt.modules.memory_coordinator)
get_session_manager = from_runtime(lambda rt: rt.modules.session_manager)
get_run_scheduler = from_runtime(lambda rt: rt.modules.scheduler)
get_inbox_service = from_runtime(lambda rt: rt.modules.inbox_service)
get_directory_browser = from_runtime(lambda rt: rt.modules.directory_browser)
get_git_service = from_runtime(lambda rt: rt.modules.git_service)
get_pr_service = from_runtime(lambda rt: rt.modules.pr_service)
get_file_service = from_runtime(lambda rt: rt.modules.file_service)
get_search_service = from_runtime(lambda rt: rt.modules.search_service)
get_code_comment_service = from_runtime(lambda rt: rt.modules.code_comment_service)
get_pty_manager = from_runtime(lambda rt: rt.modules.pty_manager)
get_port_scanner = from_runtime(lambda rt: rt.modules.port_scanner)
get_connector_manager = from_runtime(lambda rt: rt.modules.connector_manager)
get_workflow_engine = from_runtime(lambda rt: rt.modules.workflow_engine)
get_browser_service = from_runtime(lambda rt: rt.modules.browser_service)
get_swarm_service = from_runtime(lambda rt: rt.modules.swarm_service)
get_mailbox_service = from_runtime(lambda rt: rt.modules.mailbox_service)
get_usage_service = from_runtime(lambda rt: rt.modules.usage_service)
get_settings_service = from_runtime(lambda rt: rt.modules.settings_service)
get_work_item_service = from_runtime(lambda rt: rt.modules.work_item_service)
get_bootstrap_service = from_runtime(lambda rt: rt.modules.bootstrap_service)
get_workbench_stage_service = from_runtime(lambda rt: rt.modules.workbench_stage_service)
get_github_service = from_runtime(lambda rt: rt.modules.github_service)
get_device_auth_service = from_runtime(lambda rt: rt.modules.device_auth_service)

RuntimeDep = Annotated[RuntimeProtocol, Depends(get_runtime)]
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
BotFolderServiceDep = Annotated[BotFolderService, Depends(get_bot_folder_service)]
WorkbenchStageServiceDep = Annotated[WorkbenchStageService, Depends(get_workbench_stage_service)]
GitHubServiceDep = Annotated[GitHubService, Depends(get_github_service)]
DeviceAuthServiceDep = Annotated[DeviceAuthService, Depends(get_device_auth_service)]

__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "AnyAuthDep",
    "AuthDep",
    "AuthPrincipalDep",
    "BootstrapServiceDep",
    "BotFolderServiceDep",
    "BotRegistryDep",
    "BrowserServiceDep",
    "CodeCommentServiceDep",
    "ConnectorManagerDep",
    "DatabaseDep",
    "DeviceAuthServiceDep",
    "DirectoryBrowserDep",
    "FileServiceDep",
    "GitHubServiceDep",
    "GitServiceDep",
    "HarnessRegistryDep",
    "HostBridgeDep",
    "IdempotencyRepoDep",
    "InboxServiceDep",
    "LangfuseScoresClientDep",
    "LifespanDep",
    "MailboxServiceDep",
    "MemoryCoordinatorDep",
    "NodeAuthDep",
    "NotDrainingDep",
    "ObservabilityEnvDep",
    "OptionalAuthPrincipalDep",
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
    "RuntimeProtocol",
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
    "WorkbenchStageServiceDep",
    "WorkflowEngineDep",
    "WriteNotDrainingDep",
    "bearer_scheme",
    "from_runtime",
    "from_runtime_optional",
    "get_auth_principal",
    "get_bootstrap_service",
    "get_bot_folder_service",
    "get_bot_registry",
    "get_browser_service",
    "get_code_comment_service",
    "get_connector_manager",
    "get_database",
    "get_device_auth_service",
    "get_directory_browser",
    "get_file_service",
    "get_git_service",
    "get_github_service",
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
    "get_optional_auth_principal",
    "get_optional_database",
    "get_optional_harness_registry",
    "get_optional_host_bridge",
    "get_optional_port_scanner",
    "get_optional_realtime_hub",
    "get_permission_engine",
    "get_port_scanner",
    "get_pr_service",
    "get_pty_manager",
    "get_real_client_ip",
    "get_realtime_hub",
    "get_run_scheduler",
    "get_run_trace_resolver",
    "get_runtime",
    "get_runtime_or_none",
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
    "require_any_auth",
    "require_auth",
    "require_node_auth",
    "require_not_draining",
    "require_stream_auth",
    "require_write_not_draining",
]
