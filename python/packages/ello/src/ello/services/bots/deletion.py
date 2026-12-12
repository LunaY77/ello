# pyright: strict
"""Bot 删除安全策略：软归档、显式移交硬删与显式孤儿归档。"""

from __future__ import annotations

from sqlalchemy import delete, func, or_, select, update
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError, RunActiveError
from ello.models import (
    BotProjectRow,
    BotRow,
    ConnectorBotAclRow,
    ConnectorRouteRow,
    ConnectorRow,
    InboxItemRow,
    ProjectRow,
    RunRow,
    SessionNodeRow,
    SessionRow,
    WorkflowRow,
    WorktreeRow,
)

from .errors import BotArchivedError, BotDeletePolicyError
from .models import DeleteBotResult
from .naming import normalize_bot_name_key, validate_bot_name
from .repository import rowcount_of, update_bot_with_revision_in_tx


def tombstone_name(bot_id: str) -> tuple[str, str]:
    """为孤儿归档墓碑 Bot 生成释放原 `name` 后的唯一占位 `(name, name_key)`。"""
    suffix = bot_id[-12:].lower()
    cleaned = validate_bot_name(f"deleted-{suffix}")
    return cleaned, normalize_bot_name_key(cleaned)


async def check_hard_delete_preconditions_in_tx(
    session: AsyncSession,
    bot_id: str,
    *,
    expected_revision: int | None,
) -> BotRow:
    """校验硬删前置条件：目标存在、版本号一致且不存在运行中或等待用户的 Run。"""
    existing = await session.get(BotRow, bot_id)
    if existing is None:
        raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
    if expected_revision is not None and existing.revision != expected_revision:
        raise RevisionConflictError(
            entity="bot",
            entity_id=bot_id,
            expected_revision=expected_revision,
            current_revision=existing.revision,
        )
    active_runs = int(
        (
            await session.execute(
                select(func.count())
                .select_from(RunRow)
                .where(RunRow.bot_id == bot_id, RunRow.status.in_(("running", "waiting_for_user")))
            )
        ).scalar_one()
    )
    if active_runs > 0:
        raise RunActiveError(
            f"Bot '{bot_id}' has {active_runs} active run(s); cancel or wait before hard deletion.",
            details={"bot_id": bot_id, "active_run_count": active_runs},
        )
    return existing


async def bot_has_historical_audit_in_tx(session: AsyncSession, bot_id: str) -> bool:
    """判断 Bot 是否留存历史 Run、非空会话或 DAG 节点，用于孤儿归档决策。"""
    run_count = int(
        (await session.execute(select(func.count()).select_from(RunRow).where(RunRow.bot_id == bot_id))).scalar_one()
    )
    if run_count > 0:
        return True
    non_empty_sessions = int(
        (
            await session.execute(
                select(func.count())
                .select_from(SessionRow)
                .where(
                    SessionRow.bot_id == bot_id,
                    or_(SessionRow.session_kind != "home", SessionRow.latest_seq > 0),
                )
            )
        ).scalar_one()
    )
    if non_empty_sessions > 0:
        return True
    node_count = int(
        (
            await session.execute(
                select(func.count())
                .select_from(SessionNodeRow)
                .join(SessionRow, SessionNodeRow.session_id == SessionRow.id)
                .where(SessionRow.bot_id == bot_id, SessionNodeRow.seq > 0)
            )
        ).scalar_one()
    )
    return node_count > 0


async def archive_bot_in_db(
    db: Database,
    bot_id: str,
    *,
    expected_revision: int | None,
) -> tuple[DeleteBotResult, int]:
    """执行软归档并停用关联 Workflow，返回删除结果与最新 revision。"""
    now = db.now()
    async with db.uow() as uow:
        existing = await uow.session.get(BotRow, bot_id)
        if existing is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        target_rev = existing.revision if expected_revision is None else expected_revision
        archived_ts = existing.archived_at or now
        row = await update_bot_with_revision_in_tx(
            uow.session,
            bot_id=bot_id,
            expected_revision=target_rev,
            values={"archived_at": archived_ts, "enabled": 0, "paused": 1, "updated_at": now},
        )
        await uow.session.execute(
            update(WorkflowRow)
            .where(WorkflowRow.bot_id == bot_id, WorkflowRow.enabled == 1)
            .values(enabled=0, updated_at=now)
        )
        uow.track(
            "bot",
            "state_changed",
            bot_id,
            scope={"bot_id": bot_id},
            revision=row.revision,
            patch={"archived_at": archived_ts, "enabled": False, "paused": True},
        )

    result = DeleteBotResult(
        bot_id=bot_id,
        mode="archive",
        hard_deleted=False,
        bot_archived=True,
        orphan_archived=False,
        archived_at=archived_ts,
    )
    return result, row.revision


