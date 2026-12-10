# pyright: strict
"""进程级组合根（AppRuntime）：集中托管资源、注册表、领域模块与有序启停生命周期。"""

from __future__ import annotations

import asyncio
import os
import secrets
import threading
import time
from collections import OrderedDict
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from enum import StrEnum
from pathlib import Path
from typing import TYPE_CHECKING, cast

from pydantic import JsonValue

from ello.assembly.paths import Paths
from ello.core.database import ChangeEvent, Database, utc
from ello.core.lifespan import (
    DEFAULT_SHUTDOWN_GRACE_SEC,
    SUBSYSTEM_ORDER_CONNECTORS,
    SUBSYSTEM_ORDER_FS_WATCHER,
    SUBSYSTEM_ORDER_HEADLESS_BROWSER,
    SUBSYSTEM_ORDER_HOST_BRIDGE,
    SUBSYSTEM_ORDER_MODEL_POOL,
    SUBSYSTEM_ORDER_TRACING,
    LifespanCoordinator,
    ShutdownReport,
)
from ello.core.logging import configure_logging, enable_library_logging, log
from ello.core.settings import ElloConfig, Settings
from ello.observability import install_loguru_trace_patcher
from ello.services.bootstrap import BootstrapService
from ello.services.bot_groups import BotGroupService, SchedulerBotGroupReplyExecutor
from ello.services.bots import BotRegistry
from ello.services.browser import AgentBrowserDriver, BrowserService, HeadlessBrowserPool
from ello.services.connectors import (
    AdapterRegistry,
    ChannelRouter,
    ConnectorManager,
    ConnectorOutbox,
)
from ello.services.connectors.adapters import register_builtin_adapters
from ello.services.harness import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    CredentialFilter,
    HarnessRegistry,
    NativeHarness,
    SkillProbeService,
)
from ello.services.host_bridge import ExecutionHostRouter, HostBridge
from ello.services.inbox import InboxService
from ello.services.items import WorkItemService
from ello.services.memory import MemoryCoordinator, MemoryHotReloader, MemoryLayout
from ello.services.permissions import PermissionEngine
from ello.services.realtime import ChangeEventRepository, RealtimeHub, RealtimeHubConfig
from ello.services.realtime.global_bus import DeltaOp
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.services.realtime.ws import TokenVerifier, verify_ws_token
from ello.services.runs import (
    HarnessConcurrencyPolicy,
    RunRepository,
    RunScheduler,
    SessionJournal,
    StartupRecoveryReport,
)
from ello.services.sessions import IdempotencyKeyRepository, SessionManager
from ello.services.swarm import MailboxService, SwarmService
from ello.services.usage import UsageService
from ello.services.workflows import OutboxDeliveryAdapter, SchedulerWorkflowExecutor, WorkflowEngine
from ello.services.workspace.comments import CodeCommentService
from ello.services.workspace.dirs import DirectoryBrowser
from ello.services.workspace.files import FileService
from ello.services.workspace.git import GitService
from ello.services.workspace.ports import PortScanner
from ello.services.workspace.pr import PrService
from ello.services.workspace.pty import PtyManager
from ello.services.workspace.repository import WorktreeRepository
from ello.services.workspace.search import SearchService
from ello.services.workspace.watcher import FsWatcher
from ello.tracing import build_tracing
from ello.tracing.health import TracingExportHealth, get_process_export_health
from ello.tracing.scores import LangfuseScoresClient
from ello_agent.environment import link_bundled_tools
from ello_agent.models import CatalogResolver, ModelClientPool, ModelResolver
from ello_agent.session import DagJsonlSessionStore

if TYPE_CHECKING:
    from fastapi import FastAPI

    from ello.api.internal import (
        InternalBridgeDependencies,
        LocalInternalBridgeServer,
        RunTokenRegistry,
    )
    from ello.assembly.bridges import (
        GitServiceCheckpointAdapter,
        HarnessRegistryRunner,
        SchedulerSlotAdapter,
    )
    from ello.observability.audit import RunScoreAuditStore
    from ello.services.settings import AppSettingsService
    from ello.tracing.pipeline import Tracing

DEFAULT_STREAM_TICKET_TTL_SEC = 30.0
DEFAULT_MAX_STREAM_TICKETS = 1024

_DB_TRACKED_GLOBAL_ENTITIES: frozenset[str] = frozenset(
    {
        "bot",
        "bot_group",
        "bot_group_message",
        "bot_message",
        "browser",
        "code_comment",
        "connector",
        "design",
        "inbox",
        "memory_tidy",
        "outbox",
        "project",
        "run",
        "run_queue",
        "session",
        "settings",
        "swarm_dispatch",
        "swarm_task",
        "work_item",
        "workflow",
        "workflow_run",
        "worktree",
    }
)


class RuntimeState(StrEnum):
    """应用组合根生命周期状态。"""

    CREATED = "created"
    STARTING = "starting"
    READY = "ready"
    FAILED = "failed"
    STOPPING = "stopping"
    STOPPED = "stopped"


