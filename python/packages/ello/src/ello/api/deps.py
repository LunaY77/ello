# pyright: strict
"""集中式 FastAPI 依赖图：从 ``AppRuntime`` 派生全部资源、服务依赖与请求鉴权门禁。"""

from __future__ import annotations

import hmac
from typing import Annotated, Any

from fastapi import Depends, Query, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from ello.api.errors import Fault
from ello.core.database import Database
from ello.core.errors import ServerDrainingError, ServiceUnavailableError
from ello.core.lifespan import LifespanCoordinator
from ello.core.runtime import (
    DEFAULT_MAX_STREAM_TICKETS,
    DEFAULT_STREAM_TICKET_TTL_SEC,
    AppRuntime,
    StreamTicketStore,
)
from ello.core.settings import Settings
from ello.services.bots import BotRegistry
from ello.services.browser import BrowserService
from ello.services.connectors import ConnectorManager
from ello.services.harness import HarnessRegistry, SkillProbeService
from ello.services.host_bridge import HostBridge
from ello.services.inbox import InboxService
from ello.services.memory import MemoryCoordinator
from ello.services.permissions import PermissionEngine
from ello.services.realtime import RealtimeHub
from ello.services.runs import RunScheduler
from ello.services.sessions import SessionManager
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

bearer_scheme = HTTPBearer(auto_error=False)


