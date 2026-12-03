# pyright: strict
"""双模式非破坏性 Rewind 与服务端原子 Restore 服务（D4）。"""

from __future__ import annotations

from collections.abc import Awaitable, Callable
from typing import TYPE_CHECKING

from sqlalchemy import update

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import SessionNodeRow, SessionRewindRow, SessionRow
from ello.services.runs.errors import SessionOperationError

if TYPE_CHECKING:
    from ello.services.runs.journal import SessionJournal
    from ello.services.runs.ports import GitCheckpointPort, HarnessRunnerPort
    from ello.services.runs.scheduler import RunScheduler

from .ingress import as_harness_id
from .models import RestoreRequest, RestoreResponse, RewindRequest, RewindResponse
from .node_repository import SessionNodeRepository, node_row_from_entry
from .repository import SessionRepository, SessionRewindRepository


class SessionRewindService:
    """协调非破坏性 DAG 回退（可选回滚工作区文件）与服务端原子恢复。"""

    def __init__(
        self,
        *,
        db: Database,
        journal: SessionJournal,
        scheduler: RunScheduler,
        runner: HarnessRunnerPort,
        session_repo: SessionRepository,
        node_repo: SessionNodeRepository,
        rewind_repo: SessionRewindRepository,
        require_session: Callable[[str], Awaitable[SessionRow]],
        assert_no_active_run: Callable[[str], Awaitable[None]],
        git_checkpoint: GitCheckpointPort | None = None,
    ) -> None:
        self._db = db
        self._journal = journal
        self._scheduler = scheduler
        self._runner = runner
        self._session_repo = session_repo
        self._node_repo = node_repo
        self._rewind_repo = rewind_repo
        self._require_session = require_session
        self._assert_no_active_run = assert_no_active_run
        self._git_checkpoint = git_checkpoint

    async def rewind_session(self, session_id: str, request: RewindRequest) -> RewindResponse:
        """双模式非破坏性 Rewind（D4）：共用调度器每会话锁，保留全部 JSONL 字节，可选还原代码。"""
        async with self._scheduler.session_lock(session_id):
            return await self._rewind_session_locked(session_id, request)

    async def _rewind_session_locked(self, session_id: str, request: RewindRequest) -> RewindResponse:
        """在会话锁内执行节点校验、可选工作区回滚、追加控制记录与索引事务提交。"""
        session_row = await self._require_session(session_id)
        await self._assert_no_active_run(session_id)
        target_node = await self._node_repo.get(request.before_node_id)
        if target_node is None or target_node.session_id != session_id or not target_node.is_on_active_branch:
            raise SessionOperationError(
                "INVALID_REWIND_NODE",
                f"Node '{request.before_node_id}' is not on the active branch of session '{session_id}'.",
                http_status=400,
            )

        pre_rewind_git_ref: str | None = None
        if request.revert_files:
            pre_rewind_git_ref = await self._revert_workspace_for_rewind(session_row, target_node)

        rewind_result, control_entry = await self._journal.rewind_file(
            session_id,
            request.before_node_id,
            revert_files=request.revert_files,
            pre_rewind_git_ref=pre_rewind_git_ref,
        )
        caps = self._runner.capabilities(as_harness_id(session_row.harness_id))
        harness_reset_required = bool(
            session_row.harness_ref and not session_row.harness_ref_stale and not caps.native_rewind_any_node
        )

        now = self._db.now()
        async with self._db.uow() as uow:
            if rewind_result.discarded_node_ids:
                await uow.session.execute(
                    update(SessionNodeRow)
                    .where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.node_id.in_(list(rewind_result.discarded_node_ids)),
                    )
                    .values(is_on_active_branch=0)
                )
            uow.session.add(node_row_from_entry(session_id, control_entry, is_on_active_branch=False, now=now))
            uow.session.add(
                SessionRewindRow(
                    rewind_id=rewind_result.rewind_id,
                    session_id=session_id,
                    prev_head_node_id=rewind_result.prev_head_node_id,
                    new_head_node_id=rewind_result.new_head_node_id,
                    prev_harness_ref=session_row.harness_ref,
                    discarded_count=rewind_result.discarded_count,
                    prefill_text=rewind_result.prefill_text,
                    git_checkpoint_ref=pre_rewind_git_ref,
                    created_at=now,
                )
            )
            live_session = await uow.session.get(SessionRow, session_id)
            if live_session is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            live_session.active_head_node_id = rewind_result.new_head_node_id
            live_session.latest_seq = max(live_session.latest_seq, control_entry.seq)
            if harness_reset_required:
                live_session.harness_ref_stale = 1
            live_session.revision += 1
            live_session.updated_at = now
            await uow.session.flush()
            uow.track(
                "session",
                "state_changed",
                session_id,
                scope={"bot_id": live_session.bot_id, "session_id": session_id},
                revision=live_session.revision,
                patch={
                    "rewind_id": rewind_result.rewind_id,
                    "new_head_node_id": rewind_result.new_head_node_id,
                    "disk_changes_kept": rewind_result.disk_changes_kept,
                },
            )

        log.info(
            "非破坏性 Rewind 完成",
            event_name="session_rewound",
            session_id=session_id,
            rewind_id=rewind_result.rewind_id,
            revert_files=request.revert_files,
            discarded_count=rewind_result.discarded_count,
        )
        return RewindResponse(
            rewind_id=rewind_result.rewind_id,
            new_head_node_id=rewind_result.new_head_node_id,
            discarded_count=rewind_result.discarded_count,
            prefill_text=rewind_result.prefill_text,
            prefill_attachments=rewind_result.prefill_attachments,
            disk_changes_kept=rewind_result.disk_changes_kept,
            harness_context_reset_required=harness_reset_required,
        )

    async def restore_session(self, session_id: str, request: RestoreRequest) -> RestoreResponse:
        """服务端原子 Restore：共用每会话锁，仅接收 `rewind_id`，无损恢复 DAG 活跃头、`harness_ref` 与代码快照。"""
        async with self._scheduler.session_lock(session_id):
            return await self._restore_session_locked(session_id, request)

    async def _restore_session_locked(self, session_id: str, request: RestoreRequest) -> RestoreResponse:
        """在会话锁内校验回退记录、按需还原代码快照并原子恢复活跃分支索引。"""
        session_row = await self._require_session(session_id)
        await self._assert_no_active_run(session_id)
        rewind_row = await self._rewind_repo.get(request.rewind_id)
        if rewind_row is None or rewind_row.session_id != session_id:
            raise ResourceNotFoundError(entity="session_rewind", entity_id=request.rewind_id)
        if rewind_row.restored_at is not None:
            raise SessionOperationError(
                "REWIND_ALREADY_RESTORED",
                f"Rewind '{request.rewind_id}' has already been restored.",
                http_status=409,
            )

        files_restored = False
        if rewind_row.git_checkpoint_ref is not None and session_row.worktree_id and self._git_checkpoint is not None:
            worktree = await self._session_repo.get_worktree(session_row.worktree_id)
            if worktree is not None:
                await self._git_checkpoint.restore_checkpoint(worktree.path, rewind_row.git_checkpoint_ref)
                files_restored = True

        restore_result, control_entry, active_node_ids = await self._journal.restore_file(
            session_id,
            request.rewind_id,
            restored_git_ref=rewind_row.git_checkpoint_ref,
        )
        now = self._db.now()
        harness_ref_restored = False
        async with self._db.uow() as uow:
            await uow.session.execute(
                update(SessionNodeRow).where(SessionNodeRow.session_id == session_id).values(is_on_active_branch=0)
            )
            if active_node_ids:
                await uow.session.execute(
                    update(SessionNodeRow)
                    .where(
                        SessionNodeRow.session_id == session_id,
                        SessionNodeRow.node_id.in_(active_node_ids),
                    )
                    .values(is_on_active_branch=1)
                )
            uow.session.add(node_row_from_entry(session_id, control_entry, is_on_active_branch=False, now=now))
            live_rewind = await uow.session.get(SessionRewindRow, request.rewind_id)
            if live_rewind is None:
                raise ResourceNotFoundError(entity="session_rewind", entity_id=request.rewind_id)
            if live_rewind.restored_at is not None:
                raise SessionOperationError(
                    "REWIND_ALREADY_RESTORED",
                    f"Rewind '{request.rewind_id}' has already been restored.",
                    http_status=409,
                )
            live_rewind.restored_at = now
            live_session = await uow.session.get(SessionRow, session_id)
            if live_session is None:
                raise ResourceNotFoundError(entity="session", entity_id=session_id)
            live_session.active_head_node_id = restore_result.restored_head_node_id
            live_session.latest_seq = max(live_session.latest_seq, control_entry.seq)
            if rewind_row.prev_harness_ref is not None:
                live_session.harness_ref = rewind_row.prev_harness_ref
                live_session.harness_ref_stale = 0
                harness_ref_restored = True
            live_session.revision += 1
            live_session.updated_at = now
            new_revision = live_session.revision
            await uow.session.flush()
            uow.track(
                "session",
                "state_changed",
                session_id,
                scope={"bot_id": live_session.bot_id, "session_id": session_id},
                revision=new_revision,
                patch={
                    "restored_rewind_id": request.rewind_id,
                    "restored_head_node_id": restore_result.restored_head_node_id,
                },
            )

        log.info(
            "服务端 Restore 完成",
            event_name="session_restored",
            session_id=session_id,
            rewind_id=request.rewind_id,
            restored_head_node_id=restore_result.restored_head_node_id,
            files_restored=files_restored,
        )
        return RestoreResponse(
            rewind_id=request.rewind_id,
            restored_head_node_id=restore_result.restored_head_node_id,
            harness_ref_restored=harness_ref_restored,
            files_restored=files_restored,
            revision=new_revision,
        )

    async def _revert_workspace_for_rewind(
        self,
        session_row: SessionRow,
        target_node: SessionNodeRow,
    ) -> str | None:
        """备份当前工作区快照后，将工作区文件还原到目标节点对应的 Git 检查点。"""
        if target_node.git_checkpoint_ref is None:
            raise SessionOperationError(
                "GIT_CHECKPOINT_MISSING",
                f"Node '{target_node.node_id}' has no recorded git checkpoint to revert files.",
                http_status=400,
            )
        if session_row.worktree_id is None or self._git_checkpoint is None:
            raise SessionOperationError(
                "GIT_CHECKPOINT_MISSING",
                "File rollback requires a worktree-bound session with GitCheckpointPort configured.",
                http_status=400,
            )
        worktree = await self._session_repo.get_worktree(session_row.worktree_id)
        if worktree is None:
            raise ResourceNotFoundError(entity="worktree", entity_id=session_row.worktree_id)
        pre_rewind_ref = await self._git_checkpoint.create_checkpoint(
            worktree.path,
            label=f"pre-rewind:{session_row.id}:{target_node.node_id}",
        )
        await self._git_checkpoint.restore_checkpoint(worktree.path, target_node.git_checkpoint_ref)
        return pre_rewind_ref


__all__ = ["SessionRewindService"]
