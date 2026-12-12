# pyright: strict
"""NativeRunHandle：进程内 `ello_agent` 显式状态机运行句柄。"""

from __future__ import annotations

import asyncio
import contextlib
from collections.abc import Mapping, Sequence
from dataclasses import replace
from datetime import UTC, datetime
from typing import TYPE_CHECKING, Any, cast

from pydantic import JsonValue

from ello.services.realtime import SessionEventType
from ello_agent import (
    Agent,
    AgentConfig,
    AgentRuntime,
    AgentSpec,
    Message,
    MessageSource,
)
from ello_agent.context import Checkpoint, ContextBuildRequest, MessageLog, estimate_tokens
from ello_agent.environment import Environment, LocalEnvironment
from ello_agent.errors import ElloError, SessionNotFoundError
from ello_agent.events import RunCancelled, RunCompleted, RunFailed
from ello_agent.library import DirectoryLibrary, UserLibrary
from ello_agent.messages import FunctionCallItem, FunctionCallOutputItem, ReasoningItem
from ello_agent.models import ResolvedModel
from ello_agent.session import ChangedFileEntry, DagSessionWriter, RunEndedData, RunStartedData, SessionHeaderV4
from ello_agent.skills import SkillLoader
from ello_agent.tools import BUILTIN_TOOLS

from ._tracing_bridge import HarnessSpanBridge, to_bridge_run_status
from .base import (
    HarnessEvent,
    HarnessRunRequest,
    HarnessRunResult,
    RunInput,
    RunLifecycleState,
    RunTerminalStatus,
    UsageSnapshot,
    redact_harness_event,
    render_run_inputs,
    resolve_w3c_trace_context,
)
from .changed_files import ChangedFilesTracker, record_native_tool_change
from .multimodal import stage_run_inputs_sync
from .native_context import (
    compute_exact_context,
    count_text_tokens,
    merge_inputs_for_agent,
    parse_tool_arguments,
    usage_from_totals,
)
from .native_events import NativeEventForwarder, build_native_tool_gate

if TYPE_CHECKING:
    from .native import NativeHarness


class _FixedResolver:
    def __init__(self, resolved: ResolvedModel) -> None:
        self._resolved = resolved

    async def resolve(self, ref: str) -> ResolvedModel:
        return self._resolved

    async def aclose(self) -> None:
        return None


