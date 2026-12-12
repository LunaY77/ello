# pyright: strict
"""阶段 2 注册表与外部适配器装配：Harness、Skill、Connector、Permission、HostBridge 与 BrowserDriver。"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from typing import TYPE_CHECKING

from ello.api.internal import InternalBridgeDependencies, RunTokenRegistry
from ello.assembly.paths import Paths
from ello.assembly.resources import CoreResources
from ello.core.lifespan import LifespanCoordinator
from ello.core.settings import Settings
from ello.services.browser import AgentBrowserDriver, HeadlessBrowserPool
from ello.services.connectors import AdapterRegistry
from ello.services.connectors.adapters import register_builtin_adapters
from ello.services.harness import (
    AgyHarness,
    ClaudeHarness,
    CodexHarness,
    HarnessRegistry,
    HarnessRunRequest,
    NativeHarness,
    SkillProbeService,
)
from ello.services.host_bridge import ExecutionHostRouter, HostBridge
from ello.services.permissions import PermissionEngine
from ello.services.runs.journal import SessionJournalMessageLog
from ello.skills_builtin import BUILTIN_SKILLS_ROOT
from ello_agent import MessageSource
from ello_agent.environment import LocalEnvironment
from ello_agent.memory import MemoryIndexSource, MemoryStore

if TYPE_CHECKING:
    from ello.assembly.bridges import GitServiceCheckpointAdapter, HarnessRegistryRunner


@dataclass(slots=True, frozen=True)
class BaseRegistries:
    """阶段 2 基础注册表集合（不含依赖领域服务后才构造的 Runner/Checkpoint/BridgeDeps）。"""

    token_registry: RunTokenRegistry
    harness_registry: HarnessRegistry
    skill_probe_service: SkillProbeService
    adapter_registry: AdapterRegistry
    permission_engine: PermissionEngine
    host_bridge: HostBridge
    host_router: ExecutionHostRouter
    browser_driver: AgentBrowserDriver
    headless_browser_pool: HeadlessBrowserPool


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


def build_harness_registry(
    settings: Settings,
    core: CoreResources,
    *,
    environ: Mapping[str, str],
    paths: Paths | None = None,
) -> HarnessRegistry:
    """构造四大执行 Harness（native/claude/codex/agy）并注册至统一 ``HarnessRegistry``。"""
    native_skill_roots: tuple[str, ...] = (
        (str(BUILTIN_SKILLS_ROOT), str(paths.home / "skills")) if paths is not None else (str(BUILTIN_SKILLS_ROOT),)
    )

    def _memory_sources_factory(request: HarnessRunRequest) -> tuple[MessageSource, ...]:
        if not settings.memory.enabled or paths is None:
            return ()
        bot_mem_dir = paths.home / "bots" / request.bot_id / "memory"
        if not bot_mem_dir.is_dir():
            return ()
        store = MemoryStore(bot_mem_dir)
        env = LocalEnvironment(request.boundary.cwd, roots=request.boundary.roots)
        return (
            MemoryIndexSource(
                store,
                env,
                feedback_max_chars=settings.memory.feedback_max_chars,
            ),
        )

    def _message_log_factory(request: HarnessRunRequest) -> SessionJournalMessageLog:
        skip_ids = frozenset(item.input_id for item in request.inputs if item.input_id)
        return SessionJournalMessageLog(
            core.session_journal,
            session_id=request.session_id,
            run_id=request.run_id,
            skip_input_ids=skip_ids,
        )

    native = NativeHarness(
        model_resolver=core.model_resolver,
        session_store=core.session_store,
        client_pool=core.model_client_pool,
        memory_sources_factory=_memory_sources_factory,
        message_log_factory=_message_log_factory,
        skill_roots=native_skill_roots,
        credential_filter=core.credential_filter,
        redactor=core.redactor,
        compaction_policy=settings.context,
        tracing=core.tracing,
    )
    claude = ClaudeHarness(
        binary=settings.harness.claude_code.bin,
        credential_filter=core.credential_filter,
        redactor=core.redactor,
        extra_env_pass=settings.harness.claude_code.env_pass,
        environ=environ,
        tracing=core.tracing,
    )
    codex = CodexHarness(
        credential_filter=core.credential_filter,
        redactor=core.redactor,
        tracing=core.tracing,
    )
    agy = AgyHarness(
        binary=settings.harness.antigravity.bin,
        credential_filter=core.credential_filter,
        redactor=core.redactor,
        extra_env_pass=settings.harness.antigravity.env_pass,
        prefer_acp=settings.harness.antigravity.prefer_acp,
        handshake_timeout_seconds=settings.harness.antigravity.handshake_timeout_seconds,
        shared_server_idle_seconds=settings.harness.antigravity.shared_server_idle_seconds,
        realtime_hub=core.realtime_hub,
        tracing=core.tracing,
    )
    return HarnessRegistry((native, claude, codex, agy), realtime_hub=core.realtime_hub)


def build_base_registries(
    paths: Paths,
    settings: Settings,
    core: CoreResources,
    lifespan: LifespanCoordinator,
    *,
    environ: Mapping[str, str],
) -> BaseRegistries:
    """阶段 2：装配单 Run 令牌表、Harness/Skill/Connector 注册表、权限引擎与宿主浏览器驱动。"""
    token_registry = RunTokenRegistry()
    harness_registry = build_harness_registry(settings, core, environ=environ, paths=paths)
    skill_probe_service = SkillProbeService(
        personal_roots=(paths.home / "skills",),
        include_builtin=True,
    )
    adapter_registry = AdapterRegistry()
    register_builtin_adapters(adapter_registry)
    permission_engine = PermissionEngine()

    # HostBridge 与 BrowserDriver 均持有 lifespan/redactor 引用，确保停机排水期不再接受新宿主连接或泄露凭据
    host_bridge = HostBridge(ws_manager=core.realtime_hub.ws, hub=core.realtime_hub, lifespan=lifespan)
    host_router = ExecutionHostRouter(host_bridge)
    browser_driver = AgentBrowserDriver(redactor=core.redactor)
    headless_browser_pool = HeadlessBrowserPool(ello_home=paths.home, driver=browser_driver)

    return BaseRegistries(
        token_registry=token_registry,
        harness_registry=harness_registry,
        skill_probe_service=skill_probe_service,
        adapter_registry=adapter_registry,
        permission_engine=permission_engine,
        host_bridge=host_bridge,
        host_router=host_router,
        browser_driver=browser_driver,
        headless_browser_pool=headless_browser_pool,
    )


def finalize_runtime_registries(
    base: BaseRegistries,
    *,
    harness_runner: HarnessRegistryRunner,
    git_checkpoint_adapter: GitServiceCheckpointAdapter,
    internal_bridge_deps: InternalBridgeDependencies,
) -> RuntimeRegistries:
    """合成阶段 2 基础注册表与阶段 3 桥接适配器为不可变 ``RuntimeRegistries``。"""
    return RuntimeRegistries(
        token_registry=base.token_registry,
        harness_registry=base.harness_registry,
        skill_probe_service=base.skill_probe_service,
        adapter_registry=base.adapter_registry,
        permission_engine=base.permission_engine,
        harness_runner=harness_runner,
        git_checkpoint_adapter=git_checkpoint_adapter,
        host_bridge=base.host_bridge,
        host_router=base.host_router,
        browser_driver=base.browser_driver,
        internal_bridge_deps=internal_bridge_deps,
    )


__all__ = [
    "BaseRegistries",
    "RuntimeRegistries",
    "build_base_registries",
    "build_harness_registry",
    "finalize_runtime_registries",
]
