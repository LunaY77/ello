# pyright: strict
"""共享轻量测试运行时工厂：统一通过 `app.state.runtime` 挂载依赖，替代散装 `app.state.<attr>` 注入。"""

from __future__ import annotations

import os
from collections.abc import Mapping
from dataclasses import dataclass, field
from types import SimpleNamespace
from typing import Any

from fastapi import FastAPI

from ello.api.runtime_protocol import RunTraceResolver, ScoreAuditSink
from ello.assembly.resources import make_ws_token_verifier
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.core.settings import ElloConfig, Settings, TracingConfig
from ello.core.tickets import StreamTicketStore
from ello.observability.audit import RunScoreAuditStore
from ello.services.bootstrap import BootstrapService
from ello.services.realtime.ws import TokenVerifier, WebSocketManager
from ello.services.sessions import IdempotencyKeyRepository
from ello.services.settings import AppSettingsService
from ello.tracing.health import TracingExportHealth


class TestLifespan:
    """可随时切换排水态的测试用轻量 Lifespan（兼容 `LifespanCoordinator.is_draining`）。"""

    def __init__(self, *, draining: bool = False) -> None:
        self._draining = draining

    @property
    def is_draining(self) -> bool:
        return self._draining

    def set_draining(self, value: bool) -> None:
        self._draining = value


@dataclass
class TestResources:
    """轻量测试资源容器。"""

    database: Any = None
    redactor: Any = None
    stream_tickets: StreamTicketStore = field(default_factory=StreamTicketStore)
    realtime_hub: Any = None
    tracing_export_health: TracingExportHealth = field(default_factory=TracingExportHealth)
    langfuse_scores_client: Any = None
    score_audit_store: RunScoreAuditStore = field(default_factory=RunScoreAuditStore)
    idempotency_repo: Any = None


@dataclass
class TestRegistries:
    """轻量测试注册表容器。"""

    permission_engine: Any = None
    harness_registry: Any = None
    skill_probe_service: Any = None
    host_bridge: Any = None


@dataclass
class TestModules:
    """轻量测试领域模块容器。"""

    bot_registry: Any = None
    bot_folder_service: Any = None
    memory_coordinator: Any = None
    session_manager: Any = None
    scheduler: Any = None
    inbox_service: Any = None
    directory_browser: Any = None
    git_service: Any = None
    pr_service: Any = None
    file_service: Any = None
    search_service: Any = None
    code_comment_service: Any = None
    pty_manager: Any = None
    port_scanner: Any = None
    connector_manager: Any = None
    workflow_engine: Any = None
    browser_service: Any = None
    swarm_service: Any = None
    mailbox_service: Any = None
    usage_service: Any = None
    settings_service: Any = None
    work_item_service: Any = None
    bootstrap_service: Any = None


class TestRuntime:
    """满足 `RuntimeProtocol` 的轻量测试组合根，供单路由 API 测试替代散装 `app.state` 赋值。"""

    def __init__(
        self,
        *,
        token: str | bytes = b"",
        ws_token_verifier: TokenVerifier | None = None,
        ws_enable_heartbeat: bool = True,
        settings: Settings | None = None,
        tracing_config: TracingConfig | None = None,
        lifespan: LifespanCoordinator | TestLifespan | None = None,
        draining: bool = False,
        environ: Mapping[str, str] | None = None,
        score_audit_sink: ScoreAuditSink | None = None,
        run_trace_resolver: RunTraceResolver | None = None,
        resources: TestResources | None = None,
        registries: TestRegistries | None = None,
        modules: TestModules | None = None,
    ) -> None:
        if settings is not None:
            self.settings = settings
        elif tracing_config is not None:
            self.settings = ElloConfig(tracing=tracing_config)
        else:
            self.settings = ElloConfig()
        self.lifespan: Any = lifespan if lifespan is not None else TestLifespan(draining=draining)
        self.resources = resources if resources is not None else TestResources()
        self.registries = registries if registries is not None else TestRegistries()
        self.modules = modules if modules is not None else TestModules()
        self.api_token_bytes = token.encode("utf-8") if isinstance(token, str) else bytes(token)
        if ws_token_verifier is not None:
            self.ws_token_verifier: TokenVerifier | None = ws_token_verifier
        elif self.api_token_bytes:
            self.ws_token_verifier = make_ws_token_verifier(self.api_token_bytes, self.resources.stream_tickets)
        else:
            self.ws_token_verifier = None
        self.ws_enable_heartbeat = ws_enable_heartbeat
        self.environ: Mapping[str, str] = os.environ if environ is None else environ
        self.score_audit_sink = score_audit_sink
        self._run_trace_resolver = run_trace_resolver

    def set_draining(self, value: bool) -> None:
        """在测试中切换排水状态。"""
        if isinstance(self.lifespan, TestLifespan):
            self.lifespan.set_draining(value)
            return
        raise TypeError("set_draining requires TestLifespan")

    async def resolve_run_trace_id(self, run_id: str) -> str | None:
        if self._run_trace_resolver is None:
            return None
        result = self._run_trace_resolver(run_id)
        if isinstance(result, str) or result is None:
            return result
        return await result


