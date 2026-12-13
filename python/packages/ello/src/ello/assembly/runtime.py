# pyright: strict
"""进程级组合根（AppRuntime）：协调三阶段装配与 5 步有序启停生命周期。"""

from __future__ import annotations

import asyncio
import os
from collections.abc import Mapping, Sequence
from enum import StrEnum
from pathlib import Path
from typing import TYPE_CHECKING, cast

from pydantic import JsonValue

from ello.assembly.modules import RuntimeModules, build_modules
from ello.assembly.paths import Paths
from ello.assembly.registries import RuntimeRegistries, build_base_registries
from ello.assembly.resources import (
    DEFAULT_MAX_STREAM_TICKETS,
    DEFAULT_STREAM_TICKET_TTL_SEC,
    RuntimeResources,
    StreamTicketStore,
    build_core_resources,
    make_ws_token_verifier,
)
from ello.core.database import ChangeEvent, Database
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
from ello.models import BotMessageRow
from ello.observability import install_loguru_trace_patcher
from ello.services.auth import DeviceAuthService, normalize_pairing_endpoint
from ello.services.realtime import ChangeEventRepository, RealtimeHub, RealtimeHubConfig
from ello.services.realtime.global_bus import DeltaOp
from ello.services.realtime.ws import TokenVerifier
from ello.services.runs import StartupRecoveryReport
from ello.services.swarm.message_repository import BotMessageRepository, SwarmPeerDirectory
from ello.services.swarm.wakeup import deliver_mailbox_via_scheduler
from ello_agent.environment import link_bundled_tools
from ello_agent.models import ModelResolver

if TYPE_CHECKING:
    from fastapi import FastAPI

    from ello.api.internal import RunTokenRegistry
    from ello.api.runtime_protocol import ScoreAuditSink
    from ello.observability.audit import RunScoreAuditStore
    from ello.services.bots import BotRegistry
    from ello.services.harness import HarnessRegistry
    from ello.services.inbox import InboxService
    from ello.services.memory import MemoryCoordinator
    from ello.services.permissions import PermissionEngine
    from ello.services.runs import RunRepository, RunScheduler, SessionJournal
    from ello.services.sessions import SessionManager
    from ello.services.settings import AppSettingsService
    from ello.services.swarm import MailboxService
    from ello.services.usage import UsageService
    from ello.services.workspace.git import GitService
    from ello.tracing.health import TracingExportHealth
    from ello.tracing.pipeline import Tracing
    from ello_agent.session import DagJsonlSessionStore

# 声明式实体 -> SSE 事件名模板映射（未登记实体统一走默认 entity.changed），避免硬编码分支膨胀
_ENTITY_SSE_EVENT_TEMPLATES: Mapping[str, str] = {}


class RuntimeState(StrEnum):
    """应用组合根生命周期状态。"""

    CREATED = "created"
    STARTING = "starting"
    READY = "ready"
    FAILED = "failed"
    STOPPING = "stopping"
    STOPPED = "stopped"


def _to_delta_op(action: str) -> DeltaOp:
    if action == "created":
        return "created"
    if action == "deleted":
        return "deleted"
    return "updated"


def _resolve_grace_seconds(settings: Settings) -> float:
    configured = float(settings.recovery.shutdown_grace_seconds)
    return configured if configured > 0 else DEFAULT_SHUTDOWN_GRACE_SEC


