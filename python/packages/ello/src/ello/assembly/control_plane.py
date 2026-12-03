# pyright: strict
"""Ello v2 统一控制面装配根（ControlPlaneV2）：完整接线 29 表、4 Harness、Swarm、Workspace、Browser 与 5 步优雅停机。"""

from __future__ import annotations

import asyncio
import os
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, cast

from loguru import logger
from pydantic import JsonValue

from ello.api.deps import StreamTicketStore
from ello.api.internal import (
    InternalBridgeDependencies,
    LocalInternalBridgeServer,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.api.v1.observability import RunScoreAuditStore
from ello.api.v1.settings import AppSettingsService
from ello.browser import AgentBrowserDriver, BrowserService, HeadlessBrowserPool
from ello.connectors.v2 import (
    AdapterRegistry,
    ChannelRouter,
    ConnectorManager,
    OutboxV2,
)
from ello.connectors.v2.adapters import register_builtin_adapters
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
from ello.core.logging import configure_logging
from ello.core.settings import ElloConfig
from ello.db.v2_database import V2ChangeEvent, V2Database
from ello.harness.v2 import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    CredentialFilter,
    HarnessRegistry,
    NativeHarness,
    SkillProbeService,
)
from ello.host_bridge import ExecutionHostRouter, HostBridge
from ello.observability import install_loguru_trace_patcher
from ello.realtime import RealtimeHub, RealtimeHubConfig
from ello.realtime.global_bus import DeltaOp
from ello.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.realtime.ws import TokenVerifier, verify_ws_token
from ello.repositories.v2 import (
    ChangeEventRepository,
    IdempotencyKeyRepository,
    RunV2Repository,
    WorktreeRepository,
)
from ello.services.bots import BotRegistry
from ello.services.inbox_v2 import InboxService
from ello.services.memory_v2 import MemoryCoordinator, MemoryHotReloader, MemoryLayout
from ello.services.permissions_v2 import PermissionEngine
from ello.services.runs import (
    HarnessConcurrencyPolicy,
    RunScheduler,
    SessionJournal,
    StartupRecoveryReport,
)
from ello.services.sessions import SessionManager
from ello.services.swarm import MailboxService, SwarmService
from ello.services.usage import UsageService
from ello.tracing import build_tracing
from ello.tracing.health import TracingExportHealth, get_process_export_health
from ello.tracing.scores import LangfuseScoresClient

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing
from ello.workflows import OutboxDeliveryAdapter, SchedulerWorkflowExecutor, WorkflowEngine
from ello.workspace.comments import CodeCommentService
from ello.workspace.dirs import DirectoryBrowser
from ello.workspace.files import FileService
from ello.workspace.git import GitService
from ello.workspace.ports import PortScanner
from ello.workspace.pr import PrService
from ello.workspace.pty import PtyManager
from ello.workspace.search import SearchService
from ello.workspace.watcher import FsWatcher
from ello_agent.environment import link_bundled_tools
from ello_agent.models import CatalogResolver, ModelClientPool, ModelResolver
from ello_agent.session import DagJsonlSessionStore

from .bridges import (
    GitServiceCheckpointAdapter,
    HarnessRegistryRunner,
    InboxServiceAskPort,
    MemoryCoordinatorInternalPort,
    SchedulerSlotAdapter,
    SessionManagerConnectorGateway,
)
from .paths import Paths

_DB_TRACKED_GLOBAL_ENTITIES: frozenset[str] = frozenset(
    {
        "bot",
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
        "workflow",
        "workflow_run",
        "worktree",
    }
)


def _make_ws_token_verifier(expected_token: str | bytes, stream_tickets: StreamTicketStore) -> TokenVerifier:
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


def _resolve_grace_seconds(config: ElloConfig) -> float:
    configured = float(config.recovery.shutdown_grace_seconds)
    return configured if configured > 0 else DEFAULT_SHUTDOWN_GRACE_SEC


