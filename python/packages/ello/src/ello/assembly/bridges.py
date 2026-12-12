# pyright: strict
"""Ello 装配层解耦端口桥接：连接 RunScheduler、HarnessRegistry、InternalBridge、Inbox、Memory 与 Connector。"""

from __future__ import annotations

import asyncio
from collections.abc import Callable, Mapping, Sequence
from pathlib import Path
from typing import Literal, cast

from pydantic import JsonValue, ValidationError

from ello.api.internal import (
    AskCreatedItem,
    AskResolution,
    AskResolutionStatus,
    MemoryScope,
    RunTokenRegistry,
)
from ello.assembly.context_pack import BotContextPackBuilder
from ello.core.database import Database
from ello.core.errors import InvalidRequestError, ResourceNotFoundError
from ello.core.logging import log
from ello.models.enums import ID_PREFIX_RUN_QUEUE, SessionPermissionMode, generate_id
from ello.models.enums import ContextBreakdown as DbContextBreakdown
from ello.services.bots import BotProjectRepository, BotRepository
from ello.services.connectors import InboundAttachment
from ello.services.harness import (
    ApprovalDecision,
    ApprovalRequest,
    ExecutionBoundary,
    HandoffPack,
    HarnessEvent,
    HarnessFullAccessForbiddenError,
    HarnessRegistry,
    HarnessRunHandle,
    HarnessRunRequest,
    HarnessRunResult,
    HarnessToolsPolicy,
    PermissionMode,
    RunInput,
    SkillProbeService,
    TraceContext,
)
from ello.services.harness.multimodal import stage_run_inputs_sync
from ello.services.inbox import (
    ChoiceInboxPayload,
    ChoiceOption,
    ChoiceResolution,
    CmdInboxPayload,
    CmdResolution,
    DurableResumeEvent,
    InboxService,
)
from ello.services.memory import MemoryCoordinator
from ello.services.permissions import PermissionAction, PermissionEngine, PermissionPolicy, RiskMetadata
from ello.services.permissions.classifier import BROWSER_ALL_TOOLS, SHELL_TOOLS
from ello.services.realtime.session_bus import HARNESS_IDS, HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    HarnessUsage,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
)
from ello.services.runs.ports import HarnessRunHandle as SchedulerRunHandle
from ello.services.sessions import MessageIngressRequest, SessionCreateRequest, SessionManager, TextSegment
from ello.services.workbench import ensure_session_scratch_dir
from ello.services.workspace.git import GitService
from ello.services.workspace.repository import ProjectRepository, WorktreeRepository
from ello_agent import AgentSpec
from ello_agent.memory import MemoryType
from ello_agent.models.profile import ReasoningEffort

_VALID_PERMISSION_MODES: frozenset[str] = frozenset({"ask", "accept_edits", "smart_auto", "full_access"})
_VALID_EFFORTS: frozenset[str] = frozenset({"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"})


def _as_permission_mode(raw: str) -> PermissionMode:
    if raw in _VALID_PERMISSION_MODES:
        return cast(PermissionMode, raw)
    return "accept_edits"


def _as_effort(raw: str | None) -> ReasoningEffort | None:
    if raw is not None and raw in _VALID_EFFORTS:
        return cast(ReasoningEffort, raw)
    return None


def _as_harness_id(raw: str) -> HarnessId:
    if raw in HARNESS_IDS:
        return cast(HarnessId, raw)
    return "native"


class _RunContextEventSink:
    """将 `HarnessEvent` 适配转发至 `RunExecutionContext.emit`。"""

    def __init__(self, ctx: RunExecutionContext) -> None:
        self._ctx = ctx

    def emit(self, event: HarnessEvent) -> None:
        self._ctx.emit(event.event, event.payload)


