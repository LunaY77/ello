# pyright: strict
"""RunScheduler：零全局串行锁并发调度、Per-Harness 防封号护栏、Steer/Queue 操控与 D12 重启恢复引擎。"""

from __future__ import annotations

import asyncio
import json
import time
from collections import OrderedDict
from collections.abc import AsyncGenerator, Awaitable, Callable, Mapping, Sequence
from contextlib import ExitStack, asynccontextmanager
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import TYPE_CHECKING, Any, Literal, cast
from weakref import WeakValueDictionary

from loguru import logger
from pydantic import BaseModel, ConfigDict, JsonValue
from sqlalchemy import Integer, column, or_, select
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.errors import (
    DomainError,
    ModelUnavailableError,
    ResourceNotFoundError,
    RunActiveError,
    ServerDrainingError,
)
from ello.core.lifespan import RunTaskRegistry
from ello.db.v2_database import V2Database, V2UnitOfWork
from ello.db.v2_models import (
    BotRow,
    RunQueueItemRow,
    RunRow,
    SessionHarnessThreadRow,
    SessionNodeRow,
    SessionRewindRow,
    SessionRow,
)
from ello.db.v2_schema import (
    ID_PREFIX_RUN,
    QueueDeliveryMode,
    RunTriggerKind,
    generate_id,
)
from ello.observability.context import log_context_scope
from ello.realtime.hub import RealtimeHub
from ello.realtime.session_bus import HARNESS_IDS, HarnessId, SessionEventType
from ello.repositories.v2 import (
    INCOMPLETE_RUN_STATUSES,
    TERMINAL_RUN_STATUSES,
    AppSettingRepository,
    BotRepository,
    RunQueueRepository,
    RunV2Repository,
    SessionHarnessThreadRepository,
    SessionRewindRepository,
    SessionV2Repository,
    WorktreeRepository,
)
from ello.tracing.context import (
    W3CTraceContext,
    get_current_trace_context,
    is_valid_trace_id,
    new_trace_context,
    parse_traceparent,
    trace_context_scope,
)
from ello_agent.messages import (
    AssistantMessageItem,
    FunctionCallItem,
    FunctionCallOutputItem,
    ItemMeta,
    Message,
    OutputTextPart,
    ReasoningItem,
    UsageTotals,
    UserMessageItem,
    content_text,
)
from ello_agent.session import (
    ItemRecordV4,
    NodeIndexEntry,
    RunEndedData,
    RunStartedData,
    SessionDagIndex,
    SessionRecordV4,
    SystemNoticeData,
    SystemNoticeRecordV4,
)

from .errors import SessionOperationError
from .gate import ConcurrencyGate, ConcurrencySnapshot, SlotPermit
from .journal import SessionJournal
from .policy import HarnessConcurrencyPolicy
from .ports import (
    BACKGROUND_TRIGGER_KINDS,
    PRIORITY_APPROVAL_RESUME,
    PRIORITY_INTERACTIVE,
    PRIORITY_MAILBOX_WAKE,
    DeliveryMode,
    GitCheckpointPort,
    HarnessExecutionRequest,
    HarnessRunHandle,
    HarnessRunnerPort,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunLifecycleState,
    WaitSlotStatus,
    default_priority_for_trigger,
)

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan
    from ello.tracing.pipeline import Tracing

_MAX_TRACKED_CACHE_SESSIONS = 4096
_CACHE_BREAK_DROP_RATIO = 0.5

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
    wait_status: WaitSlotStatus | None = None
    permit: SlotPermit | None = None
    handle: HarnessRunHandle | None = None
    task: asyncio.Task[None] | None = None
    expected_head_node_id: str | None = None
    initial_harness_ref_stale: bool = False
    initial_rewind_id: str | None = None
    track_consistency: bool = False
    parent_trace_context: W3CTraceContext | None = None
    trace_context: W3CTraceContext | None = None
    run_span: HarnessRunSpan | None = None
    swarm_id: str | None = None
    dispatch_id: str | None = None
    worktree_id: str | None = None
    wait_started_mono: float | None = None
    wait_event_id: str | None = None
    cache_break_reason: str | None = None
    lock: asyncio.Lock = field(default_factory=asyncio.Lock)


type _HarnessSyncMode = Literal["delta", "delta_lca", "full_new", "full_rewind_fallback"]


@dataclass(frozen=True, slots=True)
class _HarnessSwitchPlan:
    next_harness: str
    native_ref: str | None
    handoff_context: str
    sync_mode: _HarnessSyncMode
    outgoing_head_node_id: str | None
    reused_native_ref: bool
    lca_node_id: str | None = None


def _truncate_text(text: str, limit: int) -> str:
    cleaned = text.strip()
    if len(cleaned) <= limit:
        return cleaned
    return f"{cleaned[: limit - 1].rstrip()}…"


def _project_item_turn(record: ItemRecordV4) -> tuple[str, str] | None:
    item = record.data.item
    if isinstance(item, ReasoningItem):
        return None
    if isinstance(item, UserMessageItem):
        text = content_text(item.content).strip()
        return ("user", text) if text else None
    if isinstance(item, AssistantMessageItem):
        text = content_text(item.content).strip()
        return ("assistant", text) if text else None
    if isinstance(item, FunctionCallItem):
        return ("tool_call", f"{item.name}({_truncate_text(item.arguments, 160)})")
    if isinstance(item, FunctionCallOutputItem):
        return ("tool_result", _truncate_text(content_text(item.output), 200))
    return None


