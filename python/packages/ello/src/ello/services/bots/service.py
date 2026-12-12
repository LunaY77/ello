# pyright: strict
"""`BotRegistry`：一等多 Bot 控制面服务门面（不可变 ULID id、唯一 name、乐观锁、安全删除与 SSE 广播）。"""

from __future__ import annotations

import asyncio
import shutil
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, cast

from pydantic import JsonValue
from sqlalchemy.exc import IntegrityError, SQLAlchemyError

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.models import BotFolderRow, BotRow
from ello.models.enums import ID_PREFIX_BOT, ID_PREFIX_SESSION, ProjectAccessRole, generate_id
from ello.services.memory import MemoryCoordinator, MemoryLayout, default_soul_content
from ello.services.realtime import RealtimeHub
from ello_agent.session import DagJsonlSessionStore

if TYPE_CHECKING:
    from ello.services.runs.journal import SessionJournal

from .access import (
    build_update_values,
    decode_cursor,
    encode_cursor,
    is_name_key_unique_violation,
    load_hydration_maps,
    reconcile_bot_projects_in_tx,
    row_to_view,
    validate_non_null_updates,
)
from .deletion import archive_bot_in_db, execute_hard_delete_in_db
from .errors import BotArchivedError, BotNameConflictError
from .models import (
    BotDeleteMode,
    BotDetailView,
    BotPage,
    BotProjectGrant,
    BotView,
    CreateBotInput,
    DeleteBotResult,
    UpdateBotInput,
)
from .naming import validate_bot_name
from .repository import (
    BotProjectRepository,
    BotRepository,
    is_foreign_key_violation,
    update_bot_with_revision_in_tx,
)