class StreamTicketStore:
    """线程安全、有界容量的 30 秒一次性 SSE/WebSocket 鉴权票据存储。"""

    def __init__(
        self,
        *,
        ttl_sec: float = DEFAULT_STREAM_TICKET_TTL_SEC,
        max_tickets: int = DEFAULT_MAX_STREAM_TICKETS,
        monotonic: Callable[[], float] = time.monotonic,
        clock: Callable[[], datetime] = lambda: datetime.now(UTC),
    ) -> None:
        if ttl_sec <= 0:
            raise ValueError("ttl_sec must be > 0")
        if max_tickets < 1:
            raise ValueError("max_tickets must be >= 1")
        self._ttl_sec = float(ttl_sec)
        self._max_tickets = max_tickets
        self._monotonic = monotonic
        self._clock = clock
        self._lock = threading.Lock()
        self._tickets: OrderedDict[str, float] = OrderedDict()

    @property
    def ttl_sec(self) -> float:
        """票据有效期（秒）。"""
        return self._ttl_sec

    def _evict_expired_locked(self, now_mono: float) -> None:
        expired = [tok for tok, exp in self._tickets.items() if exp <= now_mono]
        for tok in expired:
            self._tickets.pop(tok, None)

    def issue(self) -> tuple[str, str]:
        """签发一条一次性短票据并返回 ``(ticket, expires_at_utc_iso)``。"""
        now_mono = self._monotonic()
        expires_at = utc(self._clock() + timedelta(seconds=self._ttl_sec))
        ticket = f"stk_{secrets.token_urlsafe(32)}"
        with self._lock:
            self._evict_expired_locked(now_mono)
            while len(self._tickets) >= self._max_tickets:
                self._tickets.popitem(last=False)
            self._tickets[ticket] = now_mono + self._ttl_sec
        return ticket, expires_at

    def consume(self, ticket: str) -> bool:
        """原子校验并销毁一次性票据；有效返回 True，过期或不存在返回 False。"""
        if not ticket:
            return False
        now_mono = self._monotonic()
        with self._lock:
            self._evict_expired_locked(now_mono)
            exp = self._tickets.pop(ticket, None)
            return exp is not None and exp > now_mono

    def clear(self) -> None:
        """清空所有未消费票据。"""
        with self._lock:
            self._tickets.clear()


@dataclass(slots=True, frozen=True)
class RuntimeResources:
    """由 AppRuntime 独占并按有序停机策略回收的进程级长生命周期资源。"""

    database: Database
    redactor: SecretRedactor
    credential_filter: CredentialFilter
    stream_tickets: StreamTicketStore
    realtime_hub: RealtimeHub
    tracing: Tracing | None
    tracing_export_health: TracingExportHealth
    langfuse_scores_client: LangfuseScoresClient | None
    score_audit_store: RunScoreAuditStore
    model_resolver: ModelResolver
    model_client_pool: ModelClientPool
    session_store: DagJsonlSessionStore
    session_journal: SessionJournal
    idempotency_repo: IdempotencyKeyRepository
    run_repo: RunRepository
    headless_browser_pool: HeadlessBrowserPool
    internal_bridge_app: FastAPI
    internal_bridge: LocalInternalBridgeServer


@dataclass(slots=True, frozen=True)
class RuntimeRegistries:
    """进程内共享且显式装配的注册表与端口适配器集合。"""

    token_registry: RunTokenRegistry
    harness_registry: HarnessRegistry
    skill_probe_service: SkillProbeService
    adapter_registry: AdapterRegistry
    permission_engine: PermissionEngine
    harness_runner: HarnessRegistryRunner
    git_checkpoint_adapter: GitServiceCheckpointAdapter
    host_bridge: HostBridge
    host_router: ExecutionHostRouter
    browser_driver: AgentBrowserDriver
    internal_bridge_deps: InternalBridgeDependencies


@dataclass(slots=True, frozen=True)
class RuntimeModules:
    """具有应用级状态或后台协调循环的领域业务模块集合。"""

    memory_layout: MemoryLayout
    memory_hot_reloader: MemoryHotReloader
    memory_coordinator: MemoryCoordinator
    bot_registry: BotRegistry
    bot_group_service: BotGroupService
    inbox_service: InboxService
    directory_browser: DirectoryBrowser
    fs_watcher: FsWatcher
    pty_manager: PtyManager
    git_service: GitService
    pr_service: PrService
    file_service: FileService
    search_service: SearchService
    code_comment_service: CodeCommentService
    port_scanner: PortScanner
    scheduler: RunScheduler
    session_manager: SessionManager
    swarm_service: SwarmService
    mailbox_service: MailboxService
    connector_manager: ConnectorManager
    outbox_service: ConnectorOutbox
    channel_router: ChannelRouter
    workflow_engine: WorkflowEngine
    browser_service: BrowserService
    usage_service: UsageService
    settings_service: AppSettingsService
    work_item_service: WorkItemService
    bootstrap_service: BootstrapService


def make_ws_token_verifier(expected_token: str | bytes, stream_tickets: StreamTicketStore) -> TokenVerifier:
    """构造常时 Bearer Token 与一次性短票据双通道 WebSocket 鉴权校验器。"""
    token_bytes = expected_token.encode("utf-8") if isinstance(expected_token, str) else expected_token

    def _verify(presented: str | None) -> bool:
        if not presented:
            return False
        if token_bytes and verify_ws_token(presented, token_bytes):
            return True
        return stream_tickets.consume(presented)

    return _verify


def _to_delta_op(action: str) -> DeltaOp:
    if action == "created":
        return "created"
    if action == "deleted":
        return "deleted"
    return "updated"


def _build_redactor(extra_secrets: Mapping[str, str] | None = None) -> SecretRedactor:
    values = [val for val in (extra_secrets or {}).values() if val]
    return SecretRedactor(registry=InMemorySecretRegistry(values))