class NativeRunHandle:
    """NativeHarness 的显式状态机运行句柄（`pending -> starting -> streaming -> closing`）。

    在 `pending`/`starting` 阶段取消可直接中断底层任务，零死锁窗口。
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
        self._journal_log: MessageLog | None = None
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
        self._forwarder = NativeEventForwarder(
            request=request,
            effective_model=effective_model,
            redactor=self._run_redactor,
            span_bridge=self._span_bridge,
            emit=self._emit,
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
        """在运行中向 `ello_agent.Agent` 实时注入插话输入，并在单写者模式下登记防双写 `input_id`。"""
        if self._state != "streaming" or self._cancelled or self._agent is None:
            return False
        mark_fn = getattr(self._journal_log, "mark_input_persisted", None)
        if callable(mark_fn) and item.input_id:
            mark_fn(item.input_id)
        staged = await asyncio.to_thread(
            stage_run_inputs_sync,
            (item,),
            session_id=self._request.session_id,
            ello_home=self._request.ello_home,
        )
        await self._agent.steer(staged[0].content, idempotency_id=item.input_id)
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

    async def _estimate_aux_tokens(
        self,
        env: Environment,
        memory_sources: Sequence[MessageSource],
        library: UserLibrary | None = None,
    ) -> tuple[int, int]:
        skill_loader = SkillLoader(env, library, allowed_skills=self._request.agent_spec.allowed_skills)
        skill_list = await skill_loader.list()
        skills_text = "\n".join(f"{item.name}: {item.description}" for item in skill_list.skills)
        skills_tokens = count_text_tokens(skills_text) if skills_text else 0
        memory_tokens = await _sum_memory_source_tokens(memory_sources)
        return skills_tokens, memory_tokens

    def resolve_effective_spec(self) -> tuple[AgentSpec, dict[str, Any]]:
        """解析最终生效的 `AgentSpec`（按 Bot `tools_policy` 裁剪内置工具与宿主工具）及模型覆盖参数。"""
        return self._build_spec_and_settings()

    def _build_spec_and_settings(self) -> tuple[AgentSpec, dict[str, Any]]:
        spec = self._request.agent_spec
        extra_names = tuple(tool.name for tool in self._harness.extra_tools)
        base_tools = spec.tools if spec.tools is not None else tuple(tool.name for tool in BUILTIN_TOOLS)
        blocked_tools: set[str] = set()
        if not self._request.tools_policy.web:
            blocked_tools.update({"web_search", "web_fetch"})
        if not self._request.tools_policy.terminal:
            blocked_tools.update({"bash", "bash_output"})
        merged_tools = tuple(name for name in dict.fromkeys((*base_tools, *extra_names)) if name not in blocked_tools)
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

    async def _load_readonly_history(self) -> tuple[Sequence[Message], Checkpoint | None, int, Sequence[str]]:
        """在单写者 `SessionJournal` 模式下只读加载既有上下文历史、Checkpoint、裁剪水位与节点 ID 对齐表。

        若当轮 `request.inputs` 对应的 `user` 消息已由外层调度器入站落盘在历史尾部，
        从内存中剔除这些尾项（下界受 `max(pruned_before, checkpoint.first_kept)` 保护，绝不剪穿锚点），
        避免向 LLM 发送两条连续相同 `user` 消息。
        """
        try:
            ctx_state = await self._harness.session_store.build_context_state(self._request.session_id)
        except SessionNotFoundError:
            return (), None, 0, ()
        messages = list(ctx_state.messages)
        node_ids = list(ctx_state.message_node_ids)
        checkpoint = ctx_state.checkpoint
        pruned_before = ctx_state.pruned_before
        min_keep = max(pruned_before, checkpoint.first_kept if checkpoint is not None else 0)
        current_input_ids = {item.input_id for item in self._request.inputs if item.input_id}
        if current_input_ids:
            while len(messages) > min_keep and messages[-1].input_id in current_input_ids:
                messages.pop()
                if node_ids:
                    node_ids.pop()
        return tuple(messages), checkpoint, pruned_before, tuple(node_ids)

    def _extract_run_thinking(self, agent: Agent) -> str:
        """提取本次 Run 产生的推理摘要文本用于结果回填。"""
        chunks: list[str] = []
        for msg in agent.context.history:
            if msg.meta.run_id != self._request.run_id:
                continue
            if isinstance(msg.item, ReasoningItem):
                chunks.extend(part.text for part in msg.item.summary if part.text)
        return "\n".join(chunks).strip()

    def _extract_run_changed_files(self, agent: Agent) -> tuple[ChangedFileEntry, ...]:
        """从本轮 Native `edit`/`write` 成功工具结果提取单轮文件变更快照（过滤失败或被拒调用）。"""
        exclude_roots = tuple(
            root
            for root in (
                self._request.chat_scratch_dir,
                self._request.ello_home / "chat-scratch" if self._request.ello_home is not None else None,
            )
            if root is not None
        )
        tracker = ChangedFilesTracker(exclude_roots=exclude_roots)
        calls_by_id: dict[str, tuple[str, dict[str, JsonValue]]] = {}
        cwd = self._request.boundary.cwd
        for msg in agent.context.history:
            if msg.meta.run_id != self._request.run_id:
                continue
            if isinstance(msg.item, FunctionCallItem):
                calls_by_id[msg.item.call_id] = (msg.item.name, parse_tool_arguments(msg.item.arguments))
                continue
            if not isinstance(msg.item, FunctionCallOutputItem) or msg.meta.outcome in {"failed", "retry"}:
                continue
            meta_raw = msg.meta.metadata
            meta: Mapping[str, Any] = cast(Mapping[str, Any], meta_raw) if isinstance(meta_raw, Mapping) else {}
            if meta.get("approved") is False:
                continue
            tool_name, args = calls_by_id.get(msg.item.call_id, ("", {}))
            record_native_tool_change(tracker, tool_name=tool_name, args=args, meta=meta, cwd=cwd)
        return tracker.snapshot()

    async def _open_or_create_writer(
        self, spec: AgentSpec
    ) -> tuple[DagSessionWriter, Sequence[Message], Checkpoint | None, int, Sequence[str]]:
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
            return writer, (), None, 0, ()
        ctx_state = await store.build_context_state(sid)
        return writer, ctx_state.messages, ctx_state.checkpoint, ctx_state.pruned_before, ctx_state.message_node_ids

    def _build_result(
        self,
        status: RunTerminalStatus,
        *,
        output: str = "",
        thinking: str = "",
        usage: UsageSnapshot | None = None,
        error_code: str | None = None,
        error_message: str | None = None,
        journal_messages_persisted: bool = False,
        last_journal_node_id: str | None = None,
        changed_files: tuple[ChangedFileEntry, ...] = (),
    ) -> HarnessRunResult:
        safe_output = self._run_redactor.redact_text(output) if output else ""
        safe_thinking = self._run_redactor.redact_text(thinking) if thinking else ""
        safe_error_message = self._run_redactor.redact_text(error_message) if error_message is not None else None
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness="native",
            status=status,
            output=safe_output,
            thinking=safe_thinking,
            harness_ref=None,
            cli_resume_command=None,
            usage=usage or UsageSnapshot(),
            context=self._forwarder.latest_context,
            error_code=error_code,
            error_message=safe_error_message,
            transport_mode="in_process",
            journal_messages_persisted=journal_messages_persisted,
            last_journal_node_id=last_journal_node_id,
            changed_files=changed_files,
        )

    async def _finalize_terminal_event(
        self,
        terminal: RunCompleted | RunFailed | RunCancelled | None,
        agent: Agent,
        writer: DagSessionWriter | None,
        *,
        journal_log: MessageLog | None,
        skills_tokens: int,
        memory_tokens: int,
    ) -> HarnessRunResult:
        if journal_log is not None:
            await journal_log.sync()
        used_journal = journal_log is not None
        last_node_raw = getattr(journal_log, "last_node_id", None) if journal_log is not None else None
        last_node_id = last_node_raw if isinstance(last_node_raw, str) else None
        thinking_text = self._extract_run_thinking(agent)
        changed_files = self._extract_run_changed_files(agent)

        if isinstance(terminal, RunCompleted):
            if self._forwarder.latest_context is None:
                self._forwarder.latest_context = compute_exact_context(
                    agent,
                    prev_tokens=self._forwarder.prev_context_tokens,
                    memory_tokens=memory_tokens,
                    skills_tokens=skills_tokens,
                )
            if writer is not None:
                writer.append_run_ended(
                    RunEndedData(
                        run_id=self._request.run_id,
                        at=datetime.now(UTC),
                        status="completed",
                        usage=terminal.result.usage,
                        changed_files=changed_files,
                    ),
                    has_file_changes=bool(changed_files),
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
                thinking=thinking_text,
                usage=usage_from_totals(terminal.result.usage, reasoning_tokens=reasoning_sum),
                journal_messages_persisted=used_journal,
                last_journal_node_id=last_node_id,
                changed_files=changed_files,
            )

        if isinstance(terminal, RunCancelled):
            if writer is not None:
                writer.append_run_ended(
                    RunEndedData(
                        run_id=self._request.run_id,
                        at=datetime.now(UTC),
                        status="cancelled",
                        aborted_usage=terminal.aborted_usage,
                        changed_files=changed_files,
                    ),
                    has_file_changes=bool(changed_files),
                )
                await writer.sync()
            return self._build_result(
                "cancelled",
                thinking=thinking_text,
                journal_messages_persisted=used_journal,
                last_journal_node_id=last_node_id,
                changed_files=changed_files,
            )

        err = terminal.error if isinstance(terminal, RunFailed) else ElloError("Native run ended unexpectedly")
        safe_err_msg = self._run_redactor.redact_text(err.message)
        if writer is not None:
            writer.append_run_ended(
                RunEndedData(
                    run_id=self._request.run_id,
                    at=datetime.now(UTC),
                    status="failed",
                    error_code=err.code,
                    error_message=safe_err_msg,
                    aborted_usage=terminal.aborted_usage if isinstance(terminal, RunFailed) else None,
                    changed_files=changed_files,
                ),
                has_file_changes=bool(changed_files),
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
        return self._build_result(
            "failed",
            thinking=thinking_text,
            error_code=err.code.value,
            error_message=safe_err_msg,
            journal_messages_persisted=used_journal,
            last_journal_node_id=last_node_id,
            changed_files=changed_files,
        )

    async def _run_agent(self) -> HarnessRunResult:
        spec, model_overrides = self._build_spec_and_settings()
        sanitized_env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        env = LocalEnvironment(self._request.boundary.cwd, env=sanitized_env, roots=self._request.boundary.roots)
        writer: DagSessionWriter | None = None
        journal_log: MessageLog | None = self._harness.build_message_log(self._request)
        agent: Agent | None = None
        try:
            if journal_log is not None:
                self._journal_log = journal_log
                set_guard = getattr(journal_log, "set_write_guard", None)
                if callable(set_guard):
                    set_guard(lambda: not self._cancelled)
                history, checkpoint, pruned_before, message_node_ids = await self._load_readonly_history()
                active_log: MessageLog = journal_log
            else:
                writer, history, checkpoint, pruned_before, message_node_ids = await self._open_or_create_writer(spec)
                writer.append_run_started(RunStartedData(run_id=self._request.run_id, at=datetime.now(UTC)))
                await writer.sync()
                active_log = writer

            memory_sources = self._harness.build_memory_sources(self._request)
            mount_root = self._request.tools_policy.skill_mount_root
            skill_library: UserLibrary | None = DirectoryLibrary(mount_root) if mount_root is not None else None
            skills_tokens, memory_tokens = await self._estimate_aux_tokens(env, memory_sources, skill_library)
            tool_gate = build_native_tool_gate(
                self._request.approval_bridge,
                request=self._request,
                emit=self._emit,
                redactor=self._run_redactor,
                span_bridge=self._span_bridge,
            )
            runtime = AgentRuntime(
                model_resolver=_FixedResolver(self._resolved_model),
                client_pool=self._harness.client_pool,
                tools=self._harness.extra_tools,
                compaction=self._harness.compaction_policy,
                library=skill_library,
                tool_gate=tool_gate,
            )
            agent = Agent(
                spec,
                runtime,
                config=AgentConfig(
                    environment=env,
                    log=active_log,
                    history=history,
                    checkpoint=checkpoint,
                    pruned_before=pruned_before,
                    message_node_ids=message_node_ids,
                    sources=memory_sources,
                    model_settings=model_overrides or None,
                    agent_id=self._request.bot_id,
                    session_id=self._request.session_id,
                ),
            )
            self._agent = agent
            self._transition("streaming")
            staged_inputs = await asyncio.to_thread(
                stage_run_inputs_sync,
                self._request.inputs,
                session_id=self._request.session_id,
                ello_home=self._request.ello_home,
            )
            self._request = replace(self._request, inputs=staged_inputs)
            user_input = merge_inputs_for_agent(self._request)
            self._span_bridge.start_turn_llm(
                model=self._effective_model,
                input_payload=render_run_inputs(self._request.inputs) or None,
            )
            primary_input_id = next((item.input_id for item in self._request.inputs if item.input_id), None)
            if journal_log is not None and primary_input_id is not None and user_input:
                # 经 queue.steer 携带精确 idempotency_id 投递首轮输入，使 ReActLoop._deliver
                # 写入带 input_id 的 user 消息，从而被 SessionJournalMessageLog 精准去重且 LLM 仅收 1 条。
                await agent.steer(user_input, idempotency_id=primary_input_id)
                stream_iter = agent.stream(None, run_id=self._request.run_id)
            else:
                stream_iter = agent.stream(user_input, run_id=self._request.run_id)
            terminal: RunCompleted | RunFailed | RunCancelled | None = None
            async for ev in stream_iter:
                self._forwarder.forward(ev, agent, skills_tokens=skills_tokens, memory_tokens=memory_tokens)
                if isinstance(ev, (RunCompleted, RunFailed, RunCancelled)):
                    terminal = ev
            return await self._finalize_terminal_event(
                terminal,
                agent,
                writer,
                journal_log=journal_log,
                skills_tokens=skills_tokens,
                memory_tokens=memory_tokens,
            )
        finally:
            self._agent = None
            self._journal_log = None
            try:
                if agent is not None:
                    await agent.aclose()
            finally:
                try:
                    if writer is not None:
                        await writer.close()
                finally:
                    await env.aclose()

    async def _run_inside_gate(self) -> HarnessRunResult:
        # 并发槽位由外层 RunScheduler 统一托管，不再在 NativeRunHandle 内层重复持锁导致审批挂起死占槽位。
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

    async def _drive(self) -> HarnessRunResult:
        try:
            if self._cancelled:
                self._transition("closing", reason="cancelled")
                self._span_bridge.finish_run(status="cancelled")
                return self._build_result("cancelled")
            return await self._run_inside_gate()
        except TimeoutError:
            return self._handle_timeout()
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

    def _handle_timeout(self) -> HarnessRunResult:
        self._transition("closing", reason="timeout")
        self._span_bridge.finish_run(status="failed", error_type="RUN_TIMEOUT", error_message="Native run timed out")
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


async def _sum_memory_source_tokens(memory_sources: Sequence[MessageSource]) -> int:
    if not memory_sources:
        return 0
    probe_req = ContextBuildRequest(0)
    total = 0
    for source in memory_sources:
        for contribution in await source.contribute(probe_req):
            if isinstance(contribution, str):
                total += count_text_tokens(contribution)
            else:
                total += estimate_tokens((contribution,))
    return total


__all__ = ["NativeRunHandle"]