def _parse_cmd_resolution(raw: Mapping[str, JsonValue] | CmdResolution | None) -> CmdResolution | None:
    if isinstance(raw, CmdResolution):
        return raw
    if not isinstance(raw, Mapping):
        return None
    normalized = {key: val for key, val in raw.items() if key != "outcome"}
    try:
        return CmdResolution.model_validate(normalized)
    except ValidationError as exc:
        log.warning(
            "审批桥接收到非法的 CmdResolution 载荷",
            event_name="approval_bridge_invalid_cmd_resolution",
            error=str(exc),
        )
        return None


def _parse_choice_resolution(raw: Mapping[str, JsonValue] | ChoiceResolution | None) -> ChoiceResolution | None:
    if isinstance(raw, ChoiceResolution):
        return raw
    if not isinstance(raw, Mapping):
        return None
    normalized = {key: val for key, val in raw.items() if key != "outcome"}
    try:
        return ChoiceResolution.model_validate(normalized)
    except ValidationError as exc:
        log.warning(
            "Ask 端口收到非法的 ChoiceResolution 载荷",
            event_name="ask_port_invalid_choice_resolution",
            error=str(exc),
        )
        return None


def _resolve_choice_label(payload: Mapping[str, JsonValue], option_id: str) -> str:
    raw_options = payload.get("options")
    if not isinstance(raw_options, list):
        return option_id
    for entry in raw_options:
        if not isinstance(entry, dict):
            continue
        if entry.get("id") == option_id:
            label = entry.get("label")
            if isinstance(label, str) and label:
                return label
    return option_id


class _InboxApprovalBridge:
    """将各 Harness 的工具审批/决策请求统一桥接至 `PermissionEngine` + `InboxService` 内联挂起。"""

    def __init__(
        self,
        *,
        permission_engine: PermissionEngine,
        inbox_service: InboxService,
        policy: PermissionPolicy,
    ) -> None:
        self._engine = permission_engine
        self._inbox = inbox_service
        self._policy = policy

    async def request_approval(self, request: ApprovalRequest) -> ApprovalDecision:
        mode = _as_permission_mode(request.permission_mode)
        raw_cwd = request.risk_meta.get("cwd")
        cwd_str = raw_cwd if isinstance(raw_cwd, str) else ""
        raw_target = request.risk_meta.get("target_path")
        target_paths = (raw_target,) if isinstance(raw_target, str) and raw_target else ()
        risk_meta = RiskMetadata(
            target_paths=target_paths,
            url_origin=(
                str(request.risk_meta.get("url_origin"))
                if isinstance(request.risk_meta.get("url_origin"), str)
                else None
            ),
            app_bundle_id=(
                str(request.risk_meta.get("app_bundle_id"))
                if isinstance(request.risk_meta.get("app_bundle_id"), str)
                else None
            ),
            requires_foreground=bool(request.risk_meta.get("requires_foreground", False)),
        )
        decision = await self._engine.decide(
            self._policy,
            mode,
            request.tool_name,
            request.arguments,
            risk_meta,
            raise_on_l3=False,
        )
        if decision.action == PermissionAction.ALLOW:
            return ApprovalDecision(approved=True, reason=decision.reason)
        if decision.action != PermissionAction.ASK:
            # 显式拦截 DENY 与 HARD_BLOCKED_L3（不可绕过安全红线），绝不穿透至 Inbox
            return ApprovalDecision(approved=False, reason=decision.reason)

        cmd_payload = CmdInboxPayload(
            tool=request.tool_name,
            command_or_args=dict(request.arguments),
            cwd=cwd_str,
            risk_level=decision.risk_level.value,
        )
        # 并发槽位释放与重获由 InboxService(slot_release=SchedulerSlotAdapter) 单一托管，避免双重释放
        resolved = await self._inbox.suspend_and_wait(
            kind="cmd",
            bot_id=request.bot_id,
            title=request.summary or f"Approve {request.tool_name}",
            payload=cmd_payload,
            session_id=request.session_id,
            run_id=request.run_id,
            call_id=request.request_id,
            summary=request.summary,
            harness=request.harness,
        )
        cmd_res = _parse_cmd_resolution(resolved.resolution)
        if cmd_res is not None:
            return ApprovalDecision(approved=cmd_res.decision == "allow", reason=cmd_res.note or resolved.outcome)
        return ApprovalDecision(approved=False, reason="Approval not granted.")