def _resolve_grace_seconds(settings: Settings) -> float:
    configured = float(settings.recovery.shutdown_grace_seconds)
    return configured if configured > 0 else DEFAULT_SHUTDOWN_GRACE_SEC


class AppRuntime:
    """控制面唯一组合根，统一装配进程级资源、注册表、领域模块并协调 5 步有序停机。"""

    def __init__(
        self,
        paths: Paths,
        settings: Settings,
        *,
        resolver: ModelResolver | None = None,
        api_token: str | None = None,
        internal_bridge_host: str | None = "127.0.0.1",
        internal_bridge_port: int = 0,
        internal_bridge_uds_path: Path | None = None,
        realtime_config: RealtimeHubConfig | None = None,
        shutdown_grace_sec: float | None = None,
        allowed_browse_roots: Sequence[str | Path] | None = None,
        environ: Mapping[str, str] | None = None,
    ) -> None:
        install_loguru_trace_patcher()

        self.paths = paths
        self.settings = settings
        self.state = RuntimeState.CREATED
        self._environ = dict(os.environ if environ is None else environ)
        self._started = False
        self._start_lock = asyncio.Lock()
        self._internal_bridge_url: str | None = None
        self.recovery_report: StartupRecoveryReport | None = None

        grace = shutdown_grace_sec if shutdown_grace_sec is not None else _resolve_grace_seconds(settings)
        self.lifespan = LifespanCoordinator(shutdown_grace_sec=grace)
        from ello.assembly.bridges import SchedulerSlotAdapter

        self._slot_adapter: SchedulerSlotAdapter = SchedulerSlotAdapter()

        resources, registries, modules = self._assemble(
            resolver=resolver,
            api_token=api_token,
            internal_bridge_host=internal_bridge_host,
            internal_bridge_port=internal_bridge_port,
            internal_bridge_uds_path=internal_bridge_uds_path,
            realtime_config=realtime_config,
            allowed_browse_roots=allowed_browse_roots,
        )
        self.resources = resources
        self.registries = registries
        self.modules = modules

        self._register_lifespan_hooks()

    def _assemble(
        self,
        *,
        resolver: ModelResolver | None,
        api_token: str | None,
        internal_bridge_host: str | None,
        internal_bridge_port: int,
        internal_bridge_uds_path: Path | None,
        realtime_config: RealtimeHubConfig | None,
        allowed_browse_roots: Sequence[str | Path] | None,
    ) -> tuple[RuntimeResources, RuntimeRegistries, RuntimeModules]:
        from ello.api.internal import (
            InternalBridgeDependencies,
            LocalInternalBridgeServer,
            RunTokenRegistry,
            create_internal_bridge_app,
        )
        from ello.assembly.bridges import (
            GitServiceCheckpointAdapter,
            HarnessRegistryRunner,
            InboxServiceAskPort,
            MemoryCoordinatorInternalPort,
            SessionManagerConnectorGateway,
        )
        from ello.observability.audit import RunScoreAuditStore
        from ello.services.settings import AppSettingsService

        database = Database(self.paths.home)
        secret_values: dict[str, str] = {"api_token": api_token} if api_token else {}
        redactor = _build_redactor(secret_values)
        credential_filter = CredentialFilter(denied_values=frozenset(secret_values.values()))

        stream_tickets = StreamTicketStore()
        ws_verifier = make_ws_token_verifier(api_token, stream_tickets) if api_token else None
        realtime_hub = RealtimeHub(
            config=realtime_config,
            redactor=redactor,
            ws_token=api_token,
            ws_token_verifier=ws_verifier,
        )
        realtime_hub.global_bus.set_authoritative_only_entities(_DB_TRACKED_GLOBAL_ENTITIES)

        tracing = build_tracing(
            self.settings.tracing,
            traces_dir=self.paths.traces,
            environ=self._environ,
            redactor=redactor,
        )
        tracing_export_health = tracing.export_health if tracing is not None else get_process_export_health()
        langfuse_scores_client = (
            LangfuseScoresClient.from_settings(
                self.settings.tracing.langfuse,
                environ=self._environ,
                redactor=redactor,
            )
            if (self.settings.tracing.exporter == "langfuse" and self.settings.tracing.langfuse is not None)
            else None
        )
        score_audit_store = RunScoreAuditStore()

        model_resolver: ModelResolver = resolver or self.settings.models.resolver(self.paths.home)
        if self.settings.models.source == "config" and isinstance(model_resolver, CatalogResolver):
            model_resolver.resolve_sync("primary")
        model_client_pool = ModelClientPool()

        session_store = DagJsonlSessionStore(self.paths.sessions)
        session_journal = SessionJournal(database, session_store)
        idempotency_repo = IdempotencyKeyRepository(database)
        run_repo = RunRepository(database)

        memory_layout = MemoryLayout(self.paths.home)
        memory_hot_reloader = MemoryHotReloader(database, memory_layout, realtime=realtime_hub)
        memory_coordinator = MemoryCoordinator(
            database,
            self.paths.home,
            realtime=realtime_hub,
            hot_reloader=memory_hot_reloader,
        )
        bot_registry = BotRegistry(
            database,
            self.paths.home,
            realtime=realtime_hub,
            memory_coordinator=memory_coordinator,
            session_journal=session_journal,
        )
        permission_engine = PermissionEngine()
        inbox_service = InboxService(
            database,
            hub=realtime_hub,
            slot_release=self._slot_adapter,
            durable_resume=self._slot_adapter,
            trace_observer=self._slot_adapter,
        )

        token_registry = RunTokenRegistry()
        harness_registry = self._build_harness_registry(
            model_resolver=model_resolver,
            session_store=session_store,
            model_client_pool=model_client_pool,
            credential_filter=credential_filter,
            redactor=redactor,
            tracing=tracing,
            realtime_hub=realtime_hub,
        )
        skill_probe_service = SkillProbeService(
            personal_roots=(self.paths.home / "skills",),
            include_builtin=True,
        )

        directory_browser = DirectoryBrowser(allowed_browse_roots=allowed_browse_roots, hub=realtime_hub)
        worktree_repo = WorktreeRepository(database)
        fs_watcher = FsWatcher(realtime_hub=realtime_hub)
        pty_manager = PtyManager(
            worktree_repo=worktree_repo,
            realtime_hub=realtime_hub,
            lifespan=self.lifespan,
        )

        async def _on_worktree_sleep(worktree_id: str) -> None:
            await pty_manager.sleep_worktree(worktree_id)
            await fs_watcher.unwatch_worktree(worktree_id)

        git_service = GitService(
            database,
            browser=directory_browser,
            hub=realtime_hub,
            on_worktree_sleep=_on_worktree_sleep,
        )
        pr_service = PrService(git_service)
        file_service = FileService(database, worktree_repo=worktree_repo)
        search_service = SearchService(database, worktree_repo=worktree_repo)
        code_comment_service = CodeCommentService(database, realtime_hub=realtime_hub)
        port_scanner = PortScanner(pid_providers=(pty_manager,), worktree_repo=worktree_repo)

        git_checkpoint_adapter = GitServiceCheckpointAdapter(database, git_service)
        harness_runner = HarnessRegistryRunner(
            db=database,
            home=self.paths.home,
            harness_registry=harness_registry,
            token_registry=token_registry,
            permission_engine=permission_engine,
            inbox_service=inbox_service,
            memory_coordinator=memory_coordinator,
            bridge_url_provider=lambda: self._internal_bridge_url,
        )
        scheduler = RunScheduler(
            db=database,
            journal=session_journal,
            runner=harness_runner,
            realtime=realtime_hub,
            task_registry=self.lifespan.registry,
            policy=HarnessConcurrencyPolicy(),
            git_checkpoint=git_checkpoint_adapter,
            tracing=tracing,
        )
        self._slot_adapter.bind(scheduler)
        session_manager = SessionManager(
            db=database,
            journal=session_journal,
            scheduler=scheduler,
            runner=harness_runner,
            git_checkpoint=git_checkpoint_adapter,
            inbox_service=inbox_service,
        )

        swarm_service = SwarmService(db=database, scheduler=scheduler, realtime=realtime_hub)
        mailbox_service = MailboxService(db=database, scheduler=scheduler, realtime=realtime_hub)

        adapter_registry = AdapterRegistry()
        register_builtin_adapters(adapter_registry)
        connector_manager = ConnectorManager(
            database,
            adapter_registry,
            realtime=realtime_hub,
            lifespan=self.lifespan,
            redactor=redactor,
        )
        outbox_service = ConnectorOutbox(
            database,
            connector_manager,
            redactor=redactor,
            inbox=inbox_service,
            realtime=realtime_hub,
        )
        channel_router = ChannelRouter(
            database,
            session_gateway=SessionManagerConnectorGateway(session_manager),
            outbox=outbox_service,
            inbox=inbox_service,
        )
        connector_manager.set_inbound_sink(channel_router)

        workflow_engine = WorkflowEngine(
            db=database,
            executor=SchedulerWorkflowExecutor(db=database, scheduler=scheduler, journal=session_journal),
            realtime=realtime_hub,
            task_registry=self.lifespan.registry,
            lifespan=self.lifespan,
            inbox_service=inbox_service,
            delivery_port=OutboxDeliveryAdapter(database),
            redactor=redactor,
            tracing=tracing,
            default_workspace_root=self.paths.home,
        )

        host_bridge = HostBridge(ws_manager=realtime_hub.ws, hub=realtime_hub, lifespan=self.lifespan)
        host_router = ExecutionHostRouter(host_bridge)
        browser_driver = AgentBrowserDriver(redactor=redactor)
        headless_browser_pool = HeadlessBrowserPool(ello_home=self.paths.home, driver=browser_driver)
        browser_service = BrowserService(
            db=database,
            router=host_router,
            driver=browser_driver,
            headless_pool=headless_browser_pool,
            permission_engine=permission_engine,
            inbox_service=inbox_service,
            hub=realtime_hub,
            redactor=redactor,
            ledger_persist_path=self.paths.home / "browser" / "ledger.json",
        )

        usage_service = UsageService(
            database,
            policy_provider=lambda: scheduler.policy,
            concurrency_provider=scheduler.concurrency_snapshot,
        )
        settings_service = AppSettingsService(database)
        work_item_service = WorkItemService(database)
        bot_group_service = BotGroupService(
            database,
            executor=SchedulerBotGroupReplyExecutor(
                db=database,
                scheduler=scheduler,
                journal=session_journal,
            ),
            task_registry=self.lifespan.registry,
        )

        internal_bridge_deps = InternalBridgeDependencies(
            token_registry=token_registry,
            memory_port=MemoryCoordinatorInternalPort(memory_coordinator),
            ask_port=InboxServiceAskPort(inbox_service),
            slot_releaser=self._slot_adapter,
            browser_port=browser_service,
            swarm_port=swarm_service,
            mailbox_port=mailbox_service,
            work_item_service=work_item_service,
            redactor=redactor,
        )
        internal_bridge_app = create_internal_bridge_app(internal_bridge_deps)
        internal_bridge = LocalInternalBridgeServer(
            internal_bridge_app,
            host=None if internal_bridge_uds_path is not None else internal_bridge_host,
            port=internal_bridge_port,
            uds_path=internal_bridge_uds_path,
        )

        resources = RuntimeResources(
            database=database,
            redactor=redactor,
            credential_filter=credential_filter,
            stream_tickets=stream_tickets,
            realtime_hub=realtime_hub,
            tracing=tracing,
            tracing_export_health=tracing_export_health,
            langfuse_scores_client=langfuse_scores_client,
            score_audit_store=score_audit_store,
            model_resolver=model_resolver,
            model_client_pool=model_client_pool,
            session_store=session_store,
            session_journal=session_journal,
            idempotency_repo=idempotency_repo,
            run_repo=run_repo,
            headless_browser_pool=headless_browser_pool,
            internal_bridge_app=internal_bridge_app,
            internal_bridge=internal_bridge,
        )
        registries = RuntimeRegistries(
            token_registry=token_registry,
            harness_registry=harness_registry,
            skill_probe_service=skill_probe_service,
            adapter_registry=adapter_registry,
            permission_engine=permission_engine,
            harness_runner=harness_runner,
            git_checkpoint_adapter=git_checkpoint_adapter,
            host_bridge=host_bridge,
            host_router=host_router,
            browser_driver=browser_driver,
            internal_bridge_deps=internal_bridge_deps,
        )
        modules = RuntimeModules(
            memory_layout=memory_layout,
            memory_hot_reloader=memory_hot_reloader,
            memory_coordinator=memory_coordinator,
            bot_registry=bot_registry,
            bot_group_service=bot_group_service,
            inbox_service=inbox_service,
            directory_browser=directory_browser,
            fs_watcher=fs_watcher,
            pty_manager=pty_manager,
            git_service=git_service,
            pr_service=pr_service,
            file_service=file_service,
            search_service=search_service,
            code_comment_service=code_comment_service,
            port_scanner=port_scanner,
            scheduler=scheduler,
            session_manager=session_manager,
            swarm_service=swarm_service,
            mailbox_service=mailbox_service,
            connector_manager=connector_manager,
            outbox_service=outbox_service,
            channel_router=channel_router,
            workflow_engine=workflow_engine,
            browser_service=browser_service,
            usage_service=usage_service,
            settings_service=settings_service,
            work_item_service=work_item_service,
            bootstrap_service=BootstrapService(database, environ=self._environ),
        )
        return resources, registries, modules

    def _build_harness_registry(
        self,
        *,
        model_resolver: ModelResolver,
        session_store: DagJsonlSessionStore,
        model_client_pool: ModelClientPool,
        credential_filter: CredentialFilter,
        redactor: SecretRedactor,
        tracing: Tracing | None,
        realtime_hub: RealtimeHub,
    ) -> HarnessRegistry:
        native = NativeHarness(
            model_resolver=model_resolver,
            session_store=session_store,
            client_pool=model_client_pool,
            credential_filter=credential_filter,
            redactor=redactor,
            compaction_policy=self.settings.context,
            tracing=tracing,
        )
        claude = ClaudeHarness(
            binary=self.settings.harness.claude_code.bin,
            credential_filter=credential_filter,
            redactor=redactor,
            extra_env_pass=self.settings.harness.claude_code.env_pass,
            environ=self._environ,
            tracing=tracing,
        )
        codex = CodexHarness(
            credential_filter=credential_filter,
            redactor=redactor,
            tracing=tracing,
        )
        agy = AgyHarness(
            binary=self.settings.harness.antigravity.bin,
            credential_filter=credential_filter,
            redactor=redactor,
            extra_env_pass=self.settings.harness.antigravity.env_pass,
            tracing=tracing,
        )
        return HarnessRegistry((native, claude, codex, agy), realtime_hub=realtime_hub)

    def _register_lifespan_hooks(self) -> None:
        # Step 1: 停止新入站（Workflow 调度、Internal Bridge、挂起等待者与单 Run 令牌）
        self.lifespan.register_ingress_stopper("workflow_engine", self.modules.workflow_engine.stop)
        self.lifespan.register_ingress_stopper("internal_bridge", self._stop_internal_bridge)
        self.lifespan.register_ingress_stopper("inbox_waiters", self.modules.inbox_service.close)
        self.lifespan.register_ingress_stopper("mailbox_waiters", self.modules.mailbox_service.close)
        self.lifespan.register_ingress_stopper("run_tokens", self.registries.token_registry.clear)

        # Step 3: 持久化刷新与后台数据库通知队列排空
        self.lifespan.register_db_notify_drainer("db_bg_tasks", self.resources.database.drain_background_tasks)

        # Step 4: 按严格固定顺序关闭全部子系统（与启动依赖反向）
        self.lifespan.register_subsystem(
            "connectors",
            self.modules.connector_manager.close,
            order=SUBSYSTEM_ORDER_CONNECTORS,
        )
        self.lifespan.register_subsystem(
            "host_bridge",
            self.registries.host_bridge.close,
            order=SUBSYSTEM_ORDER_HOST_BRIDGE,
        )
        self.lifespan.register_subsystem(
            "realtime_hub",
            self.resources.realtime_hub.close,
            order=SUBSYSTEM_ORDER_HOST_BRIDGE + 1,
        )
        self.lifespan.register_subsystem(
            "fs_watcher",
            self.modules.fs_watcher.close,
            order=SUBSYSTEM_ORDER_FS_WATCHER,
        )
        self.lifespan.register_subsystem(
            "pty_manager",
            self.modules.pty_manager.close,
            order=SUBSYSTEM_ORDER_FS_WATCHER + 1,
        )
        self.lifespan.register_subsystem(
            "headless_browser_pool",
            self.resources.headless_browser_pool.close,
            order=SUBSYSTEM_ORDER_HEADLESS_BROWSER,
        )
        self.lifespan.register_subsystem(
            "harness_registry",
            self.registries.harness_registry.aclose,
            order=SUBSYSTEM_ORDER_MODEL_POOL,
        )
        self.lifespan.register_subsystem(
            "model_client_pool",
            self.resources.model_client_pool.aclose,
            order=SUBSYSTEM_ORDER_MODEL_POOL + 1,
        )
        self.lifespan.register_subsystem(
            "model_resolver",
            self._close_model_resolver,
            order=SUBSYSTEM_ORDER_MODEL_POOL + 2,
        )
        self.lifespan.register_subsystem(
            "langfuse_scores_client",
            self._close_scores_client,
            order=SUBSYSTEM_ORDER_TRACING,
        )
        self.lifespan.register_subsystem(
            "tracing",
            self._close_tracing,
            order=SUBSYSTEM_ORDER_TRACING + 1,
        )

        # Step 5: 最后关闭 SQLite 双连接池
        self.lifespan.register_database(self.resources.database.close, name="database")

    async def _stop_internal_bridge(self) -> None:
        await self.resources.internal_bridge.stop()
        self._internal_bridge_url = None

    async def _close_model_resolver(self) -> None:
        closer = getattr(self.resources.model_resolver, "aclose", None)
        if callable(closer):
            maybe = closer()
            if asyncio.iscoroutine(maybe):
                await maybe

    async def _close_scores_client(self) -> None:
        if self.resources.langfuse_scores_client is not None:
            await self.resources.langfuse_scores_client.aclose()

    async def _close_tracing(self) -> None:
        if self.resources.tracing is not None:
            await self.resources.tracing.aclose()

    def _publish_db_change_event(self, event: ChangeEvent) -> bool:
        if self.resources.realtime_hub.is_closed:
            return False
        scope_map = {str(k): str(v) for k, v in event.scope.items() if v is not None}
        payload_map: dict[str, JsonValue] = (
            dict(cast(Mapping[str, JsonValue], event.patch)) if event.patch is not None else {}
        )
        payload_map.setdefault("db_seq", event.seq)
        target_seq = event.seq if event.seq > self.resources.realtime_hub.global_bus.latest_seq else None
        delta_op = _to_delta_op(event.action)
        if event.entity == "bot_group":
            sse_event = f"bot_group.{delta_op}"
        elif event.entity == "bot_group_message":
            sse_event = f"bot_group.message.{delta_op}"
        else:
            sse_event = "entity.changed"
        try:
            self.resources.realtime_hub.publish_global(
                event.entity,
                event.entity_id,
                delta_op,
                revision=event.revision,
                payload=payload_map,
                event=sse_event,
                scope=scope_map or None,
                seq=target_seq,
                at=event.created_at,
                authoritative=True,
            )
        except RuntimeError:
            if self.resources.realtime_hub.is_closed:
                return False
            raise
        return True

    async def _forward_db_changes_to_realtime(self, queue: asyncio.Queue[ChangeEvent]) -> None:
        try:
            while True:
                event: ChangeEvent = await queue.get()
                if not self._publish_db_change_event(event):
                    break
        finally:
            self.resources.database.event_bus.close_subscription(queue)

    @property
    def config(self) -> Settings:
        """当前运行时生效的已校验应用配置。"""
        return self.settings

    @property
    def ready(self) -> bool:
        """报告运行时是否已完成启动恢复并处于就绪状态。"""
        return self.state == RuntimeState.READY

    @property
    def internal_bridge_url(self) -> str | None:
        """当前运行中的本机 Internal Agent Bridge 地址（未启动时为 None）。"""
        return self._internal_bridge_url

    @property
    def is_started(self) -> bool:
        """控制面是否已完成启动恢复。"""
        return self._started

    @property
    def db(self) -> Database:
        """进程级异步 SQLite WAL 数据库资源。"""
        return self.resources.database

    @property
    def realtime_hub(self) -> RealtimeHub:
        """全局与会话实时事件总线中心。"""
        return self.resources.realtime_hub

    @property
    def tracing(self) -> Tracing | None:
        """当前进程 Tracing 管线实例。"""
        return self.resources.tracing

    @property
    def tracing_export_health(self) -> TracingExportHealth:
        """进程 Trace 导出健康状态计数器。"""
        return self.resources.tracing_export_health

    @property
    def score_audit_store(self) -> RunScoreAuditStore:
        """本地评分审计事件缓冲区。"""
        return self.resources.score_audit_store

    @property
    def model_resolver(self) -> ModelResolver:
        """模型配置解析器。"""
        return self.resources.model_resolver

    @property
    def session_store(self) -> DagJsonlSessionStore:
        """DAG JSONL 会话落盘存储。"""
        return self.resources.session_store

    @property
    def session_journal(self) -> SessionJournal:
        """数据库与 JSONL 会话日志协同引擎。"""
        return self.resources.session_journal

    @property
    def run_repo(self) -> RunRepository:
        """运行记录持久化仓储。"""
        return self.resources.run_repo

    @property
    def internal_bridge_app(self) -> FastAPI:
        """本机 Internal Agent Bridge ASGI 应用。"""
        return self.resources.internal_bridge_app

    @property
    def token_registry(self) -> RunTokenRegistry:
        """单次运行短令牌注册表。"""
        return self.registries.token_registry

    @property
    def harness_registry(self) -> HarnessRegistry:
        """执行 Harness 注册表。"""
        return self.registries.harness_registry

    @property
    def permission_engine(self) -> PermissionEngine:
        """工具与命令权限评估引擎。"""
        return self.registries.permission_engine

    @property
    def memory_coordinator(self) -> MemoryCoordinator:
        """记忆与人格协调服务。"""
        return self.modules.memory_coordinator

    @property
    def bot_registry(self) -> BotRegistry:
        """Bot 注册与生命周期管理服务。"""
        return self.modules.bot_registry

    @property
    def inbox_service(self) -> InboxService:
        """统一收件箱与审批决议服务。"""
        return self.modules.inbox_service

    @property
    def git_service(self) -> GitService:
        """Git 仓库与工作树服务。"""
        return self.modules.git_service

    @property
    def scheduler(self) -> RunScheduler:
        """会话运行并发调度器。"""
        return self.modules.scheduler

    @property
    def session_manager(self) -> SessionManager:
        """会话编排、入站与回退管理服务。"""
        return self.modules.session_manager

    @property
    def mailbox_service(self) -> MailboxService:
        """持久化 Bot 邮箱服务。"""
        return self.modules.mailbox_service

    @property
    def usage_service(self) -> UsageService:
        """用量统计与并发配额视图服务。"""
        return self.modules.usage_service

    @property
    def settings_service(self) -> AppSettingsService:
        """持久化应用配置读写服务。"""
        return self.modules.settings_service

    async def resolve_run_trace_id(self, run_id: str) -> str | None:
        """按 ``run_id`` 从 ``runs`` 表反查关联的 32-hex ``trace_id``。"""
        row = await self.resources.run_repo.get(run_id)
        return row.trace_id if row is not None else None

    async def start(
        self,
        *,
        start_internal_bridge: bool = True,
        start_workflows: bool = True,
        start_connectors: bool = True,
    ) -> StartupRecoveryReport:
        """幂等初始化数据库、启动 Internal Bridge、执行崩溃恢复并激活后台协程。"""
        async with self._start_lock:
            if self._started and self.recovery_report is not None:
                return self.recovery_report
            if self.state not in {RuntimeState.CREATED, RuntimeState.FAILED}:
                raise RuntimeError(f"runtime cannot start from state {self.state}")

            self.state = RuntimeState.STARTING
            log.info("应用运行时开始启动", event_name="runtime_starting", home=str(self.paths.home))
            try:
                await self.resources.database.init()
                self.recovery_report = await self.modules.scheduler.recover_on_startup()

                # 以持久化 change_events 最新序号对齐 GlobalEventBus 基线，再同步预订阅变更队列
                latest_db_seq = await ChangeEventRepository(self.resources.database).latest_seq()
                self.resources.realtime_hub.global_bus.seed_seq(latest_db_seq)

                if start_internal_bridge and self._internal_bridge_url is None:
                    self._internal_bridge_url = await self.resources.internal_bridge.start()

                db_queue = self.resources.database.event_bus.open_subscription()
                self.lifespan.registry.spawn_background(
                    "db-change-bridge",
                    self._forward_db_changes_to_realtime(db_queue),
                )

                if start_workflows:
                    self.modules.workflow_engine.start()

                if start_connectors:
                    await self._start_enabled_connectors()

                self._started = True
                self.state = RuntimeState.READY
                log.info(
                    "应用运行时启动完成",
                    event_name="runtime_ready",
                    home=str(self.paths.home),
                    bridge=self._internal_bridge_url or "disabled",
                    interrupted_runs=len(self.recovery_report.interrupted_run_ids),
                )
            except BaseException as start_error:
                self.state = RuntimeState.FAILED
                log.exception(
                    "应用运行时启动失败",
                    event_name="runtime_start_failed",
                    error_type=type(start_error).__name__,
                )
                try:
                    await self.stop()
                except BaseException as cleanup_error:  # noqa: BLE001  # 聚合启动与清理期全部异常
                    log.exception(
                        "应用运行时启动失败后的资源清理也失败",
                        event_name="runtime_start_cleanup_failed",
                        error_type=type(cleanup_error).__name__,
                    )
                    raise BaseExceptionGroup(
                        "runtime start and cleanup failed",
                        [start_error, cleanup_error],
                    ) from start_error
                raise
            return self.recovery_report

    async def _start_enabled_connectors(self) -> None:
        connectors = await self.modules.connector_manager.list_connectors(enabled_only=True)
        for conn in connectors:
            try:
                await self.modules.connector_manager.start(conn.id)
            except Exception as exc:  # noqa: BLE001  # 单个连接器启动失败不阻断控制面整体启动
                log.warning(
                    "自动启动连接器失败",
                    event_name="connector_autostart_failed",
                    connector_id=conn.id,
                    connector_kind=conn.kind,
                    error=str(exc),
                )

    async def close(self) -> ShutdownReport:
        """通过 ``LifespanCoordinator`` 执行单宽限期 5 步有序停机（幂等，0 游离 Task）。"""
        if self.state != RuntimeState.STOPPED:
            self.state = RuntimeState.STOPPING
        report = await self.lifespan.shutdown(raise_on_error=False)
        self.state = RuntimeState.STOPPED
        return report

    async def stop(self) -> ShutdownReport:
        """按反向顺序有序关闭全部资源，并将清理期间的全部失败聚合为 ``BaseExceptionGroup``。"""
        report = await self.close()
        if self.lifespan.last_exceptions:
            raise BaseExceptionGroup("runtime shutdown failed", list(self.lifespan.last_exceptions))
        return report


