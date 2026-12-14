# pyright: strict
"""阶段 1 基础设施资源装配：DB 连接池、脱敏器、流短票据、实时总线、Tracing 与模型客户端池。"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from typing import TYPE_CHECKING

from ello.assembly.paths import Paths
from ello.core.database import Database
from ello.core.settings import Settings
from ello.core.tickets import (
    DEFAULT_MAX_STREAM_TICKETS,
    DEFAULT_STREAM_TICKET_TTL_SEC,
    StreamTicketStore,
)
from ello.observability.audit import RunScoreAuditStore
from ello.services.browser import HeadlessBrowserPool
from ello.services.harness import CredentialFilter
from ello.services.realtime import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor
from ello.services.realtime.ws import TokenVerifier, verify_ws_token
from ello.services.realtime.ws_protocol import mark_default_ws_token_verifier
from ello.services.runs import RunRepository, SessionJournal
from ello.services.sessions import IdempotencyKeyRepository
from ello.tracing import build_tracing
from ello.tracing.health import TracingExportHealth, get_process_export_health
from ello.tracing.scores import LangfuseScoresClient
from ello_agent.models import CatalogResolver, ModelClientPool, ModelResolver
from ello_agent.session import DagJsonlSessionStore

if TYPE_CHECKING:
    from fastapi import FastAPI

    from ello.api.internal import LocalInternalBridgeServer
    from ello.tracing.pipeline import Tracing

# 以下实体的变更事件仅允许以 SQLite change_events 持久化后的权威序号广播，避免未提交事务提前推送脏 Delta
DB_TRACKED_GLOBAL_ENTITIES: frozenset[str] = frozenset(
    {
        "bot",
        "bot_folder",
        "bot_message",
        "browser",
        "code_comment",
        "connector",
        "design",
        "device",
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


def make_ws_token_verifier(expected_token: str | bytes, stream_tickets: StreamTicketStore) -> TokenVerifier:
    """构造常时 Bearer Token 与一次性短票据双通道 WebSocket 鉴权校验器。"""
    token_bytes = expected_token.encode("utf-8") if isinstance(expected_token, str) else expected_token

    def _verify(presented: str | None) -> bool:
        if not presented:
            return False
        # 优先常时比对长期 Bearer Token，再尝试原子消费 30 秒一次性流短票据，防止时序侧信道与票据重放
        if token_bytes and verify_ws_token(presented, token_bytes):
            return True
        return stream_tickets.consume(presented)

    return mark_default_ws_token_verifier(_verify)


def _build_redactor(extra_secrets: Mapping[str, str] | None = None) -> SecretRedactor:
    values = [val for val in (extra_secrets or {}).values() if val]
    return SecretRedactor(registry=InMemorySecretRegistry(values))


@dataclass(slots=True, frozen=True)
class CoreResources:
    """阶段 1 基础资源集合（不含需待领域模块就绪后才创建的浏览器池与内部桥接服务器）。"""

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


def build_core_resources(
    paths: Paths,
    settings: Settings,
    *,
    environ: Mapping[str, str],
    resolver: ModelResolver | None = None,
    api_token: str | None = None,
    realtime_config: RealtimeHubConfig | None = None,
) -> CoreResources:
    """阶段 1：装配数据库、脱敏器、流短票据、事件总线、Tracing 管线与模型客户端池。"""
    database = Database(paths.home)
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
    realtime_hub.global_bus.set_authoritative_only_entities(DB_TRACKED_GLOBAL_ENTITIES)

    tracing = build_tracing(
        settings.tracing,
        traces_dir=paths.traces,
        environ=environ,
        redactor=redactor,
    )
    tracing_export_health = tracing.export_health if tracing is not None else get_process_export_health()
    langfuse_scores_client = (
        LangfuseScoresClient.from_settings(
            settings.tracing.langfuse,
            environ=environ,
            redactor=redactor,
        )
        if (settings.tracing.exporter == "langfuse" and settings.tracing.langfuse is not None)
        else None
    )
    score_audit_store = RunScoreAuditStore()

    model_resolver: ModelResolver = resolver or settings.models.resolver(paths.home)
    # 启动装配期即校验 primary 角色解析，确保缺失模型配置 fail-fast 暴露而非拖到首条消息才报错
    if settings.models.source == "config" and isinstance(model_resolver, CatalogResolver):
        model_resolver.resolve_sync("primary")
    model_client_pool = ModelClientPool()

    session_store = DagJsonlSessionStore(paths.sessions)
    session_journal = SessionJournal(database, session_store)
    idempotency_repo = IdempotencyKeyRepository(database)
    run_repo = RunRepository(database)

    return CoreResources(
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
    )


def finalize_runtime_resources(
    core: CoreResources,
    *,
    headless_browser_pool: HeadlessBrowserPool,
    internal_bridge_app: FastAPI,
    internal_bridge: LocalInternalBridgeServer,
) -> RuntimeResources:
    """将阶段 1 核心资源与阶段 2/3 派生的浏览器池、内部桥接服务器合成为不可变 ``RuntimeResources``。"""
    return RuntimeResources(
        database=core.database,
        redactor=core.redactor,
        credential_filter=core.credential_filter,
        stream_tickets=core.stream_tickets,
        realtime_hub=core.realtime_hub,
        tracing=core.tracing,
        tracing_export_health=core.tracing_export_health,
        langfuse_scores_client=core.langfuse_scores_client,
        score_audit_store=core.score_audit_store,
        model_resolver=core.model_resolver,
        model_client_pool=core.model_client_pool,
        session_store=core.session_store,
        session_journal=core.session_journal,
        idempotency_repo=core.idempotency_repo,
        run_repo=core.run_repo,
        headless_browser_pool=headless_browser_pool,
        internal_bridge_app=internal_bridge_app,
        internal_bridge=internal_bridge,
    )


__all__ = [
    "DB_TRACKED_GLOBAL_ENTITIES",
    "DEFAULT_MAX_STREAM_TICKETS",
    "DEFAULT_STREAM_TICKET_TTL_SEC",
    "CoreResources",
    "RuntimeResources",
    "StreamTicketStore",
    "build_core_resources",
    "finalize_runtime_resources",
    "make_ws_token_verifier",
]