class _WrappedHarnessRunHandle:
    """包装 `ello.services.harness.HarnessRunHandle`，在终态自动吊销单 Run 256-bit `ELLO_RUN_TOKEN`。"""

    def __init__(
        self,
        *,
        inner: HarnessRunHandle,
        run_id: str,
        session_id: str,
        ello_home: Path,
        token_registry: RunTokenRegistry,
    ) -> None:
        self._inner = inner
        self._run_id = run_id
        self._session_id = session_id
        self._ello_home = ello_home
        self._token_registry = token_registry
        self._revoked = False

    def _revoke_once(self) -> None:
        if not self._revoked:
            self._revoked = True
            self._token_registry.revoke(self._run_id)

    @property
    def pid(self) -> int | None:
        raw_pid = getattr(self._inner, "pid", None)
        return raw_pid if isinstance(raw_pid, int) else None

    async def wait(self) -> HarnessRunOutcome:
        try:
            result = await self._inner.wait()
            return _result_to_outcome(result)
        finally:
            self._revoke_once()

    async def steer(self, item: RunInputItem) -> bool:
        raw_input = RunInput(
            input_id=item.input_id,
            content=list(item.parts) if item.parts else item.text,
        )
        staged = await asyncio.to_thread(
            stage_run_inputs_sync,
            (raw_input,),
            session_id=self._session_id,
            ello_home=self._ello_home,
        )
        return await self._inner.steer(staged[0])

    async def cancel(self) -> None:
        try:
            await self._inner.cancel()
        finally:
            self._revoke_once()

    async def force_kill(self) -> None:
        try:
            kill_fn = getattr(self._inner, "force_kill", None)
            if callable(kill_fn):
                maybe = kill_fn()
                if asyncio.iscoroutine(maybe):
                    await maybe
            else:
                await self._inner.cancel()
        finally:
            self._revoke_once()


def _result_to_outcome(result: HarnessRunResult) -> HarnessRunOutcome:
    usage = HarnessUsage(
        requests=result.usage.requests,
        tool_calls=result.usage.tool_calls,
        prompt_tokens=result.usage.prompt_tokens,
        completion_tokens=result.usage.completion_tokens,
        cache_read_tokens=result.usage.cache_read_tokens,
        cache_write_tokens=result.usage.cache_write_tokens,
        reasoning_tokens=result.usage.reasoning_tokens,
    )
    breakdown: DbContextBreakdown | None = None
    context_tokens: int | None = None
    context_window: int | None = None
    if result.context is not None:
        context_tokens = result.context.tokens
        context_window = result.context.window
        b = result.context.breakdown
        breakdown = DbContextBreakdown(
            precision="exact" if b.precision == "exact" else "estimated",
            system_prompt=b.system_prompt,
            system_tools=b.system_tools,
            skills=b.skills,
            memory_files=b.memory_files,
            messages=b.messages,
            autocompact_buffer=b.autocompact_buffer,
            free_space=b.free_space,
        )

    terminal_status: Literal["completed", "failed", "cancelled"] = (
        "completed" if result.status == "completed" else ("cancelled" if result.status == "cancelled" else "failed")
    )
    return HarnessRunOutcome(
        status=terminal_status,
        assistant_text=result.output,
        thinking_text=result.thinking,
        harness_ref=result.harness_ref,
        usage=usage,
        context_tokens=context_tokens,
        context_window=context_window,
        context_breakdown=breakdown,
        has_file_changes=bool(result.changed_files),
        changed_files=result.changed_files,
        last_suggestion=result.suggestion,
        error_code=result.error_code,
        error_message=result.error_message,
        journal_messages_persisted=result.journal_messages_persisted,
        last_journal_node_id=result.last_journal_node_id,
    )