def build_runtime(
    paths: Paths,
    *,
    config: ElloConfig | None = None,
    resolver: ModelResolver | None = None,
    api_token: str | None = None,
    internal_bridge_host: str | None = "127.0.0.1",
    internal_bridge_port: int = 0,
    internal_bridge_uds_path: Path | None = None,
    realtime_config: RealtimeHubConfig | None = None,
    shutdown_grace_sec: float | None = None,
    allowed_browse_roots: Sequence[str | Path] | None = None,
    configure_logs: bool = True,
    environ: Mapping[str, str] | None = None,
) -> AppRuntime:
    """加载配置、初始化日志与 bundled 工具并构造完整 ``AppRuntime`` 组合根实例。"""
    install_loguru_trace_patcher()
    if configure_logs:
        enable_library_logging()
        configure_logging(paths.logs / "ello.log")

    loaded_config = config if config is not None else ElloConfig.load(paths.config)
    if configure_logs and loaded_config.logging.level != "INFO":
        configure_logging(paths.logs / "ello.log", level=loaded_config.logging.level)

    link_bundled_tools(paths.run / "bin")
    return AppRuntime(
        paths,
        loaded_config,
        resolver=resolver,
        api_token=api_token,
        internal_bridge_host=internal_bridge_host,
        internal_bridge_port=internal_bridge_port,
        internal_bridge_uds_path=internal_bridge_uds_path,
        realtime_config=realtime_config,
        shutdown_grace_sec=shutdown_grace_sec,
        allowed_browse_roots=allowed_browse_roots,
        environ=environ,
    )


