# pyright: strict
"""`RunScheduler`：零全局串行锁并发调度、Per-Harness 防封号护栏、Steer/Queue 操控与重启恢复门面。"""

from __future__ import annotations

import asyncio
import contextlib
import time
from collections.abc import AsyncGenerator, Awaitable, Callable, Mapping
from contextlib import asynccontextmanager
from typing import TYPE_CHECKING, Literal
from weakref import WeakValueDictionary

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.lifespan import RunTaskRegistry
from ello.core.logging import log
from ello.models import BotMessageRow, RunQueueItemRow, RunRow, SessionRow
from ello.models.enums import ID_PREFIX_RUN, QueueDeliveryMode, RunTriggerKind, generate_id
from ello.services.bots.repository import BotRepository
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.sessions.node_repository import SessionHarnessThreadRepository, SessionRewindRepository
from ello.services.sessions.repository import SessionRepository
from ello.tracing.context import W3CTraceContext

from .consistency import WritebackConsistencyGuard
from .errors import SessionOperationError
from .executor import DEFAULT_RUN_TIMEOUT_SECONDS, RunExecutor, RunLeaseReclaimCallback, RunTerminalCallback
from .gate import ConcurrencyGate, ConcurrencySnapshot
from .journal import SessionJournal
from .outcome import RunOutcomePersister
from .policy import HarnessConcurrencyPolicy
from .ports import (
    PRIORITY_INTERACTIVE,
    DeliveryMode,
    GitCheckpointPort,
    HarnessRunHandle,
    HarnessRunnerPort,
    HarnessRunOutcome,
    RunInputItem,
    RunLifecycleState,
    RunSubmissionResult,
    StartupRecoveryReport,
    SubmissionDisposition,
    WaitSlotStatus,
    default_priority_for_trigger,
)
from .queue_ops import RunQueueCoordinator
from .recovery import SETTING_CONTINUE_THREADS_AFTER_RESTART, SETTING_FOLLOW_UP_BEHAVIOR, RunRecoveryService
from .repository import INCOMPLETE_RUN_STATUSES, RunQueueRepository, RunRepository
from .slots import RunSlotController
from .spawner import RunSpawner
from .state import ActiveRun
from .threads import HarnessThreadManager

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan
    from ello.tracing.pipeline import Tracing

_ActiveRun = ActiveRun


