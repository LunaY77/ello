# pyright: strict
"""API 层消费的只读运行时协议（解耦 `ello.api` 与顶层组合根 `ello.assembly`，防止反向依赖）。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable, Mapping
from typing import Protocol

from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.core.settings import Settings
from ello.core.tickets import StreamTicketStore
from ello.observability.audit import RunScoreAuditStore
from ello.schemas.observability import RunScoreAuditEvent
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
from ello.services.realtime.redaction import SecretRedactor
from ello.services.realtime.ws import TokenVerifier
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
from ello.tracing.health import TracingExportHealth
from ello.tracing.scores import LangfuseScoresClient

type RunTraceResolver = Callable[[str], str | None] | Callable[[str], Awaitable[str | None]]
type ScoreAuditSink = Callable[[RunScoreAuditEvent], None] | Callable[[RunScoreAuditEvent], Awaitable[None]]


class RuntimeResourcesProtocol(Protocol):
    """API 层可见的基础设施资源容器协议。"""

    @property
    def database(self) -> Database: ...
    @property
    def redactor(self) -> SecretRedactor: ...
    @property
    def stream_tickets(self) -> StreamTicketStore: ...
    @property
    def realtime_hub(self) -> RealtimeHub: ...
    @property
    def tracing_export_health(self) -> TracingExportHealth: ...
    @property
    def langfuse_scores_client(self) -> LangfuseScoresClient | None: ...
    @property
    def score_audit_store(self) -> RunScoreAuditStore: ...
    @property
    def idempotency_repo(self) -> IdempotencyKeyRepository: ...


class RuntimeRegistriesProtocol(Protocol):
    """API 层可见的注册表容器协议。"""

    @property
    def permission_engine(self) -> PermissionEngine: ...
    @property
    def harness_registry(self) -> HarnessRegistry: ...
    @property
    def skill_probe_service(self) -> SkillProbeService: ...
    @property
    def host_bridge(self) -> HostBridge: ...


class RuntimeModulesProtocol(Protocol):
    """API 层可见的领域模块容器协议。"""

    @property
    def bot_registry(self) -> BotRegistry: ...
    @property
    def bot_folder_service(self) -> BotFolderService: ...
    @property
    def memory_coordinator(self) -> MemoryCoordinator: ...
    @property
    def session_manager(self) -> SessionManager: ...
    @property
    def scheduler(self) -> RunScheduler: ...
    @property
    def inbox_service(self) -> InboxService: ...
    @property
    def directory_browser(self) -> DirectoryBrowser: ...
    @property
    def git_service(self) -> GitService: ...
    @property
    def pr_service(self) -> PrService: ...
    @property
    def file_service(self) -> FileService: ...
    @property
    def search_service(self) -> SearchService: ...
    @property
    def code_comment_service(self) -> CodeCommentService: ...
    @property
    def pty_manager(self) -> PtyManager: ...
    @property
    def port_scanner(self) -> PortScanner: ...
    @property
    def connector_manager(self) -> ConnectorManager: ...
    @property
    def workflow_engine(self) -> WorkflowEngine: ...
    @property
    def browser_service(self) -> BrowserService: ...
    @property
    def swarm_service(self) -> SwarmService: ...
    @property
    def mailbox_service(self) -> MailboxService: ...
    @property
    def usage_service(self) -> UsageService: ...
    @property
    def settings_service(self) -> AppSettingsService: ...
    @property
    def work_item_service(self) -> WorkItemService: ...
    @property
    def bootstrap_service(self) -> BootstrapService: ...
    @property
    def workbench_stage_service(self) -> WorkbenchStageService: ...
    @property
    def github_service(self) -> GitHubService: ...
    @property
    def device_auth_service(self) -> DeviceAuthService: ...


class RuntimeProtocol(Protocol):
    """挂载在 ``app.state.runtime`` 上的唯一运行时契约。"""

    @property
    def settings(self) -> Settings: ...
    @property
    def lifespan(self) -> LifespanCoordinator: ...
    @property
    def resources(self) -> RuntimeResourcesProtocol: ...
    @property
    def registries(self) -> RuntimeRegistriesProtocol: ...
    @property
    def modules(self) -> RuntimeModulesProtocol: ...
    @property
    def api_token_bytes(self) -> bytes: ...
    @property
    def ws_token_verifier(self) -> TokenVerifier | None: ...
    @property
    def ws_enable_heartbeat(self) -> bool: ...
    @property
    def environ(self) -> Mapping[str, str]: ...
    @property
    def score_audit_sink(self) -> ScoreAuditSink | None: ...
    async def resolve_run_trace_id(self, run_id: str) -> str | None: ...


__all__ = [
    "RunTraceResolver",
    "RuntimeModulesProtocol",
    "RuntimeProtocol",
    "RuntimeRegistriesProtocol",
    "RuntimeResourcesProtocol",
    "ScoreAuditSink",
]
