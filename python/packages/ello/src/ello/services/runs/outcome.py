# pyright: strict
"""Run 结果落盘、会话上下文与线程回填、失败与取消状态持久化模块。"""

from __future__ import annotations

import json
from collections.abc import Callable
from datetime import UTC, datetime
from pathlib import Path

from pydantic import JsonValue
from sqlalchemy import select

from ello.core.database import Database, UnitOfWork
from ello.core.errors import DomainError
from ello.core.logging import log
from ello.models import RunRow, SessionNodeRow, SessionRow
from ello.services.realtime.hub import RealtimeHub
from ello.services.realtime.session_bus import HarnessId, SessionEventType
from ello.services.workbench.artifact_collector import CollectedToolEvent, RunArtifactCollector
from ello.services.workbench.visual_scratch import session_scratch_dir
from ello_agent.errors import ErrorCode
from ello_agent.messages import (
    AssistantMessageItem,
    ItemMeta,
    Message,
    OutputTextPart,
    ReasoningItem,
    ReasoningSummaryPart,
)
from ello_agent.session import RunEndedData

from .consistency import WritebackConsistencyGuard
from .journal import SessionJournal
from .ports import HarnessRunOutcome
from .repository import INCOMPLETE_RUN_STATUSES, TERMINAL_RUN_STATUSES
from .state import ActiveRun, to_usage_totals
from .threads import upsert_thread_in_uow


