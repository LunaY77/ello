# pyright: strict
"""单次 Run 执行生命周期管理器：并发槽获取、Harness 启动等待、Tracing 绑定与安全清理。"""

from __future__ import annotations

import asyncio
import json
from collections import OrderedDict
from collections.abc import Awaitable, Callable, Mapping
from contextlib import ExitStack
from datetime import UTC, datetime, timedelta
from typing import TYPE_CHECKING, Literal

from pydantic import JsonValue
from sqlalchemy import func, select
from sqlalchemy.exc import SQLAlchemyError

from ello.core.database import Database
from ello.core.errors import DomainError, ModelUnavailableError, ResourceNotFoundError
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import log
from ello.models import (
    ID_PREFIX_RUN_QUEUE,
    RunQueueItemRow,
    RunRow,
    SessionRow,
    WorkItemRow,
    generate_id,
)
from ello.observability.context import log_context_scope
from ello.services.bots.repository import BotRepository
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.sessions.repository import SessionRepository
from ello.services.workbench.visual_scratch import session_scratch_dir, snapshot_dir_mtimes_sync
from ello.tracing.context import is_valid_trace_id, new_trace_context, trace_context_scope
from ello_agent.errors import ElloError
from ello_agent.session import RunStartedData, SystemNoticeRecordV4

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
MAX_RATE_LIMIT_RETRIES = 3
RATE_LIMIT_BASE_BACKOFF_SECONDS = 15.0
RATE_LIMIT_MAX_BACKOFF_SECONDS = 600.0


def is_rate_limit_error(error_code: str | None, error_message: str | None) -> bool:
    """识别上游 429 / C10xx 限流错误码，归入轨道 A 自动退避而非任务失败。"""
    code_upper = (error_code or "").upper()
    msg_lower = (error_message or "").lower()
    if code_upper.startswith("C10") or "RATE_LIMIT" in code_upper or "429" in code_upper:
        return True
    return "429" in msg_lower or "rate limit" in msg_lower or "too many requests" in msg_lower