class HarnessRegistryRunner:
    """将 `RunScheduler` 对接至 `HarnessRegistry`（纯 CLI+Skill，单 Run Token 签发/吊销，零 MCP）。"""

    def __init__(
        self,
        *,
        db: Database,
        home: Path,
        harness_registry: HarnessRegistry,
        token_registry: RunTokenRegistry,
        permission_engine: PermissionEngine,
        inbox_service: InboxService,
        memory_coordinator: MemoryCoordinator,
        bridge_url_provider: Callable[[], str | None],
        skill_probe_service: SkillProbeService | None = None,
        allow_full_access: bool = False,
    ) -> None:
        self._db = db
        self._home = home
        self._registry = harness_registry
        self._tokens = token_registry
        self._permissions = permission_engine
        self._inbox = inbox_service
        self._memory = memory_coordinator
        self._bridge_url_provider = bridge_url_provider
        self._allow_full_access = allow_full_access
        self._bots = BotRepository(db)
        self._bot_projects = BotProjectRepository(db)
        self._projects = ProjectRepository(db)
        self._worktrees = WorktreeRepository(db)
        self._context_builder = BotContextPackBuilder(
            home=home,
            memory_coordinator=memory_coordinator,
            bots=self._bots,
            bot_projects=self._bot_projects,
            projects=self._projects,
            worktrees=self._worktrees,
            skill_probe_service=skill_probe_service,
        )

    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        """查询目标 Harness 运行时能力矩阵。"""
        adapter = self._registry.get(harness_id)
        caps = adapter.capabilities()
        return HarnessCapabilitiesView(
            live_steer=caps.live_steer,
            mid_run_model_switch=caps.mid_run_model_switch,
            native_fork_at_head=caps.native_fork_at_head,
            native_fork_any_node=caps.native_fork_any_node,
            native_rewind_any_node=caps.native_rewind_any_node,
            native_compact=caps.native_compact,
            inline_tool_approval=caps.inline_tool_approval,
            exact_context_breakdown=caps.exact_context_breakdown,
            prompt_suggestions=caps.prompt_suggestions,
        )

    async def start(
        self,
        request: HarnessExecutionRequest,
        ctx: RunExecutionContext,
    ) -> SchedulerRunHandle:
        """动态派生沙箱边界与统一 Bot 上下文包，签发单 Run Token 并启动对应 Harness。"""
        effective_perm = _as_permission_mode(request.permission_mode)
        if effective_perm == "full_access" and not self._allow_full_access:
            raise HarnessFullAccessForbiddenError(harness=request.harness_id)

        adapter = self._registry.get(request.harness_id)
        bot = await self._bots.get(request.bot_id)
        context_pack = await self._context_builder.build(
            bot_id=request.bot_id,
            bot=bot,
            run_id=request.run_id,
            requested_cwd=request.cwd,
            explicit_worktree_id=request.worktree_id,
        )

        scratch_dir = await ensure_session_scratch_dir(self._home, request.session_id)
        boundary_roots = tuple(dict.fromkeys((*context_pack.roots, scratch_dir)))
        prompt_with_scratch = context_pack.system_prompt
        scratch_line = f"- Session visual scratch directory (`ELLO_CHAT_SCRATCH_DIR`): `{scratch_dir}`"
        if scratch_line not in prompt_with_scratch:
            prompt_with_scratch = (
                f"{prompt_with_scratch}\n\n## Session Scratch Directory\n{scratch_line}"
                if prompt_with_scratch
                else f"## Session Scratch Directory\n{scratch_line}"
            )

        agent_spec = AgentSpec(
            name=bot.name if bot is not None else request.bot_id,
            prompt=prompt_with_scratch,
            model=request.model or (bot.default_model if bot is not None else None),
            allowed_skills=context_pack.allowed_skills if bot is not None else None,
        )

        tools_cfg = context_pack.tools_config
        denied_tools: set[str] = set()
        if not tools_cfg.web:
            denied_tools.update({"web_search", "web_fetch", "WebSearch", "WebFetch", "search_web"})
        if not tools_cfg.browser:
            denied_tools.update(BROWSER_ALL_TOOLS)
        if not tools_cfg.terminal:
            denied_tools.update(SHELL_TOOLS | {"Bash", "PowerShell", "bash_output"})

        boundary = ExecutionBoundary(
            cwd=context_pack.effective_cwd,
            roots=boundary_roots,
            allow_full_access=self._allow_full_access,
        )
        policy = PermissionPolicy(
            cwd=context_pack.effective_cwd,
            allowed_roots=boundary.roots,
            ello_home=self._home,
            allow_full_access=self._allow_full_access,
            deny_tools=frozenset(denied_tools),
        )
        issued = self._tokens.issue(
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            project_id=context_pack.project_id,
            worktree_id=request.worktree_id,
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            harness=request.harness_id,
            permission_mode=effective_perm,
            allow_full_access=self._allow_full_access,
            tools_config=tools_cfg,
        )
        bridge_url = self._bridge_url_provider()
        handoff_pack = (
            HandoffPack(
                strategy="latest_status",
                summary_markdown=request.handoff_context,
                source_session_id=request.session_id,
            )
            if request.handoff_context
            else None
        )
        trace_ctx = (
            TraceContext(
                traceparent=request.traceparent,
                tracestate=request.tracestate,
                trace_id=request.trace_id,
                parent_span_id=request.parent_span_id,
            )
            if (request.traceparent or request.trace_id)
            else None
        )
        raw_inputs = tuple(
            RunInput(
                input_id=item.input_id,
                content=list(item.parts) if item.parts else item.text,
            )
            for item in request.inputs
        )
        staged_inputs = await asyncio.to_thread(
            stage_run_inputs_sync,
            raw_inputs,
            session_id=request.session_id,
            ello_home=self._home,
        )
        harness_req = HarnessRunRequest(
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            boundary=boundary,
            agent_spec=agent_spec,
            inputs=staged_inputs,
            harness_ref=request.harness_ref,
            model=request.model,
            fallback_model=request.fallback_model,
            effort=_as_effort(request.effort),
            fast=request.fast,
            permission_mode=_as_permission_mode(request.permission_mode),
            handoff_pack=handoff_pack,
            event_sink=_RunContextEventSink(ctx),
            approval_bridge=_InboxApprovalBridge(
                permission_engine=self._permissions,
                inbox_service=self._inbox,
                policy=policy,
            ),
            trace_context=trace_ctx,
            bridge_url=bridge_url,
            run_token=issued.token,
            ello_home=self._home,
            chat_scratch_dir=scratch_dir,
            tools_policy=HarnessToolsPolicy(
                web=tools_cfg.web,
                browser=tools_cfg.browser,
                terminal=tools_cfg.terminal,
                computer_use=tools_cfg.computer_use,
                skill_mount_root=context_pack.skill_mount_root,
            ),
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            worktree_id=request.worktree_id,
            run_span=request.run_span,
        )
        try:
            inner = await adapter.start(harness_req)
        except Exception:
            self._tokens.revoke(request.run_id)
            raise
        return _WrappedHarnessRunHandle(
            inner=inner,
            run_id=request.run_id,
            session_id=request.session_id,
            ello_home=self._home,
            token_registry=self._tokens,
        )