class RunScheduler:
    """并发调度、运行中 Steer/Queue、审批槽释放与重启恢复核心门面。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        runner: HarnessRunnerPort,
        realtime: RealtimeHub,
        task_registry: RunTaskRegistry,
        policy: HarnessConcurrencyPolicy | None = None,
        git_checkpoint: GitCheckpointPort | None = None,
        tracing: Tracing | None = None,
        default_run_timeout_seconds: float | None = DEFAULT_RUN_TIMEOUT_SECONDS,
        on_run_lease_reclaim: RunLeaseReclaimCallback | None = None,
        monotonic: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], Awaitable[None]] = asyncio.sleep,
    ) -> None:
        self._db = db
        self._journal = journal
        self._runner = runner
        self._realtime = realtime
        self._gate = ConcurrencyGate(policy, monotonic=monotonic, sleep=sleep)
        self._session_repo = SessionRepository(db)
        self._run_repo = RunRepository(db)
        self._queue_repo = RunQueueRepository(db)

        self._session_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()
        self._active_by_session: dict[str, ActiveRun] = {}
        self._active_by_run: dict[str, ActiveRun] = {}

        self._slots = RunSlotController(
            gate=self._gate,
            run_repo=self._run_repo,
            active_by_run=self._active_by_run,
            publish_run_state=self._publish_run_state,
            monotonic=monotonic,
        )
        self._persister = RunOutcomePersister(
            db=db,
            journal=journal,
            realtime=realtime,
            consistency=WritebackConsistencyGuard(self._active_by_session),
            publish_run_state=self._publish_run_state,
        )
        self._threads = HarnessThreadManager(
            db=db,
            journal=journal,
            runner=runner,
            session_repo=self._session_repo,
            thread_repo=SessionHarnessThreadRepository(db),
        )
        self._recovery = RunRecoveryService(
            db=db,
            journal=journal,
            run_repo=self._run_repo,
            publish_run_state=self._publish_run_state,
        )
        self._executor = RunExecutor(
            db=db,
            journal=journal,
            runner=runner,
            realtime=realtime,
            task_registry=task_registry,
            gate=self._gate,
            run_repo=self._run_repo,
            session_repo=self._session_repo,
            bot_repo=BotRepository(db),
            persister=self._persister,
            active_by_session=self._active_by_session,
            active_by_run=self._active_by_run,
            publish_run_state=self._publish_run_state,
            release_llm_slot=self._release_slot_callback,
            reacquire_llm_slot=self.reacquire_llm_slot,
            schedule_queue_drain=self._schedule_queue_drain,
            tracing=tracing,
            default_timeout_seconds=default_run_timeout_seconds,
            on_run_lease_reclaim=on_run_lease_reclaim,
        )
        self._queue_ops = RunQueueCoordinator(
            journal=journal,
            runner=runner,
            realtime=realtime,
            session_repo=self._session_repo,
            run_repo=self._run_repo,
            queue_repo=self._queue_repo,
            cancel_active_run=self._executor.cancel_active_run,
            git_checkpoint=git_checkpoint,
        )
        self._spawner = RunSpawner(
            task_registry=task_registry,
            session_repo=self._session_repo,
            rewind_repo=SessionRewindRepository(db),
            run_repo=self._run_repo,
            queue_repo=self._queue_repo,
            threads=self._threads,
            recovery=self._recovery,
            executor=self._executor,
            queue_ops=self._queue_ops,
            active_by_session=self._active_by_session,
            active_by_run=self._active_by_run,
            session_lock=self.session_lock,
            publish_run_state=self._publish_run_state,
        )

    @property
    def policy(self) -> HarnessConcurrencyPolicy:
        """当前并发与错峰策略配置。"""
        return self._gate.policy

    @property
    def journal(self) -> SessionJournal:
        """当前调度器绑定的 DAG JSONL v4 会话日志协调器。"""
        return self._journal

    def set_run_terminal_hook(self, callback: RunTerminalCallback | None) -> None:
        """注册 Run 终态/异常回调（供 `SwarmService` 在 Worker 崩溃或超时时收敛任务并唤醒主控）。"""
        self._executor.set_on_run_terminal(callback)

    def set_run_lease_reclaim_hook(self, callback: RunLeaseReclaimCallback | None) -> None:
        """注册 Run 终态 PGID 租约自动回收回调（供 `WorkbenchLeaseManager` 回收 `run` 级临时进程）。"""
        self._executor.set_on_run_lease_reclaim(callback)

    def concurrency_snapshot(self) -> ConcurrencySnapshot:
        """返回当前多维并发槽与等待数快照。"""
        return self._gate.snapshot()

    def active_run_id(self, session_id: str) -> str | None:
        """查询会话当前活跃的内存 Run ID。"""
        active = self._active_by_session.get(session_id)
        return active.run_id if active is not None else None

    def active_phase(self, session_id: str) -> RunLifecycleState | None:
        """查询会话当前活跃 Run 的显式生命周期阶段。"""
        active = self._active_by_session.get(session_id)
        return active.phase if active is not None else None

    def is_run_active(self, run_id: str) -> bool:
        """查询指定 Run 当前是否在内存中活跃运行或挂起。"""
        active = self._active_by_run.get(run_id)
        return active is not None and active.phase != RunLifecycleState.CLOSED

    def run_wait_status(self, run_id: str) -> WaitSlotStatus | None:
        """查询指定活跃 Run 当前是否处于挂起等待态。"""
        active = self._active_by_run.get(run_id)
        return active.wait_status if active is not None else None

    def active_run_span(self, run_id: str) -> HarnessRunSpan | None:
        """返回指定活跃 Run 绑定的 `HarnessRunSpan`。"""
        active = self._active_by_run.get(run_id)
        return active.run_span if active is not None else None

    def active_trace_context(self, run_id: str) -> W3CTraceContext | None:
        """返回指定活跃 Run 的 W3C Trace Context。"""
        active = self._active_by_run.get(run_id)
        return active.trace_context if active is not None else None

    def session_lock(self, session_id: str) -> asyncio.Lock:
        """返回指定会话的统一互斥锁，供调度器与 SessionManager 共用消除 TOCTOU 竞态。"""
        lock = self._session_locks.get(session_id)
        if lock is None:
            lock = asyncio.Lock()
            self._session_locks[session_id] = lock
        return lock

    # ==================== Delegated Slot & Tracing Hooks ====================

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
        """在指定活跃 Run 的 `harness.run` Span 上记录审批等待/响应事件。"""
        return self._slots.record_approval_event(
            run_id,
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
        )

    def record_mailbox_event(
        self,
        run_id: str,
        status: Literal["waiting", "resumed"],
        *,
        mailbox_id: str | None = None,
        sender: str | None = None,
        message_count: int | None = None,
        wait_ms: float | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        """在指定活跃 Run 的 `harness.run` Span 上记录 Mailbox 等待/唤醒事件。"""
        return self._slots.record_mailbox_event(
            run_id,
            status,
            mailbox_id=mailbox_id,
            sender=sender,
            message_count=message_count,
            wait_ms=wait_ms,
            attributes=attributes,
        )

    def record_prompt_cache_break(
        self,
        run_id: str,
        *,
        reason: str,
        expected_prefix_hash: str | None = None,
        actual_prefix_hash: str | None = None,
        cached_tokens_before: int | None = None,
        cached_tokens_after: int | None = None,
        attributes: Mapping[str, object] | None = None,
    ) -> bool:
        """在指定活跃 Run 的 `harness.run` Span 上记录 `PromptCacheBreak` 事件。"""
        return self._slots.record_prompt_cache_break(
            run_id,
            reason=reason,
            expected_prefix_hash=expected_prefix_hash,
            actual_prefix_hash=actual_prefix_hash,
            cached_tokens_before=cached_tokens_before,
            cached_tokens_after=cached_tokens_after,
            attributes=attributes,
        )

    async def _release_slot_callback(self, run_id: str, status: WaitSlotStatus) -> None:
        """供 `RunExecutionContext` 回调释放指定等待态并发槽。"""
        await self._slots.release_llm_slot(run_id, status=status)

    async def release_llm_slot(
        self,
        run_id: str,
        *,
        status: WaitSlotStatus = "waiting_for_user",
        event_id: str | None = None,
        tool_name: str | None = None,
        sender: str | None = None,
    ) -> None:
        """挂起等待用户决策或对等 Bot 回复并释放 LLM 并发槽。"""
        await self._slots.release_llm_slot(run_id, status=status, event_id=event_id, tool_name=tool_name, sender=sender)

    async def reacquire_llm_slot(
        self,
        run_id: str,
        *,
        event_id: str | None = None,
        tool_name: str | None = None,
        decision: str | None = None,
        message_count: int | None = None,
    ) -> None:
        """结束挂起等待并重新获取 LLM 并发槽。"""
        await self._slots.reacquire_llm_slot(
            run_id, event_id=event_id, tool_name=tool_name, decision=decision, message_count=message_count
        )

    @asynccontextmanager
    async def llm_slot_suspended(
        self,
        run_id: str,
        *,
        status: WaitSlotStatus = "waiting_for_user",
    ) -> AsyncGenerator[None]:
        """上下文管理器形式的槽位释放与恢复。"""
        await self.release_llm_slot(run_id, status=status)
        try:
            yield
        finally:
            active = self._active_by_run.get(run_id)
            if active is not None and not active.cancel_requested and active.phase != RunLifecycleState.CLOSED:
                await self.reacquire_llm_slot(run_id)

    # ==================== Lifecycle, Recovery & Queue ====================

    async def recover_on_startup(
        self,
        *,
        deliver_pending_message: Callable[[BotMessageRow], Awaitable[bool]] | None = None,
    ) -> StartupRecoveryReport:
        """服务启动恢复：原子中断遗留的未终态 Run、续跑可恢复 Dispatch、补投 pending 邮件并排空队列。"""
        return await self._recovery.recover_on_startup(
            resume_session=self.resume_session,
            deliver_pending_message=deliver_pending_message,
            drain_session_queue=self._spawner.schedule_queue_drain,
        )

    def cancel_pending_timers(self) -> None:
        """取消所有挂起的延迟退避定时器（服务停机时调用）。"""
        self._executor.cancel_pending_timers()

    async def submit_message(
        self,
        session_id: str,
        item: RunInputItem,
        *,
        delivery_mode: DeliveryMode = "auto",
        trigger_kind: RunTriggerKind = "user",
        priority: int | None = None,
        traceparent: str | None = None,
        tracestate: str | None = None,
        parent_context: W3CTraceContext | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
    ) -> RunSubmissionResult:
        """向指定会话提交消息：空闲则立即起跑，运行中按 `delivery_mode` 执行 Steer / Queue / Interrupt。"""
        self._spawner.assert_accepting()
        async with self.session_lock(session_id):
            session_row = await self._require_session(session_id)
            active = self._active_by_session.get(session_id)
            effective_priority = priority if priority is not None else default_priority_for_trigger(trigger_kind)
            if active is not None:
                return await self._queue_ops.handle_mid_run_submission(
                    session_row,
                    active,
                    item,
                    delivery_mode=delivery_mode,
                    trigger_kind=trigger_kind,
                    priority=effective_priority,
                    swarm_id=swarm_id,
                    dispatch_id=dispatch_id,
                    traceparent=traceparent,
                    tracestate=tracestate,
                )
            run_id = generate_id(ID_PREFIX_RUN)
            node_entry = await self._queue_ops.append_user_turn_node(session_row, item, run_id=run_id)
            await self._spawner.spawn_managed_run(
                session_row,
                inputs=(item,),
                trigger_kind=trigger_kind,
                priority=effective_priority,
                run_id=run_id,
                traceparent=traceparent,
                tracestate=tracestate,
                parent_context=parent_context,
                swarm_id=swarm_id,
                dispatch_id=dispatch_id,
            )
            return RunSubmissionResult(
                disposition="started",
                session_id=session_row.id,
                run_id=run_id,
                node_id=node_entry.node_id,
                queue_item_id=None,
                delivery_mode=delivery_mode,
            )

    async def stop_session(self, session_id: str, *, drain_queue_on_exit: bool = False) -> RunRow | None:
        """无死锁优雅取消当前会话活跃 Run。"""
        async with self.session_lock(session_id):
            return await self.stop_session_locked(
                session_id,
                drain_queue_on_exit=drain_queue_on_exit,
                wait_exit=False,
            )

    async def stop_session_locked(
        self,
        session_id: str,
        *,
        drain_queue_on_exit: bool = False,
        wait_exit: bool = False,
        wait_timeout: float = 10.0,
        force_kill_timeout: float = 2.0,
    ) -> RunRow | None:
        """在已持 `session_lock` 前提下取消活跃 Run；等待超时升级 `force_kill`，仍存活则抛错。"""
        await self._require_session(session_id)
        active = self._active_by_session.get(session_id)
        if active is None:
            return await self._recovery.cancel_orphan_active_row(session_id)
        active.drain_queue_on_exit = drain_queue_on_exit
        await self._executor.cancel_active_run(active)
        if wait_exit:
            await self._await_cancelled_run_exit(
                session_id,
                active,
                wait_timeout=wait_timeout,
                force_kill_timeout=force_kill_timeout,
            )
        return await self._run_repo.get(active.run_id)

    async def _await_cancelled_run_exit(
        self,
        session_id: str,
        active: ActiveRun,
        *,
        wait_timeout: float,
        force_kill_timeout: float,
    ) -> None:
        """等待被取消的 Run 退出；超时触发 `force_kill` 复等，仍存活则抛出 `RUN_STOP_TIMEOUT` 阻断后续破坏性操作。"""
        task = active.task
        if task is not None and not task.done():
            try:
                await asyncio.wait_for(asyncio.shield(task), timeout=wait_timeout)
            except asyncio.CancelledError:
                pass
            except TimeoutError:
                await self._escalate_force_kill_and_wait(
                    session_id,
                    active,
                    wait_timeout=wait_timeout,
                    force_kill_timeout=force_kill_timeout,
                )
        if (task is not None and not task.done()) or self._active_by_session.get(session_id) is active:
            log.error(
                "活跃 Run 取消与强杀后仍未退出，阻断会话重置",
                event_name="run_stop_force_kill_timeout",
                session_id=session_id,
                run_id=active.run_id,
                force_kill_timeout=force_kill_timeout,
            )
            raise SessionOperationError(
                "RUN_STOP_TIMEOUT",
                f"Active run '{active.run_id}' did not exit after cancel and force_kill.",
                http_status=409,
                retryable=True,
                details={"session_id": session_id, "run_id": active.run_id},
            )

    async def _escalate_force_kill_and_wait(
        self,
        session_id: str,
        active: ActiveRun,
        *,
        wait_timeout: float,
        force_kill_timeout: float,
    ) -> None:
        """取消等待超时时记录告警、升级调用句柄 `force_kill()` 并等待短确认窗口。"""
        log.warning(
            "等待活跃 Run 取消退出超时，升级触发 force_kill",
            event_name="run_stop_wait_timeout",
            session_id=session_id,
            run_id=active.run_id,
            wait_timeout=wait_timeout,
        )
        handle: HarnessRunHandle | None = None
        async with active.lock:
            handle = active.handle
        if handle is not None:
            try:
                await handle.force_kill()
            except Exception as exc:  # noqa: BLE001
                log.warning(
                    "升级调用 force_kill 失败",
                    event_name="run_force_kill_failed",
                    session_id=session_id,
                    run_id=active.run_id,
                    error=str(exc),
                )
        task = active.task
        if task is not None and not task.done():
            task.cancel()
            with contextlib.suppress(asyncio.CancelledError, TimeoutError):
                await asyncio.wait_for(asyncio.shield(task), timeout=force_kill_timeout)

    async def cancel_pending_queue_locked(self, session_id: str) -> list[RunQueueItemRow]:
        """在调用方已持有 `session_lock(session_id)` 前提下取消会话全部待处理队列项。"""
        cancelled = await self._queue_repo.cancel_pending_for_session(session_id)
        if cancelled:
            session_row = await self._session_repo.get(session_id)
            if session_row is not None:
                for row in cancelled:
                    self._queue_ops.publish_queue_updated(session_row, row)
        return cancelled

    async def cancel_run(self, run_id: str, *, drain_queue_on_exit: bool = False) -> RunRow:
        """按 `run_id` 优雅取消指定 Run。"""
        active = self._active_by_run.get(run_id)
        if active is not None:
            active.drain_queue_on_exit = drain_queue_on_exit
            await self._executor.cancel_active_run(active)
        row = await self._run_repo.get(run_id)
        if row is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        if row.status in INCOMPLETE_RUN_STATUSES and active is None:
            row = await self._run_repo.update_status(run_id, status="cancelled")
        return row

    async def resume_session(
        self,
        session_id: str,
        *,
        fallback_model: str | None = None,
        allow_in_place_handoff: bool = False,
    ) -> RunRow:
        """一键恢复中断或因 `MODEL_UNAVAILABLE` 失败的会话。"""
        return await self._spawner.resume_session(
            session_id,
            fallback_model=fallback_model,
            allow_in_place_handoff=allow_in_place_handoff,
        )

    async def list_queue(self, session_id: str) -> list[RunQueueItemRow]:
        """按队列顺序返回指定会话当前待处理的 Steer/Queue 消息项。"""
        await self._require_session(session_id)
        return await self._queue_repo.list_pending(session_id)

    async def update_queue_item(
        self,
        session_id: str,
        queue_item_id: str,
        *,
        item: RunInputItem | None = None,
        delivery_mode: QueueDeliveryMode | None = None,
    ) -> RunQueueItemRow:
        """编辑仍在排队中的消息内容或投递模式。"""
        async with self.session_lock(session_id):
            session_row = await self._require_session(session_id)
            return await self._queue_ops.update_item(session_row, queue_item_id, item=item, delivery_mode=delivery_mode)

    async def delete_queue_item(self, session_id: str, queue_item_id: str) -> RunQueueItemRow:
        """取消指定排队消息项。"""
        async with self.session_lock(session_id):
            session_row = await self._require_session(session_id)
            return await self._queue_ops.cancel_item(session_row, queue_item_id)

    async def promote_queue_item(self, session_id: str, queue_item_id: str) -> RunQueueItemRow:
        """将排队消息提升至队首并尽可能立即以 Steer 发射。"""
        async with self.session_lock(session_id):
            session_row = await self._require_session(session_id)
            promoted, input_item = await self._queue_ops.promote_item(session_row, queue_item_id)
            active = self._active_by_session.get(session_id)
            if active is not None:
                if self._runner.capabilities(active.harness_id).live_steer:
                    return await self._queue_ops.try_live_steer(session_row, active, promoted, input_item)
                self._queue_ops.publish_queue_updated(session_row, promoted)
                return promoted
            consumed, next_input, run_id = await self._queue_ops.consume_queued_item_for_run(session_row, promoted)
            await self._spawner.spawn_managed_run(
                session_row, inputs=(next_input,), trigger_kind="user", priority=PRIORITY_INTERACTIVE, run_id=run_id
            )
            return consumed

    def _schedule_queue_drain(self, session_id: str) -> None:
        """委托派发器在 Run 退出后异步排空下一条排队消息。"""
        self._spawner.schedule_queue_drain(session_id)

    async def _persist_outcome(self, active: ActiveRun, session_row: SessionRow, outcome: HarnessRunOutcome) -> bool:
        """委托持久化器执行 Run 结果一致性校验与落盘。"""
        return await self._persister.persist_outcome(active, session_row, outcome)

    async def _update_session_after_run(
        self, active: ActiveRun, session_row: SessionRow, outcome: HarnessRunOutcome
    ) -> bool:
        """委托持久化器执行会话上下文统计与原生线程水位回填。"""
        return await self._persister.update_session_after_run(active, session_row, outcome)

    async def _require_session(self, session_id: str) -> SessionRow:
        """按主键查询会话，缺失时抛出 `ResourceNotFoundError`。"""
        row = await self._session_repo.get(session_id)
        if row is None:
            raise ResourceNotFoundError(entity="session", entity_id=session_id)
        return row

    def _publish_run_state(self, session_id: str, harness: HarnessId, run_id: str, status: str) -> None:
        """向单会话实时总线发布 `run.state` 生命周期事件。"""
        if self._realtime.is_closed:
            return
        self._realtime.publish_session(
            session_id, SessionEventType.RUN_STATE, harness=harness, run_id=run_id, payload={"status": status}
        )


__all__ = [
    "SETTING_CONTINUE_THREADS_AFTER_RESTART",
    "SETTING_FOLLOW_UP_BEHAVIOR",
    "ActiveRun",
    "RunScheduler",
    "RunSubmissionResult",
    "StartupRecoveryReport",
    "SubmissionDisposition",
]
