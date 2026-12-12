# pyright: strict
"""`BotFolderService`：左侧栏单层 Bot 文件夹 CRUD、排序、安全解散与批量标已读服务。"""

from __future__ import annotations

from sqlalchemy import delete, select
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.database import Database
from ello.core.errors import InvalidRequestError, ResourceNotFoundError, RevisionConflictError
from ello.core.logging import log
from ello.models import BotFolderRow, BotRow, SessionRow
from ello.models.enums import ID_PREFIX_BOT_FOLDER, generate_id

from .models import (
    BotFolderListResponse,
    BotFolderView,
    CreateBotFolderInput,
    MarkBotFolderReadResponse,
    ReorderBotFoldersInput,
    UpdateBotFolderInput,
)


def _row_to_view(row: BotFolderRow) -> BotFolderView:
    return BotFolderView(
        id=row.id,
        name=row.name,
        position=row.position,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
    )


async def _load_ordered_folders(session: AsyncSession) -> list[BotFolderRow]:
    stmt = select(BotFolderRow).order_by(
        BotFolderRow.position.asc(),
        BotFolderRow.created_at.asc(),
        BotFolderRow.id.asc(),
    )
    return list((await session.execute(stmt)).scalars().all())


def _renumber_positions(
    ordered_rows: list[BotFolderRow],
    *,
    now: str,
    skip_revision_id: str | None = None,
) -> list[BotFolderRow]:
    """将有序文件夹列表的 `position` 紧凑重排为 `0..N-1`，返回发生位序变更的行。"""
    changed: list[BotFolderRow] = []
    for idx, row in enumerate(ordered_rows):
        if row.position != idx:
            row.position = idx
            row.updated_at = now
            if row.id != skip_revision_id:
                row.revision += 1
            changed.append(row)
    return changed


def _validate_update_input(payload: UpdateBotFolderInput, fields_set: set[str]) -> None:
    if "name" in fields_set and payload.name is None:
        raise InvalidRequestError("Field 'name' cannot be null.", details={"field": "name"})
    if "position" in fields_set and payload.position is None:
        raise InvalidRequestError("Field 'position' cannot be null.", details={"field": "position"})


async def _reposition_folder(
    session: AsyncSession,
    folder: BotFolderRow,
    target_position: int,
    *,
    now: str,
) -> list[BotFolderRow]:
    ordered = await _load_ordered_folders(session)
    others = [row for row in ordered if row.id != folder.id]
    target_idx = min(target_position, len(others))
    reordered = [*others[:target_idx], folder, *others[target_idx:]]
    return _renumber_positions(reordered, now=now, skip_revision_id=folder.id)