class AppRuntime:
    """控制面唯一组合根，统筹三阶段装配、API 令牌绑定与 5 步有序停机。"""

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
        self._environ: dict[str, str] = dict(os.environ if environ is None else environ)
        self._started = False
        self._start_lock = asyncio.Lock()
        self._internal_bridge_url: str | None = None
        self.recovery_report: StartupRecoveryReport | None = None
        self._api_token_bytes: bytes = api_token.encode("utf-8") if api_token else b""
        self._ws_token_verifier: TokenVerifier | None = None
        self.ws_enable_heartbeat: bool = True
        self.score_audit_sink: ScoreAuditSink | None = None

        grace = shutdown_grace_sec if shutdown_grace_sec is not None else _resolve_grace_seconds(settings)
        self.lifespan = LifespanCoordinator(shutdown_grace_sec=grace)

        core = build_core_resources(
            paths,
            settings,
            environ=self._environ,
            resolver=resolver,
            api_token=api_token,
            realtime_config=realtime_config,
        )
        if api_token:
            self._ws_token_verifier = make_ws_token_verifier(api_token, core.stream_tickets)

        base_registries = build_base_registries(paths, settings, core, self.lifespan, environ=self._environ)
        self.resources, self.registries, self.modules = build_modules(
            paths,
            core,
            base_registries,
            self.lifespan,
            environ=self._environ,
            bridge_url_provider=lambda: self._internal_bridge_url,
            internal_bridge_host=internal_bridge_host,
            internal_bridge_port=internal_bridge_port,
            internal_bridge_uds_path=internal_bridge_uds_path,
            allowed_browse_roots=allowed_browse_roots,
            allow_full_access=settings.security.allow_full_access,
            pairing_endpoint_provider=lambda: normalize_pairing_endpoint(
                self.settings.api.pairing_address,
                fallback_host=self.settings.api.host,
                fallback_port=self.settings.api.port,
            ),
        )
        self._register_lifespan_hooks()

    def configure_api_token(self, token: str) -> None:
        """为当前运行时绑定 HTTP/WS Bearer 令牌与一次性流短票据双通道校验器。"""
        token_bytes = token.encode("utf-8")
        verifier = make_ws_token_verifier(token_bytes, self.resources.stream_tickets)
        self._api_token_bytes = token_bytes
        self._ws_token_verifier = verifier
        # 同步更新 WebSocketManager 的默认鉴权引用，避免未显式传入 verifier 的 WS 入口继续使用旧令牌或空校验器
        self.resources.realtime_hub.ws.configure_auth(default_token=token_bytes, token_verifier=verifier)

    def _register_lifespan_hooks(self) -> None:
        # Step 1: 最先切断新入站并立刻吊销所有单 Run 临时令牌，防止停机窗口内子进程继续发起内部桥接写操作
        self.lifespan.register_ingress_stopper("workflow_engine", self.modules.workflow_engine.stop)
        self.lifespan.register_ingress_stopper("internal_bridge", self._stop_internal_bridge)
        self.lifespan.register_ingress_stopper("inbox_waiters", self.modules.inbox_service.close)
        self.lifespan.register_ingress_stopper("mailbox_waiters", self.modules.mailbox_service.close)
        self.lifespan.register_ingress_stopper("run_tokens", self.registries.token_registry.clear)

        # Step 3: 待活跃 Run 排空后再刷新数据库后台通知队列，确保最后一批状态迁移完整落盘
        self.lifespan.register_db_notify_drainer("db_bg_tasks", self.resources.database.drain_background_tasks)

        # Step 4: 严格按启动依赖逆序关闭子系统
        # （外部连接器 -> 宿主桥接/实时流 -> 文件监控/PTY -> 浏览器 -> 模型池 -> Tracing）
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
            "workbench_leases",
            self.modules.workbench_lease_manager.close,
            order=SUBSYSTEM_ORDER_FS_WATCHER + 1,
        )
        self.lifespan.register_subsystem(
            "pty_manager",
            self.modules.pty_manager.close,
            order=SUBSYSTEM_ORDER_FS_WATCHER + 2,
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

        # Step 5: 最后关闭 SQLite 双连接池，确保所有子系统收尾写盘均在连接有效期内完成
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
        if event.entity == "device":
            sse_event = (
                "device.created"
                if delta_op == "created"
                else ("device.revoked" if delta_op == "deleted" else "device.updated")
            )
        else:
            template = _ENTITY_SSE_EVENT_TEMPLATES.get(event.entity)
            sse_event = template.format(op=delta_op) if template is not None else "entity.changed"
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
    def api_token_bytes(self) -> bytes:
        """当前绑定用于常时 Bearer 校验的令牌字节串。"""
        return self._api_token_bytes

    @property
    def ws_token_verifier(self) -> TokenVerifier | None:
        """WebSocket 双通道鉴权校验器（Bearer + 一次性流短票据）。"""
        return self._ws_token_verifier

    @property
    def environ(self) -> Mapping[str, str]:
        """当前运行时隔离的环境变量快照。"""
        return self._environ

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

    @property
    def device_auth_service(self) -> DeviceAuthService:
        """多端配对与设备级可吊销 Token 管理服务。"""
        return self.modules.device_auth_service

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
        # 通过单把 _start_lock 序列化重复 start() 调用，避免并发启动触发双迁移或双后台桥接协程
        async with self._start_lock:
            if self._started and self.recovery_report is not None:
                return self.recovery_report
            if self.state not in {RuntimeState.CREATED, RuntimeState.FAILED}:
                raise RuntimeError(f"runtime cannot start from state {self.state}")

            self.state = RuntimeState.STARTING
            log.info("应用运行时开始启动", event_name="runtime_starting", home=str(self.paths.home))
            try:
                await self.resources.database.init()
                # 主脑首次启动时确保 Ed25519 身份密钥、server_id 与 server_pepper 已安全持久化
                self.modules.device_auth_service.ensure_identity()
                self.recovery_report = await self.modules.scheduler.recover_on_startup(
                    deliver_pending_message=self._deliver_pending_mailbox_on_startup,
                )

                # 先以 change_events 最新持久化序号对齐 GlobalEventBus，再订阅内存队列，避免序号倒退或漏事件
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

                self.modules.workbench_lease_manager.start_sweeper()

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

    async def _deliver_pending_mailbox_on_startup(self, msg: BotMessageRow) -> bool:
        """启动恢复回调：通过 `deliver_mailbox_via_scheduler` 真实补投重启前遗留的 `pending` 邮件。"""
        if msg.to_session_id is None:
            return False
        _, woke_run_id, disposition, _ = await deliver_mailbox_via_scheduler(
            msg,
            peers=SwarmPeerDirectory(self.resources.database),
            scheduler=self.modules.scheduler,
            msg_repo=BotMessageRepository(self.resources.database),
        )
        return woke_run_id is not None or disposition in ("started", "steered", "queued")

    async def close(self) -> ShutdownReport:
        """通过 ``LifespanCoordinator`` 执行单宽限期 5 步有序停机（幂等，0 游离 Task）。"""
        if self.state != RuntimeState.STOPPED:
            self.state = RuntimeState.STOPPING
        self.modules.scheduler.cancel_pending_timers()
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
    if configure_logs and (loaded_config.logging.level != "INFO" or loaded_config.logging.sql_debug):
        configure_logging(
            paths.logs / "ello.log",
            level=loaded_config.logging.level,
            sql_debug=loaded_config.logging.sql_debug,
        )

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


__all__ = [
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "AppRuntime",
    "RuntimeModules",
    "RuntimeRegistries",
    "RuntimeResources",
    "RuntimeState",
    "StreamTicketStore",
    "build_runtime",
    "make_ws_token_verifier",
]
