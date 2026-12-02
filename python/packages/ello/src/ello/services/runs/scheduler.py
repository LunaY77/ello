# pyright: strict
"""RunScheduler：零全局串行锁并发调度、Per-Harness 防封号护栏、Steer/Queue 操控与 D12 重启恢复引擎。"""

from __future__ import annotations

import asyncio
import json
import time
from collections.abc import AsyncGenerator, Awaitable, Callable, Mapping
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Any, Literal, cast
from weakref import WeakValueDictionary

from loguru import logger
from pydantic import BaseModel, ConfigDict, JsonValue
from sqlalchemy import select

from ello.core.errors import (
    DomainError,
    ModelUnavailableError,
    ResourceNotFoundError,
    RunActiveError,
    ServerDrainingError,
)
from ello.core.lifespan import RunTaskRegistry
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotRow, RunQueueItemRow, RunRow, SessionRow
from ello.db.v2_schema import (
    ID_PREFIX_RUN,
    QueueDeliveryMode,
    RunTriggerKind,
    generate_id,
)
from ello.realtime.hub import RealtimeHub
from ello.realtime.session_bus import HARNESS_IDS, HarnessId, SessionEventType
from ello.repositories.v2 import (
    AppSettingRepository,
    BotRepository,
    RunQueueRepository,
    RunV2Repository,
    SessionV2Repository,
    WorktreeRepository,
)
from ello_agent.messages import AssistantMessageItem, ItemMeta, Message, OutputTextPart, UsageTotals
from ello_agent.session import NodeIndexEntry, RunEndedData, RunStartedData, SystemNoticeData

from .errors import SessionOperationError
from .gate import ConcurrencyGate, ConcurrencySnapshot, SlotPermit
from .journal import SessionJournal
from .policy import HarnessConcurrencyPolicy
from .ports import (
    BACKGROUND_TRIGGER_KINDS,
    PRIORITY_APPROVAL_RESUME,
    PRIORITY_INTERACTIVE,
    DeliveryMode,
    GitCheckpointPort,
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunnerPort,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunLifecycleState,
    default_priority_for_trigger,
)

SETTING_FOLLOW_UP_BEHAVIOR = "follow_up_behavior"
SETTING_CONTINUE_THREADS_AFTER_RESTART = "continue_threads_after_restart"

type SubmissionDisposition = Literal["started", "steered", "queued", "interrupting"]


class RunSubmissionResult(BaseModel):
    """消息入站后的调度结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    disposition: SubmissionDisposition
    session_id: str
    run_id: str | None = None
    node_id: str | None = None
    queue_item_id: str | None = None
    delivery_mode: DeliveryMode


class StartupRecoveryReport(BaseModel):
    """服务重启恢复审计报告（对应 D12）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    interrupted_run_ids: tuple[str, ...]
    interrupted_session_ids: tuple[str, ...]
    auto_resumed_session_ids: tuple[str, ...]
    continue_threads_after_restart: bool


@dataclass(slots=True)
class _ActiveRun:
    run_id: str
    session_id: str
    bot_id: str
    harness_id: HarnessId
    priority: int
    is_background: bool
    phase: RunLifecycleState = RunLifecycleState.PENDING
    cancel_requested: bool = False
    drain_queue_on_exit: bool = True
    waiting_for_user: bool = False
    permit: SlotPermit | None = None
    handle: HarnessRunHandle | None = None
    task: asyncio.Task[None] | None = None
    lock: asyncio.Lock = field(default_factory=asyncio.Lock)


def _as_harness_id(raw: str) -> HarnessId:
    if raw in HARNESS_IDS:
        return cast("HarnessId", raw)
    return "native"


def _parse_bool_setting(raw_json: str | None, *, default: bool) -> bool:
    if raw_json is None:
        return default
    try:
        parsed = json.loads(raw_json)
    except ValueError:
        return default
    return bool(parsed) if isinstance(parsed, bool) else default


def _parse_follow_up_behavior(raw_json: str | None) -> Literal["steer", "queue"]:
    if raw_json is None:
        return "steer"
    try:
        parsed = json.loads(raw_json)
    except ValueError:
        return "steer"
    if parsed == "queue":
        return "queue"
    return "steer"


def _build_user_message(item: RunInputItem, *, run_id: str) -> Message:
    parts: list[dict[str, Any]] = []
    if item.parts:
        parts.extend(dict(part) for part in item.parts)
    if not parts:
        parts.append({"type": "input_text", "text": item.text})
    metadata: dict[str, JsonValue] | None = None
    if item.segments or item.mentioned_bot_ids:
        metadata = {
            "segments": list(item.segments),
            "mentioned_bot_ids": list(item.mentioned_bot_ids),
        }
    message = Message.user(parts, input_id=item.input_id, run_id=run_id)
    if metadata is None:
        return message
    return message.model_copy(update={"meta": message.meta.model_copy(update={"metadata": metadata})})


def _to_usage_totals(outcome: HarnessRunOutcome) -> UsageTotals | None:
    if outcome.usage is None:
        return None
    return UsageTotals(
        requests=outcome.usage.requests,
        tool_calls=outcome.usage.tool_calls,
        prompt_tokens=outcome.usage.prompt_tokens,
        completion_tokens=outcome.usage.completion_tokens,
        cache_read_tokens=outcome.usage.cache_read_tokens,
        cache_write_tokens=outcome.usage.cache_write_tokens,
    )