class ControlPlaneV2:
    """Ello v2 控制面唯一装配根，托管全部子系统生命周期与单宽限期 5 步优雅停机。"""

    def __init__(
        self,
        paths: Paths,
        config: ElloConfig,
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
        self.config = config
        self._environ = dict(os.environ if environ is None else environ)
        self._started = False
        self._start_lock = asyncio.Lock()
        self._internal_bridge_url: str | None = None
        self.recovery_report: StartupRecoveryReport | None = None

        grace = shutdown_grace_sec if shutdown_grace_sec is not None else _resolve_grace_seconds(config)
        self.lifespan = LifespanCoordinator(shutdown_grace_sec=grace)
        self.db = V2Database(paths.home)

        secret_values: dict[str, str] = {}
        if api_token:
            secret_values["api_token"] = api_token
        self.redactor = _build_redactor(secret_values)
        self.credential_filter = CredentialFilter(
            denied_values=frozenset(secret_values.values()),
        )

        # 实时三通道总线与票据存储
        self.stream_tickets = StreamTicketStore()
        ws_verifier = _make_ws_token_verifier(api_token, self.stream_tickets) if api_token else None
        self.realtime_hub = RealtimeHub(
            config=realtime_config,
            redactor=self.redactor,
            ws_token=api_token,
            ws_token_verifier=ws_verifier,
        )
        # 持久化实体统一由 `change_events` 桥接器权威发布，杜绝与业务层双发和序号漂移
        self.realtime_hub.global_bus.set_authoritative_only_entities(_DB_TRACKED_GLOBAL_ENTITIES)

        # Langfuse v4 + OTel 可观测链路与评分客户端
        self.tracing: Tracing | None = build_tracing(
            config.tracing,
            traces_dir=paths.traces,
            environ=self._environ,
            redactor=self.redactor,
        )
        self.tracing_export_health: TracingExportHealth = (
            self.tracing.export_health if self.tracing is not None else get_process_export_health()
        )
        self.langfuse_scores_client: LangfuseScoresClient | None = (
            LangfuseScoresClient.from_settings(
                config.tracing.langfuse,
                environ=self._environ,
                redactor=self.redactor,
            )
            if (config.tracing.exporter == "langfuse" and config.tracing.langfuse is not None)
            else None
        )
        self.score_audit_store = RunScoreAuditStore()

        # 模型解析与共享连接池
        self.model_resolver: ModelResolver = resolver or config.models.resolver(paths.home)
        if config.models.source == "config" and isinstance(self.model_resolver, CatalogResolver):
            self.model_resolver.resolve_sync("primary")
        self.model_client_pool = ModelClientPool()

        # DAG JSONL v4 与会话日志协同引擎
        self.session_store = DagJsonlSessionStore(paths.sessions)
        self.session_journal = SessionJournal(self.db, self.session_store)
        self.idempotency_repo = IdempotencyKeyRepository(self.db)
        self.run_repo = RunV2Repository(self.db)

        # Memory / Bot / Permissions / Inbox
        self.memory_layout = MemoryLayout(paths.home)
        self.memory_hot_reloader = MemoryHotReloader(self.db, self.memory_layout, realtime=self.realtime_hub)
        self.memory_coordinator = MemoryCoordinator(
            self.db,
            paths.home,
            realtime=self.realtime_hub,
            hot_reloader=self.memory_hot_reloader,
        )
        self.bot_registry = BotRegistry(
            self.db,
            paths.home,
            realtime=self.realtime_hub,
            memory_coordinator=self.memory_coordinator,
            session_journal=self.session_journal,
        )
        self.permission_engine = PermissionEngine()
        self._slot_adapter = SchedulerSlotAdapter()
        self.inbox_service = InboxService(
            self.db,
            hub=self.realtime_hub,
            slot_release=self._slot_adapter,
            durable_resume=self._slot_adapter,
            trace_observer=self._slot_adapter,
        )

        # 四大纯 CLI+Skill Harness（零 MCP）与 Skill 探测器
        self.token_registry = RunTokenRegistry()
        self.harness_registry = self._build_harness_registry()
        self.skill_probe_service = SkillProbeService(
            personal_roots=(paths.home / "skills",),
            include_builtin=True,
        )

        # Workspace Infrastructure（独立于 Agent Run 生命周期）
        self.directory_browser = DirectoryBrowser(
            allowed_browse_roots=allowed_browse_roots,
            hub=self.realtime_hub,
        )
        worktree_repo = WorktreeRepository(self.db)
        self.fs_watcher = FsWatcher(realtime_hub=self.realtime_hub)
        self.pty_manager = PtyManager(
            worktree_repo=worktree_repo,
            realtime_hub=self.realtime_hub,
            lifespan=self.lifespan,
        )

        async def _on_worktree_sleep(worktree_id: str) -> None:
            await self.pty_manager.sleep_worktree(worktree_id)
            await self.fs_watcher.unwatch_worktree(worktree_id)

        self.git_service = GitService(
            self.db,
            browser=self.directory_browser,
            hub=self.realtime_hub,
            on_worktree_sleep=_on_worktree_sleep,
        )
        self.pr_service = PrService(self.git_service)
        self.file_service = FileService(self.db, worktree_repo=worktree_repo)
        self.search_service = SearchService(self.db, worktree_repo=worktree_repo)
        self.code_comment_service = CodeCommentService(self.db, realtime_hub=self.realtime_hub)
        self.port_scanner = PortScanner(
            pid_providers=(self.pty_manager,),
            worktree_repo=worktree_repo,
        )

        # RunScheduler（含双层 session_harness_threads 与启动恢复）+ SessionManager
        self.git_checkpoint_adapter = GitServiceCheckpointAdapter(self.db, self.git_service)
        self.harness_runner = HarnessRegistryRunner(
            db=self.db,
            home=paths.home,
            harness_registry=self.harness_registry,
            token_registry=self.token_registry,
            permission_engine=self.permission_engine,
            inbox_service=self.inbox_service,
            memory_coordinator=self.memory_coordinator,
            bridge_url_provider=lambda: self._internal_bridge_url,
        )
        self.scheduler = RunScheduler(
            db=self.db,
            journal=self.session_journal,
            runner=self.harness_runner,
            realtime=self.realtime_hub,
            task_registry=self.lifespan.registry,
            policy=HarnessConcurrencyPolicy(),
            git_checkpoint=self.git_checkpoint_adapter,
            tracing=self.tracing,
        )
        self._slot_adapter.bind(self.scheduler)
        self.session_manager = SessionManager(
            db=self.db,
            journal=self.session_journal,
            scheduler=self.scheduler,
            runner=self.harness_runner,
            git_checkpoint=self.git_checkpoint_adapter,
        )

        # 原生 Swarm 与持久化 Bot Mailbox
        self.swarm_service = SwarmService(
            db=self.db,
            scheduler=self.scheduler,
            realtime=self.realtime_hub,
        )
        self.mailbox_service = MailboxService(
            db=self.db,
            scheduler=self.scheduler,
            realtime=self.realtime_hub,
        )

        # 可插拔 ConnectorManager（动态注册内置适配器，零硬编码）+ OutboxV2 + ChannelRouter
        self.adapter_registry = AdapterRegistry()
        register_builtin_adapters(self.adapter_registry)
        self.connector_manager = ConnectorManager(
            self.db,
            self.adapter_registry,
            realtime=self.realtime_hub,
            lifespan=self.lifespan,
            redactor=self.redactor,
        )
        self.outbox_service = OutboxV2(
            self.db,
            self.connector_manager,
            redactor=self.redactor,
            inbox=self.inbox_service,
            realtime=self.realtime_hub,
        )
        self.channel_router = ChannelRouter(
            self.db,
            session_gateway=SessionManagerConnectorGateway(self.session_manager),
            outbox=self.outbox_service,
            inbox=self.inbox_service,
        )
        self.connector_manager.set_inbound_sink(self.channel_router)

        # WorkflowEngine（Cron/Interval/Event + 零 Token --precheck + 202 异步追踪）
        self.workflow_engine = WorkflowEngine(
            db=self.db,
            executor=SchedulerWorkflowExecutor(
                db=self.db,
                scheduler=self.scheduler,
                journal=self.session_journal,
            ),
            realtime=self.realtime_hub,
            task_registry=self.lifespan.registry,
            lifespan=self.lifespan,
            inbox_service=self.inbox_service,
            delivery_port=OutboxDeliveryAdapter(self.db),
            redactor=self.redactor,
            tracing=self.tracing,
            default_workspace_root=paths.home,
        )

        # Desktop HostBridge + HeadlessBrowserPool + BrowserService
        self.host_bridge = HostBridge(
            ws_manager=self.realtime_hub.ws,
            hub=self.realtime_hub,
            lifespan=self.lifespan,
        )
        self.host_router = ExecutionHostRouter(self.host_bridge)
        self.browser_driver = AgentBrowserDriver(redactor=self.redactor)
        self.headless_browser_pool = HeadlessBrowserPool(
            ello_home=paths.home,
            driver=self.browser_driver,
        )
        self.browser_service = BrowserService(
            db=self.db,
            router=self.host_router,
            driver=self.browser_driver,
            headless_pool=self.headless_browser_pool,
            permission_engine=self.permission_engine,
            inbox_service=self.inbox_service,
            hub=self.realtime_hub,
            redactor=self.redactor,
            ledger_persist_path=paths.home / "browser" / "ledger.json",
        )

        # FinOps Usage & Settings 服务
        self.usage_service = UsageService(
            self.db,
            policy_provider=lambda: self.scheduler.policy,
            concurrency_provider=self.scheduler.concurrency_snapshot,
        )
        self.settings_service = AppSettingsService(self.db)

        # 本机 Internal Agent Bridge（仅 127.0.0.1 或 UDS，零 MCP）
        self.internal_bridge_deps = InternalBridgeDependencies(
            token_registry=self.token_registry,
            memory_port=MemoryCoordinatorInternalPort(self.memory_coordinator),
            ask_port=InboxServiceAskPort(self.inbox_service),
            slot_releaser=self._slot_adapter,
            browser_port=self.browser_service,
            swarm_port=self.swarm_service,
            mailbox_port=self.mailbox_service,
            redactor=self.redactor,
        )
        self.internal_bridge_app = create_internal_bridge_app(self.internal_bridge_deps)
        self.internal_bridge = LocalInternalBridgeServer(
            self.internal_bridge_app,
            host=None if internal_bridge_uds_path is not None else internal_bridge_host,
            port=internal_bridge_port,
            uds_path=internal_bridge_uds_path,
        )

        self._register_lifespan_hooks()

    def _build_harness_registry(self) -> HarnessRegistry:
        native = NativeHarness(
            model_resolver=self.model_resolver,
            session_store=self.session_store,
            client_pool=self.model_client_pool,
            credential_filter=self.credential_filter,
            redactor=self.redactor,
            compaction_policy=self.config.context,
            tracing=self.tracing,
        )
        claude = ClaudeHarness(
            binary=self.config.harness.claude_code.bin,
            credential_filter=self.credential_filter,
            redactor=self.redactor,
            extra_env_pass=self.config.harness.claude_code.env_pass,
            environ=self._environ,
            tracing=self.tracing,
        )
        codex = CodexHarness(
            credential_filter=self.credential_filter,
            redactor=self.redactor,
            tracing=self.tracing,
        )
        agy = AgyHarness(
            binary=self.config.harness.antigravity.bin,
            credential_filter=self.credential_filter,
            redactor=self.redactor,
            extra_env_pass=self.config.harness.antigravity.env_pass,
            tracing=self.tracing,
        )
        return HarnessRegistry((native, claude, codex, agy), realtime_hub=self.realtime_hub)

    def _register_lifespan_hooks(self) -> None:
        # Step 1: 停止新入站（Workflow 调度、Internal Bridge、挂起等待者与单 Run 令牌）
        self.lifespan.register_ingress_stopper("workflow_engine", self.workflow_engine.stop)
        self.lifespan.register_ingress_stopper("internal_bridge", self._stop_internal_bridge)
        self.lifespan.register_ingress_stopper("inbox_waiters", self.inbox_service.close)
        self.lifespan.register_ingress_stopper("mailbox_waiters", self.mailbox_service.close)
        self.lifespan.register_ingress_stopper("run_tokens", self.token_registry.clear)

        # Step 3: 持久化刷新与后台数据库通知队列排空
        self.lifespan.register_db_notify_drainer("v2_db_bg_tasks", self.db.drain_background_tasks)

        # Step 4: 按严格固定顺序关闭全部子系统
        self.lifespan.register_subsystem(
            "connectors",
            self.connector_manager.close,
            order=SUBSYSTEM_ORDER_CONNECTORS,
        )
        self.lifespan.register_subsystem(
            "host_bridge",
            self.host_bridge.close,
            order=SUBSYSTEM_ORDER_HOST_BRIDGE,
        )
        self.lifespan.register_subsystem(
            "realtime_hub",
            self.realtime_hub.close,
            order=SUBSYSTEM_ORDER_HOST_BRIDGE + 1,
        )
        self.lifespan.register_subsystem(
            "fs_watcher",
            self.fs_watcher.close,
            order=SUBSYSTEM_ORDER_FS_WATCHER,
        )
        self.lifespan.register_subsystem(
            "pty_manager",
            self.pty_manager.close,
            order=SUBSYSTEM_ORDER_FS_WATCHER + 1,
        )
        self.lifespan.register_subsystem(
            "headless_browser_pool",
            self.headless_browser_pool.close,
            order=SUBSYSTEM_ORDER_HEADLESS_BROWSER,
        )
        self.lifespan.register_subsystem(
            "harness_registry",
            self.harness_registry.aclose,
            order=SUBSYSTEM_ORDER_MODEL_POOL,
        )
        self.lifespan.register_subsystem(
            "model_client_pool",
            self.model_client_pool.aclose,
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

        # Step 5: 最后关闭 SQLite v2 双连接池
        self.lifespan.register_database(self.db.close, name="v2_database")

    async def _stop_internal_bridge(self) -> None:
        await self.internal_bridge.stop()
        self._internal_bridge_url = None

    async def _close_model_resolver(self) -> None:
        closer = getattr(self.model_resolver, "aclose", None)
        if callable(closer):
            maybe = closer()
            if asyncio.iscoroutine(maybe):
                await maybe

    async def _close_scores_client(self) -> None:
        if self.langfuse_scores_client is not None:
            await self.langfuse_scores_client.aclose()

    async def _close_tracing(self) -> None:
        if self.tracing is not None:
            await self.tracing.aclose()

    async def _forward_db_changes_to_realtime(self, queue: asyncio.Queue[V2ChangeEvent]) -> None:
        try:
            while True:
                event: V2ChangeEvent = await queue.get()
                if self.realtime_hub.is_closed:
                    break
                scope_map = {str(k): str(v) for k, v in event.scope.items() if v is not None}
                payload_map: dict[str, JsonValue] = (
                    dict(cast(Mapping[str, JsonValue], event.patch)) if event.patch is not None else {}
                )
                payload_map.setdefault("db_seq", event.seq)
                target_seq = event.seq if event.seq > self.realtime_hub.global_bus.latest_seq else None
                try:
                    self.realtime_hub.publish_global(
                        event.entity,
                        event.entity_id,
                        _to_delta_op(event.action),
                        revision=event.revision,
                        payload=payload_map,
                        scope=scope_map or None,
                        seq=target_seq,
                        at=event.created_at,
                        authoritative=True,
                    )
                except RuntimeError:
                    if self.realtime_hub.is_closed:
                        break
                    raise
        finally:
            self.db.event_bus.close_subscription(queue)

    @property
    def internal_bridge_url(self) -> str | None:
        """当前运行中的本机 Internal Agent Bridge 地址（未启动时为 None）。"""
        return self._internal_bridge_url

    @property
    def is_started(self) -> bool:
        """控制面是否已完成启动恢复。"""
        return self._started

    async def resolve_run_trace_id(self, run_id: str) -> str | None:
        """按 `run_id` 从 SQLite v2 `runs` 表反查关联的 32-hex `trace_id`。"""
        row = await self.run_repo.get(run_id)
        return row.trace_id if row is not None else None

    async def start(
        self,
        *,
        start_internal_bridge: bool = True,
        start_workflows: bool = True,
        start_connectors: bool = True,
    ) -> StartupRecoveryReport:
        """幂等初始化 29 表数据库、启动 Internal Bridge、执行崩溃恢复并激活后台协程。"""
        async with self._start_lock:
            if self._started and self.recovery_report is not None:
                return self.recovery_report

            await self.db.init()
            self.recovery_report = await self.scheduler.recover_on_startup()

            # 以持久化 change_events 最新序号对齐 GlobalEventBus 基线，再同步预订阅变更队列
            latest_db_seq = await ChangeEventRepository(self.db).latest_seq()
            self.realtime_hub.global_bus.seed_seq(latest_db_seq)

            if start_internal_bridge and self._internal_bridge_url is None:
                self._internal_bridge_url = await self.internal_bridge.start()

            db_queue = self.db.event_bus.open_subscription()
            self.lifespan.registry.spawn_background(
                "db-change-bridge",
                self._forward_db_changes_to_realtime(db_queue),
            )

            if start_workflows:
                self.workflow_engine.start()

            if start_connectors:
                await self._start_enabled_connectors()

            self._started = True
            logger.info(
                "ControlPlaneV2 started home={} bridge={} interrupted_runs={}",
                self.paths.home,
                self._internal_bridge_url or "disabled",
                len(self.recovery_report.interrupted_run_ids),
            )
            return self.recovery_report

    async def _start_enabled_connectors(self) -> None:
        connectors = await self.connector_manager.list_connectors(enabled_only=True)
        for conn in connectors:
            try:
                await self.connector_manager.start(conn.id)
            except Exception as exc:  # noqa: BLE001  # 单个连接器启动失败不阻断控制面整体启动
                logger.warning("Failed to auto-start connector id={} kind={}: {}", conn.id, conn.kind, exc)

    async def close(self) -> ShutdownReport:
        """通过 `LifespanCoordinator` 执行单宽限期 5 步有序停机（幂等，0 游离 Task）。"""
        return await self.lifespan.shutdown()


def build_control_plane(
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
) -> ControlPlaneV2:
    """加载配置、初始化日志与 bundled 工具并构造完整 `ControlPlaneV2` 控制面实例。"""
    install_loguru_trace_patcher()
    if configure_logs:
        logger.enable("ello_agent")
        logger.enable("ello")
        configure_logging(paths.logs / "ello.log")

    loaded_config = config if config is not None else ElloConfig.load(paths.config)
    if configure_logs and loaded_config.logging.level != "INFO":
        configure_logging(paths.logs / "ello.log", level=loaded_config.logging.level)

    link_bundled_tools(paths.run / "bin")
    return ControlPlaneV2(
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


def bind_control_plane_state(app_state: object, cp: ControlPlaneV2, *, token: str) -> None:
    """将 `ControlPlaneV2` 全部服务绑定到 FastAPI `app.state`，供全部 21 组 v2 路由解析。"""
    setter: Callable[[object, str, object], None] = setattr
    setter(app_state, "control_plane", cp)
    setter(app_state, "token", token.encode("utf-8"))
    setter(app_state, "v2_db", cp.db)
    setter(app_state, "lifespan", cp.lifespan)
    setter(app_state, "realtime_hub", cp.realtime_hub)
    setter(app_state, "ws_manager", cp.realtime_hub.ws)
    setter(app_state, "stream_tickets", cp.stream_tickets)
    setter(app_state, "ws_token_verifier", _make_ws_token_verifier(token, cp.stream_tickets))
    setter(app_state, "bot_registry", cp.bot_registry)
    setter(app_state, "memory_coordinator", cp.memory_coordinator)
    setter(app_state, "session_manager", cp.session_manager)
    setter(app_state, "scheduler", cp.scheduler)
    setter(app_state, "inbox_service", cp.inbox_service)
    setter(app_state, "idempotency_repo", cp.idempotency_repo)
    setter(app_state, "permission_engine", cp.permission_engine)
    setter(app_state, "harness_registry", cp.harness_registry)
    setter(app_state, "skill_probe_service", cp.skill_probe_service)
    setter(app_state, "directory_browser", cp.directory_browser)
    setter(app_state, "git_service", cp.git_service)
    setter(app_state, "pr_service", cp.pr_service)
    setter(app_state, "file_service", cp.file_service)
    setter(app_state, "search_service", cp.search_service)
    setter(app_state, "fs_watcher", cp.fs_watcher)
    setter(app_state, "code_comment_service", cp.code_comment_service)
    setter(app_state, "pty_manager", cp.pty_manager)
    setter(app_state, "port_scanner", cp.port_scanner)
    setter(app_state, "connector_manager", cp.connector_manager)
    setter(app_state, "workflow_engine", cp.workflow_engine)
    setter(app_state, "host_bridge", cp.host_bridge)
    setter(app_state, "browser_service", cp.browser_service)
    setter(app_state, "swarm_service", cp.swarm_service)
    setter(app_state, "mailbox_service", cp.mailbox_service)
    setter(app_state, "usage_service", cp.usage_service)
    setter(app_state, "settings_service", cp.settings_service)
    setter(app_state, "tracing_config", cp.config.tracing)
    setter(app_state, "tracing_export_health", cp.tracing_export_health)
    setter(app_state, "langfuse_scores_client", cp.langfuse_scores_client)
    setter(app_state, "score_audit_store", cp.score_audit_store)
    setter(app_state, "run_trace_resolver", cp.resolve_run_trace_id)


__all__ = [
    "ControlPlaneV2",
    "bind_control_plane_state",
    "build_control_plane",
]
