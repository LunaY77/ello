# pyright: strict
"""NativeHarness：直接构建在纯内核 `ello_agent` 之上的进程内执行适配器。

核心能力：
- 纯 `AgentSpec` + 共享 `ModelClientPool` + `DagJsonlSessionStore`（JSONL v4）；
- 通过 `ApprovalBridge` 桥接为 `ToolGate`（零循环依赖权限服务）；
- 显式状态机（`pending -> starting -> streaming -> closing`），零死锁取消；
- 7 行精确上下文构成分解（`precision="exact"`）；
- `MODEL_UNAVAILABLE` 结构化守卫与可选 `fallback_model` 自动降级。
"""

from __future__ import annotations

import os
from collections.abc import Callable, Sequence
from typing import TYPE_CHECKING

from ello.core.errors import ModelUnavailableError
from ello.services.realtime import SecretRedactor
from ello.tracing.context import W3CTraceContext, inject_trace_env
from ello_agent import Agent, AgentConfig, AgentRuntime, AgentSpec, CompactionPolicy, MessageSource
from ello_agent.context import MessageLog, estimate_tokens
from ello_agent.environment import LocalEnvironment
from ello_agent.errors import CompactionError, ModelConfigError
from ello_agent.models import ModelClientPool, ModelResolver, ResolvedModel
from ello_agent.session import DagJsonlSessionStore
from ello_agent.tools import AnyTool

from ._native_models import discover_native_models
from .base import (
    CredentialFilter,
    HarnessCapabilities,
    HarnessCompactRequest,
    HarnessCompactResult,
    HarnessConcurrencyGate,
    HarnessForkRequest,
    HarnessForkResult,
    HarnessFullAccessForbiddenError,
    HarnessId,
    HarnessProbeResult,
    HarnessRunHandle,
    HarnessRunRequest,
    ModelCapabilitySchema,
    build_run_scoped_env,
    prepend_ello_bin_to_path,
    resolve_w3c_trace_context,
)
from .native_context import DEFAULT_NATIVE_COMMANDS, JsonlSessionStoreV4, PooledResolver
from .native_control_tools import NativeControlPlanePorts, build_native_control_tools
from .native_handle import NativeRunHandle

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing


