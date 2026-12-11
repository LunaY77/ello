# pyright: strict
"""单次 Run 执行生命周期管理器：并发槽获取、Harness 启动等待、Tracing 绑定与安全清理。"""

from __future__ import annotations

import asyncio
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Mapping
from contextlib import ExitStack
from datetime import UTC, datetime
from typing import TYPE_CHECKING, Literal

from pydantic import JsonValue
from sqlalchemy.exc import SQLAlchemyError

from ello.core.database import Database
from ello.core.errors import DomainError, ModelUnavailableError, ResourceNotFoundError
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import log
from ello.models import SessionRow
from ello.observability.context import log_context_scope
from ello.services.bots.repository import BotRepository
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.sessions.repository import SessionRepository
from ello.tracing.context import is_valid_trace_id, new_trace_context, trace_context_scope
from ello_agent.errors import ElloError
from ello_agent.session import RunStartedData

from .gate import ConcurrencyGate, SlotPermit
from .journal import SessionJournal
from .outcome import RunOutcomePersister
from .ports import (
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunnerPort,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunLifecycleState,
    WaitSlotStatus,
)
from .repository import RunRepository
from .state import ActiveRun, resolve_permission_mode

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

_MAX_TRACKED_CACHE_SESSIONS = 4096
_CACHE_BREAK_DROP_RATIO = 0.5
DEFAULT_RUN_TIMEOUT_SECONDS: float = 1800.0
type RunTerminalCallback = Callable[[ActiveRun, str, str | None, str | None], Awaitable[None]]
_UNEXPECTED_EXEC_ERRORS = (
    ElloError,
    RuntimeError,
    OSError,
    ValueError,
    TypeError,
    TimeoutError,
    LookupError,
    SQLAlchemyError,
)