def bind_runtime_state(app_state: object, runtime: AppRuntime, *, token: str) -> None:
    """将 ``AppRuntime`` 与核心路由状态集中绑定到 FastAPI ``app.state``。"""
    setter: Callable[[object, str, object], None] = setattr
    bindings: tuple[tuple[str, object], ...] = (
        ("runtime", runtime),
        ("control_plane", runtime),
        ("token", token.encode("utf-8")),
        ("database", runtime.resources.database),
        ("lifespan", runtime.lifespan),
        ("realtime_hub", runtime.resources.realtime_hub),
        ("ws_manager", runtime.resources.realtime_hub.ws),
        ("stream_tickets", runtime.resources.stream_tickets),
        ("ws_token_verifier", make_ws_token_verifier(token, runtime.resources.stream_tickets)),
        ("bot_registry", runtime.modules.bot_registry),
        ("bot_group_service", runtime.modules.bot_group_service),
        ("memory_coordinator", runtime.modules.memory_coordinator),
        ("session_manager", runtime.modules.session_manager),
        ("scheduler", runtime.modules.scheduler),
        ("inbox_service", runtime.modules.inbox_service),
        ("idempotency_repo", runtime.resources.idempotency_repo),
        ("permission_engine", runtime.registries.permission_engine),
        ("harness_registry", runtime.registries.harness_registry),
        ("skill_probe_service", runtime.registries.skill_probe_service),
        ("directory_browser", runtime.modules.directory_browser),
        ("git_service", runtime.modules.git_service),
        ("pr_service", runtime.modules.pr_service),
        ("file_service", runtime.modules.file_service),
        ("search_service", runtime.modules.search_service),
        ("fs_watcher", runtime.modules.fs_watcher),
        ("code_comment_service", runtime.modules.code_comment_service),
        ("pty_manager", runtime.modules.pty_manager),
        ("port_scanner", runtime.modules.port_scanner),
        ("connector_manager", runtime.modules.connector_manager),
        ("workflow_engine", runtime.modules.workflow_engine),
        ("host_bridge", runtime.registries.host_bridge),
        ("browser_service", runtime.modules.browser_service),
        ("swarm_service", runtime.modules.swarm_service),
        ("mailbox_service", runtime.modules.mailbox_service),
        ("usage_service", runtime.modules.usage_service),
        ("settings_service", runtime.modules.settings_service),
        ("work_item_service", runtime.modules.work_item_service),
        ("bootstrap_service", runtime.modules.bootstrap_service),
        ("tracing_config", runtime.settings.tracing),
        ("tracing_export_health", runtime.resources.tracing_export_health),
        ("langfuse_scores_client", runtime.resources.langfuse_scores_client),
        ("score_audit_store", runtime.resources.score_audit_store),
        ("run_trace_resolver", runtime.resolve_run_trace_id),
    )
    for attr_name, value in bindings:
        setter(app_state, attr_name, value)


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "AppRuntime",
    "RuntimeModules",
    "RuntimeRegistries",
    "RuntimeResources",
    "RuntimeState",
    "StreamTicketStore",
    "bind_runtime_state",
    "build_runtime",
    "make_ws_token_verifier",
]
