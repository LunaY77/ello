# pyright: strict
"""Run 结果写回一致性守卫：防止被取消、被取代或已 Rewind 的陈旧 Run 覆盖最新会话状态。"""

from __future__ import annotations

from collections.abc import Mapping

from sqlalchemy import Integer, column, or_, select
from sqlalchemy.ext.asyncio import AsyncSession

from ello.models import RunRow, SessionNodeRow, SessionRewindRow, SessionRow

from .repository import INCOMPLETE_RUN_STATUSES, TERMINAL_RUN_STATUSES
from .state import ActiveRun


class WritebackConsistencyGuard:
    """在 Run 落盘与事务提交前双重校验状态一致性，阻断过期结果污染。"""

    def __init__(self, active_by_session: Mapping[str, ActiveRun]) -> None:
        self._active_by_session = active_by_session

    async def validate_writeback_consistency(
        self,
        db_session: AsyncSession,
        active: ActiveRun,
        *,
        outcome_status: str,
        allow_already_completed: bool,
        fallback_expected_head: str | None,
    ) -> tuple[RunRow | None, SessionRow | None, str | None]:
        """联合校验 Run 与 Session 写回前置不变量，返回 `(run_row, session_row, reject_reason)`。"""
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
        active: ActiveRun,
        *,
        outcome_status: str,
        allow_already_completed: bool,
    ) -> tuple[RunRow | None, str | None]:
        """校验目标 Run 未被取消、未被内存中或数据库中的更新 Run 取代且未进入冲突终态。"""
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
        """检查数据库当前 Run 状态是否允许本次写回。"""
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
        active: ActiveRun,
        *,
        fallback_expected_head: str | None,
    ) -> tuple[SessionRow | None, str | None]:
        """校验目标 Session 未切换 Harness、未失效原生线程、未发生 Rewind 且活跃头一致。"""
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

    @staticmethod
    async def _has_newer_or_other_active_run(
        db_session: AsyncSession,
        session_id: str,
        run_id: str,
    ) -> bool:
        """检查同一会话是否存在其他未终态 Run 或插入序号更新的 Run。"""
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

    @staticmethod
    async def _has_new_rewind(
        db_session: AsyncSession,
        session_id: str,
        initial_rewind_id: str | None,
    ) -> bool:
        """检查会话在 Run 启动后是否产生了新的回退记录。"""
        rowid_col = column("rowid", Integer)
        stmt = (
            select(SessionRewindRow.rewind_id)
            .where(SessionRewindRow.session_id == session_id)
            .order_by(SessionRewindRow.created_at.desc(), rowid_col.desc())
            .limit(1)
        )
        latest_rewind_id = (await db_session.execute(stmt)).scalar_one_or_none()
        return latest_rewind_id != initial_rewind_id

    @staticmethod
    async def _is_head_consistent(
        db_session: AsyncSession,
        *,
        session_id: str,
        run_id: str,
        expected_head: str | None,
        current_head: str | None,
    ) -> bool:
        """验证当前会话活跃头节点与预期头节点之间仅包含本 Run 或 `system.notice` 增量节点。"""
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


__all__ = ["WritebackConsistencyGuard"]