type RunTerminalCallback = Callable[[ActiveRun, str, str | None, str | None], Awaitable[None]]
type RunLeaseReclaimCallback = Callable[[str], Awaitable[object]]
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
        on_run_lease_reclaim: RunLeaseReclaimCallback | None = None,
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
        self._on_run_lease_reclaim = on_run_lease_reclaim
        self._session_cached_tokens: OrderedDict[str, int] = OrderedDict()
        self._pending_timers: set[asyncio.TimerHandle] = set()

    def cancel_pending_timers(self) -> None:
        """取消所有挂起的限流退避定时器（服务停机时统一清理，杜绝游离回调）。"""
        for handle in list(self._pending_timers):
            handle.cancel()
        self._pending_timers.clear()

    @property
    def default_timeout_seconds(self) -> float | None:
        """单次 Run 的默认硬超时上限（秒）。"""
        return self._default_timeout_seconds

    def set_on_run_terminal(self, callback: RunTerminalCallback | None) -> None:
        """注册 Run 终态/异常退出回调（供 `SwarmService` 在 Worker 崩溃或超时时兜底收敛任务）。"""
        self._on_run_terminal = callback

    def set_on_run_lease_reclaim(self, callback: RunLeaseReclaimCallback | None) -> None:
        """注册 Run 终态 PGID 租约自动回收回调（所有 Run 无条件触发）。"""
        self._on_run_lease_reclaim = callback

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
        final_status: Literal["completed", "failed", "cancelled", "interrupted"] = "cancelled"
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
                if outcome.status == "failed" and is_rate_limit_error(outcome.error_code, outcome.error_message):
                    deferred = await self._defer_rate_limited_run(
                        active,
                        inputs=inputs,
                        error_code=outcome.error_code,
                        error_message=outcome.error_message,
                    )
                    if deferred:
                        final_status = "interrupted"
                        final_error_type = outcome.error_code
                        final_error_message = outcome.error_message
                        return
                persisted = await self._persister.persist_outcome(active, session_row, outcome)
                final_status = outcome.status if persisted else "cancelled"
                final_output = outcome.assistant_text or None
                final_error_type = outcome.error_code
                final_error_message = outcome.error_message
            except asyncio.CancelledError:
                await self._handle_task_cancellation(active)
                raise
            except (ModelUnavailableError, DomainError) as exc:
                err_code = exc.code.value if isinstance(exc, ModelUnavailableError) else exc.public_code
                if is_rate_limit_error(err_code, exc.message) and await self._defer_rate_limited_run(
                    active,
                    inputs=inputs,
                    error_code=err_code,
                    error_message=exc.message,
                ):
                    final_status = "interrupted"
                    final_error_type = err_code
                    final_error_message = exc.message
                    return
                final_status = "failed"
                final_error_type = err_code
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
                await self._finalize_run_execution(
                    active,
                    final_status=final_status,
                    final_output=final_output,
                    final_error_type=final_error_type,
                    final_error_message=final_error_message,
                )

    async def _finalize_run_execution(
        self,
        active: ActiveRun,
        *,
        final_status: Literal["completed", "failed", "cancelled", "interrupted"],
        final_output: str | None,
        final_error_type: str | None,
        final_error_message: str | None,
    ) -> None:
        if active.run_span is not None and not active.run_span.closed:
            span_status: Literal["completed", "failed", "cancelled"] = (
                "cancelled" if final_status == "interrupted" else final_status
            )
            active.run_span.finish(
                status=span_status,
                output=final_output,
                error_type=final_error_type,
                error_message=final_error_message,
            )
        await self._cleanup_active_run(active, final_status=final_status)
        if self._on_run_lease_reclaim is not None:
            try:
                await asyncio.shield(self._on_run_lease_reclaim(active.run_id))
            except _UNEXPECTED_EXEC_ERRORS:
                log.exception(
                    "Run 终态 PGID 租约自动清场回调执行失败",
                    event_name="run_terminal_lease_reclaim_failed",
                    run_id=active.run_id,
                    session_id=active.session_id,
                )
        if self._on_run_terminal is not None and active.dispatch_id is not None:
            try:
                await asyncio.shield(self._on_run_terminal(active, final_status, final_error_type, final_error_message))
            except _UNEXPECTED_EXEC_ERRORS:
                log.exception(
                    "Run 终态 Swarm 回调执行失败",
                    event_name="run_terminal_swarm_callback_failed",
                    run_id=active.run_id,
                    dispatch_id=active.dispatch_id,
                )

    async def _defer_rate_limited_run(
        self,
        active: ActiveRun,
        *,
        inputs: tuple[RunInputItem, ...],
        error_code: str | None,
        error_message: str | None,
    ) -> bool:
        """轨道 A 限流退避：跨 Run 继承连续重试计数、写 `not_before_at` 延迟队列并切关联 `WorkItem` 为 `waiting`。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            run_row = await uow.session.get(RunRow, active.run_id)
            current_retries = run_row.infra_retry_count if run_row is not None else 0
            if current_retries == 0:
                prev_runs = list(
                    (
                        await uow.session.execute(
                            select(RunRow)
                            .where(RunRow.session_id == active.session_id, RunRow.id != active.run_id)
                            .order_by(RunRow.created_at.desc(), RunRow.id.desc())
                            .limit(1)
                        )
                    )
                    .scalars()
                    .all()
                )
                if prev_runs:
                    prev = prev_runs[0]
                    if prev.status == "interrupted" and is_rate_limit_error(prev.error_code, prev.error_message):
                        current_retries = max(current_retries, int(prev.infra_retry_count or 0))
            if current_retries >= MAX_RATE_LIMIT_RETRIES:
                return False
            next_retry = current_retries + 1
            backoff_s = min(RATE_LIMIT_MAX_BACKOFF_SECONDS, RATE_LIMIT_BASE_BACKOFF_SECONDS * (2**current_retries))
            not_before_dt = datetime.now(UTC) + timedelta(seconds=backoff_s)
            not_before_at = not_before_dt.isoformat(timespec="milliseconds").replace("+00:00", "Z")
            if run_row is not None:
                run_row.status = "interrupted"
                run_row.infra_retry_count = next_retry
                run_row.error_code = error_code or "RATE_LIMITED"
                run_row.error_message = error_message or "Rate limited; deferred for automatic resume."
                run_row.ended_at = now

            max_pos = (
                await uow.session.execute(
                    select(func.coalesce(func.max(RunQueueItemRow.position), 0)).where(
                        RunQueueItemRow.session_id == active.session_id
                    )
                )
            ).scalar_one()
            first_input = (
                inputs[0].model_dump(mode="json")
                if inputs
                else {"input_id": generate_id("inp_"), "text": "Resume after rate limit reset."}
            )
            uow.session.add(
                RunQueueItemRow(
                    id=generate_id(ID_PREFIX_RUN_QUEUE),
                    session_id=active.session_id,
                    input_id=str(first_input.get("input_id") or generate_id("inp_")),
                    payload_json=json.dumps(first_input, ensure_ascii=False, separators=(",", ":")),
                    delivery_mode="queue",
                    position=int(max_pos) + 1,
                    status="queued",
                    trigger_kind="delegation" if active.dispatch_id else "user",
                    priority=active.priority,
                    swarm_id=active.swarm_id,
                    dispatch_id=active.dispatch_id,
                    traceparent=active.trace_context.traceparent if active.trace_context is not None else None,
                    tracestate=active.trace_context.tracestate if active.trace_context is not None else None,
                    not_before_at=not_before_at,
                    created_at=now,
                    updated_at=now,
                )
            )

            waiting_note = f"rate limit reset at {not_before_at}"
            linked_items = list(
                (
                    await uow.session.execute(
                        select(WorkItemRow).where(
                            WorkItemRow.session_id == active.session_id,
                            WorkItemRow.status == "in_progress",
                        )
                    )
                )
                .scalars()
                .all()
            )
            for item in linked_items:
                item.status = "waiting"
                item.waiting_note = waiting_note
                item.revision += 1
                item.updated_at = now
                uow.track(
                    entity="work_item",
                    action="updated",
                    entity_id=item.id,
                    scope={"bot_id": item.owner_bot_id, "session_id": item.session_id},
                    revision=item.revision,
                    patch={"status": "waiting", "waiting_note": waiting_note},
                )

            await uow.session.flush()

        self._publish_run_state(active.session_id, active.harness_id, active.run_id, "interrupted")
        log.warning(
            "触发 429/C10xx 限流轨道 A 退避，已预约延迟续跑并切换关联 WorkItem 为 waiting",
            event_name="run_rate_limit_deferred",
            run_id=active.run_id,
            session_id=active.session_id,
            dispatch_id=active.dispatch_id,
            error_code=error_code,
            not_before_at=not_before_at,
            backoff_seconds=backoff_s,
            retry_attempt=next_retry,
        )
        loop = asyncio.get_running_loop()
        timer_ref: list[asyncio.TimerHandle] = []

        def _fire_drain() -> None:
            if timer_ref:
                self._pending_timers.discard(timer_ref[0])
            self._schedule_queue_drain(active.session_id)

        handle = loop.call_later(backoff_s, _fire_drain)
        timer_ref.append(handle)
        self._pending_timers.add(handle)
        return True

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
        active.effective_cwd = request.cwd
        scratch_dir = session_scratch_dir(self._db.home, active.session_id)
        try:
            active.scratch_baseline_mtimes = await asyncio.to_thread(snapshot_dir_mtimes_sync, scratch_dir)
        except Exception as exc:  # noqa: BLE001 — 旁路基线快照失败必须降级为空基线，绝不阻塞 Run 启动
            # 会话隔离目录快照失败时降级为空基线，避免阻塞 Run 启动。
            log.warning(
                "采集会话隔离目录基线失败，已降级使用空基线",
                event_name="run_scratch_baseline_failed",
                run_id=active.run_id,
                session_id=active.session_id,
                error=str(exc),
            )
            active.scratch_baseline_mtimes = {}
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

    async def _load_persisted_handoff_context(self, session_id: str) -> str | None:
        """首轮运行无 `harness_ref` 时从目标会话 DAG 回读持久化 `handoff.received` / `handoff.pack` 交接上下文。"""
        records = await self._journal.read_active_records(session_id)
        for record in reversed(records):
            if (
                isinstance(record, SystemNoticeRecordV4)
                and record.data.code in {"handoff.received", "handoff.pack"}
                and record.data.text.strip()
            ):
                return record.data.text.strip()
        return None

    async def _build_execution_request(
        self,
        active: ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> HarnessExecutionRequest:
        """组装下发给 `HarnessRunnerPort.start` 的完整执行上下文（首轮自动装载持久化交接摘要）。"""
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
        resolved_handoff = handoff_context
        if valid_ref is None and resolved_handoff is None:
            resolved_handoff = await self._load_persisted_handoff_context(session_row.id)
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
            handoff_context=resolved_handoff,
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
            active.external_trace.record_event(event, payload)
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