class BotRegistry:
    """多 Bot 一等注册表与生命周期协调服务，严禁任何单 Agent 硬编码。"""

    def __init__(
        self,
        db: Database,
        home: Path,
        *,
        realtime: RealtimeHub | None = None,
        memory_coordinator: MemoryCoordinator | None = None,
        session_journal: SessionJournal | None = None,
    ) -> None:
        self._db = db
        self._home = home
        self._layout = MemoryLayout(home)
        self._bots = BotRepository(db)
        self._bot_projects = BotProjectRepository(db)
        self._realtime = realtime
        self._memory = memory_coordinator or MemoryCoordinator(db, home, realtime=realtime)
        if session_journal is None:
            from ello.services.runs.journal import SessionJournal

            session_journal = SessionJournal(db, DagJsonlSessionStore(home / "sessions"))
        self._session_journal = session_journal

    def _emit_global(
        self,
        entity: str,
        entity_id: str,
        op: str,
        *,
        revision: int | None = None,
        scope: Mapping[str, str] | None = None,
        payload: Mapping[str, JsonValue] | None = None,
        event: str = "entity.changed",
    ) -> None:
        """向全局实时总线广播实体变更事件。"""
        if self._realtime is None or self._realtime.is_closed:
            return
        if op not in ("created", "updated", "deleted"):
            return
        self._realtime.publish_global(
            entity,
            entity_id,
            op,
            revision=revision,
            payload=payload,
            event=event,
            scope=scope,
        )

    async def _hydrate_bots(self, rows: Sequence[BotRow]) -> list[BotView]:
        """批量水合 Bot 行列表的授权项目与运行态摘要。"""
        if not rows:
            return []
        maps = await load_hydration_maps(self._db, [row.id for row in rows])
        return [row_to_view(row, maps) for row in rows]

    # ==================== CRUD & Query ====================

    async def _ensure_folder_exists(self, folder_id: str | None) -> None:
        if folder_id is None:
            return
        async with self._db.read_session() as session:
            if await session.get(BotFolderRow, folder_id) is None:
                raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id)

    async def _validate_update_targets(
        self,
        bot_id: str,
        payload: UpdateBotInput,
        fields_set: set[str],
        *,
        project_ids_update: tuple[str, ...] | None,
        new_name: str | None,
    ) -> None:
        if project_ids_update is not None:
            await self._bot_projects.ensure_projects_exist(project_ids_update)
        if "folder_id" in fields_set:
            await self._ensure_folder_exists(payload.folder_id)
        if new_name is not None:
            existing_owner = await self._bots.get_by_name(new_name)
            if existing_owner is not None and existing_owner.id != bot_id:
                raise BotNameConflictError(name=new_name)

    async def create(self, payload: CreateBotInput) -> BotView:
        """创建新 Bot：生成不可变 ULID `bot_...`、初始化磁盘目录与默认 `SOUL.md`、自动创建唯一 `Home Chat`。"""
        name = validate_bot_name(payload.name)
        if await self._bots.get_by_name(name) is not None:
            raise BotNameConflictError(name=name)

        unique_project_ids = tuple(dict.fromkeys(payload.project_ids))
        await self._bot_projects.ensure_projects_exist(unique_project_ids)
        await self._ensure_folder_exists(payload.folder_id)

        bot_id = generate_id(ID_PREFIX_BOT)
        initial_soul = (
            payload.initial_soul if payload.initial_soul is not None else default_soul_content(name, payload.role)
        )
        paths, soul_etag = await self._layout.ensure_bot_layout(bot_id, initial_soul=initial_soul)

        now = self._db.now()
        home_session_id = generate_id(ID_PREFIX_SESSION)
        try:
            row = await self._bots.insert_with_home_session(
                bot_id=bot_id,
                home_session_id=home_session_id,
                name=name,
                payload=payload,
                soul_etag=soul_etag,
                project_ids=unique_project_ids,
                now=now,
            )
        except BotNameConflictError:
            await asyncio.to_thread(shutil.rmtree, paths.root, True)
            raise
        except IntegrityError as exc:
            await asyncio.to_thread(shutil.rmtree, paths.root, True)
            if is_name_key_unique_violation(exc):
                raise BotNameConflictError(name=name) from exc
            if payload.folder_id is not None and is_foreign_key_violation(exc):
                raise ResourceNotFoundError(entity="bot_folder", entity_id=payload.folder_id) from exc
            raise
        except BaseException:
            await asyncio.to_thread(shutil.rmtree, paths.root, True)
            raise

        try:
            await self._session_journal.init_session(
                home_session_id,
                cwd=str(paths.workspace_dir),
                agent=name,
                model=payload.default_model or "default",
            )
        except BaseException:
            await self._rollback_created_bot(
                bot_id=bot_id,
                home_session_id=home_session_id,
                bot_root=paths.root,
            )
            raise

        await self._memory.hot_reloader.prime(bot_id)
        self._emit_global(
            "bot",
            bot_id,
            "created",
            revision=row.revision,
            scope={"bot_id": bot_id},
            payload={"name": name},
        )
        self._emit_global(
            "session",
            home_session_id,
            "created",
            revision=1,
            scope={"bot_id": bot_id, "session_id": home_session_id},
            payload={"session_kind": "home", "title": name},
        )
        log.info(
            "创建 Bot 成功",
            event_name="bot_created",
            bot_id=bot_id,
            bot_name=name,
            home_session_id=home_session_id,
        )
        return (await self._hydrate_bots([row]))[0]

    async def get(self, bot_id: str) -> BotView:
        """按不可变 `bot_id` 查询 Bot 视图（含只读 `runtime_summary`）。"""
        row = await self._bots.get(bot_id)
        if row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return (await self._hydrate_bots([row]))[0]

    async def get_by_name(self, name: str) -> BotView:
        """按全 Unicode 大小写不敏感唯一 `name` 查询 Bot 视图。"""
        normalized = validate_bot_name(name)
        row = await self._bots.get_by_name(normalized)
        if row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=normalized)
        return (await self._hydrate_bots([row]))[0]

    async def get_detail(self, bot_id: str) -> BotDetailView:
        """查询 Bot 完整详情（含只读 `runtime_summary` 与轻量 `memory_stats`，不含记忆全文）。"""
        view = await self.get(bot_id)
        stats = await self._memory.get_bot_memory_stats(bot_id)
        return BotDetailView(**view.model_dump(), memory_stats=stats)

    async def list(
        self,
        *,
        include_archived: bool = False,
        include_paused: bool = True,
        cursor: str | None = None,
        limit: int = 50,
    ) -> BotPage:
        """游标分页列举 Bot（批量水合 `runtime_summary` 与授权项目，零 N+1 查询）。"""
        clamped_limit = max(1, min(limit, 200))
        decoded = decode_cursor(cursor)
        rows = await self._bots.list_page(
            include_archived=include_archived,
            include_paused=include_paused,
            cursor=decoded,
            limit=clamped_limit,
        )
        has_more = len(rows) > clamped_limit
        page_rows = rows[:clamped_limit]
        items = tuple(await self._hydrate_bots(page_rows))
        next_cursor = encode_cursor(page_rows[-1].created_at, page_rows[-1].id) if has_more and page_rows else None
        return BotPage(items=items, next_cursor=next_cursor, has_more=has_more)

    async def update(self, bot_id: str, payload: UpdateBotInput) -> BotView:
        """按乐观锁 `expected_revision` 更新 Bot 配置（含 `name` 重命名与项目授权同步，绝不修改 `id`）。"""
        fields_set = payload.model_fields_set
        validate_non_null_updates(payload, fields_set)

        values, patch, new_name = build_update_values(payload, fields_set)
        project_ids_update = (
            tuple(dict.fromkeys(payload.project_ids))
            if "project_ids" in fields_set and payload.project_ids is not None
            else None
        )
        await self._validate_update_targets(
            bot_id,
            payload,
            fields_set,
            project_ids_update=project_ids_update,
            new_name=new_name,
        )

        now = self._db.now()
        values["updated_at"] = now
        folder_id_to_check = payload.folder_id if "folder_id" in fields_set else None
        try:
            async with self._db.uow() as uow:
                existing = await uow.session.get(BotRow, bot_id)
                if existing is None:
                    raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
                if existing.archived_at is not None:
                    raise BotArchivedError(
                        f"Archived bot '{bot_id}' cannot be updated.",
                        details={"bot_id": bot_id},
                    )
                if folder_id_to_check is not None and await uow.session.get(BotFolderRow, folder_id_to_check) is None:
                    raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id_to_check)
                row = await update_bot_with_revision_in_tx(
                    uow.session,
                    bot_id=bot_id,
                    expected_revision=payload.expected_revision,
                    values=values,
                )
                if project_ids_update is not None:
                    await reconcile_bot_projects_in_tx(uow.session, bot_id, project_ids_update, now)
                    patch["project_ids"] = list(project_ids_update)
                uow.track("bot", "updated", bot_id, scope={"bot_id": bot_id}, revision=row.revision, patch=patch)
        except IntegrityError as exc:
            if is_name_key_unique_violation(exc):
                raise BotNameConflictError(name=new_name or "") from exc
            if folder_id_to_check is not None and is_foreign_key_violation(exc):
                raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id_to_check) from exc
            raise

        self._emit_global(
            "bot",
            bot_id,
            "updated",
            revision=row.revision,
            scope={"bot_id": bot_id},
            payload=patch,
        )
        return (await self._hydrate_bots([row]))[0]

    # ==================== Lifecycle Controls ====================

    async def pause(self, bot_id: str, *, expected_revision: int | None = None) -> BotView:
        """暂停 Bot 自动巡检与自动接活（保留手动对话能力）。"""
        return await self._set_toggle_flag(bot_id, field="paused", value=True, expected_revision=expected_revision)

    async def resume(self, bot_id: str, *, expected_revision: int | None = None) -> BotView:
        """恢复已暂停 Bot 的巡检与自动接活。"""
        return await self._set_toggle_flag(bot_id, field="paused", value=False, expected_revision=expected_revision)

    async def mute(self, bot_id: str, *, expected_revision: int | None = None) -> BotView:
        """静音 Bot 系统通知（保留未读提示计数）。"""
        return await self._set_toggle_flag(bot_id, field="muted", value=True, expected_revision=expected_revision)

    async def unmute(self, bot_id: str, *, expected_revision: int | None = None) -> BotView:
        """取消 Bot 系统通知静音。"""
        return await self._set_toggle_flag(bot_id, field="muted", value=False, expected_revision=expected_revision)

    async def _set_toggle_flag(
        self,
        bot_id: str,
        *,
        field: str,
        value: bool,
        expected_revision: int | None,
    ) -> BotView:
        """原子切换 Bot 的 `paused` / `muted` 开关并广播增量变更。"""
        now = self._db.now()
        async with self._db.uow() as uow:
            existing = await uow.session.get(BotRow, bot_id)
            if existing is None:
                raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
            if existing.archived_at is not None:
                raise BotArchivedError(
                    f"Archived bot '{bot_id}' cannot change '{field}'.",
                    details={"bot_id": bot_id, "field": field},
                )
            target_rev = existing.revision if expected_revision is None else expected_revision
            row = await update_bot_with_revision_in_tx(
                uow.session, bot_id=bot_id, expected_revision=target_rev, values={field: int(value), "updated_at": now}
            )
            uow.track(
                "bot", "state_changed", bot_id, scope={"bot_id": bot_id}, revision=row.revision, patch={field: value}
            )

        self._emit_global(
            "bot", bot_id, "updated", revision=row.revision, scope={"bot_id": bot_id}, payload={field: value}
        )
        return (await self._hydrate_bots([row]))[0]

    # ==================== Project Authorization ====================

    async def grant_project(
        self,
        bot_id: str,
        project_id: str,
        *,
        access_role: ProjectAccessRole = "member",
    ) -> BotProjectGrant:
        """授予 Bot 访问目标 Project 的权限（幂等更新 `access_role`）。"""
        if await self._bots.get(bot_id) is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        if not await self._bot_projects.project_exists(project_id):
            raise ResourceNotFoundError(entity="project", entity_id=project_id)
        row = await self._bot_projects.grant(bot_id, project_id, access_role=access_role)
        self._emit_global(
            "bot",
            bot_id,
            "updated",
            scope={"bot_id": bot_id, "project_id": project_id},
            payload={"project_access": {"project_id": project_id, "access_role": access_role, "granted": True}},
        )
        return BotProjectGrant(
            bot_id=row.bot_id,
            project_id=row.project_id,
            access_role=cast(ProjectAccessRole, row.access_role),
            created_at=row.created_at,
        )

    async def revoke_project(self, bot_id: str, project_id: str) -> bool:
        """撤销 Bot 对指定 Project 的访问权限。"""
        if await self._bots.get(bot_id) is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        removed = await self._bot_projects.revoke(bot_id, project_id)
        if removed:
            self._emit_global(
                "bot",
                bot_id,
                "updated",
                scope={"bot_id": bot_id, "project_id": project_id},
                payload={"project_access": {"project_id": project_id, "granted": False}},
            )
        return removed

    async def list_projects(self, bot_id: str) -> tuple[BotProjectGrant, ...]:
        """列举指定 Bot 已获授权的全部 Project 记录。"""
        if await self._bots.get(bot_id) is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        rows = await self._bot_projects.list_projects_for_bot(bot_id)
        return tuple(
            BotProjectGrant(
                bot_id=r.bot_id,
                project_id=r.project_id,
                access_role=cast(ProjectAccessRole, r.access_role),
                created_at=r.created_at,
            )
            for r in rows
        )

    async def is_project_authorized(self, bot_id: str, project_id: str) -> bool:
        """判断指定 Bot 是否获权访问目标 Project。"""
        return await self._bot_projects.is_authorized(bot_id, project_id)

    # ==================== Deletion Policy ====================

    async def delete(
        self,
        bot_id: str,
        *,
        mode: BotDeleteMode = "archive",
        reassign_to_bot_id: str | None = None,
        allow_orphan_archive: bool = False,
        expected_revision: int | None = None,
    ) -> DeleteBotResult:
        """按安全删除策略删除 Bot：默认软归档 `archive`；硬删 `hard` 必须显式移交或确认孤儿归档。"""
        if mode == "archive":
            result, revision = await archive_bot_in_db(self._db, bot_id, expected_revision=expected_revision)
            self._emit_global(
                "bot",
                bot_id,
                "updated",
                revision=revision,
                scope={"bot_id": bot_id},
                payload={"archived_at": result.archived_at, "enabled": False, "paused": True, "mode": "archive"},
            )
            return result

        result, deleted_session_ids = await execute_hard_delete_in_db(
            self._db,
            bot_id,
            reassign_to_bot_id=reassign_to_bot_id,
            allow_orphan_archive=allow_orphan_archive,
            expected_revision=expected_revision,
        )
        if deleted_session_ids:
            await self._unlink_session_files(deleted_session_ids)
        await self._finalize_hard_delete_side_effects(bot_id, result, reassign_to_bot_id=reassign_to_bot_id)
        return result

    async def _finalize_hard_delete_side_effects(
        self,
        bot_id: str,
        result: DeleteBotResult,
        *,
        reassign_to_bot_id: str | None,
    ) -> None:
        """硬删提交后清理磁盘目录、释放记忆缓存并广播 SSE 事件。"""
        if result.hard_deleted:
            await asyncio.to_thread(shutil.rmtree, self._layout.bot_paths(bot_id).root, True)
            self._memory.forget_bot(bot_id)
            self._emit_global(
                "bot",
                bot_id,
                "deleted",
                scope={"bot_id": bot_id},
                payload={"mode": "hard", "hard_deleted": True, "reassign_to_bot_id": reassign_to_bot_id},
            )
            return
        self._emit_global(
            "bot",
            bot_id,
            "updated",
            scope={"bot_id": bot_id},
            payload={
                "mode": "hard",
                "hard_deleted": False,
                "orphan_archived": True,
                "archived_at": result.archived_at,
            },
        )

    async def _unlink_session_files(self, session_ids: Sequence[str]) -> None:
        """清理空会话磁盘 `.v4.jsonl` 文件，单文件失败仅记录告警不阻断删除主流程。"""
        for sid in session_ids:
            try:
                await asyncio.to_thread(self._session_journal.store.path(sid).unlink, True)
            except OSError:
                log.warning("清理空会话磁盘文件失败", event_name="bot_session_file_unlink_failed", session_id=sid)

    async def _rollback_created_bot(self, *, bot_id: str, home_session_id: str, bot_root: Path) -> None:
        """回滚新建 Bot 在 Home Session 初始化失败后的数据库记录与磁盘产物。"""
        try:
            await self._bots.rollback_created_rows(bot_id=bot_id, home_session_id=home_session_id)
        except SQLAlchemyError:
            log.exception("回滚新建 Bot 数据库记录失败", event_name="bot_create_rollback_db_failed", bot_id=bot_id)
        await self._unlink_session_files((home_session_id,))
        try:
            await asyncio.to_thread(shutil.rmtree, bot_root, True)
        except OSError:
            log.exception("回滚新建 Bot 磁盘目录失败", event_name="bot_create_rollback_fs_failed", bot_id=bot_id)


__all__ = ["BotRegistry"]