class RunExecutor:
    """执行单次 Run 从槽位获取、Harness 启停、Tracing 采样到结果落盘与资源清理的完整生命周期。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        runner: HarnessRunnerPort,
        realtime: RealtimeHub,
        task_registry: RunTaskRegistry,
        gate: ConcurrencyGate,
        run_repo: RunRepository,
        session_repo: SessionRepository,
        bot_repo: BotRepository,
        persister: RunOutcomePersister,
        active_by_session: dict[str, ActiveRun],
        active_by_run: dict[str, ActiveRun],
        publish_run_state: Callable[[str, HarnessId, str, str], None],
        release_llm_slot: Callable[[str, WaitSlotStatus], Awaitable[None]],
        reacquire_llm_slot: Callable[[str], Awaitable[None]],
        schedule_queue_drain: Callable[[str], None],
        tracing: Tracing | None = None,
        default_timeout_seconds: float | None = DEFAULT_RUN_TIMEOUT_SECONDS,
        on_run_terminal: RunTerminalCallback | None = None,
    ) -> None:
        self._db = db
        self._journal = journal
        self._runner = runner
        self._realtime = realtime
        self._task_registry = task_registry
        self._gate = gate
        self._run_repo = run_repo
        self._session_repo = session_repo
        self._bot_repo = bot_repo
        self._persister = persister
        self._active_by_session = active_by_session
        self._active_by_run = active_by_run
        self._publish_run_state = publish_run_state
        self._release_llm_slot = release_llm_slot
        self._reacquire_llm_slot = reacquire_llm_slot
        self._schedule_queue_drain = schedule_queue_drain
        self._tracing = tracing
        self._default_timeout_seconds = default_timeout_seconds
        self._on_run_terminal = on_run_terminal
        self._session_cached_tokens: OrderedDict[str, int] = OrderedDict()

    @property
    def default_timeout_seconds(self) -> float | None:
        """单次 Run 的默认硬超时上限（秒）。"""
        return self._default_timeout_seconds

    def set_on_run_terminal(self, callback: RunTerminalCallback | None) -> None:
        """注册 Run 终态/异常退出回调（供 `SwarmService` 在 Worker 崩溃或超时时兜底收敛任务）。"""
        self._on_run_terminal = callback

    async def execute_run(
        self,
        active: ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> None:
        """在托管协程内驱动单次 Run 完整运行，并在 `finally` 中无条件归还槽位与清理注册表。"""
        final_status: Literal["completed", "failed", "cancelled"] = "cancelled"
        final_output: str | None = None
        final_error_type: str | None = None
        final_error_message: str | None = None
        with ExitStack() as stack:
            self._enter_run_tracing(stack, active, session_row, inputs=inputs)
            try:
                await self._persist_run_trace_identity(active)
                permit = await self._acquire_initial_slot(active)
                if permit is None:
                    await self._persister.mark_cancelled(active)
                    return
                outcome = await self._start_and_wait_harness(
                    active,
                    session_row,
                    inputs=inputs,
                    handoff_context=handoff_context,
                    resume_from_interrupted=resume_from_interrupted,
                )
                self._check_session_prompt_cache_break(active, outcome)
                persisted = await self._persister.persist_outcome(active, session_row, outcome)
                final_status = outcome.status if persisted else "cancelled"
                final_output = outcome.assistant_text or None
                final_error_type = outcome.error_code
                final_error_message = outcome.error_message
            except asyncio.CancelledError:
                await self._handle_task_cancellation(active)
                raise
            except ModelUnavailableError as exc:
                final_status = "failed"
                final_error_type = exc.code.value
                final_error_message = exc.message
                await self._persister.persist_domain_failure(active, exc)
            except DomainError as exc:
                final_status = "failed"
                final_error_type = exc.public_code
                final_error_message = exc.message
                await self._persister.persist_domain_failure(active, exc)
            except _UNEXPECTED_EXEC_ERRORS as exc:
                final_status = "failed"
                final_error_type = type(exc).__name__
                final_error_message = str(exc) or type(exc).__name__
                log.exception(
                    "Run 执行发生未预期异常",
                    event_name="run_unexpected_failure",
                    run_id=active.run_id,
                    session_id=active.session_id,
                )
                await self._persister.persist_unexpected_failure(active, exc)
            finally:
                if active.run_span is not None and not active.run_span.closed:
                    active.run_span.finish(
                        status=final_status,
                        output=final_output,
                        error_type=final_error_type,
                        error_message=final_error_message,
                    )
                await self._cleanup_active_run(active, final_status=final_status)
                if self._on_run_terminal is not None and active.dispatch_id is not None:
                    try:
                        await asyncio.shield(
                            self._on_run_terminal(active, final_status, final_error_type, final_error_message)
                        )
                    except _UNEXPECTED_EXEC_ERRORS:
                        log.exception(
                            "Run 终态 Swarm 回调执行失败",
                            event_name="run_terminal_swarm_callback_failed",
                            run_id=active.run_id,
                            dispatch_id=active.dispatch_id,
                        )

    async def cancel_active_run(self, active: ActiveRun) -> None:
        """按显式生命周期阶段无死锁取消运行中或排队中的 Run。"""
        handle_to_cancel: HarnessRunHandle | None = None
        task_to_cancel: asyncio.Task[None] | None = None
        # 锁顺序不变量：仅在 active.lock 内完成状态迁移与句柄快照，
        # 严禁持锁 await handle.cancel()，否则与 _start_and_wait_harness / _cleanup_active_run
        # 形成互等死锁；在 PENDING/STARTING 阶段尚未产出 handle，需直接 cancel 宿主协程。
        async with active.lock:
            active.cancel_requested = True
            if active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                return
            previous_phase = active.phase
            active.phase = RunLifecycleState.CLOSING
            if previous_phase in (RunLifecycleState.PENDING, RunLifecycleState.STARTING):
                task_to_cancel = active.task
            elif previous_phase == RunLifecycleState.STREAMING:
                handle_to_cancel = active.handle
                if active.wait_status is not None:
                    task_to_cancel = active.task
        if handle_to_cancel is not None:
            await handle_to_cancel.cancel()
        if task_to_cancel is not None and not task_to_cancel.done():
            task_to_cancel.cancel()

    def _enter_run_tracing(
        self,
        stack: ExitStack,
        active: ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
    ) -> None:
        """绑定 W3C Trace Context、可选 `HarnessRunSpan` 与协程结构化日志上下文。"""
        first_input = next((item.text for item in inputs if item.text), None)
        if self._tracing is not None:
            run_span = self._tracing.start_harness_run(
                harness=active.harness_id,
                run_id=active.run_id,
                session_id=active.session_id,
                bot_id=active.bot_id,
                model=session_row.model_override,
                swarm_id=active.swarm_id,
                dispatch_id=active.dispatch_id,
                worktree_id=active.worktree_id,
                input_text=first_input,
                parent_context=active.parent_trace_context,
            )
            active.run_span = run_span
            active.trace_context = run_span.trace_context
            if active.cache_break_reason is not None:
                prev_cached = self._session_cached_tokens.get(active.session_id)
                run_span.record_prompt_cache_break(
                    reason=active.cache_break_reason,
                    cached_tokens_before=prev_cached,
                    cached_tokens_after=0,
                )
        else:
            if active.parent_trace_context is not None:
                run_w3c = active.parent_trace_context.child()
            else:
                valid_tid = active.run_id if is_valid_trace_id(active.run_id) else None
                run_w3c = new_trace_context(trace_id=valid_tid)
            active.trace_context = run_w3c
            stack.enter_context(trace_context_scope(run_w3c))

        stack.enter_context(
            log_context_scope(
                trace_id=active.trace_context.trace_id if active.trace_context is not None else None,
                span_id=active.trace_context.span_id if active.trace_context is not None else None,
                run_id=active.run_id,
                session_id=active.session_id,
                bot_id=active.bot_id,
            )
        )

    async def _persist_run_trace_identity(self, active: ActiveRun) -> None:
        """将当前活跃 Trace ID 与 Parent Span ID 持久化回填到 `runs` 表。"""
        trace_ctx = active.trace_context
        if trace_ctx is None:
            return
        try:
            await self._run_repo.update_trace_context(
                active.run_id,
                trace_id=trace_ctx.trace_id,
                parent_span_id=trace_ctx.parent_span_id,
            )
        except ResourceNotFoundError:
            log.debug("跳过已删除 Run 的 trace_id 回填", event_name="run_trace_backfill_skipped", run_id=active.run_id)

    def _check_session_prompt_cache_break(self, active: ActiveRun, outcome: HarnessRunOutcome) -> None:
        """监测会话缓存命中 Token 突降并记录 `PromptCacheBreak` 事件。"""
        if outcome.usage is None:
            return
        current_cached = outcome.usage.cache_read_tokens
        previous_cached = self._session_cached_tokens.get(active.session_id)
        if (
            previous_cached is not None
            and previous_cached > 0
            and outcome.usage.prompt_tokens > 0
            and (current_cached == 0 or current_cached < int(previous_cached * _CACHE_BREAK_DROP_RATIO))
            and active.run_span is not None
        ):
            active.run_span.record_prompt_cache_break(
                reason="cached_tokens_dropped",
                cached_tokens_before=previous_cached,
                cached_tokens_after=current_cached,
            )
        self._session_cached_tokens[active.session_id] = current_cached
        self._session_cached_tokens.move_to_end(active.session_id)
        while len(self._session_cached_tokens) > _MAX_TRACKED_CACHE_SESSIONS:
            self._session_cached_tokens.popitem(last=False)

    async def _acquire_initial_slot(self, active: ActiveRun) -> SlotPermit | None:
        """获取初始多维并发槽并执行外部 CLI 启动错峰。"""
        if active.cancel_requested:
            return None
        permit = await self._gate.acquire(
            run_id=active.run_id,
            bot_id=active.bot_id,
            harness_id=active.harness_id,
            priority=active.priority,
            is_background=active.is_background,
        )
        async with active.lock:
            active.permit = permit
        if active.cancel_requested:
            return None
        await self._gate.apply_launch_stagger(active.harness_id)
        if active.cancel_requested:
            return None
        return permit

    async def _start_and_wait_harness(
        self,
        active: ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> HarnessRunOutcome:
        """推进状态至 `STARTING -> STREAMING`、启动 Harness 并等待执行完成。"""
        async with active.lock:
            if active.cancel_requested:
                return HarnessRunOutcome(status="cancelled")
            active.phase = RunLifecycleState.STARTING

        await self._run_repo.update_status(active.run_id, status="running")
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, "running")
        started_entry = await self._journal.append_run_started(
            active.session_id,
            RunStartedData(run_id=active.run_id, at=datetime.now(UTC)),
        )
        active.expected_head_node_id = started_entry.node_id

        request = await self._build_execution_request(
            active,
            session_row,
            inputs=inputs,
            handoff_context=handoff_context,
            resume_from_interrupted=resume_from_interrupted,
        )
        ctx = self._build_execution_context(active)
        handle = await self._runner.start(request, ctx)
        active.handle = handle

        # 竞态收口：runner.start() 异步拉起子进程期间可能已并发收到 cancel_active_run，
        # 必须在拿到 handle 后再次持锁检查 cancel_requested，避免已取消的 Run 泄漏孤儿进程进入 STREAMING。
        cancel_immediately = False
        async with active.lock:
            if active.cancel_requested:
                active.phase = RunLifecycleState.CLOSING
                cancel_immediately = True
            else:
                active.phase = RunLifecycleState.STREAMING

        if handle.pid is not None:
            await self._run_repo.update_status(active.run_id, status="running", harness_pid=handle.pid)

        if cancel_immediately:
            await handle.cancel()
            return HarnessRunOutcome(status="cancelled")

        timeout = self._default_timeout_seconds
        if timeout is not None and timeout > 0:
            try:
                async with asyncio.timeout(timeout):
                    return await handle.wait()
            except TimeoutError:
                log.warning(
                    "Run 执行触发默认超时上限，正在强停底层句柄",
                    event_name="run_execution_timed_out",
                    run_id=active.run_id,
                    session_id=active.session_id,
                    timeout_seconds=timeout,
                )
                await asyncio.shield(handle.cancel())
                return HarnessRunOutcome(
                    status="failed",
                    error_code="RUN_TIMEOUT",
                    error_message=f"Run timed out after {timeout:.0f}s.",
                )
        return await handle.wait()

    async def _build_execution_request(
        self,
        active: ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> HarnessExecutionRequest:
        """组装下发给 `HarnessRunnerPort.start` 的完整执行上下文。"""
        bot = await self._bot_repo.get(session_row.bot_id)
        worktree = await self._session_repo.get_worktree(session_row.worktree_id) if session_row.worktree_id else None
        cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / session_row.bot_id / "workspace")
        effective_model = session_row.model_override or (bot.default_model if bot is not None else None)
        fallback_model = bot.fallback_model if bot is not None else None
        effective_effort = session_row.effort_override or (bot.default_effort if bot is not None else "medium")
        effective_fast = (
            bool(session_row.fast_override)
            if session_row.fast_override is not None
            else (bool(bot.default_fast) if bot is not None else False)
        )
        effective_perm = resolve_permission_mode(session_row, bot)
        valid_ref = session_row.harness_ref if (session_row.harness_ref and not session_row.harness_ref_stale) else None
        trace_ctx = active.trace_context
        return HarnessExecutionRequest(
            run_id=active.run_id,
            session_id=session_row.id,
            bot_id=session_row.bot_id,
            harness_id=active.harness_id,
            harness_ref=valid_ref,
            model=effective_model,
            fallback_model=fallback_model,
            effort=effective_effort,
            fast=effective_fast,
            permission_mode=effective_perm,
            cwd=cwd,
            inputs=inputs,
            handoff_context=handoff_context,
            resume_from_interrupted=resume_from_interrupted,
            traceparent=trace_ctx.traceparent if trace_ctx is not None else None,
            tracestate=trace_ctx.tracestate if trace_ctx is not None else None,
            trace_id=trace_ctx.trace_id if trace_ctx is not None else None,
            parent_span_id=trace_ctx.parent_span_id if trace_ctx is not None else None,
            swarm_id=active.swarm_id,
            dispatch_id=active.dispatch_id,
            worktree_id=active.worktree_id,
            run_span=active.run_span,
        )

    def _build_execution_context(self, active: ActiveRun) -> RunExecutionContext:
        """构造注入给运行中 Harness 的事件与槽位回调桥接。"""

        def _emit(event: SessionEventType, payload: Mapping[str, JsonValue] | None) -> None:
            if not self._realtime.is_closed:
                self._realtime.publish_session(
                    active.session_id,
                    event,
                    harness=active.harness_id,
                    run_id=active.run_id,
                    payload=payload,
                )

        return RunExecutionContext(
            run_id=active.run_id,
            session_id=active.session_id,
            harness_id=active.harness_id,
            emit_event=_emit,
            release_slot=lambda: self._release_llm_slot(active.run_id, "waiting_for_user"),
            release_peer_slot=lambda: self._release_llm_slot(active.run_id, "waiting_for_peer"),
            reacquire_slot=lambda: self._reacquire_llm_slot(active.run_id),
            is_cancelling=lambda: active.cancel_requested,
            trace_context=active.trace_context,
            run_span=active.run_span,
        )

    async def _handle_task_cancellation(self, active: ActiveRun) -> None:
        """响应任务取消：保护性通知底层句柄取消并落库取消态，不掩盖 `CancelledError`。"""
        handle: HarnessRunHandle | None = None
        async with active.lock:
            active.cancel_requested = True
            active.phase = RunLifecycleState.CLOSING
            handle = active.handle
        # 取消路径使用 asyncio.shield 保护底层句柄终止与 DB 取消态落盘，
        # 防止外层二次 cancel 打断清理导致子进程残留或 Run 永久卡死在 running；
        # 调用方在捕获后仍继续 re-raise CancelledError 以遵守结构化取消传播。
        if handle is not None:
            try:
                await asyncio.shield(handle.cancel())
            except _UNEXPECTED_EXEC_ERRORS:
                log.exception("取消回调清理失败", event_name="run_cancel_handle_failed", run_id=active.run_id)
        try:
            await asyncio.shield(self._persister.mark_cancelled(active))
        except _UNEXPECTED_EXEC_ERRORS:
            log.exception("取消态落库失败", event_name="run_cancel_persist_failed", run_id=active.run_id)

    async def _cleanup_active_run(self, active: ActiveRun, *, final_status: str) -> None:
        """标记关闭、归还并发槽、移除内存索引并按需调度下一条排队消息。"""
        permit: SlotPermit | None = None
        async with active.lock:
            active.phase = RunLifecycleState.CLOSED
            active.wait_status = None
            permit = active.permit
            active.permit = None
        if permit is not None:
            # 无论正常退出、异常还是取消，都必须 shield 归还并发槽，否则全局/Harness 槽位会永久泄漏。
            await asyncio.shield(self._gate.release(permit))
        # 按对象身份（is active）清理注册表，防止并发已接替该会话的新 Run 被旧 Run 的 finally 误删。
        if self._active_by_session.get(active.session_id) is active:
            self._active_by_session.pop(active.session_id, None)
        if self._active_by_run.get(active.run_id) is active:
            self._active_by_run.pop(active.run_id, None)

        if active.drain_queue_on_exit and not self._task_registry.is_draining and final_status != "failed":
            self._schedule_queue_drain(active.session_id)


__all__ = ["RunExecutor"]