class RunOutcomePersister:
    """负责 Run 终态落盘、DAG 消息追加、会话上下文/原生线程更新与实时事件发布。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        realtime: RealtimeHub,
        consistency: WritebackConsistencyGuard,
        publish_run_state: Callable[[str, HarnessId, str, str], None],
    ) -> None:
        self._db = db
        self._journal = journal
        self._realtime = realtime
        self._consistency = consistency
        self._publish_run_state = publish_run_state
        self._artifact_collector = RunArtifactCollector()

    async def _collect_assistant_metadata(
        self,
        active: ActiveRun,
        outcome: HarnessRunOutcome,
    ) -> dict[str, JsonValue] | None:
        """在 Run 成功完成时聚合跨全引擎产物并生成 `metadata.deliverables`。"""
        if outcome.status != "completed":
            return None
        tool_events = tuple(
            CollectedToolEvent(name=name, arguments_json=args_json, failed=failed)
            for name, args_json, failed in active.external_trace.iter_tool_calls()
        )
        try:
            deliverables = await self._artifact_collector.collect(
                tool_events=tool_events,
                changed_files=outcome.changed_files,
                scratch_dir=session_scratch_dir(self._db.home, active.session_id),
                scratch_baseline_mtimes=active.scratch_baseline_mtimes,
                assistant_text=outcome.assistant_text,
                workspace_root=Path(active.effective_cwd) if active.effective_cwd else None,
            )
        except Exception as exc:  # noqa: BLE001 — 旁路产物采集失败必须降级跳过，绝不破坏主 Run 完成态
            # 产物采集属于增强型旁路能力，任何 I/O 或扫描异常必须降级跳过，绝不能破坏主 Run 完成态落盘。
            log.warning(
                "Run 产物采集失败，已降级跳过 metadata.deliverables",
                event_name="run_artifact_collect_failed",
                run_id=active.run_id,
                session_id=active.session_id,
                error=str(exc),
            )
            return None
        if not deliverables:
            return None
        return {"deliverables": [item.to_metadata_dict() for item in deliverables]}

    async def persist_outcome(
        self,
        active: ActiveRun,
        session_row: SessionRow,
        outcome: HarnessRunOutcome,
    ) -> bool:
        """校验一致性后将 Run 终态、助手回复、上下文水位与原生线程原子落盘。"""
        # 双重一致性守卫不变量（落盘前读检 + 写事务内复检）：
        # 1) 写 JSONL 前先读检，阻断已被 cancel/rewind/supersede 的陈旧 Run 向会话日志追加脏节点；
        # 2) 写 SQLite 时在 BEGIN IMMEDIATE 事务内复检，消除 JSONL 追加到 DB 提交之间的 TOCTOU 窗口。
        async with self._db.read_session() as read_db:
            _, _, reject_reason = await self._consistency.validate_writeback_consistency(
                read_db,
                active,
                outcome_status=outcome.status,
                allow_already_completed=False,
                fallback_expected_head=session_row.active_head_node_id,
            )
        if reject_reason is not None:
            log.warning(
                "拒绝陈旧 Run 结果写回（落盘前拦截）",
                event_name="run_writeback_rejected_pre_journal",
                run_id=active.run_id,
                session_id=active.session_id,
                reason=reject_reason,
                outcome_status=outcome.status,
            )
            if reject_reason == "cancel_requested":
                await self.mark_cancelled(active)
            return False

        has_file_changes = outcome.has_file_changes or bool(outcome.changed_files)
        if not outcome.journal_messages_persisted and outcome.status != "cancelled":
            if active.external_trace.has_tool_calls():
                for trace_msg in active.external_trace.build_journal_messages(run_id=active.run_id):
                    trace_entry = await self._journal.append_message(
                        active.session_id,
                        trace_msg,
                        has_file_changes=False,
                        run_id=active.run_id,
                    )
                    active.expected_head_node_id = trace_entry.node_id
            elif outcome.thinking_text.strip():
                reasoning_msg = Message(
                    item=ReasoningItem(summary=[ReasoningSummaryPart(text=outcome.thinking_text)]),
                    meta=ItemMeta(run_id=active.run_id),
                )
                reasoning_entry = await self._journal.append_message(
                    active.session_id,
                    reasoning_msg,
                    has_file_changes=False,
                    run_id=active.run_id,
                )
                active.expected_head_node_id = reasoning_entry.node_id

            if outcome.assistant_text:
                assistant_metadata = await self._collect_assistant_metadata(active, outcome)
                assistant_msg = Message(
                    item=AssistantMessageItem(content=[OutputTextPart(text=outcome.assistant_text)]),
                    meta=ItemMeta(run_id=active.run_id, metadata=assistant_metadata),
                )
                msg_entry = await self._journal.append_message(
                    active.session_id,
                    assistant_msg,
                    has_file_changes=has_file_changes,
                    run_id=active.run_id,
                )
                active.expected_head_node_id = msg_entry.node_id

        ended_entry = await self._journal.append_run_ended(
            active.session_id,
            RunEndedData(
                run_id=active.run_id,
                at=datetime.now(UTC),
                status=outcome.status,
                usage=to_usage_totals(outcome) if outcome.status == "completed" else None,
                error_message=outcome.error_message,
                changed_files=outcome.changed_files,
            ),
            has_file_changes=has_file_changes,
        )
        active.expected_head_node_id = ended_entry.node_id

        now = self._db.now()
        updated_window: int | None = None
        async with self._db.uow() as uow:
            live_run, live_session, tx_reject = await self._consistency.validate_writeback_consistency(
                uow.session,
                active,
                outcome_status=outcome.status,
                allow_already_completed=False,
                fallback_expected_head=active.expected_head_node_id,
            )
            if tx_reject is not None or live_run is None or live_session is None:
                log.warning(
                    "拒绝陈旧 Run 结果写回（事务内拦截）",
                    event_name="run_writeback_rejected_in_tx",
                    run_id=active.run_id,
                    session_id=active.session_id,
                    reason=tx_reject or "missing_entity",
                    outcome_status=outcome.status,
                )
                return False

            self._apply_run_outcome_in_uow(uow, live_run, outcome, now=now)
            updated_window = await self._apply_session_outcome_in_uow(uow, active, live_session, outcome, now=now)

        self._publish_session_outcome_events(active, outcome, updated_window=updated_window)
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, outcome.status)
        return True

    async def update_session_after_run(
        self,
        active: ActiveRun,
        session_row: SessionRow,
        outcome: HarnessRunOutcome,
    ) -> bool:
        """在一致性守卫保护下更新会话上下文统计与原生线程水位。"""
        now = self._db.now()
        updated_window: int | None = None
        async with self._db.uow() as uow:
            _, live_session, reject_reason = await self._consistency.validate_writeback_consistency(
                uow.session,
                active,
                outcome_status=outcome.status,
                allow_already_completed=True,
                fallback_expected_head=session_row.active_head_node_id,
            )
            if reject_reason is not None or live_session is None:
                log.warning(
                    "拒绝陈旧会话状态写回",
                    event_name="run_session_writeback_rejected",
                    run_id=active.run_id,
                    session_id=active.session_id,
                    reason=reject_reason or "session_not_found",
                    outcome_status=outcome.status,
                )
                return False
            updated_window = await self._apply_session_outcome_in_uow(uow, active, live_session, outcome, now=now)

        self._publish_session_outcome_events(active, outcome, updated_window=updated_window)
        return True

    async def persist_domain_failure(self, active: ActiveRun, exc: DomainError) -> None:
        """将领域异常写入失败态、补齐 `run.ended` 持久化记录并广播结构化 `ERROR` 与 `RUN_STATE` 事件。"""
        code = exc.public_code
        if not await self._mark_run_failed_if_active(active, error_code=code, error_message=exc.message):
            return
        await self._append_failed_run_ended_if_started(active, error_code=code, error_message=exc.message)
        if not self._realtime.is_closed:
            self._realtime.publish_session(
                active.session_id,
                SessionEventType.ERROR,
                harness=active.harness_id,
                run_id=active.run_id,
                payload={"code": code, "message": exc.message, "details": dict(exc.details)},
            )
            self._publish_run_state(active.session_id, active.harness_id, active.run_id, "failed")

    async def persist_unexpected_failure(self, active: ActiveRun, exc: Exception) -> None:
        """将未预期异常记为 `INTERNAL_ERROR`、补齐 `run.ended` 记录并更新 Run 状态为 `failed`。"""
        message = str(exc) or type(exc).__name__
        if not await self._mark_run_failed_if_active(active, error_code="INTERNAL_ERROR", error_message=message):
            return
        await self._append_failed_run_ended_if_started(active, error_code="INTERNAL_ERROR", error_message=message)
        self._publish_run_state(active.session_id, active.harness_id, active.run_id, "failed")

    async def _append_failed_run_ended_if_started(
        self,
        active: ActiveRun,
        *,
        error_code: str,
        error_message: str,
    ) -> None:
        """若本次 Run 已向 `SessionJournal` 写入 `run.started` 且尚未落盘 `run.ended`，补写失败终态记录。"""
        async with self._db.read_session() as read_db:
            kinds = set(
                (
                    await read_db.execute(
                        select(SessionNodeRow.kind).where(
                            SessionNodeRow.session_id == active.session_id,
                            SessionNodeRow.run_id == active.run_id,
                            SessionNodeRow.kind.in_(("run.started", "run.ended")),
                        )
                    )
                )
                .scalars()
                .all()
            )
        if "run.started" not in kinds or "run.ended" in kinds:
            return
        parsed_kernel_code: ErrorCode | None = None
        try:
            parsed_kernel_code = ErrorCode(error_code)
        except ValueError:
            parsed_kernel_code = None
        formatted_message = (
            error_message
            if (parsed_kernel_code is not None or error_code in error_message)
            else f"{error_code}: {error_message}"
        )
        try:
            ended_entry = await self._journal.append_run_ended(
                active.session_id,
                RunEndedData(
                    run_id=active.run_id,
                    at=datetime.now(UTC),
                    status="failed",
                    error_code=parsed_kernel_code,
                    error_message=formatted_message,
                ),
            )
            active.expected_head_node_id = ended_entry.node_id
        except Exception as exc:  # noqa: BLE001  # 兜底日志补写失败不阻断失败态广播
            log.warning(
                "早期失败 Run 补写 run.ended 日志失败",
                event_name="run_failure_journal_ended_failed",
                run_id=active.run_id,
                session_id=active.session_id,
                error=str(exc),
            )

    async def mark_cancelled(self, active: ActiveRun) -> None:
        """若目标 Run 仍处于未终态，则原子标为 `cancelled` 并发布实时状态。"""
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

    async def _mark_run_failed_if_active(
        self,
        active: ActiveRun,
        *,
        error_code: str,
        error_message: str,
    ) -> bool:
        """仅当数据库 Run 尚未进入终态且未被取消时落库失败态。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            live_run = await uow.session.get(RunRow, active.run_id)
            if live_run is None or live_run.status in TERMINAL_RUN_STATUSES or active.cancel_requested:
                log.warning(
                    "拒绝覆盖已终态或已取消 Run 的失败写回",
                    event_name="run_failure_writeback_rejected",
                    run_id=active.run_id,
                    session_id=active.session_id,
                    db_status=live_run.status if live_run is not None else "missing",
                    cancel_requested=active.cancel_requested,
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

    @staticmethod
    def _apply_run_outcome_in_uow(
        uow: UnitOfWork,
        live_run: RunRow,
        outcome: HarnessRunOutcome,
        *,
        now: str,
    ) -> None:
        """在写事务内写入 Run 终态、用量与错误信息。"""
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

    @staticmethod
    async def _apply_session_outcome_in_uow(
        uow: UnitOfWork,
        active: ActiveRun,
        latest: SessionRow,
        outcome: HarnessRunOutcome,
        *,
        now: str,
    ) -> int | None:
        """在写事务内回写上下文水位、`harness_ref`、`last_suggestion` 与原生线程同步水位。"""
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
                await upsert_thread_in_uow(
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
        active: ActiveRun,
        outcome: HarnessRunOutcome,
        *,
        updated_window: int | None,
    ) -> None:
        """发布上下文水位更新与下一步建议事件到会话实时总线。"""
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


__all__ = ["RunOutcomePersister"]
