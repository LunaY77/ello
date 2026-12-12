# pyright: strict
"""服务重启恢复、孤儿活跃 Run 取消与降级模型原地交接模块。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable

from sqlalchemy import select

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import (
    BotMessageRow,
    MailboxDeliveryRow,
    RunQueueItemRow,
    RunRow,
    SessionRow,
    SwarmDispatchRow,
    SwarmTaskRow,
    generate_id,
)
from ello.services.realtime.session_bus import HarnessId
from ello_agent.session import SystemNoticeData

from .journal import SessionJournal
from .ports import StartupRecoveryReport
from .repository import RunRepository
from .state import as_harness_id, parse_bool_setting

SETTING_FOLLOW_UP_BEHAVIOR = "follow_up_behavior"
SETTING_CONTINUE_THREADS_AFTER_RESTART = "continue_threads_after_restart"
MAX_INFRA_RECOVERY_RETRIES = 3


class RunRecoveryService:
    """负责服务启动期的未终态 Run 恢复、孤儿取消与 `MODEL_UNAVAILABLE` 降级切换。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        run_repo: RunRepository,
        publish_run_state: Callable[[str, HarnessId, str, str], None],
    ) -> None:
        self._db = db
        self._journal = journal
        self._run_repo = run_repo
        self._publish_run_state = publish_run_state

    async def recover_on_startup(
        self,
        *,
        resume_session: Callable[[str], Awaitable[RunRow]],
        deliver_pending_message: Callable[[BotMessageRow], Awaitable[bool]] | None = None,
        drain_session_queue: Callable[[str], None] | None = None,
    ) -> StartupRecoveryReport:
        """服务启动轨道 A 恢复：中断遗留 Run、续跑可恢复 Dispatch、去重补投 pending 邮件并排空空闲队列。"""
        stale_runs = await self._run_repo.interrupt_incomplete_runs()

        setting_row = await self._run_repo.get_app_setting(SETTING_CONTINUE_THREADS_AFTER_RESTART)
        continue_after_restart = parse_bool_setting(
            setting_row.value_json if setting_row is not None else None,
            default=False,
        )

        interrupted_run_ids = tuple(snap.run_id for snap in stale_runs)
        interrupted_session_ids = tuple(dict.fromkeys(snap.session_id for snap in stale_runs))
        for snap in stale_runs:
            self._publish_run_state(
                snap.session_id,
                as_harness_id(snap.harness_id),
                snap.run_id,
                "interrupted",
            )

        recovered_dispatches, dispatch_resume_sessions = await self._scan_recoverable_dispatches()
        redelivered_messages = await self._redeliver_pending_mailbox_messages(deliver_pending_message)
        auto_resumed: list[str] = []
        seen_sessions: set[str] = set()

        if continue_after_restart:
            waiting_sessions = {
                snap.session_id
                for snap in stale_runs
                if snap.previous_status in ("waiting_for_user", "waiting_for_peer")
            }
            for snap in stale_runs:
                if snap.session_id in waiting_sessions or snap.session_id in seen_sessions:
                    continue
                seen_sessions.add(snap.session_id)
                await resume_session(snap.session_id)
                auto_resumed.append(snap.session_id)

        for sid in dispatch_resume_sessions:
            if sid in seen_sessions:
                continue
            seen_sessions.add(sid)
            await resume_session(sid)
            auto_resumed.append(sid)

        drained_sessions = await self._drain_idle_queued_sessions(
            already_resumed=seen_sessions,
            drain_session_queue=drain_session_queue,
        )

        log.info(
            "重启恢复完成",
            event_name="run_startup_recovery_completed",
            interrupted_runs=len(stale_runs),
            recovered_dispatches=len(recovered_dispatches),
            redelivered_messages=len(redelivered_messages),
            drained_queue_sessions=len(drained_sessions),
            continue_threads_after_restart=continue_after_restart,
        )
        return StartupRecoveryReport(
            interrupted_run_ids=interrupted_run_ids,
            interrupted_session_ids=interrupted_session_ids,
            auto_resumed_session_ids=tuple(auto_resumed),
            continue_threads_after_restart=continue_after_restart,
            recovered_dispatch_ids=tuple(recovered_dispatches),
            redelivered_message_ids=tuple(redelivered_messages),
            drained_queue_session_ids=tuple(drained_sessions),
        )

    async def _scan_recoverable_dispatches(self) -> tuple[list[str], list[str]]:
        """扫描中断时仍在 `running` 且所属任务已就绪的 `swarm_dispatches`，轨道 A 续跑。"""
        recovered_dispatch_ids: list[str] = []
        resume_session_ids: list[str] = []
        async with self._db.uow() as uow:
            rows = list(
                (
                    await uow.session.execute(
                        select(SwarmDispatchRow)
                        .join(SwarmTaskRow, SwarmDispatchRow.task_id == SwarmTaskRow.id)
                        .where(
                            SwarmDispatchRow.status == "running",
                            SwarmTaskRow.status.in_(("ready", "running")),
                            SwarmDispatchRow.infra_retry_count < MAX_INFRA_RECOVERY_RETRIES,
                        )
                    )
                )
                .scalars()
                .all()
            )
            for row in rows:
                row.infra_retry_count += 1
                recovered_dispatch_ids.append(row.id)
                if row.session_id not in resume_session_ids:
                    resume_session_ids.append(row.session_id)
            if rows:
                await uow.session.flush()
        return recovered_dispatch_ids, resume_session_ids

    async def _redeliver_pending_mailbox_messages(
        self,
        deliver_pending_message: Callable[[BotMessageRow], Awaitable[bool]] | None,
    ) -> list[str]:
        """扫描遗留 `pending` 邮件并结合 `mailbox_deliveries` 幂等去重补投；未注入投递回调时不假标已投递。"""
        if deliver_pending_message is None:
            return []
        now = self._db.now()
        async with self._db.read_session() as session:
            pending_msgs = list(
                (
                    await session.execute(
                        select(BotMessageRow)
                        .where(BotMessageRow.status == "pending", BotMessageRow.to_session_id.is_not(None))
                        .order_by(BotMessageRow.created_at.asc(), BotMessageRow.id.asc())
                    )
                )
                .scalars()
                .all()
            )
            existing_pairs = {
                (str(sid), str(mid))
                for sid, mid in (
                    await session.execute(select(MailboxDeliveryRow.session_id, MailboxDeliveryRow.message_id))
                ).all()
            }

        redelivered: list[str] = []
        for msg in pending_msgs:
            if msg.to_session_id is None:
                continue
            if (msg.to_session_id, msg.id) in existing_pairs:
                continue
            delivered_ok = await deliver_pending_message(msg)
            if not delivered_ok:
                continue
            async with self._db.uow() as uow:
                existing = await uow.session.get(
                    MailboxDeliveryRow,
                    {"session_id": msg.to_session_id, "message_id": msg.id},
                )
                if existing is None:
                    uow.session.add(
                        MailboxDeliveryRow(
                            session_id=msg.to_session_id,
                            message_id=msg.id,
                            operation_id=generate_id("rec_"),
                            delivered_at=now,
                        )
                    )
                live_msg = await uow.session.get(BotMessageRow, msg.id)
                if live_msg is not None and live_msg.status == "pending":
                    live_msg.status = "delivered"
                    live_msg.delivered_at = now
                await uow.session.flush()
            redelivered.append(msg.id)
        return redelivered

    async def _drain_idle_queued_sessions(
        self,
        *,
        already_resumed: set[str],
        drain_session_queue: Callable[[str], None] | None,
    ) -> list[str]:
        """扫描已到点（`not_before_at <= now`）的 `run_queue_items(status='queued')` 并触发空闲会话排水。"""
        now = self._db.now()
        async with self._db.read_session() as session:
            rows = list(
                (
                    await session.execute(
                        select(RunQueueItemRow)
                        .where(RunQueueItemRow.status == "queued")
                        .order_by(RunQueueItemRow.position.asc(), RunQueueItemRow.created_at.asc())
                    )
                )
                .scalars()
                .all()
            )
            active_session_ids = set(
                (
                    await session.execute(
                        select(RunRow.session_id).where(
                            RunRow.status.in_(("queued", "running", "waiting_for_user", "waiting_for_peer"))
                        )
                    )
                )
                .scalars()
                .all()
            )
        drained: list[str] = []
        seen: set[str] = set(already_resumed) | active_session_ids
        for item in rows:
            if item.not_before_at is not None and item.not_before_at > now:
                continue
            if item.session_id in seen:
                continue
            seen.add(item.session_id)
            if drain_session_queue is not None:
                drain_session_queue(item.session_id)
            drained.append(item.session_id)
        return drained

    async def cancel_orphan_active_row(self, session_id: str) -> RunRow | None:
        """取消仅残留在数据库、内存已无句柄的孤儿未终态 Run。"""
        row = await self._run_repo.get_active_for_session(session_id)
        if row is None:
            return None
        updated = await self._run_repo.update_status(row.id, status="cancelled")
        self._publish_run_state(session_id, as_harness_id(row.harness_id), row.id, "cancelled")
        return updated

    async def apply_fallback_model(
        self,
        session_row: SessionRow,
        *,
        fallback_model: str,
        allow_in_place_handoff: bool,
    ) -> SessionRow:
        """应用恢复用备选模型并在允许原地交接时置旧 `harness_ref` 失效。"""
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


__all__ = [
    "SETTING_CONTINUE_THREADS_AFTER_RESTART",
    "SETTING_FOLLOW_UP_BEHAVIOR",
    "RunRecoveryService",
]