class GitServiceCheckpointAdapter:
    """将 `SessionManager` / `RunScheduler` 的 `GitCheckpointPort` 桥接至 `GitService`。"""

    def __init__(self, db: Database, git_service: GitService) -> None:
        self._worktrees = WorktreeRepository(db)
        self._git = git_service

    async def _find_worktree_id(self, worktree_path: str) -> str | None:
        target = await asyncio.to_thread(lambda: str(Path(worktree_path).resolve()))
        row = await self._worktrees.get_by_path(target)
        if row is not None:
            return row.id
        return None

    async def create_checkpoint(self, worktree_path: str, *, label: str) -> str | None:
        wid = await self._find_worktree_id(worktree_path)
        if wid is None:
            return None
        try:
            res = await self._git.create_checkpoint(wid, message=label)
        except Exception as exc:  # noqa: BLE001  # 非 Git 仓库或无改动时优雅跳过快照
            log.debug(
                "跳过 Git 检查点创建",
                event_name="git_checkpoint_skipped",
                worktree_id=wid,
                error=str(exc),
            )
            return None
        return res.checkpoint_ref

    async def restore_checkpoint(self, worktree_path: str, checkpoint_ref: str) -> None:
        wid = await self._find_worktree_id(worktree_path)
        if wid is None:
            return
        await self._git.restore_checkpoint(wid, checkpoint_ref=checkpoint_ref, create_backup=False)


