# pyright: strict
"""服务重启恢复（D12）、孤儿活跃 Run 取消与降级模型原地交接模块。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import RunRow, SessionRow
from ello.services.realtime.session_bus import HarnessId
from ello_agent.session import SystemNoticeData

from .journal import SessionJournal
from .ports import StartupRecoveryReport
from .repository import RunRepository
from .state import as_harness_id, parse_bool_setting

SETTING_FOLLOW_UP_BEHAVIOR = "follow_up_behavior"
SETTING_CONTINUE_THREADS_AFTER_RESTART = "continue_threads_after_restart"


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
    ) -> StartupRecoveryReport:
        """服务启动恢复（D12）：原子中断遗留的未终态 Run，并按全局开关决定是否自动续跑。"""
        stale_runs = await self._run_repo.interrupt_incomplete_runs()

        setting_row = await self._run_repo.get_app_setting(SETTING_CONTINUE_THREADS_AFTER_RESTART)
        continue_after_restart = parse_bool_setting(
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
                as_harness_id(snap.harness_id),
                snap.run_id,
                "interrupted",
            )
        log.info(
            "重启恢复完成",
            event_name="run_startup_recovery_completed",
            interrupted_runs=len(stale_runs),
            queued=queued_count,
            running=running_count,
            waiting_user=waiting_user_count,
            waiting_peer=waiting_peer_count,
            continue_threads_after_restart=continue_after_restart,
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
                await resume_session(snap.session_id)
                auto_resumed.append(snap.session_id)

        return StartupRecoveryReport(
            interrupted_run_ids=interrupted_run_ids,
            interrupted_session_ids=interrupted_session_ids,
            auto_resumed_session_ids=tuple(auto_resumed),
            continue_threads_after_restart=continue_after_restart,
        )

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
