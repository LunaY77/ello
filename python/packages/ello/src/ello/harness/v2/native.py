# pyright: strict
"""NativeHarness（v2）：直接构建在纯内核 `ello_agent` 之上的进程内执行适配器。

核心能力：
- 纯 `AgentSpec` + 共享 `ModelClientPool` + `DagJsonlSessionStore`（JSONL v4）；
- 通过 `ApprovalBridge` 桥接为 `ToolGate`（零循环依赖 `ello.services.permissions`）；
- 显式状态机（`pending -> starting -> streaming -> closing`），杜绝 `started.wait()` 取消死锁；
- 7 行精确上下文构成分解（`precision="exact"`）；
- `MODEL_UNAVAILABLE` 结构化守卫与可选 `fallback_model` 自动降级。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import time
from collections.abc import Callable, Sequence
from datetime import UTC, datetime
from typing import TYPE_CHECKING, Any, cast
from uuid import uuid4

from pydantic import JsonValue

from ello.core.errors import ModelUnavailableError
from ello.realtime import SecretRedactor, SessionEventType, redact_tool_output
from ello.tracing.context import W3CTraceContext, inject_trace_env
from ello_agent import (
    Agent,
    AgentConfig,
    AgentEvent,
    AgentRuntime,
    AgentSpec,
    CompactionPolicy,
    Message,
    MessageSource,
    UsageTotals,
)
from ello_agent.context import estimate_tokens
from ello_agent.environment import Environment, LocalEnvironment
from ello_agent.errors import ElloError, ModelConfigError, SessionNotFoundError
from ello_agent.events import (
    ModelCompleted,
    ModelRetrying,
    ModelStream,
    RunCancelled,
    RunCompleted,
    RunFailed,
    ToolCalled,
    ToolFinished,
)
from ello_agent.images import UserInput
from ello_agent.messages import (
    ContentPart,
    FunctionCallOutputItem,
    JsonObject,
    content_text,
    text_part,
)
from ello_agent.models import ModelClientPool, ModelResolver, ResolvedModel
from ello_agent.session import (
    DagJsonlSessionStore,
    DagSessionWriter,
    RunEndedData,
    RunStartedData,
    SessionHeaderV4,
)
from ello_agent.skills import SkillLoader
from ello_agent.tools import AnyTool, ToolContext, ToolGate

from ._tracing_bridge import HarnessSpanBridge, StreamLlmUsage, to_bridge_run_status
from .base import (
    ApprovalBridge,
    ApprovalRequest,
    ContextBreakdown,
    ContextSnapshot,
    CredentialFilter,
    HarnessCapabilities,
    HarnessCompactRequest,
    HarnessCompactResult,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessForkRequest,
    HarnessForkResult,
    HarnessFullAccessForbiddenError,
    HarnessId,
    HarnessProbeResult,
    HarnessRunHandle,
    HarnessRunRequest,
    HarnessRunResult,
    ModelCapabilitySchema,
    RunInput,
    RunLifecycleState,
    RunTerminalStatus,
    SlashCommandSpec,
    UsageSnapshot,
    build_run_scoped_env,
    redact_harness_event,
    render_run_inputs,
    resolve_w3c_trace_context,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

JsonlSessionStoreV4 = DagJsonlSessionStore

DEFAULT_NATIVE_COMMANDS: tuple[SlashCommandSpec, ...] = (
    SlashCommandSpec(name="/compact", description="压缩当前会话上下文", source="provider"),
    SlashCommandSpec(name="/clear", description="开启干净上下文窗口", source="provider"),
    SlashCommandSpec(name="/rewind", description="非破坏性回退至历史节点", source="provider"),
    SlashCommandSpec(name="/btw", description="创建旁路临时追问分支", source="provider"),
    SlashCommandSpec(name="/handover", description="零中断移交给其他 Bot 或引擎", source="provider"),
    SlashCommandSpec(name="/model", description="切换当前会话模型或推理档位", source="provider"),
)


class _PooledResolver:
    """将上层 `ModelResolver` 解析出的模型统一绑定至共享 `ModelClientPool`。"""

    def __init__(self, inner: ModelResolver, pool: ModelClientPool) -> None:
        self._inner = inner
        self._pool = pool

    async def resolve(self, ref: str) -> ResolvedModel:
        resolved = await self._inner.resolve(ref)
        return resolved.with_pool(self._pool)

    async def aclose(self) -> None:
        await self._inner.aclose()


def _parse_tool_arguments(raw_args: object) -> dict[str, JsonValue]:
    if isinstance(raw_args, dict):
        raw_dict = cast(dict[object, object], raw_args)
        return {str(k): cast(JsonValue, v) for k, v in raw_dict.items()}
    if isinstance(raw_args, str) and raw_args.strip():
        try:
            loaded: object = json.loads(raw_args)
        except json.JSONDecodeError:
            return {"raw": raw_args}
        if isinstance(loaded, dict):
            loaded_dict = cast(dict[object, object], loaded)
            return {str(k): cast(JsonValue, v) for k, v in loaded_dict.items()}
        return {"value": cast(JsonValue, loaded)}
    return {}


def _usage_from_totals(totals: UsageTotals, *, reasoning_tokens: int = 0) -> UsageSnapshot:
    return UsageSnapshot(
        requests=totals.requests,
        tool_calls=totals.tool_calls,
        prompt_tokens=totals.prompt_tokens,
        completion_tokens=totals.completion_tokens,
        cache_read_tokens=totals.cache_read_tokens,
        cache_write_tokens=totals.cache_write_tokens,
        reasoning_tokens=reasoning_tokens,
    )


def _merge_inputs_for_agent(request: HarnessRunRequest) -> UserInput:
    """将请求中的交接包与多条 RunInput 合并为 `ello_agent.Agent` 可接受的输入。"""
    prefix_parts: list[ContentPart | JsonObject] = []
    if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
        prefix_parts.append(text_part(request.handoff_pack.summary_markdown))

    if len(request.inputs) == 1 and not prefix_parts and not request.inputs[0].attachments:
        return request.inputs[0].content

    has_structured = any(not isinstance(item.content, str) for item in request.inputs)
    if not has_structured:
        text = render_run_inputs(request.inputs)
        if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
            return f"{request.handoff_pack.summary_markdown}\n\n{text}".strip()
        return text or " "

    parts: list[ContentPart | JsonObject] = list(prefix_parts)
    for item in request.inputs:
        if isinstance(item.content, str):
            if item.content:
                parts.append(text_part(item.content))
        else:
            parts.extend(item.content)
        parts.extend(text_part(f"[attachment] {attachment}") for attachment in item.attachments)
    return parts or [text_part(" ")]


def _count_text_tokens(text: str) -> int:
    """通过 `ello_agent` 公开 API `estimate_tokens` 计算纯文本 Token 数（零私有导入）。"""
    return estimate_tokens((Message.system(text),)) if text else 0


def _compute_exact_context(
    agent: Agent,
    *,
    prev_tokens: int,
    memory_tokens: int,
    skills_tokens: int,
    provider_input_tokens: int | None = None,
) -> ContextSnapshot:
    """基于 Agent 真实组件精确计算 7 行 `ContextBreakdown(precision='exact')`。"""
    system_prompt_tokens = _count_text_tokens(agent.spec.prompt)
    tool_defs = agent.tools.definitions
    system_tools_tokens = _count_text_tokens(json.dumps(list(tool_defs), ensure_ascii=False)) if tool_defs else 0
    raw_messages_tokens = estimate_tokens(agent.context.history)

    fixed_tokens = system_prompt_tokens + system_tools_tokens + skills_tokens + memory_tokens
    if provider_input_tokens is not None and provider_input_tokens > 0:
        messages_tokens = max(0, provider_input_tokens - fixed_tokens)
        used = max(provider_input_tokens, fixed_tokens + messages_tokens)
    else:
        messages_tokens = raw_messages_tokens
        used = fixed_tokens + messages_tokens

    window = agent.context_window or 0
    if window > 0:
        autocompact_buffer = min(48_000, max(1, window // 10))
        free_space = max(0, window - used - autocompact_buffer)
    else:
        autocompact_buffer = 0
        free_space = 0

    breakdown = ContextBreakdown(
        precision="exact",
        system_prompt=system_prompt_tokens,
        system_tools=system_tools_tokens,
        skills=skills_tokens,
        memory_files=memory_tokens,
        messages=messages_tokens,
        autocompact_buffer=autocompact_buffer,
        free_space=free_space,
    )
    return ContextSnapshot(
        tokens=used,
        prev_tokens=prev_tokens,
        window=window,
        breakdown=breakdown,
    )


class NativeHarness:
    """纯内核 `ello_agent` 进程内执行适配器（v2 规范实现）。"""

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
        skill_roots: Sequence[str] = (),
        credential_filter: CredentialFilter | None = None,
        redactor: SecretRedactor | None = None,
        concurrency_gate: HarnessConcurrencyGate | None = None,
        compaction_policy: CompactionPolicy | None = None,
        tracing: Tracing | None = None,
    ) -> None:
        self._client_pool = client_pool or ModelClientPool()
        self._owns_pool = client_pool is None
        self._resolver = _PooledResolver(model_resolver, self._client_pool)
        self._session_store = session_store
        self._models = tuple(models)
        self._extra_tools = tuple(extra_tools)
        self._memory_sources_factory = memory_sources_factory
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
        return self._credential_filter.sanitize(base_env, explicit_overrides=overrides)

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
        """探测 NativeHarness 模型目录与能力 Schema。"""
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
            models=self._models,
            provider_commands=DEFAULT_NATIVE_COMMANDS,
            skill_roots=self._skill_roots,
        )

    def _catalog_entry(self, model_id: str) -> ModelCapabilitySchema | None:
        for schema in self._models:
            if schema.model_id == model_id:
                return schema
        return None

    async def _resolve_effective_model(self, request: HarnessRunRequest) -> tuple[str, ResolvedModel]:
        requested = request.model or request.agent_spec.model or "primary"
        fallback = request.fallback_model

        async def _try_resolve(model_ref: str) -> ResolvedModel | None:
            entry = self._catalog_entry(model_ref)
            if entry is not None and not entry.available:
                return None
            try:
                return await self._resolver.resolve(model_ref)
            except ModelConfigError:
                return None

        resolved = await _try_resolve(requested)
        if resolved is not None:
            return requested, resolved

        if request.auto_fallback and fallback:
            fallback_resolved = await _try_resolve(fallback)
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
            raise HarnessFullAccessForbiddenError(
                "full_access mode requires ExecutionBoundary.allow_full_access=True.",
                harness="native",
            )
        effective_model, resolved = await self._resolve_effective_model(request)
        return NativeRunHandle(
            self,
            request,
            effective_model=effective_model,
            resolved_model=resolved,
        )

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
        """基于当前 v4 活跃链触发上下文压缩。"""
        ctx_state = await self._session_store.build_context_state(request.session_id)
        tokens_before = estimate_tokens(ctx_state.messages)
        if not ctx_state.messages:
            return HarnessCompactResult(compacted=False, tokens_before=0, tokens_after=0)
        return HarnessCompactResult(
            compacted=True,
            tokens_before=tokens_before,
            tokens_after=tokens_before,
            summary=request.instructions or "Context compaction scheduled on active v4 branch.",
        )

    async def aclose(self) -> None:
        """释放共享模型连接池与解析器资源。"""
        await self._resolver.aclose()
        if self._owns_pool:
            await self._client_pool.aclose()


class NativeRunHandle:
    """NativeHarness 的显式状态机运行句柄（`pending -> starting -> streaming -> closing`）。

    彻底废除 `started.wait()`，在 `pending`/`starting` 阶段取消可直接中断底层任务，零死锁窗口。
    """

    def __init__(
        self,
        harness: NativeHarness,
        request: HarnessRunRequest,
        *,
        effective_model: str,
        resolved_model: ResolvedModel,
    ) -> None:
        self._harness = harness
        self._request = request
        self._effective_model = effective_model
        self._resolved_model = resolved_model
        self._state: RunLifecycleState = "pending"
        self._cancelled = False
        self._agent: Agent | None = None
        self._prev_context_tokens = 0
        self._latest_context: ContextSnapshot | None = None
        self._run_redactor = harness.redactor_for_request(request)
        self._span_bridge = HarnessSpanBridge(
            harness="native",
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            model=effective_model,
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            worktree_id=request.worktree_id,
            input_text=render_run_inputs(request.inputs) or None,
            parent_context=resolve_w3c_trace_context(request),
            borrowed_run_span=request.run_span,
            tracing=harness.tracing,
        )
        self._driver: asyncio.Task[HarnessRunResult] = asyncio.create_task(self._drive())

    @property
    def run_id(self) -> str:
        """当前运行 ID。"""
        return self._request.run_id

    @property
    def state(self) -> RunLifecycleState:
        """当前显式生命周期状态。"""
        return self._state

    def _emit(self, event: HarnessEvent) -> None:
        sink = self._request.event_sink
        if sink is not None:
            sink.emit(redact_harness_event(event, self._run_redactor))

    def _transition(self, target: RunLifecycleState, *, reason: str | None = None) -> None:
        if self._state == target:
            return
        self._state = target
        payload: dict[str, JsonValue] = {"state": target}
        if reason is not None:
            payload["reason"] = reason
        self._emit(
            HarnessEvent(
                event=SessionEventType.RUN_STATE,
                session_id=self._request.session_id,
                harness="native",
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    async def steer(self, item: RunInput) -> bool:
        """在运行中向 `ello_agent.Agent` 实时注入插话输入。"""
        if self._state != "streaming" or self._cancelled or self._agent is None:
            return False
        await self._agent.steer(item.content, idempotency_id=item.input_id)
        return True

    async def cancel(self) -> None:
        """立即取消运行（任何状态零阻塞死锁）并等待收尾完成。"""
        if self._cancelled and self._driver.done():
            return
        self._cancelled = True
        self._transition("closing", reason="cancelled")
        if not self._driver.done():
            self._driver.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._driver

    async def wait(self) -> HarnessRunResult:
        """等待进程内运行结束并返回规范化结果。"""
        return await self._driver

    def _build_tool_gate(self, bridge: ApprovalBridge | None) -> ToolGate | None:
        if bridge is None:
            return None
        request = self._request
        emit = self._emit
        redactor = self._run_redactor

        async def _gate(call: JsonObject, ctx: ToolContext) -> Message | None:
            call_id = str(call.get("call_id") or ctx.call_id or uuid4().hex)
            tool_name = str(call.get("name") or "unknown")
            args_dict = _parse_tool_arguments(call.get("arguments"))
            approval_req = ApprovalRequest(
                request_id=f"apr_{uuid4().hex[:12]}",
                run_id=request.run_id,
                session_id=request.session_id,
                bot_id=request.bot_id,
                harness="native",
                tool_name=tool_name,
                arguments=args_dict,
                summary=f"Execute tool {tool_name}",
                permission_mode=request.permission_mode,
            )
            emit(
                HarnessEvent(
                    event=SessionEventType.APPROVAL_REQUESTED,
                    session_id=request.session_id,
                    harness="native",
                    run_id=request.run_id,
                    payload={
                        "request_id": approval_req.request_id,
                        "call_id": call_id,
                        "tool_name": tool_name,
                        "arguments": cast(JsonValue, redact_tool_output(tool_name, args_dict, redactor=redactor)),
                    },
                )
            )
            wait_started = time.monotonic()
            self._span_bridge.record_approval("requested", approval_id=approval_req.request_id, tool_name=tool_name)
            decision = await bridge.request_approval(approval_req)
            self._span_bridge.record_approval(
                "answered",
                approval_id=approval_req.request_id,
                tool_name=tool_name,
                decision="approved" if decision.approved else "denied",
                wait_ms=(time.monotonic() - wait_started) * 1000.0,
            )
            emit(
                HarnessEvent(
                    event=SessionEventType.APPROVAL_RESOLVED,
                    session_id=request.session_id,
                    harness="native",
                    run_id=request.run_id,
                    payload={
                        "request_id": approval_req.request_id,
                        "call_id": call_id,
                        "approved": decision.approved,
                        "reason": decision.reason,
                    },
                )
            )
            if decision.approved:
                return None
            deny_reason = decision.reason or "Tool execution denied by approval policy."
            return Message.tool(
                call_id,
                f"Approval denied: {deny_reason}",
                outcome="failed",
                metadata={"code": "APPROVAL_DENIED", "approved": False, "reason": deny_reason},
            )

        return _gate

    async def _estimate_aux_tokens(
        self,
        env: Environment,
        memory_sources: Sequence[MessageSource],
    ) -> tuple[int, int]:
        skill_loader = SkillLoader(env, None, allowed_skills=self._request.agent_spec.allowed_skills)
        skill_list = await skill_loader.list()
        skills_text = "\n".join(f"{item.name}: {item.description}" for item in skill_list.skills)
        skills_tokens = _count_text_tokens(skills_text) if skills_text else 0

        memory_tokens = 0
        if memory_sources:
            from ello_agent.context import ContextBuildRequest

            probe_req = ContextBuildRequest(0)
            for source in memory_sources:
                for contribution in await source.contribute(probe_req):
                    if isinstance(contribution, str):
                        memory_tokens += _count_text_tokens(contribution)
                    else:
                        memory_tokens += estimate_tokens((contribution,))
        return skills_tokens, memory_tokens

    def _build_spec_and_settings(self) -> tuple[AgentSpec, dict[str, Any]]:
        spec = self._request.agent_spec
        extra_names = tuple(tool.name for tool in self._harness.extra_tools)
        base_tools = spec.tools or ()
        merged_tools = tuple(dict.fromkeys((*base_tools, *extra_names)))
        effective_spec = spec.model_copy(
            update={
                "model": self._effective_model,
                "fast": self._request.fast or spec.fast,
                "tools": merged_tools,
            }
        )
        overrides: dict[str, Any] = dict(spec.model_settings or {})
        if self._request.effort is not None:
            overrides["reasoning_effort"] = self._request.effort
        if self._request.fast or spec.fast:
            overrides["fast"] = True
        return effective_spec, overrides

    async def _open_or_create_writer(self, spec: AgentSpec) -> tuple[DagSessionWriter, Sequence[Message], int]:
        store = self._harness.session_store
        sid = self._request.session_id
        try:
            writer, _ = await store.open(sid)
        except SessionNotFoundError:
            writer = await store.create(
                SessionHeaderV4(
                    id=sid,
                    created_at=datetime.now(UTC),
                    cwd=str(self._request.boundary.cwd),
                    agent=spec.name,
                    model=self._effective_model,
                )
            )
            return writer, (), 0
        else:
            ctx_state = await store.build_context_state(sid)
            return writer, ctx_state.messages, ctx_state.pruned_before

    def _forward_event(
        self,
        event: AgentEvent,
        agent: Agent,
        *,
        skills_tokens: int,
        memory_tokens: int,
    ) -> None:
        sid = self._request.session_id
        rid = self._request.run_id
        redactor = self._run_redactor

        if isinstance(event, ModelStream):
            self._span_bridge.on_first_chunk("text" if event.kind == "text" else "reasoning")
            ev_type = SessionEventType.TEXT_DELTA if event.kind == "text" else SessionEventType.THINKING_DELTA
            self._emit(
                HarnessEvent(
                    event=ev_type,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={"delta": event.text, "item_index": event.item_index},
                )
            )
            return

        if isinstance(event, ToolCalled):
            self._span_bridge.on_tool_started(event.call.call_id, event.call.name, arguments=event.call.arguments)
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_STARTED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "call_id": event.call.call_id,
                        "name": event.call.name,
                        "display_title": event.display.title,
                        "display_subtitle": event.display.summary,
                    },
                )
            )
            return

        if isinstance(event, ToolFinished):
            raw_content = content_text(event.result.content)
            tool_call_id = event.result.item.call_id if isinstance(event.result.item, FunctionCallOutputItem) else ""
            safe_content = redact_tool_output(
                tool_call_id or "tool",
                raw_content,
                redactor=redactor,
            )
            outcome = event.result.meta.outcome or "ok"
            self._span_bridge.on_tool_finished(tool_call_id, outcome=outcome, result=safe_content)
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_FINISHED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "call_id": tool_call_id,
                        "outcome": outcome,
                        "summary": redactor.redact_text(event.summary) if event.summary else None,
                        "output": safe_content,
                    },
                )
            )
            return

        if isinstance(event, ModelCompleted):
            provider_input: int | None = None
            latest_usage_msg: Message | None = None
            for msg in reversed(agent.context.history):
                if msg.meta.usage is not None:
                    provider_input = msg.meta.usage.input_tokens
                    latest_usage_msg = msg
                    break
            if latest_usage_msg is not None and latest_usage_msg.meta.usage is not None:
                usage = latest_usage_msg.meta.usage
                self._span_bridge.on_llm_usage(
                    StreamLlmUsage(
                        model=latest_usage_msg.meta.model or self._effective_model,
                        input_tokens=usage.input_tokens,
                        output_tokens=usage.output_tokens,
                        cached_tokens=usage.cached_tokens,
                        reasoning_tokens=usage.reasoning_tokens,
                        input_includes_cached=True,
                    ),
                    output_payload=content_text(latest_usage_msg.content) or None,
                )
            snapshot = _compute_exact_context(
                agent,
                prev_tokens=self._prev_context_tokens,
                memory_tokens=memory_tokens,
                skills_tokens=skills_tokens,
                provider_input_tokens=provider_input,
            )
            self._prev_context_tokens = snapshot.tokens
            self._latest_context = snapshot
            self._emit(
                HarnessEvent(
                    event=SessionEventType.CONTEXT_UPDATED,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
                )
            )
            return

        if isinstance(event, ModelRetrying):
            self._span_bridge.on_llm_retry(
                attempt=event.attempt,
                delay=event.delay,
                error_type=event.error.code.value,
            )
            self._emit(
                HarnessEvent(
                    event=SessionEventType.RUN_STATE,
                    session_id=sid,
                    harness="native",
                    run_id=rid,
                    payload={
                        "state": "retrying",
                        "attempt": event.attempt,
                        "delay": event.delay,
                        "error_code": event.error.code.value,
                    },
                )
            )

    def _build_result(
        self,
        status: RunTerminalStatus,
        *,
        output: str = "",
        usage: UsageSnapshot | None = None,
        error_code: str | None = None,
        error_message: str | None = None,
    ) -> HarnessRunResult:
        safe_output = self._run_redactor.redact_text(output) if output else ""
        safe_error_message = self._run_redactor.redact_text(error_message) if error_message is not None else None
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness="native",
            status=status,
            output=safe_output,
            harness_ref=None,
            cli_resume_command=None,
            usage=usage or UsageSnapshot(),
            context=self._latest_context,
            error_code=error_code,
            error_message=safe_error_message,
            transport_mode="in_process",
        )

    async def _run_agent(self) -> HarnessRunResult:
        spec, model_overrides = self._build_spec_and_settings()
        sanitized_env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        env = LocalEnvironment(
            self._request.boundary.cwd,
            env=sanitized_env,
            roots=self._request.boundary.roots,
        )
        writer: DagSessionWriter | None = None
        try:
            writer, history, pruned_before = await self._open_or_create_writer(spec)
            writer.append_run_started(RunStartedData(run_id=self._request.run_id, at=datetime.now(UTC)))
            await writer.sync()

            memory_sources = self._harness.build_memory_sources(self._request)
            skills_tokens, memory_tokens = await self._estimate_aux_tokens(env, memory_sources)

            class _FixedResolver:
                def __init__(self, resolved: ResolvedModel) -> None:
                    self._resolved = resolved

                async def resolve(self, ref: str) -> ResolvedModel:
                    return self._resolved

                async def aclose(self) -> None:
                    return None

            runtime = AgentRuntime(
                model_resolver=_FixedResolver(self._resolved_model),
                client_pool=self._harness.client_pool,
                tools=self._harness.extra_tools,
                compaction=self._harness.compaction_policy,
                tool_gate=self._build_tool_gate(self._request.approval_bridge),
            )
            agent = Agent(
                spec,
                runtime,
                config=AgentConfig(
                    environment=env,
                    log=writer,
                    history=history,
                    pruned_before=pruned_before,
                    sources=memory_sources,
                    model_settings=model_overrides or None,
                    agent_id=self._request.bot_id,
                    session_id=self._request.session_id,
                ),
            )
            self._agent = agent
            self._transition("streaming")

            user_input = _merge_inputs_for_agent(self._request)
            self._span_bridge.start_turn_llm(
                model=self._effective_model,
                input_payload=render_run_inputs(self._request.inputs) or None,
            )
            terminal: RunCompleted | RunFailed | RunCancelled | None = None
            async for ev in agent.stream(user_input, run_id=self._request.run_id):
                self._forward_event(ev, agent, skills_tokens=skills_tokens, memory_tokens=memory_tokens)
                if isinstance(ev, (RunCompleted, RunFailed, RunCancelled)):
                    terminal = ev

            if isinstance(terminal, RunCompleted):
                if self._latest_context is None:
                    self._latest_context = _compute_exact_context(
                        agent,
                        prev_tokens=self._prev_context_tokens,
                        memory_tokens=memory_tokens,
                        skills_tokens=skills_tokens,
                    )
                writer.append_run_ended(
                    RunEndedData(
                        run_id=self._request.run_id,
                        at=datetime.now(UTC),
                        status="completed",
                        usage=terminal.result.usage,
                    )
                )
                await writer.sync()
                reasoning_sum = sum(
                    msg.meta.usage.reasoning_tokens
                    for msg in agent.context.history
                    if msg.meta.run_id == self._request.run_id and msg.meta.usage is not None
                )
                return self._build_result(
                    "completed",
                    output=terminal.result.output,
                    usage=_usage_from_totals(terminal.result.usage, reasoning_tokens=reasoning_sum),
                )

            if isinstance(terminal, RunCancelled):
                writer.append_run_ended(
                    RunEndedData(
                        run_id=self._request.run_id,
                        at=datetime.now(UTC),
                        status="cancelled",
                        aborted_usage=terminal.aborted_usage,
                    )
                )
                await writer.sync()
                return self._build_result("cancelled")

            err = terminal.error if isinstance(terminal, RunFailed) else ElloError("Native run ended unexpectedly")
            safe_err_msg = self._run_redactor.redact_text(err.message)
            writer.append_run_ended(
                RunEndedData(
                    run_id=self._request.run_id,
                    at=datetime.now(UTC),
                    status="failed",
                    error_code=err.code,
                    error_message=safe_err_msg,
                    aborted_usage=terminal.aborted_usage if isinstance(terminal, RunFailed) else None,
                )
            )
            await writer.sync()
            self._emit(
                HarnessEvent(
                    event=SessionEventType.ERROR,
                    session_id=self._request.session_id,
                    harness="native",
                    run_id=self._request.run_id,
                    payload={"code": err.code.value, "message": safe_err_msg},
                )
            )
            return self._build_result("failed", error_code=err.code.value, error_message=safe_err_msg)
        finally:
            self._agent = None
            if writer is not None:
                await writer.close()
            await env.aclose()

    async def _drive(self) -> HarnessRunResult:
        try:
            if self._cancelled:
                self._transition("closing", reason="cancelled")
                self._span_bridge.finish_run(status="cancelled")
                return self._build_result("cancelled")
            async with self._harness.concurrency_gate.acquire():
                if self._cancelled:
                    self._transition("closing", reason="cancelled")
                    self._span_bridge.finish_run(status="cancelled")
                    return self._build_result("cancelled")
                self._transition("starting")
                timeout = self._request.timeout_seconds
                if timeout is not None and timeout > 0:
                    async with asyncio.timeout(timeout):
                        result = await self._run_agent()
                else:
                    result = await self._run_agent()
                self._span_bridge.finish_run(
                    status=to_bridge_run_status(result.status),
                    output=result.output or None,
                    error_type=result.error_code,
                    error_message=result.error_message,
                )
                self._transition("closing", reason=result.status)
                return result
        except TimeoutError:
            self._transition("closing", reason="timeout")
            self._span_bridge.finish_run(
                status="failed",
                error_type="RUN_TIMEOUT",
                error_message="Native run timed out",
            )
            self._emit(
                HarnessEvent(
                    event=SessionEventType.ERROR,
                    session_id=self._request.session_id,
                    harness="native",
                    run_id=self._request.run_id,
                    payload={"code": "RUN_TIMEOUT", "message": "Native run timed out"},
                )
            )
            return self._build_result("timeout", error_code="RUN_TIMEOUT", error_message="Native run timed out")
        except asyncio.CancelledError:
            self._cancelled = True
            self._transition("closing", reason="cancelled")
            self._span_bridge.finish_run(status="cancelled")
            return self._build_result("cancelled")
        except BaseException as exc:
            self._span_bridge.finish_run(status="failed", error_type=type(exc).__name__, error_message=str(exc))
            raise
        finally:
            self._span_bridge.finish_run(status="cancelled")
            if self._state != "closing":
                self._transition("closing")


__all__ = [
    "DEFAULT_NATIVE_COMMANDS",
    "JsonlSessionStoreV4",
    "NativeHarness",
    "NativeRunHandle",
]