def _project_portable_turns(records: Sequence[SessionRecordV4]) -> list[tuple[str, str]]:
    """投影跨 Harness 可移植对话轮次，严格剥离厂商私有 `ReasoningItem` 与加密思维块。"""
    turns: list[tuple[str, str]] = []
    for record in records:
        if isinstance(record, ItemRecordV4):
            projected = _project_item_turn(record)
            if projected is not None:
                turns.append(projected)
        elif (
            isinstance(record, SystemNoticeRecordV4)
            and record.data.code != "harness.epoch"
            and record.data.text.strip()
        ):
            turns.append(("notice", record.data.text.strip()))
    return turns


def _strip_current_run_tail(
    records: Sequence[SessionRecordV4],
    current_run_id: str | None,
) -> list[SessionRecordV4]:
    trimmed = list(records)
    if current_run_id is None:
        return trimmed
    while trimmed and trimmed[-1].run_id == current_run_id:
        trimmed.pop()
    return trimmed


def _find_lca_index(
    index: SessionDagIndex,
    anchor_node_id: str,
    pre_turn_records: Sequence[SessionRecordV4],
) -> int | None:
    if anchor_node_id not in index.nodes_by_id:
        return None
    anchor_chain_ids = {entry.node_id for entry in index.chain_to(anchor_node_id)}
    for idx in range(len(pre_turn_records) - 1, -1, -1):
        if pre_turn_records[idx].node_id in anchor_chain_ids:
            return idx
    return None


def _render_delta_handoff_context(
    *,
    previous_harness: str,
    next_harness: str,
    anchor_node_id: str,
    head_node_id: str | None,
    records: Sequence[SessionRecordV4],
    from_lca: bool = False,
) -> str:
    turns = _project_portable_turns(records)
    mode = "delta_lca" if from_lca else "delta"
    header = [
        f"## Harness Delta Sync ({mode})",
        f"- Switched from `{previous_harness}` back to `{next_harness}` (reusing native thread).",
        f"- Synced anchor: `{anchor_node_id}` -> `{head_node_id or 'none'}`",
        f"- Delta turns projected: {len(turns)}",
    ]
    if not turns:
        return "\n".join([*header, "- Status: No intermediate dialogue turns occurred since last sync."])
    body = [f"### [{role}]\n{text}" for role, text in turns]
    return "\n\n".join(["\n".join(header), *body])


def _render_full_handoff_context(
    *,
    previous_harness: str,
    next_harness: str,
    head_node_id: str | None,
    records: Sequence[SessionRecordV4],
    reason: str,
) -> str:
    turns = _project_portable_turns(records)
    header = [
        "## Harness Handoff Context (full)",
        f"- Switched from `{previous_harness}` to `{next_harness}` ({reason}).",
        f"- Head node: `{head_node_id or 'none'}`",
        f"- Portable turns projected: {len(turns)}",
    ]
    if not turns:
        return "\n".join([*header, "- Status: No prior dialogue turns recorded."])
    body = [f"### [{role}]\n{text}" for role, text in turns]
    return "\n\n".join(["\n".join(header), *body])