class RunScheduler:
    """Ello v2 并发调度、运行中 Steer/Queue、审批槽释放与重启恢复核心引擎。

    - 零全局串行锁：仅保证单 Session 互斥，多 Bot × 多 Session 真并行执行；
    - Per-Harness 并发上限（默认 `agy<=2`/`claude<=2`/`codex<=3`/`native<=8`）与 `300ms` 外部 CLI 启动错峰；
    - D7 内联审批槽释放：`waiting_for_user` 保持 Session 互斥锁同时释放全局/Harness LLM 槽；
    - 无 `started.wait()` 死锁：`pending -> starting -> streaming -> closing -> closed` 显式状态机；
    - 所有后台协程严格托管于 `RunTaskRegistry`，停机零游离 Task。
    """

    def __init__(
        self,
        *,
        db: V2Database,
        journal: SessionJournal,
        runner: HarnessRunnerPort,
        realtime: RealtimeHub,
        task_registry: RunTaskRegistry,
        policy: HarnessConcurrencyPolicy | None = None,
        git_checkpoint: GitCheckpointPort | None = None,
        monotonic: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], Awaitable[None]] = asyncio.sleep,
    ) -> None:
        self._db = db
        self._journal = journal
        self._runner = runner
        self._realtime = realtime
        self._task_registry = task_registry
        self._git_checkpoint = git_checkpoint
        self._gate = ConcurrencyGate(policy, monotonic=monotonic, sleep=sleep)
        self._session_repo = SessionV2Repository(db)
        self._bot_repo = BotRepository(db)
        self._worktree_repo = WorktreeRepository(db)
        self._run_repo = RunV2Repository(db)
        self._queue_repo = RunQueueRepository(db)
        self._setting_repo = AppSettingRepository(db)

        self._session_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()
        self._active_by_session: dict[str, _ActiveRun] = {}
        self._active_by_run: dict[str, _ActiveRun] = {}

    @property
    def policy(self) -> HarnessConcurrencyPolicy:
        """当前并发与错峰策略配置。"""
        return self._gate.policy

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

    def session_lock(self, session_id: str) -> asyncio.Lock:
        """返回指定会话的统一互斥锁，供调度器与 SessionManager 共用消除 TOCTOU 竞态。"""
        return self._lock_for_session(session_id)

    def _lock_for_session(self, session_id: str) -> asyncio.Lock:
        lock = self._session_locks.get(session_id)
        if lock is None:
            lock = asyncio.Lock()
            self._session_locks[session_id] = lock
        return lock

    async def recover_on_startup(self) -> StartupRecoveryReport:
        """服务启动恢复（D12）：标记遗留活跃 Run 为 `interrupted`（保留 pending Inbox），按设置决定是否自动续跑。"""
        async with self._db.read_session() as db_session:
            stmt = select(RunRow).where(RunRow.status.in_(("running", "waiting_for_user")))
            stale_runs = list((await db_session.execute(stmt)).scalars().all())

        setting_row = await self._setting_repo.get(SETTING_CONTINUE_THREADS_AFTER_RESTART)
        continue_after_restart = _parse_bool_setting(
            setting_row.value_json if setting_row is not None else None,
            default=False,
        )

        if not stale_runs:
            return StartupRecoveryReport(
                interrupted_run_ids=(),
                interrupted_session_ids=(),
                auto_resumed_session_ids=(),
                continue_threads_after_restart=continue_after_restart,
            )

        await self._run_repo.mark_active_interrupted()
        interrupted_run_ids = tuple(run.id for run in stale_runs)
        interrupted_session_ids = tuple(dict.fromkeys(run.session_id for run in stale_runs))
        for run in stale_runs:
            self._publish_run_state(
                run.session_id,
                _as_harness_id(run.harness_id),
                run.id,
                "interrupted",
            )
        logger.info(
            "重启恢复完成 interrupted_runs={} continue_threads_after_restart={}",
            len(stale_runs),
            continue_after_restart,
        )

        auto_resumed: list[str] = []
        if continue_after_restart:
            waiting_sessions = {run.session_id for run in stale_runs if run.status == "waiting_for_user"}
            seen_sessions: set[str] = set()
            for run in stale_runs:
                if run.session_id in waiting_sessions or run.session_id in seen_sessions:
                    continue
                seen_sessions.add(run.session_id)
                await self.resume_session(run.session_id)
                auto_resumed.append(run.session_id)

        return StartupRecoveryReport(
            interrupted_run_ids=interrupted_run_ids,
            interrupted_session_ids=interrupted_session_ids,
            auto_resumed_session_ids=tuple(auto_resumed),
            continue_threads_after_restart=continue_after_restart,
        )

    async def submit_message(
        self,
        session_id: str,
        item: RunInputItem,
        *,
        delivery_mode: DeliveryMode = "auto",
        trigger_kind: RunTriggerKind = "user",
        priority: int | None = None,
    ) -> RunSubmissionResult:
        """向指定会话提交消息：空闲则立即起跑，运行中按 `delivery_mode` 执行 Steer / Queue / Interrupt。"""
        self._assert_accepting()
        async with self._lock_for_session(session_id):
            session_row = await self._require_session(session_id)
            active = await self._find_active_run(session_id)
            if active is None:
                return await self._start_fresh_run(
                    session_row,
                    item,
                    delivery_mode=delivery_mode,
                    trigger_kind=trigger_kind,
                    priority=priority,
                )
            return await self._handle_mid_run_submission(session_row, active, item, delivery_mode=delivery_mode)

    async def stop_session(self, session_id: str, *, drain_queue_on_exit: bool = False) -> RunRow | None:
        """无死锁优雅取消当前会话活跃 Run（状态机覆盖 `pending/starting/streaming/closing`）。"""
        async with self._lock_for_session(session_id):
            await self._require_session(session_id)
            active = self._active_by_session.get(session_id)
            if active is None:
                return await self._cancel_orphan_active_row(session_id)
            active.drain_queue_on_exit = drain_queue_on_exit
            await self._cancel_active_run(active)
        return await self._run_repo.get(active.run_id)

    async def cancel_run(self, run_id: str, *, drain_queue_on_exit: bool = False) -> RunRow:
        """按 `run_id` 优雅取消指定 Run。"""
        active = self._active_by_run.get(run_id)
        if active is not None:
            active.drain_queue_on_exit = drain_queue_on_exit
            await self._cancel_active_run(active)
        row = await self._run_repo.get(run_id)
        if row is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        if row.status in ("queued", "running", "waiting_for_user") and active is None:
            row = await self._run_repo.update_status(run_id, status="cancelled")
        return row

    async def resume_session(
        self,
        session_id: str,
        *,
        fallback_model: str | None = None,
        allow_in_place_handoff: bool = False,
    ) -> RunRow:
        """一键恢复中断或因 `MODEL_UNAVAILABLE` 失败的会话（支持切换 `fallback_model` 与原地交接）。"""
        self._assert_accepting()
        async with self._lock_for_session(session_id):
            session_row = await self._require_session(session_id)
            if await self._find_active_run(session_id) is not None:
                raise RunActiveError(f"Session '{session_id}' already has an active run.")
            recent_runs = await self._run_repo.list_by_session(session_id, limit=1)
            pending_items = await self._queue_repo.list_pending(session_id)
            latest_run = recent_runs[0] if recent_runs else None
            recoverable = (
                (latest_run is not None and latest_run.status in {"interrupted", "failed"})
                or bool(pending_items)
                or fallback_model is not None
            )
            if not recoverable:
                raise SessionOperationError(
                    "NO_RECOVERABLE_RUN",
                    f"Session '{session_id}' has no interrupted or failed run to resume.",
                    http_status=409,
                )

            handoff_context: str | None = None
            if fallback_model is not None:
                session_row = await self._apply_fallback_model(
                    session_row,
                    fallback_model=fallback_model,
                    allow_in_place_handoff=allow_in_place_handoff,
                )
                if allow_in_place_handoff:
                    handoff_context = f"Resumed session after switching model to {fallback_model}."

            inputs: tuple[RunInputItem, ...] = ()
            run_id: str | None = None
            if pending_items:
                _consumed, next_input, run_id = await self._consume_queued_item_for_run(
                    session_row,
                    pending_items[0],
                )
                inputs = (next_input,)

            return await self._spawn_managed_run(
                session_row,
                inputs=inputs,
                trigger_kind="user",
                priority=PRIORITY_INTERACTIVE,
                run_id=run_id,
                handoff_context=handoff_context,
                resume_from_interrupted=True,
            )

    async def release_llm_slot(self, run_id: str) -> None:
        """D7 内联审批挂起：保持单 Session 互斥锁，释放全局/Harness/Bot LLM 并发槽，不饿死其他会话。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        permit_to_release: SlotPermit | None = None
        async with active.lock:
            if active.waiting_for_user or active.permit is None:
                return
            active.waiting_for_user = True
            permit_to_release = active.permit
            active.permit = None
        await self._run_repo.update_status(run_id, status="waiting_for_user")
        self._publish_run_state(active.session_id, active.harness_id, run_id, "waiting_for_user")
        await self._gate.release(permit_to_release)
        logger.info("内联审批释放 LLM 并发槽 run_id={} session_id={}", run_id, active.session_id)

    async def reacquire_llm_slot(self, run_id: str) -> None:
        """D7 内联审批恢复：重新获取 LLM 并发槽并将 Run 状态切回 `running`。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        async with active.lock:
            if not active.waiting_for_user and active.permit is not None:
                return
            if active.cancel_requested or active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                raise asyncio.CancelledError(f"Run {run_id} was cancelled while waiting for user")
        permit = await self._gate.acquire(
            run_id=active.run_id,
            bot_id=active.bot_id,
            harness_id=active.harness_id,
            priority=max(active.priority, PRIORITY_APPROVAL_RESUME),
            is_background=active.is_background,
        )
        should_release = False
        async with active.lock:
            if active.cancel_requested or active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                should_release = True
            else:
                active.permit = permit
                active.waiting_for_user = False
        if should_release:
            await self._gate.release(permit)
            raise asyncio.CancelledError(f"Run {run_id} was cancelled during slot reacquire")
        await self._run_repo.update_status(run_id, status="running")
        self._publish_run_state(active.session_id, active.harness_id, run_id, "running")
        logger.info("内联审批重获 LLM 并发槽 run_id={} session_id={}", run_id, active.session_id)

    @asynccontextmanager
    async def llm_slot_suspended(self, run_id: str) -> AsyncGenerator[None]:
        """上下文管理器形式的 D7 槽位释放与恢复，确保异常路径不泄漏槽位。"""
        await self.release_llm_slot(run_id)
        try:
            yield
        finally:
            active = self._active_by_run.get(run_id)
            if active is not None and not active.cancel_requested and active.phase != RunLifecycleState.CLOSED:
                await self.reacquire_llm_slot(run_id)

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
        """编辑仍在排队中的消息内容或投递模式（支撑 `⌥Up` 撤回编辑）。"""
        async with self._lock_for_session(session_id):
            session_row = await self._require_session(session_id)
            existing = await self._require_queue_item(session_id, queue_item_id)
            if existing.status != "queued":
                raise SessionOperationError(
                    "INVALID_QUEUE_STATE",
                    f"Queue item '{queue_item_id}' in status '{existing.status}' cannot be modified.",
                    http_status=409,
                )
            payload = item.model_dump(mode="json") if item is not None else None
            updated = await self._queue_repo.update_item(
                queue_item_id,
                delivery_mode=delivery_mode,
                payload=payload,
            )
            self._publish_queue_updated(session_row, updated)
            return updated

    async def delete_queue_item(self, session_id: str, queue_item_id: str) -> RunQueueItemRow:
        """取消指定排队消息项。"""
        async with self._lock_for_session(session_id):
            session_row = await self._require_session(session_id)
            existing = await self._require_queue_item(session_id, queue_item_id)
            if existing.status not in ("queued", "steering"):
                raise SessionOperationError(
                    "INVALID_QUEUE_STATE",
                    f"Queue item '{queue_item_id}' in status '{existing.status}' cannot be cancelled.",
                    http_status=409,
                )
            cancelled = await self._queue_repo.update_item(queue_item_id, status="cancelled")
            self._publish_queue_updated(session_row, cancelled)
            return cancelled

    async def promote_queue_item(self, session_id: str, queue_item_id: str) -> RunQueueItemRow:
        """将排队消息提升至队首并尽可能立即以 Steer 发射（支撑 `⇧⌘Enter`）。"""
        async with self._lock_for_session(session_id):
            session_row = await self._require_session(session_id)
            existing = await self._require_queue_item(session_id, queue_item_id)
            if existing.status != "queued":
                raise SessionOperationError(
                    "INVALID_QUEUE_STATE",
                    f"Queue item '{queue_item_id}' in status '{existing.status}' cannot be promoted.",
                    http_status=409,
                )
            promoted = await self._queue_repo.promote(queue_item_id)
            active = self._active_by_session.get(session_id)
            input_item = self._deserialize_queue_input(promoted)
            if active is not None:
                caps = self._runner.capabilities(active.harness_id)
                if caps.live_steer:
                    promoted = await self._try_live_steer(session_row, active, promoted, input_item)
                else:
                    self._publish_queue_updated(session_row, promoted)
                return promoted
            # 若会话已变为空闲，立即消费队首启动 Run
            consumed, next_input, run_id = await self._consume_queued_item_for_run(session_row, promoted)
            await self._spawn_managed_run(
                session_row,
                inputs=(next_input,),
                trigger_kind="user",
                priority=PRIORITY_INTERACTIVE,
                run_id=run_id,
            )
            return consumed

    async def _start_fresh_run(
        self,
        session_row: SessionRow,
        item: RunInputItem,
        *,
        delivery_mode: DeliveryMode,
        trigger_kind: RunTriggerKind,
        priority: int | None,
    ) -> RunSubmissionResult:
        run_id = generate_id(ID_PREFIX_RUN)
        node_entry = await self._append_user_turn_node(session_row, item, run_id=run_id)
        effective_priority = priority if priority is not None else default_priority_for_trigger(trigger_kind)
        await self._spawn_managed_run(
            session_row,
            inputs=(item,),
            trigger_kind=trigger_kind,
            priority=effective_priority,
            run_id=run_id,
        )
        return RunSubmissionResult(
            disposition="started",
            session_id=session_row.id,
            run_id=run_id,
            node_id=node_entry.node_id,
            queue_item_id=None,
            delivery_mode=delivery_mode,
        )

    async def _handle_mid_run_submission(
        self,
        session_row: SessionRow,
        active: _ActiveRun,
        item: RunInputItem,
        *,
        delivery_mode: DeliveryMode,
    ) -> RunSubmissionResult:
        if delivery_mode == "interrupt":
            queued = await self._queue_repo.enqueue(
                session_id=session_row.id,
                input_id=item.input_id,
                payload=item.model_dump(mode="json"),
                delivery_mode="steer",
                status="queued",
            )
            promoted = await self._queue_repo.promote(queued.id)
            self._publish_queue_updated(session_row, promoted)
            active.drain_queue_on_exit = True
            await self._cancel_active_run(active)
            return RunSubmissionResult(
                disposition="interrupting",
                session_id=session_row.id,
                run_id=active.run_id,
                queue_item_id=promoted.id,
                delivery_mode="interrupt",
            )

        want_steer = await self._should_try_steer(active.harness_id, delivery_mode)
        if want_steer:
            queued = await self._queue_repo.enqueue(
                session_id=session_row.id,
                input_id=item.input_id,
                payload=item.model_dump(mode="json"),
                delivery_mode="steer",
                status="steering",
            )
            updated = await self._try_live_steer(session_row, active, queued, item)
            disposition: SubmissionDisposition = "steered" if updated.status == "injected" else "queued"
            return RunSubmissionResult(
                disposition=disposition,
                session_id=session_row.id,
                run_id=active.run_id,
                queue_item_id=updated.id,
                delivery_mode="steer" if disposition == "steered" else "queue",
            )

        stored_mode: QueueDeliveryMode = "queue" if delivery_mode == "queue" else "auto"
        queued = await self._queue_repo.enqueue(
            session_id=session_row.id,
            input_id=item.input_id,
            payload=item.model_dump(mode="json"),
            delivery_mode=stored_mode,
            status="queued",
        )
        self._publish_queue_updated(session_row, queued)
        return RunSubmissionResult(
            disposition="queued",
            session_id=session_row.id,
            run_id=active.run_id,
            queue_item_id=queued.id,
            delivery_mode="queue",
        )

    async def _try_live_steer(
        self,
        session_row: SessionRow,
        active: _ActiveRun,
        queue_row: RunQueueItemRow,
        item: RunInputItem,
    ) -> RunQueueItemRow:
        handle: HarnessRunHandle | None = None
        async with active.lock:
            if active.phase == RunLifecycleState.STREAMING and not active.cancel_requested:
                handle = active.handle
        injected = False
        if handle is not None:
            try:
                injected = await handle.steer(item)
            except Exception:  # noqa: BLE001  # Steer 注入失败时记录日志并安全降级为队列不丢消息
                logger.exception("实时 Steer 注入失败，自动降级为队列 run_id={} qid={}", active.run_id, queue_row.id)
                injected = False
        if injected:
            updated = await self._queue_repo.update_item(queue_row.id, status="injected")
            await self._append_user_turn_node(session_row, item, run_id=active.run_id)
        else:
            updated = await self._queue_repo.update_item(queue_row.id, status="queued")
        self._publish_queue_updated(session_row, updated)
        return updated

    async def _spawn_managed_run(
        self,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        trigger_kind: RunTriggerKind,
        priority: int,
        run_id: str | None = None,
        handoff_context: str | None = None,
        resume_from_interrupted: bool = False,
    ) -> RunRow:
        self._assert_accepting()
        session_row, switch_context = await self._apply_pending_harness_switch(session_row)
        merged_handoff = "\n\n".join(part for part in (switch_context, handoff_context) if part) or None
        harness_id = _as_harness_id(session_row.harness_id)
        run_row = await self._run_repo.create(
            run_id=run_id,
            session_id=session_row.id,
            bot_id=session_row.bot_id,
            harness_id=harness_id,
            trigger_kind=trigger_kind,
            status="queued",
            priority=priority,
        )
        active = _ActiveRun(
            run_id=run_row.id,
            session_id=session_row.id,
            bot_id=session_row.bot_id,
            harness_id=harness_id,
            priority=priority,
            is_background=trigger_kind in BACKGROUND_TRIGGER_KINDS,
        )
        self._active_by_session[session_row.id] = active
        self._active_by_run[run_row.id] = active
        self._publish_run_state(session_row.id, harness_id, run_row.id, "queued")

        async def _on_cancel() -> None:
            active.drain_queue_on_exit = False
            await self._cancel_active_run(active)

        async def _on_force_kill() -> None:
            handle = active.handle
            if handle is not None:
                await handle.force_kill()

        try:
            task = self._task_registry.spawn_run(
                run_row.id,
                self._execute_run(
                    active,
                    session_row,
                    inputs=inputs,
                    handoff_context=merged_handoff,
                    resume_from_interrupted=resume_from_interrupted,
                ),
                on_cancel=_on_cancel,
                on_force_kill=_on_force_kill,
            )
            active.task = task
        except BaseException:
            self._active_by_session.pop(session_row.id, None)
            self._active_by_run.pop(run_row.id, None)
            raise
        return run_row

    async def _execute_run(
        self,
        active: _ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> None:
        final_status: Literal["completed", "failed", "cancelled"] = "cancelled"
        try:
            permit = await self._acquire_initial_slot(active)
            if permit is None:
                await self._mark_cancelled(active)
                return
            outcome = await self._start_and_wait_harness(
                active,
                session_row,
                inputs=inputs,
                handoff_context=handoff_context,
                resume_from_interrupted=resume_from_interrupted,
            )
            final_status = outcome.status
            await self._persist_outcome(active, session_row, outcome)
        except asyncio.CancelledError:
            await self._handle_task_cancellation(active)
            raise
        except ModelUnavailableError as exc:
            final_status = "failed"
            await self._persist_domain_failure(active, session_row, exc)
        except DomainError as exc:
            final_status = "failed"
            await self._persist_domain_failure(active, session_row, exc)
        except Exception as exc:  # noqa: BLE001  # 兜底隔离未知执行器异常并落库失败状态
            final_status = "failed"
            logger.exception("Run 执行发生未预期异常 run_id={} session_id={}", active.run_id, active.session_id)
            await self._persist_unexpected_failure(active, session_row, exc)
        finally:
            await self._cleanup_active_run(active, final_status=final_status)

    async def _acquire_initial_slot(self, active: _ActiveRun) -> SlotPermit | None:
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
        active: _ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> HarnessRunOutcome:
        async with active.lock:
            if active.cancel_requested:
                return HarnessRunOutcome(status="cancelled")
            active.phase = RunLifecycleState.STARTING

        await self._run_repo.update_status(active.run_id, status="running")
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, "running")
        await self._journal.append_run_started(
            active.session_id,
            RunStartedData(run_id=active.run_id, at=datetime.now(UTC)),
        )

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

        return await handle.wait()

    async def _build_execution_request(
        self,
        active: _ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
        handoff_context: str | None,
        resume_from_interrupted: bool,
    ) -> HarnessExecutionRequest:
        bot = await self._bot_repo.get(session_row.bot_id)
        worktree = await self._worktree_repo.get(session_row.worktree_id) if session_row.worktree_id else None
        cwd = worktree.path if worktree is not None else str(self._db.home / "bots" / session_row.bot_id / "workspace")
        effective_model = session_row.model_override or (bot.default_model if bot is not None else None)
        fallback_model = bot.fallback_model if bot is not None else None
        effective_effort = session_row.effort_override or (bot.default_effort if bot is not None else "medium")
        effective_fast = (
            bool(session_row.fast_override)
            if session_row.fast_override is not None
            else (bool(bot.default_fast) if bot is not None else False)
        )
        effective_perm = self._resolve_permission_mode(session_row, bot)
        valid_ref = session_row.harness_ref if (session_row.harness_ref and not session_row.harness_ref_stale) else None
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
        )

    def _build_execution_context(self, active: _ActiveRun) -> RunExecutionContext:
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
            release_slot=lambda: self.release_llm_slot(active.run_id),
            reacquire_slot=lambda: self.reacquire_llm_slot(active.run_id),
            is_cancelling=lambda: active.cancel_requested,
        )

    async def _persist_outcome(
        self,
        active: _ActiveRun,
        session_row: SessionRow,
        outcome: HarnessRunOutcome,
    ) -> None:
        if outcome.assistant_text:
            assistant_msg = Message(
                item=AssistantMessageItem(content=[OutputTextPart(text=outcome.assistant_text)]),
                meta=ItemMeta(run_id=active.run_id),
            )
            await self._journal.append_message(
                active.session_id,
                assistant_msg,
                has_file_changes=outcome.has_file_changes,
                run_id=active.run_id,
            )

        await self._journal.append_run_ended(
            active.session_id,
            RunEndedData(
                run_id=active.run_id,
                at=datetime.now(UTC),
                status=outcome.status,
                usage=_to_usage_totals(outcome) if outcome.status == "completed" else None,
                error_message=outcome.error_message,
            ),
            has_file_changes=outcome.has_file_changes,
        )

        usage_dict = outcome.usage.model_dump(mode="json") if outcome.usage is not None else None
        await self._run_repo.update_status(
            active.run_id,
            status=outcome.status,
            usage=usage_dict,
            cost_usd_est=outcome.usage.cost_usd_est if outcome.usage is not None else None,
            cache_savings_usd_est=outcome.usage.cache_savings_usd_est if outcome.usage is not None else None,
            error_code=outcome.error_code,
            error_message=outcome.error_message,
        )
        await self._update_session_after_run(active, session_row, outcome)
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, outcome.status)

    async def _update_session_after_run(
        self,
        active: _ActiveRun,
        _session_row: SessionRow,
        outcome: HarnessRunOutcome,
    ) -> None:
        if outcome.context_tokens is None and outcome.harness_ref is None and outcome.last_suggestion is None:
            return

        now = self._db.now()
        updated_window: int | None = None
        async with self._db.uow() as uow:
            latest = await uow.session.get(SessionRow, active.session_id)
            if latest is None:
                return
            patch: dict[str, JsonValue] = {}
            if outcome.context_tokens is not None:
                updated_window = outcome.context_window if outcome.context_window is not None else latest.context_window
                latest.context_prev_tokens = latest.context_tokens
                latest.context_tokens = outcome.context_tokens
                latest.context_window = updated_window
                if outcome.context_breakdown is not None:
                    latest.context_breakdown_json = outcome.context_breakdown.model_dump_json()
                patch["context_tokens"] = outcome.context_tokens
                patch["context_window"] = updated_window
            if outcome.harness_ref is not None:
                latest.harness_ref = outcome.harness_ref
                latest.harness_ref_stale = 0
                patch["harness_ref"] = outcome.harness_ref
                patch["harness_ref_stale"] = False
            if outcome.last_suggestion is not None:
                latest.last_suggestion = outcome.last_suggestion
                patch["last_suggestion"] = outcome.last_suggestion
            latest.revision += 1
            latest.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                active.session_id,
                scope={
                    "bot_id": latest.bot_id,
                    "project_id": latest.project_id,
                    "worktree_id": latest.worktree_id,
                    "session_id": active.session_id,
                },
                revision=latest.revision,
                patch=patch,
            )

        if outcome.context_tokens is not None and updated_window is not None and not self._realtime.is_closed:
            self._realtime.publish_session(
                active.session_id,
                SessionEventType.CONTEXT_UPDATED,
                harness=active.harness_id,
                run_id=active.run_id,
                payload={"tokens": outcome.context_tokens, "window": updated_window},
            )
        if outcome.last_suggestion is not None and not self._realtime.is_closed:
            self._realtime.publish_session(
                active.session_id,
                SessionEventType.SUGGESTION_GENERATED,
                harness=active.harness_id,
                run_id=active.run_id,
                payload={"suggestion": outcome.last_suggestion},
            )

    async def _persist_domain_failure(
        self,
        active: _ActiveRun,
        _session_row: SessionRow,
        exc: DomainError,
    ) -> None:
        code = exc.error_code if isinstance(exc, SessionOperationError) else exc.code.value
        await self._run_repo.update_status(
            active.run_id,
            status="failed",
            error_code=code,
            error_message=exc.message,
        )
        if not self._realtime.is_closed:
            self._realtime.publish_session(
                active.session_id,
                SessionEventType.ERROR,
                harness=active.harness_id,
                run_id=active.run_id,
                payload={"code": code, "message": exc.message, "details": dict(exc.details)},
            )
            self._publish_run_state(active.session_id, active.harness_id, active.run_id, "failed")

    async def _persist_unexpected_failure(
        self,
        active: _ActiveRun,
        _session_row: SessionRow,
        exc: Exception,
    ) -> None:
        await self._run_repo.update_status(
            active.run_id,
            status="failed",
            error_code="INTERNAL_ERROR",
            error_message=str(exc) or type(exc).__name__,
        )
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, "failed")

    async def _handle_task_cancellation(self, active: _ActiveRun) -> None:
        handle: HarnessRunHandle | None = None
        async with active.lock:
            active.cancel_requested = True
            active.phase = RunLifecycleState.CLOSING
            handle = active.handle
        if handle is not None:
            try:
                await asyncio.shield(handle.cancel())
            except Exception:  # noqa: BLE001  # 取消路径清理不得掩盖 CancelledError
                logger.exception("取消回调清理失败 run_id={}", active.run_id)
        try:
            await asyncio.shield(self._mark_cancelled(active))
        except Exception:  # noqa: BLE001  # 停机取消时落库失败仅记录日志，避免覆盖 CancelledError
            logger.exception("取消态落库失败 run_id={}", active.run_id)

    async def _mark_cancelled(self, active: _ActiveRun) -> None:
        existing = await self._run_repo.get(active.run_id)
        if existing is not None and existing.status in ("queued", "running", "waiting_for_user"):
            await self._run_repo.update_status(active.run_id, status="cancelled")
            self._publish_run_state(active.session_id, active.harness_id, active.run_id, "cancelled")

    async def _cleanup_active_run(self, active: _ActiveRun, *, final_status: str) -> None:
        permit: SlotPermit | None = None
        async with active.lock:
            active.phase = RunLifecycleState.CLOSED
            active.waiting_for_user = False
            permit = active.permit
            active.permit = None
        if permit is not None:
            await asyncio.shield(self._gate.release(permit))
        if self._active_by_session.get(active.session_id) is active:
            self._active_by_session.pop(active.session_id, None)
        if self._active_by_run.get(active.run_id) is active:
            self._active_by_run.pop(active.run_id, None)

        if active.drain_queue_on_exit and not self._task_registry.is_draining and final_status != "failed":
            self._schedule_queue_drain(active.session_id)

    def _schedule_queue_drain(self, session_id: str) -> None:
        if self._task_registry.is_draining:
            return
        try:
            self._task_registry.spawn_background(
                f"drain:{session_id}",
                self._drain_next_queued_item(session_id),
            )
        except ServerDrainingError:
            return

    async def _drain_next_queued_item(self, session_id: str) -> None:
        async with self._lock_for_session(session_id):
            if self._task_registry.is_draining or await self._find_active_run(session_id) is not None:
                return
            session_row = await self._session_repo.get(session_id)
            if session_row is None:
                return
            pending = await self._queue_repo.list_pending(session_id)
            next_item = next((row for row in pending if row.status == "queued"), None)
            if next_item is None:
                return
            _consumed, input_item, run_id = await self._consume_queued_item_for_run(session_row, next_item)
            await self._spawn_managed_run(
                session_row,
                inputs=(input_item,),
                trigger_kind="user",
                priority=PRIORITY_INTERACTIVE,
                run_id=run_id,
            )

    async def _consume_queued_item_for_run(
        self,
        session_row: SessionRow,
        item_row: RunQueueItemRow,
    ) -> tuple[RunQueueItemRow, RunInputItem, str]:
        consumed = await self._queue_repo.update_item(item_row.id, status="consumed")
        self._publish_queue_updated(session_row, consumed)
        next_input = self._deserialize_queue_input(consumed)
        run_id = generate_id(ID_PREFIX_RUN)
        await self._append_user_turn_node(session_row, next_input, run_id=run_id)
        return consumed, next_input, run_id

    async def _cancel_active_run(self, active: _ActiveRun) -> None:
        handle_to_cancel: HarnessRunHandle | None = None
        task_to_cancel: asyncio.Task[None] | None = None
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
                if active.waiting_for_user:
                    task_to_cancel = active.task
        if handle_to_cancel is not None:
            await handle_to_cancel.cancel()
        if task_to_cancel is not None and not task_to_cancel.done():
            task_to_cancel.cancel()

    async def _cancel_orphan_active_row(self, session_id: str) -> RunRow | None:
        row = await self._run_repo.get_active_for_session(session_id)
        if row is None:
            return None
        updated = await self._run_repo.update_status(row.id, status="cancelled")
        self._publish_run_state(session_id, _as_harness_id(row.harness_id), row.id, "cancelled")
        return updated

    async def _append_user_turn_node(
        self,
        session_row: SessionRow,
        item: RunInputItem,
        *,
        run_id: str | None,
    ) -> NodeIndexEntry:
        checkpoint_ref: str | None = None
        if session_row.worktree_id and self._git_checkpoint is not None:
            worktree = await self._worktree_repo.get(session_row.worktree_id)
            if worktree is not None:
                checkpoint_ref = await self._git_checkpoint.create_checkpoint(
                    worktree.path,
                    label=f"turn:{session_row.id}:{item.input_id}",
                )
        message = _build_user_message(item, run_id=run_id or "")
        return await self._journal.append_message(
            session_row.id,
            message,
            reply_to_node_id=item.reply_to_node_id,
            git_checkpoint_ref=checkpoint_ref,
            source_kind=item.source_kind,
            source_connector_id=item.source_connector_id,
            input_id=item.input_id,
            run_id=run_id,
        )

    async def _apply_pending_harness_switch(self, session_row: SessionRow) -> tuple[SessionRow, str | None]:
        target_harness = session_row.pending_harness_switch
        if not target_harness:
            return session_row, None
        now = self._db.now()
        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, session_row.id)
            if live is None or not live.pending_harness_switch:
                return (live or session_row), None
            previous_harness = live.harness_id
            next_harness = live.pending_harness_switch
            live.harness_id = next_harness
            live.harness_ref = None
            live.harness_ref_stale = 0
            live.pending_harness_switch = None
            live.revision += 1
            live.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                live.id,
                scope={
                    "bot_id": live.bot_id,
                    "project_id": live.project_id,
                    "worktree_id": live.worktree_id,
                    "session_id": live.id,
                },
                revision=live.revision,
                patch={"harness_id": next_harness, "pending_harness_switch": None},
            )
            updated = live
        await self._journal.append_notice(
            session_row.id,
            SystemNoticeData(
                code="harness.epoch",
                text=f"Switched harness from {previous_harness} to {next_harness} for new turn.",
                metadata={"from_harness": previous_harness, "to_harness": next_harness},
            ),
        )
        return updated, f"Handed over from harness '{previous_harness}' to '{next_harness}'."

    async def _apply_fallback_model(
        self,
        session_row: SessionRow,
        *,
        fallback_model: str,
        allow_in_place_handoff: bool,
    ) -> SessionRow:
        now = self._db.now()
        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, session_row.id)
            if live is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_row.id)
            live.model_override = fallback_model
            if allow_in_place_handoff:
                live.harness_ref_stale = 1
            live.revision += 1
            live.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "updated",
                live.id,
                scope={
                    "bot_id": live.bot_id,
                    "project_id": live.project_id,
                    "worktree_id": live.worktree_id,
                    "session_id": live.id,
                },
                revision=live.revision,
                patch={"model_override": fallback_model, "harness_ref_stale": bool(live.harness_ref_stale)},
            )
            updated = live
        if allow_in_place_handoff:
            await self._journal.append_notice(
                session_row.id,
                SystemNoticeData(
                    code="harness.epoch",
                    text=f"In-place context handoff activated with fallback model '{fallback_model}'.",
                    metadata={"fallback_model": fallback_model},
                ),
            )
        return updated

    async def _should_try_steer(self, harness_id: HarnessId, delivery_mode: DeliveryMode) -> bool:
        if delivery_mode == "queue":
            return False
        caps = self._runner.capabilities(harness_id)
        if delivery_mode == "steer":
            return caps.live_steer
        setting = await self._setting_repo.get(SETTING_FOLLOW_UP_BEHAVIOR)
        behavior = _parse_follow_up_behavior(setting.value_json if setting is not None else None)
        return behavior == "steer" and caps.live_steer

    async def _find_active_run(self, session_id: str) -> _ActiveRun | None:
        return self._active_by_session.get(session_id)

    async def _require_session(self, session_id: str) -> SessionRow:
        row = await self._session_repo.get(session_id)
        if row is None:
            raise ResourceNotFoundError(entity="session", entity_id=session_id)
        return row

    async def _require_queue_item(self, session_id: str, queue_item_id: str) -> RunQueueItemRow:
        row = await self._queue_repo.get(queue_item_id)
        if row is None or row.session_id != session_id:
            raise ResourceNotFoundError(entity="run_queue_item", entity_id=queue_item_id)
        return row

    def _assert_accepting(self) -> None:
        if self._task_registry.is_draining:
            raise ServerDrainingError()

    @staticmethod
    def _resolve_permission_mode(session_row: SessionRow, bot: BotRow | None) -> str:
        if session_row.permission_mode_override:
            return session_row.permission_mode_override
        if bot is not None and bot.default_permission_mode != "inherit":
            return bot.default_permission_mode
        return "accept_edits"

    @staticmethod
    def _deserialize_queue_input(row: RunQueueItemRow) -> RunInputItem:
        raw = json.loads(row.payload_json)
        if isinstance(raw, dict):
            return RunInputItem.model_validate(raw)
        return RunInputItem(input_id=row.input_id, text=str(raw))

    def _publish_run_state(self, session_id: str, harness: HarnessId, run_id: str, status: str) -> None:
        if self._realtime.is_closed:
            return
        self._realtime.publish_session(
            session_id,
            SessionEventType.RUN_STATE,
            harness=harness,
            run_id=run_id,
            payload={"status": status},
        )

    def _publish_queue_updated(self, session_row: SessionRow, item: RunQueueItemRow) -> None:
        if self._realtime.is_closed:
            return
        self._realtime.publish_session(
            session_row.id,
            SessionEventType.QUEUE_UPDATED,
            harness=_as_harness_id(session_row.harness_id),
            payload={
                "queue_item_id": item.id,
                "status": item.status,
                "delivery_mode": item.delivery_mode,
                "position": item.position,
            },
        )


__all__ = [
    "SETTING_CONTINUE_THREADS_AFTER_RESTART",
    "SETTING_FOLLOW_UP_BEHAVIOR",
    "RunScheduler",
    "RunSubmissionResult",
    "StartupRecoveryReport",
    "SubmissionDisposition",
]