class SchedulerSlotAdapter:
    """将 `InboxService` 与 `InternalBridge` 的槽位释放、追踪与冷路径续跑桥接至 `RunScheduler`。"""

    def __init__(self, *, scheduler_provider: Callable[[], RunScheduler | None]) -> None:
        # 注入只读调度器提供者闭包，避免初始化阶段暴露可变 bind() 状态
        self._scheduler_provider = scheduler_provider

    def _scheduler(self) -> RunScheduler | None:
        return self._scheduler_provider()

    async def release_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        scheduler = self._scheduler()
        if scheduler is None or not run_id:
            return
        try:
            await scheduler.release_llm_slot(run_id, status="waiting_for_user")
        except ResourceNotFoundError:
            log.debug(
                "非活跃 Run 跳过释放 LLM 并发槽位",
                event_name="llm_slot_release_skipped",
                run_id=run_id,
                inbox_item_id=inbox_item_id,
            )

    async def reacquire_slot(
        self,
        *,
        run_id: str,
        session_id: str,
        bot_id: str,
        inbox_item_id: str,
    ) -> None:
        scheduler = self._scheduler()
        if scheduler is None or not run_id:
            return
        try:
            await scheduler.reacquire_llm_slot(run_id)
        except ResourceNotFoundError:
            log.debug(
                "非活跃 Run 跳过重新获取 LLM 并发槽位",
                event_name="llm_slot_reacquire_skipped",
                run_id=run_id,
                inbox_item_id=inbox_item_id,
            )

    def record_approval_event(
        self,
        run_id: str,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        scheduler = self._scheduler()
        if scheduler is None:
            return False
        return scheduler.record_approval_event(
            run_id,
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
        )

    async def dispatch_approval_resume(self, event: DurableResumeEvent) -> None:
        scheduler = self._scheduler()
        if scheduler is None or not event.session_id:
            return
        summary = f"Approval resolved for inbox item {event.item_id} (kind={event.kind})."
        await scheduler.submit_message(
            event.session_id,
            RunInputItem(
                input_id=generate_id(ID_PREFIX_RUN_QUEUE),
                text=summary,
                source_kind="approval_resume",
            ),
            delivery_mode="queue",
            trigger_kind="approval_resume",
        )


def _resolve_memory_scope(
    scope: MemoryScope,
    project_id: str | None,
) -> tuple[Literal["bot", "project"], str | None]:
    """严格校验内部记忆调用的 scope 与上下文，杜绝静默降级到 Bot 记忆并伪造回显。"""
    # 不变量：仅允许明确落盘到请求所声明的存储域；未实现或缺少绑定上下文时必须 fail-closed 拒绝
    if scope == "personal":
        raise InvalidRequestError("Memory scope 'personal' is not supported; use 'bot' or 'project'.")
    if scope == "project":
        normalized_project = project_id.strip() if isinstance(project_id, str) else ""
        if not normalized_project:
            raise InvalidRequestError("Memory scope 'project' requires an active project_id in the run context.")
        return "project", normalized_project
    if scope == "bot":
        return "bot", None
    raise InvalidRequestError(f"Unsupported memory scope: {scope!r}")


class MemoryCoordinatorInternalPort:
    """将 `/internal/v1/memory/{search,read,write}` 桥接至 `MemoryCoordinator` 并严格校对 `scope`。"""

    def __init__(self, coordinator: MemoryCoordinator) -> None:
        self._coord = coordinator

    async def search(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        query: str,
        limit: int,
        scope: MemoryScope = "bot",
    ) -> Sequence[Mapping[str, JsonValue]]:
        resolved_scope, resolved_project_id = _resolve_memory_scope(scope, project_id)
        needle = query.strip().lower()
        results: list[dict[str, JsonValue]] = []
        if resolved_scope == "project" and resolved_project_id is not None:
            listing = await self._coord.list_project_memory(resolved_project_id, limit=200)
            items = listing.items
        else:
            listing_bot = await self._coord.list_bot_memory(bot_id, limit=200)
            items = listing_bot.items

        for item in items:
            haystack = f"{item.name} {item.description} {item.type.value}".lower()
            if not needle or needle in haystack:
                results.append(
                    {
                        "topic": item.name,
                        "description": item.description,
                        "type": item.type.value,
                        "revision": item.revision,
                        "uri": item.uri,
                        "scope": resolved_scope,
                    }
                )
            if len(results) >= limit:
                break
        return results

    async def read(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        resolved_scope, resolved_project_id = _resolve_memory_scope(scope, project_id)
        if resolved_scope == "project" and resolved_project_id is not None:
            detail = await self._coord.get_project_topic(resolved_project_id, topic)
        else:
            detail = await self._coord.get_bot_topic(bot_id, topic)
        return {
            "topic": detail.name,
            "description": detail.description,
            "type": detail.type.value,
            "body": detail.body,
            "revision": detail.revision,
            "maintenance": detail.maintenance,
            "uri": detail.uri,
            "scope": resolved_scope,
        }

    async def write(
        self,
        *,
        bot_id: str,
        project_id: str | None,
        topic: str,
        content: str,
        expected_revision: str | None = None,
        scope: MemoryScope = "bot",
    ) -> Mapping[str, JsonValue]:
        resolved_scope, resolved_project_id = _resolve_memory_scope(scope, project_id)
        first_line = next((line.strip() for line in content.splitlines() if line.strip()), topic)
        description = first_line[:110] or topic
        if resolved_scope == "project" and resolved_project_id is not None:
            detail = await self._coord.put_project_topic(
                resolved_project_id,
                topic,
                description=description,
                memory_type=MemoryType.PROJECT,
                body=content,
                expected_revision=expected_revision,
            )
        else:
            detail = await self._coord.put_bot_topic(
                bot_id,
                topic,
                description=description,
                memory_type=MemoryType.REFERENCE,
                body=content,
                expected_revision=expected_revision,
            )
        return {
            "topic": detail.name,
            "revision": detail.revision,
            "uri": detail.uri,
            "scope": resolved_scope,
        }


class InboxServiceAskPort:
    """将 `/internal/v1/ask` 桥接至 `InboxService` 的 `choice` 类型收件箱项与内联热路径等待。"""

    def __init__(self, inbox_service: InboxService) -> None:
        self._inbox = inbox_service

    def discard_waiter(self, inbox_item_id: str) -> None:
        """移除指定条目的预注册热路径等待器（供非阻塞 `wait=False` 或异常回滚路径调用）。"""
        self._inbox.discard_waiter(inbox_item_id)

    async def create_choice_item(
        self,
        *,
        session_id: str,
        bot_id: str,
        run_id: str,
        question: str,
        options: Sequence[str],
        recommended: str | None = None,
        note: str | None = None,
        dispatch_id: str | None = None,
    ) -> AskCreatedItem:
        choice_options = tuple(
            ChoiceOption(
                id=f"opt_{idx + 1}",
                label=opt,
                recommended=(recommended is not None and opt == recommended),
            )
            for idx, opt in enumerate(options)
        )
        payload = ChoiceInboxPayload(
            question=question,
            multi_select=False,
            options=choice_options,
            allow_note=True,
        )
        # 在广播 SSE 前同步注册热路径等待器，消除创建与决议之间的竞态与误触发 durable_resume
        item = await self._inbox.create_item(
            kind="choice",
            bot_id=bot_id,
            title=question[:120],
            payload=payload,
            session_id=session_id,
            run_id=run_id,
            summary=note or question[:200],
            register_waiter=True,
        )
        return AskCreatedItem(
            inbox_item_id=item.id,
            session_id=session_id,
            run_id=run_id,
            question=question,
            options=tuple(options),
            recommended=recommended,
        )

    async def wait_for_resolution(
        self,
        inbox_item_id: str,
        *,
        timeout_seconds: float | None = None,
    ) -> AskResolution:
        try:
            resolved = await self._inbox.await_item_resolution(inbox_item_id, timeout=timeout_seconds)
        except TimeoutError:
            return AskResolution(inbox_item_id=inbox_item_id, status="timeout", approved=False)

        if resolved is None:
            return AskResolution(inbox_item_id=inbox_item_id, status="cancelled", approved=False)

        item = resolved.item
        status_val: AskResolutionStatus = "resolved" if item.state == "resolved" else "cancelled"
        choice_res = _parse_choice_resolution(resolved.resolution or item.resolution)
        choice_val: str | None = None
        note_val: str | None = None
        if choice_res is not None:
            if choice_res.selected_option_ids:
                choice_val = _resolve_choice_label(item.payload, choice_res.selected_option_ids[0])
            note_val = choice_res.note
        return AskResolution(
            inbox_item_id=inbox_item_id,
            status=status_val,
            approved=item.state == "resolved",
            choice=choice_val,
            note=note_val,
        )


class SessionManagerConnectorGateway:
    """将 `ChannelRouter` 的入站会话创建与消息投递对接至 `SessionManager`（零提权）。"""

    def __init__(self, session_manager: SessionManager) -> None:
        self._sessions = session_manager

    async def create_session(
        self,
        *,
        bot_id: str,
        harness_id: str,
        title: str,
        permission_mode_override: SessionPermissionMode | None = None,
    ) -> str:
        safe_mode = None if permission_mode_override == "full_access" else permission_mode_override
        created = await self._sessions.create_session(
            SessionCreateRequest(
                bot_id=bot_id,
                session_kind="project",
                harness_id=_as_harness_id(harness_id),
                title=title,
                permission_mode_override=safe_mode,
            )
        )
        return created.id

    async def send_message(
        self,
        *,
        session_id: str,
        bot_id: str,
        text: str,
        attachments: tuple[InboundAttachment, ...],
        metadata: Mapping[str, JsonValue],
    ) -> str:
        parts: list[dict[str, JsonValue]] = [
            {
                "type": "input_attachment",
                "kind": att.kind,
                "name": att.name,
                "media_type": att.media_type,
                "path": att.path,
                "size_bytes": att.size_bytes,
            }
            for att in attachments
        ]
        res = await self._sessions.send_message(
            session_id,
            MessageIngressRequest(
                segments=[TextSegment(text=text)],
                parts=parts,
                delivery_mode="auto",
            ),
        )
        return res.run_id or res.queue_item_id or session_id


__all__ = [
    "GitServiceCheckpointAdapter",
    "HarnessRegistryRunner",
    "InboxServiceAskPort",
    "MemoryCoordinatorInternalPort",
    "SchedulerSlotAdapter",
    "SessionManagerConnectorGateway",
]