def make_test_runtime(
    *,
    token: str | bytes = b"",
    ws_token_verifier: TokenVerifier | None = None,
    ws_enable_heartbeat: bool = True,
    settings: Settings | None = None,
    tracing_config: TracingConfig | None = None,
    lifespan: LifespanCoordinator | TestLifespan | None = None,
    draining: bool = False,
    environ: Mapping[str, str] | None = None,
    database: Database | None = None,
    redactor: Any = None,
    stream_tickets: StreamTicketStore | None = None,
    realtime_hub: Any = None,
    ws_manager: Any = None,
    tracing_export_health: TracingExportHealth | None = None,
    langfuse_scores_client: Any = None,
    score_audit_store: RunScoreAuditStore | None = None,
    score_audit_sink: ScoreAuditSink | None = None,
    run_trace_resolver: RunTraceResolver | None = None,
    idempotency_repo: Any = None,
    permission_engine: Any = None,
    harness_registry: Any = None,
    skill_probe_service: Any = None,
    host_bridge: Any = None,
    bot_registry: Any = None,
    bot_folder_service: Any = None,
    memory_coordinator: Any = None,
    session_manager: Any = None,
    scheduler: Any = None,
    inbox_service: Any = None,
    directory_browser: Any = None,
    git_service: Any = None,
    pr_service: Any = None,
    file_service: Any = None,
    search_service: Any = None,
    code_comment_service: Any = None,
    pty_manager: Any = None,
    port_scanner: Any = None,
    connector_manager: Any = None,
    workflow_engine: Any = None,
    browser_service: Any = None,
    swarm_service: Any = None,
    mailbox_service: Any = None,
    usage_service: Any = None,
    settings_service: Any = None,
    work_item_service: Any = None,
    bootstrap_service: Any = None,
) -> TestRuntime:
    """按需构造轻量 `TestRuntime`（自动补齐 `IdempotencyKeyRepository` 与 `BootstrapService`）。"""
    effective_idem = idempotency_repo
    if effective_idem is None and database is not None:
        effective_idem = IdempotencyKeyRepository(database)
    effective_settings_svc = settings_service
    if effective_settings_svc is None and database is not None:
        effective_settings_svc = AppSettingsService(database)
    effective_bootstrap = bootstrap_service
    if effective_bootstrap is None:
        effective_bootstrap = BootstrapService(database, environ=environ)

    effective_hub = realtime_hub
    if effective_hub is None:
        effective_hub = SimpleNamespace(ws=ws_manager if ws_manager is not None else WebSocketManager())

    resources = TestResources(
        database=database,
        redactor=redactor,
        stream_tickets=stream_tickets if stream_tickets is not None else StreamTicketStore(),
        realtime_hub=effective_hub,
        tracing_export_health=(tracing_export_health if tracing_export_health is not None else TracingExportHealth()),
        langfuse_scores_client=langfuse_scores_client,
        score_audit_store=score_audit_store if score_audit_store is not None else RunScoreAuditStore(),
        idempotency_repo=effective_idem,
    )
    registries = TestRegistries(
        permission_engine=permission_engine,
        harness_registry=harness_registry,
        skill_probe_service=skill_probe_service,
        host_bridge=host_bridge,
    )
    modules = TestModules(
        bot_registry=bot_registry,
        bot_folder_service=bot_folder_service,
        memory_coordinator=memory_coordinator,
        session_manager=session_manager,
        scheduler=scheduler,
        inbox_service=inbox_service,
        directory_browser=directory_browser,
        git_service=git_service,
        pr_service=pr_service,
        file_service=file_service,
        search_service=search_service,
        code_comment_service=code_comment_service,
        pty_manager=pty_manager,
        port_scanner=port_scanner,
        connector_manager=connector_manager,
        workflow_engine=workflow_engine,
        browser_service=browser_service,
        swarm_service=swarm_service,
        mailbox_service=mailbox_service,
        usage_service=usage_service,
        settings_service=effective_settings_svc,
        work_item_service=work_item_service,
        bootstrap_service=effective_bootstrap,
    )
    return TestRuntime(
        token=token,
        ws_token_verifier=ws_token_verifier,
        ws_enable_heartbeat=ws_enable_heartbeat,
        settings=settings,
        tracing_config=tracing_config,
        lifespan=lifespan,
        draining=draining,
        environ=environ,
        score_audit_sink=score_audit_sink,
        run_trace_resolver=run_trace_resolver,
        resources=resources,
        registries=registries,
        modules=modules,
    )


def mount_test_runtime(app: FastAPI, **kwargs: Any) -> TestRuntime:
    """创建轻量 `TestRuntime` 并唯一挂载到 `app.state.runtime`。"""
    runtime = make_test_runtime(**kwargs)
    app.state.runtime = runtime
    return runtime


__all__ = [
    "TestLifespan",
    "TestModules",
    "TestRegistries",
    "TestResources",
    "TestRuntime",
    "make_test_runtime",
    "mount_test_runtime",
]