async def hard_delete_with_reassign_in_db(
    db: Database,
    bot_id: str,
    *,
    target_bot_id: str,
    expected_revision: int | None,
) -> DeleteBotResult:
    """将所有资产、会话、Run 与收件箱原子移交至目标 Bot 后物理删除原 Bot。"""
    now = db.now()
    async with db.uow() as uow:
        await check_hard_delete_preconditions_in_tx(uow.session, bot_id, expected_revision=expected_revision)
        target = await uow.session.get(BotRow, target_bot_id)
        if target is None:
            raise ResourceNotFoundError(entity="bot", entity_id=target_bot_id)
        if target.archived_at is not None:
            raise BotArchivedError(
                f"Reassignment target bot '{target_bot_id}' is archived.",
                details={"reassign_to_bot_id": target_bot_id},
            )

        reassigned_projects = rowcount_of(
            await uow.session.execute(
                update(ProjectRow)
                .where(ProjectRow.default_bot_id == bot_id)
                .values(default_bot_id=target_bot_id, revision=ProjectRow.revision + 1, updated_at=now)
            )
        )
        reassigned_connectors = rowcount_of(
            await uow.session.execute(
                update(ConnectorRow)
                .where(ConnectorRow.default_bot_id == bot_id)
                .values(default_bot_id=target_bot_id, revision=ConnectorRow.revision + 1, updated_at=now)
            )
        )
        reassigned_worktrees = rowcount_of(
            await uow.session.execute(
                update(WorktreeRow)
                .where(WorktreeRow.owner_bot_id == bot_id)
                .values(owner_bot_id=target_bot_id, revision=WorktreeRow.revision + 1, updated_at=now)
            )
        )
        reassigned_workflows = rowcount_of(
            await uow.session.execute(
                update(WorkflowRow)
                .where(WorkflowRow.bot_id == bot_id)
                .values(bot_id=target_bot_id, revision=WorkflowRow.revision + 1, updated_at=now)
            )
        )
        # 原 Bot 的 Home Chat 归档后再移交，避免触发 target_bot 的 uq_sessions_bot_home 唯一约束冲突
        archived_homes = rowcount_of(
            await uow.session.execute(
                update(SessionRow)
                .where(SessionRow.bot_id == bot_id, SessionRow.session_kind == "home")
                .values(
                    bot_id=target_bot_id,
                    archived_at=func.coalesce(SessionRow.archived_at, now),
                    revision=SessionRow.revision + 1,
                    updated_at=now,
                )
            )
        )
        reassigned_other_sessions = rowcount_of(
            await uow.session.execute(
                update(SessionRow)
                .where(SessionRow.bot_id == bot_id, SessionRow.session_kind != "home")
                .values(bot_id=target_bot_id, revision=SessionRow.revision + 1, updated_at=now)
            )
        )
        reassigned_runs = rowcount_of(
            await uow.session.execute(update(RunRow).where(RunRow.bot_id == bot_id).values(bot_id=target_bot_id))
        )
        await uow.session.execute(
            update(InboxItemRow).where(InboxItemRow.bot_id == bot_id).values(bot_id=target_bot_id)
        )
        await uow.session.execute(delete(BotRow).where(BotRow.id == bot_id))
        uow.track(
            "bot",
            "deleted",
            bot_id,
            scope={"bot_id": bot_id},
            patch={"mode": "hard", "reassign_to_bot_id": target_bot_id},
        )

    return DeleteBotResult(
        bot_id=bot_id,
        mode="hard",
        hard_deleted=True,
        bot_archived=False,
        orphan_archived=False,
        reassign_to_bot_id=target_bot_id,
        reassigned_project_count=reassigned_projects,
        reassigned_connector_count=reassigned_connectors,
        reassigned_worktree_count=reassigned_worktrees,
        reassigned_session_count=archived_homes + reassigned_other_sessions,
        reassigned_run_count=reassigned_runs,
        reassigned_workflow_count=reassigned_workflows,
        archived_session_count=archived_homes,
    )