class NativeHarness:
    """纯内核 `ello_agent` 进程内执行适配器。"""

    id: HarnessId = "native"

    def __init__(
        self,
        *,
        model_resolver: ModelResolver,
        session_store: DagJsonlSessionStore,
        client_pool: ModelClientPool | None = None,
        models: Sequence[ModelCapabilitySchema] = (),
        extra_tools: Sequence[AnyTool] = (),
        memory_sources_factory: Callable[[HarnessRunRequest], Sequence[MessageSource]] | None = None,
        message_log_factory: Callable[[HarnessRunRequest], MessageLog] | None = None,
        skill_roots: Sequence[str] = (),
        credential_filter: CredentialFilter | None = None,
        redactor: SecretRedactor | None = None,
        concurrency_gate: HarnessConcurrencyGate | None = None,
        compaction_policy: CompactionPolicy | None = None,
        tracing: Tracing | None = None,
        control_ports: NativeControlPlanePorts | None = None,
    ) -> None:
        self._client_pool = client_pool or ModelClientPool()
        self._owns_pool = client_pool is None
        self._raw_resolver = model_resolver
        self._resolver = PooledResolver(model_resolver, self._client_pool)
        self._session_store = session_store
        self._explicit_models: tuple[ModelCapabilitySchema, ...] | None = tuple(models) if models else None
        self._models = self._explicit_models if self._explicit_models is not None else ()
        self._base_extra_tools: tuple[AnyTool, ...] = tuple(extra_tools)
        control_tools = build_native_control_tools(control_ports) if control_ports is not None else ()
        self._extra_tools = (*self._base_extra_tools, *control_tools)
        self._memory_sources_factory = memory_sources_factory
        self._message_log_factory = message_log_factory
        self._skill_roots = tuple(skill_roots)
        self._credential_filter = credential_filter or CredentialFilter()
        self._redactor = self._credential_filter.build_redactor(redactor)
        self._concurrency_gate = concurrency_gate or HarnessConcurrencyGate("native")
        self._compaction_policy = compaction_policy or CompactionPolicy()
        self._tracing = tracing

    @property
    def tracing(self) -> Tracing | None:
        """可选绑定的 Tracing 管线（未配置时为 None，零开销降级）。"""
        return self._tracing

    @property
    def client_pool(self) -> ModelClientPool:
        """当前适配器持有的共享 `ModelClientPool`。"""
        return self._client_pool

    @property
    def session_store(self) -> DagJsonlSessionStore:
        """当前适配器绑定的 DAG JSONL v4 会话存储。"""
        return self._session_store

    @property
    def redactor(self) -> SecretRedactor:
        """当前适配器绑定的输出脱敏器。"""
        return self._redactor

    @property
    def extra_tools(self) -> tuple[AnyTool, ...]:
        """额外挂载的宿主工具列表。"""
        return self._extra_tools

    def bind_control_ports(self, ports: NativeControlPlanePorts) -> None:
        """在应用阶段 3 业务服务就绪后注入进程内控制面直连工具集。"""
        self._extra_tools = (*self._base_extra_tools, *build_native_control_tools(ports))

    @property
    def compaction_policy(self) -> CompactionPolicy:
        """当前适配器绑定的压缩策略。"""
        return self._compaction_policy

    @property
    def concurrency_gate(self) -> HarnessConcurrencyGate:
        """当前适配器的并发门禁。"""
        return self._concurrency_gate

    def build_env(
        self,
        request: HarnessRunRequest,
        *,
        active_trace: W3CTraceContext | None = None,
    ) -> dict[str, str]:
        """构造经过 `CredentialFilter` 清洗的运行环境，并经 `inject_trace_env()` 注入 W3C 追踪变量。"""
        base_env = dict(request.boundary.env) if request.boundary.env else dict(os.environ)
        resolved_trace = resolve_w3c_trace_context(request, active_override=active_trace)
        overrides: dict[str, str] = inject_trace_env(build_run_scoped_env(request), resolved_trace)
        sanitized = self._credential_filter.sanitize(base_env, explicit_overrides=overrides)
        sanitized["PATH"] = prepend_ello_bin_to_path(sanitized.get("PATH"))
        return sanitized

    def redactor_for_request(self, request: HarnessRunRequest) -> SecretRedactor:
        """构造包含当前 Run 临时 `run_token` 的输出脱敏器。"""
        if not request.run_token:
            return self._redactor
        return self._credential_filter.build_redactor(self._redactor, extra_secrets=(request.run_token,))

    def build_memory_sources(self, request: HarnessRunRequest) -> tuple[MessageSource, ...]:
        """按请求构造记忆上下文消息源集合。"""
        if self._memory_sources_factory is None:
            return ()
        return tuple(self._memory_sources_factory(request))

    @property
    def has_message_log_factory(self) -> bool:
        """是否已装配统一 `SessionJournal` 单写者消息日志工厂。"""
        return self._message_log_factory is not None

    def build_message_log(self, request: HarnessRunRequest) -> MessageLog | None:
        """按请求构造经 `SessionJournal` 落盘的单写者 `MessageLog`。"""
        if self._message_log_factory is None:
            return None
        return self._message_log_factory(request)

    def capabilities(self) -> HarnessCapabilities:
        """返回 NativeHarness 的完整能力矩阵。"""
        return HarnessCapabilities(
            streaming_text=True,
            streaming_reasoning=True,
            streaming_tool_events=True,
            live_steer=True,
            mid_run_model_switch=True,
            native_fork_at_head=True,
            native_fork_any_node=True,
            native_rewind_any_node=True,
            native_compact=True,
            inline_tool_approval=True,
            exact_context_breakdown=True,
            prompt_suggestions=False,
            supports_smart_auto=True,
        )

    async def probe(self) -> HarnessProbeResult:
        """探测 NativeHarness 模型目录与能力 Schema（支持从 `config.toml` / `models.json` 动态发现）。"""
        models = (
            self._explicit_models
            if self._explicit_models is not None
            else await discover_native_models(self._raw_resolver, provider_commands=DEFAULT_NATIVE_COMMANDS)
        )
        self._models = models
        return HarnessProbeResult(
            harness_id="native",
            installed=True,
            healthy=True,
            auth_mode="api_key",
            cli_version="in-process",
            latest_version=None,
            upgrade_available=False,
            upgrade_hint=None,
            capabilities=self.capabilities(),
            models=models,
            provider_commands=DEFAULT_NATIVE_COMMANDS,
            skill_roots=self._skill_roots,
        )

    def _catalog_entry(self, model_id: str) -> ModelCapabilitySchema | None:
        for schema in self._models:
            if schema.model_id == model_id:
                return schema
        return None

    async def _try_resolve_model(self, model_ref: str) -> ResolvedModel | None:
        entry = self._catalog_entry(model_ref)
        if entry is not None and not entry.available:
            return None
        try:
            return await self._resolver.resolve(model_ref)
        except ModelConfigError:
            return None

    async def _resolve_effective_model(self, request: HarnessRunRequest) -> tuple[str, ResolvedModel]:
        requested = request.model or request.agent_spec.model or "primary"
        fallback = request.fallback_model

        resolved = await self._try_resolve_model(requested)
        if resolved is not None:
            return requested, resolved

        if request.auto_fallback and fallback:
            fallback_resolved = await self._try_resolve_model(fallback)
            if fallback_resolved is not None:
                return fallback, fallback_resolved

        raise ModelUnavailableError(
            model=requested,
            fallback_model=fallback,
            in_place_handoff_allowed=True,
        )

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """前置校验权限基线与模型可用性后，启动进程内 `NativeRunHandle`。"""
        if request.permission_mode == "full_access" and not request.boundary.allow_full_access:
            raise HarnessFullAccessForbiddenError(harness="native")
        effective_model, resolved = await self._resolve_effective_model(request)
        return NativeRunHandle(self, request, effective_model=effective_model, resolved_model=resolved)

    async def fork(self, request: HarnessForkRequest) -> HarnessForkResult:
        """基于 DAG JSONL v4 执行任意历史节点或 HEAD 的零拷贝分叉。"""
        await self._session_store.fork(
            request.source_session_id,
            new_session_id=request.new_session_id,
            up_to_node_id=request.up_to_node_id,
        )
        return HarnessForkResult(
            new_session_id=request.new_session_id,
            fork_mode="native",
            new_harness_ref=None,
            cli_resume_command=None,
            handoff_required=False,
        )

    async def compact(self, request: HarnessCompactRequest) -> HarnessCompactResult:
        """基于当前 v4 活跃链真正执行底层 `Agent.compact()` 并持久化 Checkpoint 与 WorkingLedger。"""
        ctx_state = await self._session_store.build_context_state(request.session_id)
        if not ctx_state.messages:
            return HarnessCompactResult(compacted=False, tokens_before=0, tokens_after=0)
        tokens_before_est = estimate_tokens(ctx_state.messages)
        writer, _ = await self._session_store.open(request.session_id)
        env = LocalEnvironment(request.boundary.cwd, roots=request.boundary.roots)
        try:
            model_ref = ctx_state.params.model or "primary"
            runtime = AgentRuntime(
                model_resolver=self._resolver,
                client_pool=self._client_pool,
                compaction=self._compaction_policy,
            )
            agent = Agent(
                AgentSpec(name="compact", model=model_ref, tools=()),
                runtime,
                config=AgentConfig(
                    environment=env,
                    log=writer,
                    history=ctx_state.messages,
                    checkpoint=ctx_state.checkpoint,
                    pruned_before=ctx_state.pruned_before,
                    message_node_ids=ctx_state.message_node_ids,
                    session_id=request.session_id,
                ),
            )
            try:
                compacted_event = await agent.compact(request.instructions)
                await writer.sync()
                checkpoint = agent.context.last_checkpoint
                return HarnessCompactResult(
                    compacted=True,
                    tokens_before=compacted_event.tokens_before,
                    tokens_after=compacted_event.tokens_after,
                    summary=checkpoint.summary if checkpoint is not None else None,
                )
            except CompactionError as exc:
                return HarnessCompactResult(
                    compacted=False,
                    tokens_before=tokens_before_est,
                    tokens_after=tokens_before_est,
                    summary=exc.message,
                )
            finally:
                await agent.aclose()
        finally:
            try:
                await writer.close()
            finally:
                await env.aclose()

    async def aclose(self) -> None:
        """释放共享模型连接池与解析器资源。"""
        await self._resolver.aclose()
        if self._owns_pool:
            await self._client_pool.aclose()


__all__ = [
    "DEFAULT_NATIVE_COMMANDS",
    "JsonlSessionStoreV4",
    "NativeHarness",
    "NativeRunHandle",
]