def get_runtime(request: Request) -> AppRuntime:
    """取得挂载在应用状态上的 ``AppRuntime`` 组合根。"""
    runtime = getattr(request.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime
    control_plane = getattr(request.app.state, "control_plane", None)
    if isinstance(control_plane, AppRuntime):
        return control_plane
    raise ServiceUnavailableError("AppRuntime is not configured on app.state.")


def get_settings(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> Settings:
    """取得 Runtime 启动时加载的已校验应用配置。"""
    return runtime.settings


def get_database(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> Database:
    """取得 Runtime 独占托管的异步 SQLite WAL 数据库引擎。"""
    return runtime.resources.database


def get_lifespan_coordinator(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> LifespanCoordinator:
    """取得 Runtime 持有的有序停机协调器。"""
    return runtime.lifespan


def get_realtime_hub(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> RealtimeHub:
    """取得全局与会话实时事件总线中心。"""
    return runtime.resources.realtime_hub


def get_stream_tickets(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> StreamTicketStore:
    """取得一次性 SSE/WebSocket 鉴权短票据存储。"""
    return runtime.resources.stream_tickets


def get_bot_registry(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> BotRegistry:
    """取得 Bot 注册与生命周期服务。"""
    return runtime.modules.bot_registry


def get_memory_coordinator(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> MemoryCoordinator:
    """取得记忆与人格协调服务。"""
    return runtime.modules.memory_coordinator


def get_session_manager(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> SessionManager:
    """取得会话编排与回退管理服务。"""
    return runtime.modules.session_manager


def get_run_scheduler(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> RunScheduler:
    """取得会话运行并发调度器。"""
    return runtime.modules.scheduler


def get_inbox_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> InboxService:
    """取得统一收件箱与审批服务。"""
    return runtime.modules.inbox_service


def get_permission_engine(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> PermissionEngine:
    """取得工具权限评估引擎。"""
    return runtime.registries.permission_engine


def get_harness_registry(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> HarnessRegistry:
    """取得执行 Harness 注册表。"""
    return runtime.registries.harness_registry


def get_skill_probe_service(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> SkillProbeService:
    """取得技能发现与探测服务。"""
    return runtime.registries.skill_probe_service


def get_directory_browser(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> DirectoryBrowser:
    """取得安全目录浏览服务。"""
    return runtime.modules.directory_browser


def get_git_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> GitService:
    """取得 Git 仓库与工作树服务。"""
    return runtime.modules.git_service


def get_pr_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> PrService:
    """取得 Pull Request 辅助服务。"""
    return runtime.modules.pr_service


def get_file_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> FileService:
    """取得工作区文件读写服务。"""
    return runtime.modules.file_service


def get_search_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> SearchService:
    """取得工作区代码搜索服务。"""
    return runtime.modules.search_service


def get_code_comment_service(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> CodeCommentService:
    """取得代码评审批注服务。"""
    return runtime.modules.code_comment_service


def get_pty_manager(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> PtyManager:
    """取得交互式终端 PTY 管理器。"""
    return runtime.modules.pty_manager


def get_port_scanner(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> PortScanner:
    """取得终端端口扫描服务。"""
    return runtime.modules.port_scanner


def get_connector_manager(
    runtime: Annotated[AppRuntime, Depends(get_runtime)],
) -> ConnectorManager:
    """取得外部连接器管理器。"""
    return runtime.modules.connector_manager


def get_workflow_engine(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> WorkflowEngine:
    """取得工作流调度与执行引擎。"""
    return runtime.modules.workflow_engine


def get_host_bridge(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> HostBridge:
    """取得桌面宿主执行桥接器。"""
    return runtime.registries.host_bridge


def get_browser_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> BrowserService:
    """取得受控浏览器会话与操作服务。"""
    return runtime.modules.browser_service


def get_swarm_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> SwarmService:
    """取得原生 Swarm 任务编排服务。"""
    return runtime.modules.swarm_service


def get_mailbox_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> MailboxService:
    """取得持久化 Bot 邮箱服务。"""
    return runtime.modules.mailbox_service


def get_usage_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> UsageService:
    """取得用量统计与并发配额视图服务。"""
    return runtime.modules.usage_service


def get_settings_service(runtime: Annotated[AppRuntime, Depends(get_runtime)]) -> Any:
    """取得持久化应用配置读写服务。"""
    return runtime.modules.settings_service


def get_v2_db(request: Request) -> Database:
    """直接从应用状态解析数据库实例（供尚未完成路由瘦身的处理器使用）。"""
    runtime = getattr(request.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime.resources.database
    db = getattr(request.app.state, "v2_db", None)
    if isinstance(db, Database):
        return db
    raise ServiceUnavailableError("Database is not configured on app.state.")


def get_lifespan(request: Request) -> LifespanCoordinator | None:
    """从应用状态获取可选的 ``LifespanCoordinator``。"""
    runtime = getattr(request.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime.lifespan
    lifespan = getattr(request.app.state, "lifespan", None)
    return lifespan if isinstance(lifespan, LifespanCoordinator) else None


def _expected_token_bytes(request: Request) -> bytes:
    raw = getattr(request.app.state, "token", None)
    if isinstance(raw, (bytes, bytearray)):
        return bytes(raw)
    if isinstance(raw, str):
        return raw.encode("utf-8")
    return b""


def _assert_not_draining_for_write(request: Request) -> None:
    if request.method in ("GET", "HEAD", "OPTIONS"):
        return
    lifespan = get_lifespan(request)
    if lifespan is not None and lifespan.is_draining:
        raise ServerDrainingError()
    if bool(getattr(request.app.state, "draining", False)):
        raise ServerDrainingError()


def _verify_bearer(request: Request, credentials: HTTPAuthorizationCredentials | None) -> bool:
    expected = _expected_token_bytes(request)
    if not expected or credentials is None or credentials.scheme.lower() != "bearer":
        return False
    return hmac.compare_digest(credentials.credentials.encode("utf-8"), expected)


def require_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> None:
    """校验 fail-closed Bearer Token 与停机写排水门禁。"""
    if request.method == "OPTIONS":
        return
    if not _verify_bearer(request, credentials):
        raw_auth = request.headers.get("authorization", "")
        raise Fault(401, "UNAUTHORIZED" if raw_auth else "MISSING_AUTH", "Unauthorized")
    _assert_not_draining_for_write(request)


def require_stream_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
    ticket: Annotated[str | None, Query()] = None,
) -> None:
    """校验流式 SSE 入口：支持 Bearer Header 或经 ``/v1/auth/stream-ticket`` 签发的一次性短票据。"""
    if request.method == "OPTIONS":
        return
    if _verify_bearer(request, credentials):
        return
    runtime = getattr(request.app.state, "runtime", None)
    store = (
        runtime.resources.stream_tickets
        if isinstance(runtime, AppRuntime)
        else getattr(request.app.state, "stream_tickets", None)
    )
    if ticket and isinstance(store, StreamTicketStore) and store.consume(ticket):
        return
    raise Fault(401, "UNAUTHORIZED", "Unauthorized")


RuntimeDep = Annotated[AppRuntime, Depends(get_runtime)]
SettingsDep = Annotated[Settings, Depends(get_settings)]
DatabaseDep = Annotated[Database, Depends(get_database)]
LifespanDep = Annotated[LifespanCoordinator, Depends(get_lifespan_coordinator)]
RealtimeHubDep = Annotated[RealtimeHub, Depends(get_realtime_hub)]
StreamTicketsDep = Annotated[StreamTicketStore, Depends(get_stream_tickets)]
BotRegistryDep = Annotated[BotRegistry, Depends(get_bot_registry)]
MemoryCoordinatorDep = Annotated[MemoryCoordinator, Depends(get_memory_coordinator)]
SessionManagerDep = Annotated[SessionManager, Depends(get_session_manager)]
RunSchedulerDep = Annotated[RunScheduler, Depends(get_run_scheduler)]
InboxServiceDep = Annotated[InboxService, Depends(get_inbox_service)]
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
SettingsServiceDep = Annotated[Any, Depends(get_settings_service)]
AuthDep = Annotated[None, Depends(require_auth)]
StreamAuthDep = Annotated[None, Depends(require_stream_auth)]


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "AuthDep",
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
    "InboxServiceDep",
    "LifespanDep",
    "MailboxServiceDep",
    "MemoryCoordinatorDep",
    "PermissionEngineDep",
    "PortScannerDep",
    "PrServiceDep",
    "PtyManagerDep",
    "RealtimeHubDep",
    "RunSchedulerDep",
    "RuntimeDep",
    "SearchServiceDep",
    "SessionManagerDep",
    "SettingsDep",
    "SettingsServiceDep",
    "SkillProbeServiceDep",
    "StreamAuthDep",
    "StreamTicketStore",
    "StreamTicketsDep",
    "SwarmServiceDep",
    "UsageServiceDep",
    "WorkflowEngineDep",
    "bearer_scheme",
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
    "get_inbox_service",
    "get_lifespan",
    "get_lifespan_coordinator",
    "get_mailbox_service",
    "get_memory_coordinator",
    "get_permission_engine",
    "get_port_scanner",
    "get_pr_service",
    "get_pty_manager",
    "get_realtime_hub",
    "get_run_scheduler",
    "get_runtime",
    "get_search_service",
    "get_session_manager",
    "get_settings",
    "get_settings_service",
    "get_skill_probe_service",
    "get_stream_tickets",
    "get_swarm_service",
    "get_usage_service",
    "get_v2_db",
    "get_workflow_engine",
    "require_auth",
    "require_stream_auth",
]