class BotFolderService:
    """封装 `bot_folders` 的轻量管理操作：增删改、重排、原子归类与安全解散。"""

    def __init__(self, db: Database) -> None:
        self._db = db

    async def list_folders(self) -> BotFolderListResponse:
        """按 `(position ASC, created_at ASC, id ASC)` 返回全部 Bot 文件夹。"""
        async with self._db.read_session() as session:
            rows = await _load_ordered_folders(session)
        return BotFolderListResponse(items=tuple(_row_to_view(row) for row in rows))

    async def create_folder(self, payload: CreateBotFolderInput) -> BotFolderView:
        """创建文件夹；可选指定位序，并原子将 `bot_ids` 归入该文件夹。"""
        folder_id = generate_id(ID_PREFIX_BOT_FOLDER)
        now = self._db.now()
        unique_bot_ids = tuple(dict.fromkeys(payload.bot_ids))

        async with self._db.uow() as uow:
            existing = await _load_ordered_folders(uow.session)
            insert_at = len(existing) if payload.position is None else min(payload.position, len(existing))

            # 校验所有待归入 Bot 存在且未归档，保持原子性
            bots_to_assign: list[BotRow] = []
            if unique_bot_ids:
                bot_rows = list(
                    (
                        await uow.session.execute(
                            select(BotRow).where(
                                BotRow.id.in_(unique_bot_ids),
                                BotRow.archived_at.is_(None),
                            )
                        )
                    )
                    .scalars()
                    .all()
                )
                by_id = {b.id: b for b in bot_rows}
                for bid in unique_bot_ids:
                    bot_row = by_id.get(bid)
                    if bot_row is None:
                        raise ResourceNotFoundError(entity="bot", entity_id=bid)
                    bots_to_assign.append(bot_row)

            folder = BotFolderRow(
                id=folder_id,
                name=payload.name,
                position=insert_at,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(folder)
            await uow.session.flush()

            # 插入到目标下标后紧凑重编号，避免位序冲突或漂移
            reordered = [*existing[:insert_at], folder, *existing[insert_at:]]
            shifted = _renumber_positions(reordered, now=now, skip_revision_id=folder_id)
            await uow.session.flush()

            uow.track(
                "bot_folder",
                "created",
                folder.id,
                scope={"folder_id": folder.id},
                revision=folder.revision,
                patch={"name": folder.name, "position": folder.position},
            )
            for row in shifted:
                if row.id != folder_id:
                    uow.track(
                        "bot_folder",
                        "updated",
                        row.id,
                        scope={"folder_id": row.id},
                        revision=row.revision,
                        patch={"position": row.position},
                    )

            for idx, bot_row in enumerate(bots_to_assign):
                bot_row.folder_id = folder.id
                bot_row.folder_position = idx
                bot_row.revision += 1
                bot_row.updated_at = now
                uow.track(
                    "bot",
                    "updated",
                    bot_row.id,
                    scope={"bot_id": bot_row.id},
                    revision=bot_row.revision,
                    patch={"folder_id": folder.id, "folder_position": idx},
                )

            await uow.session.flush()
            view = _row_to_view(folder)

        log.info(
            "创建 Bot 文件夹成功",
            event_name="bot_folder_created",
            folder_id=view.id,
            folder_name=view.name,
            position=view.position,
            assigned_bot_count=len(unique_bot_ids),
        )
        return view

    async def update_folder(self, folder_id: str, payload: UpdateBotFolderInput) -> BotFolderView:
        """重命名或移动文件夹顺序（支持可选 `expected_revision` 乐观锁）。"""
        fields_set = payload.model_fields_set
        _validate_update_input(payload, fields_set)

        now = self._db.now()
        async with self._db.uow() as uow:
            folder = await uow.session.get(BotFolderRow, folder_id)
            if folder is None:
                raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id)
            if payload.expected_revision is not None and folder.revision != payload.expected_revision:
                raise RevisionConflictError(
                    entity="bot_folder",
                    entity_id=folder_id,
                    expected_revision=payload.expected_revision,
                    current_revision=folder.revision,
                )

            patch: dict[str, str | int] = {}
            if "name" in fields_set and payload.name is not None and payload.name != folder.name:
                folder.name = payload.name
                patch["name"] = payload.name

            shifted: list[BotFolderRow] = []
            if "position" in fields_set and payload.position is not None:
                shifted = await _reposition_folder(uow.session, folder, payload.position, now=now)
                if any(r.id == folder_id for r in shifted):
                    patch["position"] = folder.position

            if patch:
                folder.revision += 1
                folder.updated_at = now
                await uow.session.flush()
                uow.track(
                    "bot_folder",
                    "updated",
                    folder.id,
                    scope={"folder_id": folder.id},
                    revision=folder.revision,
                    patch=patch,
                )
            for row in shifted:
                if row.id != folder_id:
                    uow.track(
                        "bot_folder",
                        "updated",
                        row.id,
                        scope={"folder_id": row.id},
                        revision=row.revision,
                        patch={"position": row.position},
                    )
            await uow.session.flush()
            return _row_to_view(folder)

    async def reorder_folders(self, payload: ReorderBotFoldersInput) -> BotFolderListResponse:
        """按 `ordered_ids` 批量重写全部文件夹位序（未列入的文件夹保持原有相对顺序接在末尾）。"""
        seen: set[str] = set()
        for fid in payload.ordered_ids:
            if fid in seen:
                raise InvalidRequestError(f"Duplicate folder id '{fid}' in ordered_ids.", details={"folder_id": fid})
            seen.add(fid)

        now = self._db.now()
        async with self._db.uow() as uow:
            existing = await _load_ordered_folders(uow.session)
            by_id = {row.id: row for row in existing}
            for fid in payload.ordered_ids:
                if fid not in by_id:
                    raise ResourceNotFoundError(entity="bot_folder", entity_id=fid)

            reordered: list[BotFolderRow] = [by_id[fid] for fid in payload.ordered_ids]
            reordered.extend(row for row in existing if row.id not in seen)
            changed = _renumber_positions(reordered, now=now)
            await uow.session.flush()
            for row in changed:
                uow.track(
                    "bot_folder",
                    "updated",
                    row.id,
                    scope={"folder_id": row.id},
                    revision=row.revision,
                    patch={"position": row.position},
                )
            return BotFolderListResponse(items=tuple(_row_to_view(row) for row in reordered))

    async def delete_folder(self, folder_id: str) -> None:
        """安全解散文件夹：删除文件夹行（外键 `ON DELETE SET NULL` 释放成员 Bot），绝不删除任何 Bot。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            folder = await uow.session.get(BotFolderRow, folder_id)
            if folder is None:
                raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id)

            affected_bots = list(
                (await uow.session.execute(select(BotRow).where(BotRow.folder_id == folder_id))).scalars().all()
            )
            affected_bot_ids = [b.id for b in affected_bots]

            # 直接删除文件夹行，由外键 ON DELETE SET NULL 兜底清零 bots.folder_id
            await uow.session.execute(delete(BotFolderRow).where(BotFolderRow.id == folder_id))
            await uow.session.flush()

            # 同步重置曾属该文件夹 Bot 的 folder_position 并广播增量变更
            if affected_bot_ids:
                refreshed_bots = list(
                    (await uow.session.execute(select(BotRow).where(BotRow.id.in_(affected_bot_ids)))).scalars().all()
                )
                for bot_row in refreshed_bots:
                    bot_row.folder_id = None
                    bot_row.folder_position = 0
                    bot_row.revision += 1
                    bot_row.updated_at = now
                    uow.track(
                        "bot",
                        "updated",
                        bot_row.id,
                        scope={"bot_id": bot_row.id},
                        revision=bot_row.revision,
                        patch={"folder_id": None, "folder_position": 0},
                    )

            remaining = await _load_ordered_folders(uow.session)
            shifted = _renumber_positions(remaining, now=now)
            await uow.session.flush()
            for row in shifted:
                uow.track(
                    "bot_folder",
                    "updated",
                    row.id,
                    scope={"folder_id": row.id},
                    revision=row.revision,
                    patch={"position": row.position},
                )
            uow.track("bot_folder", "deleted", folder_id, scope={"folder_id": folder_id})

        log.info(
            "解散 Bot 文件夹成功",
            event_name="bot_folder_deleted",
            folder_id=folder_id,
            released_bot_count=len(affected_bot_ids),
        )

    async def mark_all_read(self, folder_id: str) -> MarkBotFolderReadResponse:
        """将该文件夹内所有未归档 Bot 的未读会话批量标为已读。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            folder = await uow.session.get(BotFolderRow, folder_id)
            if folder is None:
                raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id)

            bot_ids = list(
                (
                    await uow.session.execute(
                        select(BotRow.id).where(
                            BotRow.folder_id == folder_id,
                            BotRow.archived_at.is_(None),
                        )
                    )
                )
                .scalars()
                .all()
            )
            if not bot_ids:
                return MarkBotFolderReadResponse(folder_id=folder_id, marked_session_count=0)

            unread_sessions = list(
                (
                    await uow.session.execute(
                        select(SessionRow).where(
                            SessionRow.bot_id.in_(bot_ids),
                            SessionRow.archived_at.is_(None),
                            SessionRow.ephemeral == 0,
                            SessionRow.latest_seq > SessionRow.last_read_seq,
                        )
                    )
                )
                .scalars()
                .all()
            )
            for sess in unread_sessions:
                sess.last_read_seq = sess.latest_seq
                sess.revision += 1
                sess.updated_at = now
                uow.track(
                    "session",
                    "updated",
                    sess.id,
                    scope={"bot_id": sess.bot_id, "session_id": sess.id},
                    revision=sess.revision,
                    patch={"last_read_seq": sess.last_read_seq, "unread_count": 0},
                )
            if unread_sessions:
                uow.track(
                    "bot_folder",
                    "updated",
                    folder_id,
                    scope={"folder_id": folder_id},
                    revision=folder.revision,
                    patch={"marked_session_count": len(unread_sessions)},
                )
            await uow.session.flush()
            return MarkBotFolderReadResponse(folder_id=folder_id, marked_session_count=len(unread_sessions))


__all__ = ["BotFolderService"]