async def _upsert_thread_in_uow(
    uow: V2UnitOfWork,
    *,
    session_id: str,
    harness_id: str,
    native_ref: str,
    synced_up_to_node_id: str | None,
    now: str,
) -> None:
    cleaned_ref = native_ref.strip()
    cleaned_harness = harness_id.strip()
    if not cleaned_ref or not cleaned_harness:
        return
    existing = await uow.session.get(SessionHarnessThreadRow, (session_id, cleaned_harness))
    if existing is not None:
        existing.native_ref = cleaned_ref
        existing.synced_up_to_node_id = synced_up_to_node_id
        existing.updated_at = now
    else:
        uow.session.add(
            SessionHarnessThreadRow(
                session_id=session_id,
                harness_id=cleaned_harness,
                native_ref=cleaned_ref,
                synced_up_to_node_id=synced_up_to_node_id,
                updated_at=now,
            )
        )
    await uow.session.flush()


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
        tracing: Tracing | None = None,
        monotonic: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], Awaitable[None]] = asyncio.sleep,
    ) -> None:
        self._db = db
        self._journal = journal
        self._runner = runner
        self._realtime = realtime
        self._task_registry = task_registry
        self._git_checkpoint = git_checkpoint
        self._tracing = tracing
        self._monotonic = monotonic
        self._gate = ConcurrencyGate(policy, monotonic=monotonic, sleep=sleep)
        self._session_repo = SessionV2Repository(db)
        self._thread_repo = SessionHarnessThreadRepository(db)
        self._rewind_repo = SessionRewindRepository(db)
        self._bot_repo = BotRepository(db)
        self._worktree_repo = WorktreeRepository(db)
        self._run_repo = RunV2Repository(db)
        self._queue_repo = RunQueueRepository(db)
        self._setting_repo = AppSettingRepository(db)

        self._session_locks: WeakValueDictionary[str, asyncio.Lock] = WeakValueDictionary()
        self._active_by_session: dict[str, _ActiveRun] = {}
        self._active_by_run: dict[str, _ActiveRun] = {}
        self._session_cached_tokens: OrderedDict[str, int] = OrderedDict()

    @property
    def policy(self) -> HarnessConcurrencyPolicy:
        """当前并发与错峰策略配置。"""
        return self._gate.policy

    @property
    def journal(self) -> SessionJournal:
        """当前调度器绑定的 DAG JSONL v4 会话日志协调器。"""
        return self._journal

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
        """查询指定活跃 Run 当前是否处于 `waiting_for_user` 或 `waiting_for_peer` 挂起态。"""
        active = self._active_by_run.get(run_id)
        return active.wait_status if active is not None else None

    def active_run_span(self, run_id: str) -> HarnessRunSpan | None:
        """返回指定活跃 Run 绑定的 `HarnessRunSpan`（未启用 tracing 或已结束时返回 None）。"""
        active = self._active_by_run.get(run_id)
        return active.run_span if active is not None else None

    def active_trace_context(self, run_id: str) -> W3CTraceContext | None:
        """返回指定活跃 Run 的 W3C Trace Context。"""
        active = self._active_by_run.get(run_id)
        return active.trace_context if active is not None else None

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
        """在指定活跃 Run 的 `harness.run` Span 上记录 `approval.requested` / `approval.answered` 事件。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            return False
        if status == "requested":
            active.wait_event_id = approval_id
            active.wait_started_mono = self._monotonic()
        else:
            if wait_ms is None and active.wait_started_mono is not None:
                wait_ms = max(0.0, (self._monotonic() - active.wait_started_mono) * 1000.0)
            active.wait_event_id = None
            active.wait_started_mono = None
        if active.run_span is None:
            return False
        active.run_span.record_approval_event(
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
            attributes=attributes,
        )
        return True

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
        """在指定活跃 Run 的 `harness.run` Span 上记录 `mailbox.waiting` / `mailbox.resumed` 事件。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            return False
        if status == "waiting":
            active.wait_event_id = mailbox_id or run_id
            active.wait_started_mono = self._monotonic()
        else:
            if wait_ms is None and active.wait_started_mono is not None:
                wait_ms = max(0.0, (self._monotonic() - active.wait_started_mono) * 1000.0)
            active.wait_event_id = None
            active.wait_started_mono = None
        if active.run_span is None:
            return False
        active.run_span.record_mailbox_event(
            status,
            mailbox_id=mailbox_id,
            sender=sender,
            message_count=message_count,
            wait_ms=wait_ms,
            attributes=attributes,
        )
        return True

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
        """在指定活跃 Run 的 `harness.run` Span 上记录 `PromptCacheBreak` 结构化事件。"""
        active = self._active_by_run.get(run_id)
        if active is None or active.run_span is None:
            return False
        active.run_span.record_prompt_cache_break(
            reason=reason,
            expected_prefix_hash=expected_prefix_hash,
            actual_prefix_hash=actual_prefix_hash,
            cached_tokens_before=cached_tokens_before,
            cached_tokens_after=cached_tokens_after,
            attributes=attributes,
        )
        return True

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
        """服务启动恢复（D12）：原子中断遗留的 queued/running/waiting_for_user/waiting_for_peer Run。"""
        stale_runs = await self._run_repo.interrupt_incomplete_runs()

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

        interrupted_run_ids = tuple(snap.run_id for snap in stale_runs)
        interrupted_session_ids = tuple(dict.fromkeys(snap.session_id for snap in stale_runs))
        queued_count = sum(1 for snap in stale_runs if snap.previous_status == "queued")
        running_count = sum(1 for snap in stale_runs if snap.previous_status == "running")
        waiting_user_count = sum(1 for snap in stale_runs if snap.previous_status == "waiting_for_user")
        waiting_peer_count = sum(1 for snap in stale_runs if snap.previous_status == "waiting_for_peer")
        for snap in stale_runs:
            self._publish_run_state(
                snap.session_id,
                _as_harness_id(snap.harness_id),
                snap.run_id,
                "interrupted",
            )
        logger.info(
            "重启恢复完成 interrupted_runs={} queued={} running={} waiting_user={} waiting_peer={} "
            "continue_threads_after_restart={}",
            len(stale_runs),
            queued_count,
            running_count,
            waiting_user_count,
            waiting_peer_count,
            continue_after_restart,
        )

        auto_resumed: list[str] = []
        if continue_after_restart:
            waiting_sessions = {
                snap.session_id
                for snap in stale_runs
                if snap.previous_status in ("waiting_for_user", "waiting_for_peer")
            }
            seen_sessions: set[str] = set()
            for snap in stale_runs:
                if snap.session_id in waiting_sessions or snap.session_id in seen_sessions:
                    continue
                seen_sessions.add(snap.session_id)
                await self.resume_session(snap.session_id)
                auto_resumed.append(snap.session_id)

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
        traceparent: str | None = None,
        tracestate: str | None = None,
        parent_context: W3CTraceContext | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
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
                    traceparent=traceparent,
                    tracestate=tracestate,
                    parent_context=parent_context,
                    swarm_id=swarm_id,
                    dispatch_id=dispatch_id,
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

    async def release_llm_slot(
        self,
        run_id: str,
        *,
        status: WaitSlotStatus = "waiting_for_user",
        event_id: str | None = None,
        tool_name: str | None = None,
        sender: str | None = None,
    ) -> None:
        """挂起等待用户决策或对等 Bot 回复：保持单 Session 互斥锁，释放全局/Harness/Bot LLM 并发槽。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        permit_to_release: SlotPermit | None = None
        async with active.lock:
            if active.wait_status is not None or active.permit is None:
                return
            active.wait_status = status
            permit_to_release = active.permit
            active.permit = None
        if active.wait_event_id is None:
            if status == "waiting_for_peer":
                self.record_mailbox_event(run_id, "waiting", mailbox_id=event_id, sender=sender)
            else:
                self.record_approval_event(run_id, "requested", approval_id=event_id or run_id, tool_name=tool_name)
        await self._run_repo.update_status(run_id, status=status)
        self._publish_run_state(active.session_id, active.harness_id, run_id, status)
        await self._gate.release(permit_to_release)
        logger.info("挂起等待释放 LLM 并发槽 run_id={} session_id={} status={}", run_id, active.session_id, status)

    async def reacquire_llm_slot(
        self,
        run_id: str,
        *,
        event_id: str | None = None,
        tool_name: str | None = None,
        decision: str | None = None,
        message_count: int | None = None,
    ) -> None:
        """结束挂起等待：重新获取 LLM 并发槽并将 Run 状态切回 `running`。"""
        active = self._active_by_run.get(run_id)
        if active is None:
            raise ResourceNotFoundError(entity="run", entity_id=run_id)
        previous_wait_status: WaitSlotStatus | None = None
        async with active.lock:
            if active.wait_status is None and active.permit is not None:
                return
            if active.cancel_requested or active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                raise asyncio.CancelledError(f"Run {run_id} was cancelled while waiting ({active.wait_status})")
            previous_wait_status = active.wait_status
        resume_priority = (
            PRIORITY_MAILBOX_WAKE if previous_wait_status == "waiting_for_peer" else PRIORITY_APPROVAL_RESUME
        )
        permit = await self._gate.acquire(
            run_id=active.run_id,
            bot_id=active.bot_id,
            harness_id=active.harness_id,
            priority=max(active.priority, resume_priority),
            is_background=active.is_background,
        )
        should_release = False
        async with active.lock:
            if active.cancel_requested or active.phase in (RunLifecycleState.CLOSING, RunLifecycleState.CLOSED):
                should_release = True
            else:
                active.permit = permit
                active.wait_status = None
        if should_release:
            await self._gate.release(permit)
            raise asyncio.CancelledError(f"Run {run_id} was cancelled during slot reacquire")
        if active.wait_event_id is not None:
            if previous_wait_status == "waiting_for_peer":
                self.record_mailbox_event(
                    run_id,
                    "resumed",
                    mailbox_id=event_id or active.wait_event_id,
                    message_count=message_count,
                )
            else:
                self.record_approval_event(
                    run_id,
                    "answered",
                    approval_id=event_id or active.wait_event_id,
                    tool_name=tool_name,
                    decision=decision,
                )
        await self._run_repo.update_status(run_id, status="running")
        self._publish_run_state(active.session_id, active.harness_id, run_id, "running")
        logger.info(
            "挂起恢复重获 LLM 并发槽 run_id={} session_id={} previous_status={}",
            run_id,
            active.session_id,
            previous_wait_status,
        )

    @asynccontextmanager
    async def llm_slot_suspended(
        self,
        run_id: str,
        *,
        status: WaitSlotStatus = "waiting_for_user",
    ) -> AsyncGenerator[None]:
        """上下文管理器形式的槽位释放与恢复（支持 `waiting_for_user` 与 `waiting_for_peer`），确保异常路径不泄漏。"""
        await self.release_llm_slot(run_id, status=status)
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
        traceparent: str | None = None,
        tracestate: str | None = None,
        parent_context: W3CTraceContext | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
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
            steered_entry = await self._append_user_turn_node(session_row, item, run_id=active.run_id)
            active.expected_head_node_id = steered_entry.node_id
        else:
            updated = await self._queue_repo.update_item(queue_row.id, status="queued")
        self._publish_queue_updated(session_row, updated)
        return updated

    @staticmethod
    def _resolve_parent_trace_context(
        *,
        parent_context: W3CTraceContext | None,
        traceparent: str | None,
        tracestate: str | None,
    ) -> W3CTraceContext | None:
        if parent_context is not None:
            return parent_context
        if traceparent:
            parsed = parse_traceparent(traceparent, tracestate=tracestate)
            if parsed is not None:
                return parsed
        return get_current_trace_context()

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
        traceparent: str | None = None,
        tracestate: str | None = None,
        parent_context: W3CTraceContext | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
    ) -> RunRow:
        self._assert_accepting()
        session_row, switch_context = await self._apply_pending_harness_switch(session_row, current_run_id=run_id)
        merged_handoff = "\n\n".join(part for part in (switch_context, handoff_context) if part) or None
        fresh_session = await self._session_repo.get(session_row.id) or session_row
        latest_rewinds = await self._rewind_repo.list_for_session(fresh_session.id, limit=1)
        harness_id = _as_harness_id(fresh_session.harness_id)
        parent_w3c = self._resolve_parent_trace_context(
            parent_context=parent_context,
            traceparent=traceparent,
            tracestate=tracestate,
        )
        cache_break_reason: str | None = None
        if switch_context is not None:
            cache_break_reason = "harness_switch"
        elif handoff_context is not None and resume_from_interrupted:
            cache_break_reason = "fallback_model_handoff"

        run_row = await self._run_repo.create(
            run_id=run_id,
            session_id=fresh_session.id,
            bot_id=fresh_session.bot_id,
            harness_id=harness_id,
            trigger_kind=trigger_kind,
            status="queued",
            priority=priority,
            trace_id=parent_w3c.trace_id if parent_w3c is not None else None,
            parent_span_id=parent_w3c.span_id if parent_w3c is not None else None,
        )
        active = _ActiveRun(
            run_id=run_row.id,
            session_id=fresh_session.id,
            bot_id=fresh_session.bot_id,
            harness_id=harness_id,
            priority=priority,
            is_background=trigger_kind in BACKGROUND_TRIGGER_KINDS,
            expected_head_node_id=fresh_session.active_head_node_id,
            initial_harness_ref_stale=bool(fresh_session.harness_ref_stale),
            initial_rewind_id=latest_rewinds[0].rewind_id if latest_rewinds else None,
            track_consistency=True,
            parent_trace_context=parent_w3c,
            swarm_id=swarm_id,
            dispatch_id=dispatch_id,
            worktree_id=fresh_session.worktree_id,
            cache_break_reason=cache_break_reason,
        )
        self._active_by_session[fresh_session.id] = active
        self._active_by_run[run_row.id] = active
        self._publish_run_state(fresh_session.id, harness_id, run_row.id, "queued")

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
                    fresh_session,
                    inputs=inputs,
                    handoff_context=merged_handoff,
                    resume_from_interrupted=resume_from_interrupted,
                ),
                on_cancel=_on_cancel,
                on_force_kill=_on_force_kill,
            )
            active.task = task
        except BaseException:
            self._active_by_session.pop(fresh_session.id, None)
            self._active_by_run.pop(run_row.id, None)
            raise
        return run_row

    def _enter_run_tracing(
        self,
        stack: ExitStack,
        active: _ActiveRun,
        session_row: SessionRow,
        *,
        inputs: tuple[RunInputItem, ...],
    ) -> None:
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

    async def _persist_run_trace_identity(self, active: _ActiveRun) -> None:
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
            logger.debug("跳过已删除 Run 的 trace_id 回填 run_id={}", active.run_id)

    def _check_session_prompt_cache_break(self, active: _ActiveRun, outcome: HarnessRunOutcome) -> None:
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
        final_output: str | None = None
        final_error_type: str | None = None
        final_error_message: str | None = None
        with ExitStack() as stack:
            self._enter_run_tracing(stack, active, session_row, inputs=inputs)
            try:
                await self._persist_run_trace_identity(active)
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
                self._check_session_prompt_cache_break(active, outcome)
                persisted = await self._persist_outcome(active, session_row, outcome)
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
                await self._persist_domain_failure(active, session_row, exc)
            except DomainError as exc:
                final_status = "failed"
                final_error_type = exc.error_code if isinstance(exc, SessionOperationError) else exc.code.value
                final_error_message = exc.message
                await self._persist_domain_failure(active, session_row, exc)
            except Exception as exc:  # noqa: BLE001  # 兜底隔离未知执行器异常并落库失败状态
                final_status = "failed"
                final_error_type = type(exc).__name__
                final_error_message = str(exc) or type(exc).__name__
                logger.exception("Run 执行发生未预期异常 run_id={} session_id={}", active.run_id, active.session_id)
                await self._persist_unexpected_failure(active, session_row, exc)
            finally:
                if active.run_span is not None and not active.run_span.closed:
                    active.run_span.finish(
                        status=final_status,
                        output=final_output,
                        error_type=final_error_type,
                        error_message=final_error_message,
                    )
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
            release_slot=lambda: self.release_llm_slot(active.run_id, status="waiting_for_user"),
            release_peer_slot=lambda: self.release_llm_slot(active.run_id, status="waiting_for_peer"),
            reacquire_slot=lambda: self.reacquire_llm_slot(active.run_id),
            is_cancelling=lambda: active.cancel_requested,
            trace_context=active.trace_context,
            run_span=active.run_span,
        )

    async def _persist_outcome(
        self,
        active: _ActiveRun,
        session_row: SessionRow,
        outcome: HarnessRunOutcome,
    ) -> bool:
        async with self._db.read_session() as read_db:
            _, _, reject_reason = await self._validate_writeback_consistency(
                read_db,
                active,
                outcome_status=outcome.status,
                allow_already_completed=False,
                fallback_expected_head=session_row.active_head_node_id,
            )
        if reject_reason is not None:
            logger.warning(
                "拒绝陈旧 Run 结果写回（落盘前拦截） run_id={} session_id={} reason={} outcome_status={}",
                active.run_id,
                active.session_id,
                reject_reason,
                outcome.status,
            )
            if reject_reason == "cancel_requested":
                await self._mark_cancelled(active)
            return False

        if outcome.assistant_text and outcome.status != "cancelled":
            assistant_msg = Message(
                item=AssistantMessageItem(content=[OutputTextPart(text=outcome.assistant_text)]),
                meta=ItemMeta(run_id=active.run_id),
            )
            msg_entry = await self._journal.append_message(
                active.session_id,
                assistant_msg,
                has_file_changes=outcome.has_file_changes,
                run_id=active.run_id,
            )
            active.expected_head_node_id = msg_entry.node_id

        ended_entry = await self._journal.append_run_ended(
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
        active.expected_head_node_id = ended_entry.node_id

        now = self._db.now()
        updated_window: int | None = None
        async with self._db.uow() as uow:
            live_run, live_session, tx_reject = await self._validate_writeback_consistency(
                uow.session,
                active,
                outcome_status=outcome.status,
                allow_already_completed=False,
                fallback_expected_head=active.expected_head_node_id,
            )
            if tx_reject is not None or live_run is None or live_session is None:
                logger.warning(
                    "拒绝陈旧 Run 结果写回（事务内拦截） run_id={} session_id={} reason={} outcome_status={}",
                    active.run_id,
                    active.session_id,
                    tx_reject or "missing_entity",
                    outcome.status,
                )
                return False

            self._apply_run_outcome_in_uow(uow, live_run, outcome, now=now)
            updated_window = await self._apply_session_outcome_in_uow(uow, active, live_session, outcome, now=now)

        self._publish_session_outcome_events(active, outcome, updated_window=updated_window)
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, outcome.status)
        return True

    async def _update_session_after_run(
        self,
        active: _ActiveRun,
        session_row: SessionRow,
        outcome: HarnessRunOutcome,
    ) -> bool:
        now = self._db.now()
        updated_window: int | None = None
        async with self._db.uow() as uow:
            _, live_session, reject_reason = await self._validate_writeback_consistency(
                uow.session,
                active,
                outcome_status=outcome.status,
                allow_already_completed=True,
                fallback_expected_head=session_row.active_head_node_id,
            )
            if reject_reason is not None or live_session is None:
                logger.warning(
                    "拒绝陈旧会话状态写回 run_id={} session_id={} reason={} outcome_status={}",
                    active.run_id,
                    active.session_id,
                    reject_reason or "session_not_found",
                    outcome.status,
                )
                return False
            updated_window = await self._apply_session_outcome_in_uow(uow, active, live_session, outcome, now=now)

        self._publish_session_outcome_events(active, outcome, updated_window=updated_window)
        return True

    def _apply_run_outcome_in_uow(
        self,
        uow: V2UnitOfWork,
        live_run: RunRow,
        outcome: HarnessRunOutcome,
        *,
        now: str,
    ) -> None:
        live_run.status = outcome.status
        live_run.ended_at = now
        if outcome.usage is not None:
            usage_dict = outcome.usage.model_dump(mode="json")
            live_run.usage_json = json.dumps(usage_dict, ensure_ascii=False, separators=(",", ":"))
            live_run.cost_usd_est = outcome.usage.cost_usd_est
            live_run.cache_savings_usd_est = outcome.usage.cache_savings_usd_est
        if outcome.error_code is not None:
            live_run.error_code = outcome.error_code
        if outcome.error_message is not None:
            live_run.error_message = outcome.error_message
        uow.track(
            "run",
            "state_changed",
            live_run.id,
            scope={"bot_id": live_run.bot_id, "session_id": live_run.session_id},
            patch={"status": outcome.status},
        )

    async def _apply_session_outcome_in_uow(
        self,
        uow: V2UnitOfWork,
        active: _ActiveRun,
        latest: SessionRow,
        outcome: HarnessRunOutcome,
        *,
        now: str,
    ) -> int | None:
        updated_window: int | None = None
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

        if patch:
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

        if outcome.status == "completed":
            effective_ref = outcome.harness_ref or (latest.harness_ref if not latest.harness_ref_stale else None)
            if effective_ref and effective_ref.strip():
                await _upsert_thread_in_uow(
                    uow,
                    session_id=latest.id,
                    harness_id=active.harness_id,
                    native_ref=effective_ref,
                    synced_up_to_node_id=latest.active_head_node_id,
                    now=now,
                )
        return updated_window

    def _publish_session_outcome_events(
        self,
        active: _ActiveRun,
        outcome: HarnessRunOutcome,
        *,
        updated_window: int | None,
    ) -> None:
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

    async def _validate_writeback_consistency(
        self,
        db_session: AsyncSession,
        active: _ActiveRun,
        *,
        outcome_status: str,
        allow_already_completed: bool,
        fallback_expected_head: str | None,
    ) -> tuple[RunRow | None, SessionRow | None, str | None]:
        live_run, run_reject = await self._validate_run_writeback(
            db_session,
            active,
            outcome_status=outcome_status,
            allow_already_completed=allow_already_completed,
        )
        if run_reject is not None or live_run is None:
            return live_run, None, run_reject or "run_not_found"

        live_session, session_reject = await self._validate_session_writeback(
            db_session,
            active,
            fallback_expected_head=fallback_expected_head,
        )
        if session_reject is not None or live_session is None:
            return live_run, live_session, session_reject or "session_not_found"
        return live_run, live_session, None

    async def _validate_run_writeback(
        self,
        db_session: AsyncSession,
        active: _ActiveRun,
        *,
        outcome_status: str,
        allow_already_completed: bool,
    ) -> tuple[RunRow | None, str | None]:
        if active.cancel_requested and outcome_status != "cancelled":
            return None, "cancel_requested"
        current_active = self._active_by_session.get(active.session_id)
        if current_active is not None and current_active is not active:
            return None, "superseded_in_memory"

        live_run = await db_session.get(RunRow, active.run_id)
        if live_run is None:
            return None, "run_not_found"
        status_reject = self._check_run_terminal_conflict(
            live_run.status,
            outcome_status=outcome_status,
            allow_already_completed=allow_already_completed,
        )
        if status_reject is not None:
            return live_run, status_reject
        if await self._has_newer_or_other_active_run(db_session, active.session_id, active.run_id):
            return live_run, "superseded_by_newer_run"
        return live_run, None

    @staticmethod
    def _check_run_terminal_conflict(
        db_status: str,
        *,
        outcome_status: str,
        allow_already_completed: bool,
    ) -> str | None:
        if allow_already_completed:
            if db_status in {"cancelled", "interrupted", "failed"}:
                return f"run_terminal:{db_status}"
            if db_status == "completed" and outcome_status != "completed":
                return "run_already_completed"
            return None
        if db_status in TERMINAL_RUN_STATUSES:
            return f"run_terminal:{db_status}"
        return None

    async def _validate_session_writeback(
        self,
        db_session: AsyncSession,
        active: _ActiveRun,
        *,
        fallback_expected_head: str | None,
    ) -> tuple[SessionRow | None, str | None]:
        live_session = await db_session.get(SessionRow, active.session_id)
        if live_session is None:
            return None, "session_not_found"
        if live_session.harness_id != active.harness_id:
            return live_session, "harness_changed"
        if not active.initial_harness_ref_stale and live_session.harness_ref_stale:
            return live_session, "harness_ref_invalidated"
        if active.track_consistency and await self._has_new_rewind(
            db_session, active.session_id, active.initial_rewind_id
        ):
            return live_session, "session_rewound"

        expected_head = (
            active.expected_head_node_id if active.expected_head_node_id is not None else fallback_expected_head
        )
        if not await self._is_head_consistent(
            db_session,
            session_id=active.session_id,
            run_id=active.run_id,
            expected_head=expected_head,
            current_head=live_session.active_head_node_id,
        ):
            return live_session, "head_node_diverged"
        return live_session, None

    async def _has_newer_or_other_active_run(
        self,
        db_session: AsyncSession,
        session_id: str,
        run_id: str,
    ) -> bool:
        rowid_col = column("rowid", Integer)
        live_rowid = (
            await db_session.execute(select(rowid_col).select_from(RunRow).where(RunRow.id == run_id))
        ).scalar_one_or_none()
        if live_rowid is None:
            return True
        stmt = (
            select(RunRow.id)
            .where(
                RunRow.session_id == session_id,
                RunRow.id != run_id,
                or_(
                    RunRow.status.in_(INCOMPLETE_RUN_STATUSES),
                    rowid_col > live_rowid,
                ),
            )
            .limit(1)
        )
        return (await db_session.execute(stmt)).scalar_one_or_none() is not None

    async def _has_new_rewind(
        self,
        db_session: AsyncSession,
        session_id: str,
        initial_rewind_id: str | None,
    ) -> bool:
        rowid_col = column("rowid", Integer)
        stmt = (
            select(SessionRewindRow.rewind_id)
            .where(SessionRewindRow.session_id == session_id)
            .order_by(SessionRewindRow.created_at.desc(), rowid_col.desc())
            .limit(1)
        )
        latest_rewind_id = (await db_session.execute(stmt)).scalar_one_or_none()
        return latest_rewind_id != initial_rewind_id

    async def _is_head_consistent(
        self,
        db_session: AsyncSession,
        *,
        session_id: str,
        run_id: str,
        expected_head: str | None,
        current_head: str | None,
    ) -> bool:
        if current_head == expected_head:
            return True
        if expected_head is None:
            if current_head is None:
                return True
            head_node = await db_session.get(SessionNodeRow, current_head)
            if head_node is None or head_node.session_id != session_id or not head_node.is_on_active_branch:
                return False
            return head_node.run_id == run_id or head_node.kind == "system.notice"

        if current_head is None:
            return False
        expected_node = await db_session.get(SessionNodeRow, expected_head)
        current_node = await db_session.get(SessionNodeRow, current_head)
        if expected_node is None or current_node is None:
            return False
        if expected_node.session_id != session_id or current_node.session_id != session_id:
            return False
        if not expected_node.is_on_active_branch or not current_node.is_on_active_branch:
            return False
        if current_node.seq < expected_node.seq:
            return False

        stmt = select(SessionNodeRow).where(
            SessionNodeRow.session_id == session_id,
            SessionNodeRow.is_on_active_branch == 1,
            SessionNodeRow.seq > expected_node.seq,
            SessionNodeRow.seq <= current_node.seq,
        )
        intervening = (await db_session.execute(stmt)).scalars().all()
        return all(node.run_id == run_id or node.kind == "system.notice" for node in intervening)

    async def _persist_domain_failure(
        self,
        active: _ActiveRun,
        _session_row: SessionRow,
        exc: DomainError,
    ) -> None:
        code = exc.error_code if isinstance(exc, SessionOperationError) else exc.code.value
        if not await self._mark_run_failed_if_active(active, error_code=code, error_message=exc.message):
            return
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
        message = str(exc) or type(exc).__name__
        if not await self._mark_run_failed_if_active(active, error_code="INTERNAL_ERROR", error_message=message):
            return
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, "failed")

    async def _mark_run_failed_if_active(
        self,
        active: _ActiveRun,
        *,
        error_code: str,
        error_message: str,
    ) -> bool:
        now = self._db.now()
        async with self._db.uow() as uow:
            live_run = await uow.session.get(RunRow, active.run_id)
            if live_run is None or live_run.status in TERMINAL_RUN_STATUSES or active.cancel_requested:
                logger.warning(
                    "拒绝覆盖已终态或已取消 Run 的失败写回 run_id={} session_id={} db_status={} cancel_requested={}",
                    active.run_id,
                    active.session_id,
                    live_run.status if live_run is not None else "missing",
                    active.cancel_requested,
                )
                return False
            live_run.status = "failed"
            live_run.ended_at = now
            live_run.error_code = error_code
            live_run.error_message = error_message
            await uow.session.flush()
            uow.track(
                "run",
                "state_changed",
                live_run.id,
                scope={"bot_id": live_run.bot_id, "session_id": live_run.session_id},
                patch={"status": "failed"},
            )
            return True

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
        now = self._db.now()
        updated = False
        async with self._db.uow() as uow:
            live_run = await uow.session.get(RunRow, active.run_id)
            if live_run is not None and live_run.status in INCOMPLETE_RUN_STATUSES:
                live_run.status = "cancelled"
                live_run.ended_at = now
                await uow.session.flush()
                uow.track(
                    "run",
                    "state_changed",
                    live_run.id,
                    scope={"bot_id": live_run.bot_id, "session_id": live_run.session_id},
                    patch={"status": "cancelled"},
                )
                updated = True
        if updated:
            self._publish_run_state(active.session_id, active.harness_id, active.run_id, "cancelled")

    async def _cleanup_active_run(self, active: _ActiveRun, *, final_status: str) -> None:
        permit: SlotPermit | None = None
        async with active.lock:
            active.phase = RunLifecycleState.CLOSED
            active.wait_status = None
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
                if active.wait_status is not None:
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

    async def _apply_pending_harness_switch(
        self,
        session_row: SessionRow,
        *,
        current_run_id: str | None = None,
    ) -> tuple[SessionRow, str | None]:
        for _ in range(2):
            current = await self._session_repo.get(session_row.id)
            if current is None or not current.pending_harness_switch:
                return (current or session_row), None
            previous_harness = current.harness_id
            target_harness = current.pending_harness_switch
            if target_harness == previous_harness:
                return await self._clear_noop_harness_switch(current), None

            active_records = await self._journal.read_active_records(current.id)
            pre_turn_records = _strip_current_run_tail(active_records, current_run_id)
            target_thread = await self._thread_repo.get(current.id, target_harness)
            plan = await self._resolve_harness_switch_plan(
                session_id=current.id,
                previous_harness=previous_harness,
                next_harness=target_harness,
                pre_turn_records=pre_turn_records,
                target_thread=target_thread,
            )
            committed, updated = await self._commit_harness_switch_in_uow(
                session_id=current.id,
                previous_harness=previous_harness,
                target_harness=target_harness,
                plan=plan,
            )
            if not committed or updated is None:
                if updated is not None and not updated.pending_harness_switch:
                    return updated, None
                continue
            await self._journal.append_notice(
                session_row.id,
                SystemNoticeData(
                    code="harness.epoch",
                    text=f"Switched harness from {previous_harness} to {target_harness} for new turn.",
                    metadata={
                        "from_harness": previous_harness,
                        "to_harness": target_harness,
                        "sync_mode": plan.sync_mode,
                        "reused_native_ref": plan.reused_native_ref,
                    },
                ),
            )
            logger.info(
                "同会话 Harness 切换完成 session_id={} from={} to={} sync_mode={} reused_ref={}",
                session_row.id,
                previous_harness,
                target_harness,
                plan.sync_mode,
                plan.reused_native_ref,
            )
            return updated, plan.handoff_context

        latest = await self._session_repo.get(session_row.id)
        return (latest or session_row), None

    async def _commit_harness_switch_in_uow(
        self,
        *,
        session_id: str,
        previous_harness: str,
        target_harness: str,
        plan: _HarnessSwitchPlan,
    ) -> tuple[bool, SessionRow | None]:
        now = self._db.now()
        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, session_id)
            if live is None or not live.pending_harness_switch:
                return False, live
            if live.harness_id != previous_harness or live.pending_harness_switch != target_harness:
                return False, live
            if live.harness_ref and live.harness_ref.strip() and not live.harness_ref_stale:
                await _upsert_thread_in_uow(
                    uow,
                    session_id=live.id,
                    harness_id=previous_harness,
                    native_ref=live.harness_ref,
                    synced_up_to_node_id=plan.outgoing_head_node_id,
                    now=now,
                )
            live.harness_id = target_harness
            live.harness_ref = plan.native_ref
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
                patch={
                    "harness_id": target_harness,
                    "harness_ref": plan.native_ref,
                    "pending_harness_switch": None,
                },
            )
            return True, live

    async def _clear_noop_harness_switch(self, current: SessionRow) -> SessionRow:
        now = self._db.now()
        async with self._db.uow() as uow:
            live = await uow.session.get(SessionRow, current.id)
            if live is None:
                return current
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
                patch={"pending_harness_switch": None},
            )
            return live

    async def _resolve_harness_switch_plan(
        self,
        *,
        session_id: str,
        previous_harness: str,
        next_harness: str,
        pre_turn_records: Sequence[SessionRecordV4],
        target_thread: SessionHarnessThreadRow | None,
    ) -> _HarnessSwitchPlan:
        head_node_id = pre_turn_records[-1].node_id if pre_turn_records else None
        if target_thread is None or not target_thread.native_ref.strip():
            context = _render_full_handoff_context(
                previous_harness=previous_harness,
                next_harness=next_harness,
                head_node_id=head_node_id,
                records=pre_turn_records,
                reason="no prior native thread",
            )
            return _HarnessSwitchPlan(
                next_harness=next_harness,
                native_ref=None,
                handoff_context=context,
                sync_mode="full_new",
                outgoing_head_node_id=head_node_id,
                reused_native_ref=False,
            )

        anchor_id = target_thread.synced_up_to_node_id
        anchor_idx = (
            next((idx for idx, rec in enumerate(pre_turn_records) if rec.node_id == anchor_id), None)
            if anchor_id is not None
            else None
        )
        if anchor_id is not None and anchor_idx is not None:
            delta_records = pre_turn_records[anchor_idx + 1 :]
            context = _render_delta_handoff_context(
                previous_harness=previous_harness,
                next_harness=next_harness,
                anchor_node_id=anchor_id,
                head_node_id=head_node_id,
                records=delta_records,
                from_lca=False,
            )
            return _HarnessSwitchPlan(
                next_harness=next_harness,
                native_ref=target_thread.native_ref,
                handoff_context=context,
                sync_mode="delta",
                outgoing_head_node_id=head_node_id,
                reused_native_ref=True,
            )

        dag_index = await self._journal.store.get_index(session_id)
        lca_idx = _find_lca_index(dag_index, anchor_id, pre_turn_records) if anchor_id is not None else None
        lca_node_id = pre_turn_records[lca_idx].node_id if lca_idx is not None else None
        caps = self._runner.capabilities(_as_harness_id(next_harness))

        if caps.native_rewind_any_node and lca_idx is not None and lca_node_id is not None:
            delta_records = pre_turn_records[lca_idx + 1 :]
            logger.warning(
                "Harness 同步基准不在活跃链，回退至最近共同祖先增量投影 session_id={} harness={} anchor={} lca={}",
                session_id,
                next_harness,
                anchor_id,
                lca_node_id,
            )
            context = _render_delta_handoff_context(
                previous_harness=previous_harness,
                next_harness=next_harness,
                anchor_node_id=lca_node_id,
                head_node_id=head_node_id,
                records=delta_records,
                from_lca=True,
            )
            return _HarnessSwitchPlan(
                next_harness=next_harness,
                native_ref=target_thread.native_ref,
                handoff_context=context,
                sync_mode="delta_lca",
                outgoing_head_node_id=head_node_id,
                reused_native_ref=True,
                lca_node_id=lca_node_id,
            )

        logger.warning(
            "Harness 同步基准被 Rewind 截断，安全回退为全量交接包 session_id={} harness={} anchor={} lca={}",
            session_id,
            next_harness,
            anchor_id,
            lca_node_id,
        )
        context = _render_full_handoff_context(
            previous_harness=previous_harness,
            next_harness=next_harness,
            head_node_id=head_node_id,
            records=pre_turn_records,
            reason="synced anchor truncated by rewind; falling back to full handoff",
        )
        return _HarnessSwitchPlan(
            next_harness=next_harness,
            native_ref=None,
            handoff_context=context,
            sync_mode="full_rewind_fallback",
            outgoing_head_node_id=head_node_id,
            reused_native_ref=False,
            lca_node_id=lca_node_id,
        )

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