async def hard_delete_orphan_archive_in_db(
    db: Database,
    bot_id: str,
    *,
    expected_revision: int | None,
) -> tuple[DeleteBotResult, list[str]]:
    """无接管 Bot 时解除外部引用；无历史审计则物理删除并返回待清会话 ID，有历史则孤儿墓碑归档。"""
    now = db.now()
    async with db.uow() as uow:
        existing = await check_hard_delete_preconditions_in_tx(uow.session, bot_id, expected_revision=expected_revision)
        await uow.session.execute(
            update(ProjectRow)
            .where(ProjectRow.default_bot_id == bot_id)
            .values(default_bot_id=None, revision=ProjectRow.revision + 1, updated_at=now)
        )
        await uow.session.execute(
            update(ConnectorRow)
            .where(ConnectorRow.default_bot_id == bot_id)
            .values(default_bot_id=None, revision=ConnectorRow.revision + 1, updated_at=now)
        )
        await uow.session.execute(
            update(WorktreeRow)
            .where(WorktreeRow.owner_bot_id == bot_id)
            .values(owner_bot_id=None, revision=WorktreeRow.revision + 1, updated_at=now)
        )
        await uow.session.execute(delete(BotProjectRow).where(BotProjectRow.bot_id == bot_id))
        await uow.session.execute(delete(WorkflowRow).where(WorkflowRow.bot_id == bot_id))
        await uow.session.execute(delete(ConnectorBotAclRow).where(ConnectorBotAclRow.bot_id == bot_id))
        await uow.session.execute(delete(ConnectorRouteRow).where(ConnectorRouteRow.bot_id == bot_id))

        if not await bot_has_historical_audit_in_tx(uow.session, bot_id):
            deleted_session_ids = list(
                (await uow.session.execute(select(SessionRow.id).where(SessionRow.bot_id == bot_id))).scalars().all()
            )
            await uow.session.execute(delete(SessionRow).where(SessionRow.bot_id == bot_id))
            await uow.session.execute(delete(BotRow).where(BotRow.id == bot_id))
            uow.track("bot", "deleted", bot_id, scope={"bot_id": bot_id}, patch={"mode": "hard"})
            return (
                DeleteBotResult(
                    bot_id=bot_id,
                    mode="hard",
                    hard_deleted=True,
                    bot_archived=False,
                    orphan_archived=False,
                ),
                deleted_session_ids,
            )

        archived_sessions = rowcount_of(
            await uow.session.execute(
                update(SessionRow)
                .where(SessionRow.bot_id == bot_id, SessionRow.archived_at.is_(None))
                .values(archived_at=now, revision=SessionRow.revision + 1, updated_at=now)
            )
        )
        archived_ts = existing.archived_at or now
        existing.name, existing.name_key = tombstone_name(bot_id)
        existing.archived_at = archived_ts
        existing.enabled = 0
        existing.paused = 1
        existing.revision += 1
        existing.updated_at = now
        await uow.session.flush()
        uow.track(
            "bot",
            "state_changed",
            bot_id,
            scope={"bot_id": bot_id},
            revision=existing.revision,
            patch={"orphan_archived": True, "archived_at": archived_ts},
        )
        return (
            DeleteBotResult(
                bot_id=bot_id,
                mode="hard",
                hard_deleted=False,
                bot_archived=True,
                orphan_archived=True,
                archived_at=archived_ts,
                archived_session_count=archived_sessions,
            ),
            [],
        )


async def execute_hard_delete_in_db(
    db: Database,
    bot_id: str,
    *,
    reassign_to_bot_id: str | None,
    allow_orphan_archive: bool,
    expected_revision: int | None,
) -> tuple[DeleteBotResult, list[str]]:
    """校验硬删策略并执行移交硬删或孤儿归档事务，返回删除结果与待清会话 ID 列表。"""
    if reassign_to_bot_id is None and not allow_orphan_archive:
        raise BotDeletePolicyError(
            "Hard delete rejected: specify reassign_to_bot_id or allow_orphan_archive=true.",
            details={"bot_id": bot_id, "mode": "hard"},
        )
    if reassign_to_bot_id is not None and reassign_to_bot_id == bot_id:
        raise BotDeletePolicyError(
            "reassign_to_bot_id must be a different bot.",
            details={"bot_id": bot_id, "reassign_to_bot_id": reassign_to_bot_id},
        )
    if reassign_to_bot_id is not None:
        result = await hard_delete_with_reassign_in_db(
            db,
            bot_id,
            target_bot_id=reassign_to_bot_id,
            expected_revision=expected_revision,
        )
        return result, []
    return await hard_delete_orphan_archive_in_db(db, bot_id, expected_revision=expected_revision)


__all__ = [
    "archive_bot_in_db",
    "bot_has_historical_audit_in_tx",
    "check_hard_delete_preconditions_in_tx",
    "execute_hard_delete_in_db",
    "hard_delete_orphan_archive_in_db",
    "hard_delete_with_reassign_in_db",
    "tombstone_name",
]
