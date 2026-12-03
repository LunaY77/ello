# pyright: strict
"""`BotRegistry`：一等多 Bot 控制面服务（不可变 ULID id、可变唯一 handle、乐观锁、D6 删除策略与 SSE 广播）。"""

from __future__ import annotations

import asyncio
import base64
import json
import shutil
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any, cast

from loguru import logger
from pydantic import JsonValue
from sqlalchemy import and_, delete, func, or_, select, update
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.errors import ResourceNotFoundError, RevisionConflictError, RunActiveError
from ello.db.v2_database import V2Database
from ello.db.v2_models import (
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
from ello.db.v2_schema import (
    ID_PREFIX_BOT,
    ID_PREFIX_SESSION,
    BotPermissionMode,
    ComputerTarget,
    ProjectAccessRole,
    WhoCanAskMode,
    generate_id,
)
from ello.realtime import RealtimeHub
from ello.repositories.v2 import BotProjectRepository, BotRepository, ProjectRepository
from ello.services.memory_v2 import MemoryCoordinator, MemoryLayout, default_soul_content
from ello.services.runs.journal import SessionJournal
from ello_agent.session import DagJsonlSessionStore

from .errors import (
    BotArchivedError,
    BotDeletePolicyError,
    BotHandleConflictError,
    BotServiceError,
    InvalidBotCursorError,
)
from .models import (
    BotDeleteMode,
    BotDetailView,
    BotMemoryTidyConfig,
    BotNotifyPrefs,
    BotPage,
    BotPatrolConfig,
    BotProjectGrant,
    BotRuntimeSummary,
    BotToolsConfig,
    BotView,
    CreateBotInput,
    DeleteBotResult,
    UpdateBotInput,
    validate_bot_handle,
)

_NON_NULLABLE_UPDATE_FIELDS: frozenset[str] = frozenset(
    {
        "handle",
        "display_name",
        "role",
        "icon",
        "color",
        "enabled",
        "paused",
        "muted",
        "default_harness_id",
        "default_effort",
        "default_fast",
        "default_permission_mode",
        "computer_target",
        "who_can_ask",
        "tools_config",
        "allowed_skills",
        "patrol_config",
        "mem_tidy_config",
        "notify_prefs",
        "project_ids",
    }
)


def _dumps_json(value: Any) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def _rowcount_of(result: Any) -> int:
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


async def _update_bot_with_revision(
    session: AsyncSession,
    *,
    bot_id: str,
    expected_revision: int,
    values: dict[str, Any],
) -> BotRow:
    stmt = (
        update(BotRow)
        .where(BotRow.id == bot_id, BotRow.revision == expected_revision)
        .values(**values, revision=expected_revision + 1)
    )
    result = await session.execute(stmt)
    if _rowcount_of(result) == 0:
        current_rev = (await session.execute(select(BotRow.revision).where(BotRow.id == bot_id))).scalar_one_or_none()
        if current_rev is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        raise RevisionConflictError(
            entity="bot",
            entity_id=bot_id,
            expected_revision=expected_revision,
            current_revision=int(current_rev),
        )
    row = await session.get(BotRow, bot_id, populate_existing=True)
    if row is None:
        raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
    return row


def _is_handle_unique_violation(exc: IntegrityError) -> bool:
    detail = str(getattr(exc, "orig", exc))
    return "bots.handle" in detail or "UNIQUE constraint failed: bots.handle" in detail


def _encode_cursor(created_at: str, bot_id: str) -> str:
    raw = f"{created_at}|{bot_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def _decode_cursor(cursor: str | None) -> tuple[str, str] | None:
    if not cursor:
        return None
    try:
        decoded = base64.b64decode(cursor, altchars=b"-_", validate=True).decode("utf-8")
    except ValueError as exc:
        raise InvalidBotCursorError("Invalid pagination cursor.") from exc
    parts = decoded.split("|")
    if len(parts) != 2 or not parts[0] or not parts[1]:
        raise InvalidBotCursorError("Invalid pagination cursor.")
    return parts[0], parts[1]


def _parse_json_dict(raw: str) -> dict[str, Any]:
    try:
        parsed: Any = json.loads(raw)
    except ValueError:
        return {}
    return cast(dict[str, Any], parsed) if isinstance(parsed, dict) else {}


def _parse_json_str_list(raw: str) -> tuple[str, ...]:
    try:
        parsed: Any = json.loads(raw)
    except ValueError:
        return ()
    if not isinstance(parsed, list):
        return ()
    items = cast(list[Any], parsed)
    return tuple(item for item in items if isinstance(item, str))


def _tombstone_handle(bot_id: str) -> str:
    suffix = bot_id[-12:].lower()
    candidate = f"deleted-{suffix}"
    return validate_bot_handle(candidate)


@dataclass(frozen=True, slots=True)
class _HydrationMaps:
    grants_by_bot: dict[str, list[BotProjectGrant]]
    home_by_bot: dict[str, str]
    active_runs_by_bot: dict[str, int]
    pending_inbox_by_bot: dict[str, int]
    unread_sessions_by_bot: dict[str, int]
    last_active_by_bot: dict[str, str]
    next_sched_by_bot: dict[str, str]


class BotRegistry:
    """多 Bot 一等注册表与生命周期协调服务，严禁任何单 Agent 硬编码。"""

    def __init__(
        self,
        db: V2Database,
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
        self._projects = ProjectRepository(db)
        self._realtime = realtime
        self._memory = memory_coordinator or MemoryCoordinator(db, home, realtime=realtime)
        self._session_journal = session_journal or SessionJournal(db, DagJsonlSessionStore(home / "sessions"))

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

    # ==================== CRUD & Query ====================

    async def create(self, payload: CreateBotInput) -> BotView:
        """创建新 Bot：生成不可变 ULID `bot_...`、初始化磁盘目录与默认 `SOUL.md`、自动创建唯一 `Home Chat`。"""
        handle = validate_bot_handle(payload.handle)
        if await self._bots.get_by_handle(handle) is not None:
            raise BotHandleConflictError(handle=handle)

        unique_project_ids = tuple(dict.fromkeys(payload.project_ids))
        await self._ensure_projects_exist(unique_project_ids)

        bot_id = generate_id(ID_PREFIX_BOT)
        initial_soul = (
            payload.initial_soul
            if payload.initial_soul is not None
            else default_soul_content(payload.display_name, handle, payload.role)
        )
        paths, soul_etag = await self._layout.ensure_bot_layout(bot_id, initial_soul=initial_soul)

        now = self._db.now()
        home_session_id = generate_id(ID_PREFIX_SESSION)
        try:
            row = await self._insert_bot_and_home_session(
                bot_id=bot_id,
                home_session_id=home_session_id,
                handle=handle,
                payload=payload,
                soul_etag=soul_etag,
                project_ids=unique_project_ids,
                now=now,
            )
        except IntegrityError as exc:
            await asyncio.to_thread(shutil.rmtree, paths.root, True)
            if _is_handle_unique_violation(exc):
                raise BotHandleConflictError(handle=handle) from exc
            raise
        except BaseException:
            await asyncio.to_thread(shutil.rmtree, paths.root, True)
            raise

        try:
            await self._session_journal.init_session(
                home_session_id,
                cwd=str(paths.workspace_dir),
                agent=handle,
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
            payload={"handle": handle, "display_name": payload.display_name},
        )
        self._emit_global(
            "session",
            home_session_id,
            "created",
            revision=1,
            scope={"bot_id": bot_id, "session_id": home_session_id},
            payload={"session_kind": "home", "title": payload.display_name},
        )
        return (await self._hydrate_bots([row]))[0]

    async def get(self, bot_id: str) -> BotView:
        """按不可变 `bot_id` 查询 Bot 视图（含只读 `runtime_summary`）。"""
        row = await self._bots.get(bot_id)
        if row is None:
            raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
        return (await self._hydrate_bots([row]))[0]

    async def get_by_handle(self, handle: str) -> BotView:
        """按唯一可变 `handle` 查询 Bot 视图。"""
        normalized = validate_bot_handle(handle)
        row = await self._bots.get_by_handle(normalized)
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
        decoded = _decode_cursor(cursor)
        async with self._db.read_session() as session:
            stmt = select(BotRow)
            if not include_archived:
                stmt = stmt.where(BotRow.archived_at.is_(None))
            if not include_paused:
                stmt = stmt.where(BotRow.paused == 0)
            if decoded is not None:
                cursor_created_at, cursor_id = decoded
                stmt = stmt.where(
                    or_(
                        BotRow.created_at > cursor_created_at,
                        and_(BotRow.created_at == cursor_created_at, BotRow.id > cursor_id),
                    )
                )
            stmt = stmt.order_by(BotRow.created_at.asc(), BotRow.id.asc()).limit(clamped_limit + 1)
            rows = list((await session.execute(stmt)).scalars().all())

        has_more = len(rows) > clamped_limit
        page_rows = rows[:clamped_limit]
        items = tuple(await self._hydrate_bots(page_rows))
        next_cursor = _encode_cursor(page_rows[-1].created_at, page_rows[-1].id) if has_more and page_rows else None
        return BotPage(items=items, next_cursor=next_cursor, has_more=has_more)

    async def update(self, bot_id: str, payload: UpdateBotInput) -> BotView:
        """按乐观锁 `expected_revision` 更新 Bot 配置（含 `handle` 重命名与项目授权同步，绝不修改 `id`）。"""
        fields_set = payload.model_fields_set
        self._validate_non_null_updates(payload, fields_set)

        values, patch, new_handle = self._build_update_values(payload, fields_set)
        project_ids_update = (
            tuple(dict.fromkeys(payload.project_ids))
            if "project_ids" in fields_set and payload.project_ids is not None
            else None
        )
        if project_ids_update is not None:
            await self._ensure_projects_exist(project_ids_update)

        if new_handle is not None:
            existing_owner = await self._bots.get_by_handle(new_handle)
            if existing_owner is not None and existing_owner.id != bot_id:
                raise BotHandleConflictError(handle=new_handle)

        now = self._db.now()
        values["updated_at"] = now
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
                row = await _update_bot_with_revision(
                    uow.session,
                    bot_id=bot_id,
                    expected_revision=payload.expected_revision,
                    values=values,
                )
                if project_ids_update is not None:
                    await self._reconcile_bot_projects_in_tx(uow.session, bot_id, project_ids_update, now)
                    patch["project_ids"] = list(project_ids_update)
                uow.track("bot", "updated", bot_id, scope={"bot_id": bot_id}, revision=row.revision, patch=patch)
        except IntegrityError as exc:
            if _is_handle_unique_violation(exc):
                raise BotHandleConflictError(handle=new_handle or "") from exc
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

    # ==================== Lifecycle Controls: Pause / Resume / Mute / Unmute ====================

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
            row = await _update_bot_with_revision(
                uow.session,
                bot_id=bot_id,
                expected_revision=target_rev,
                values={field: int(value), "updated_at": now},
            )
            uow.track(
                "bot",
                "state_changed",
                bot_id,
                scope={"bot_id": bot_id},
                revision=row.revision,
                patch={field: value},
            )

        self._emit_global(
            "bot",
            bot_id,
            "updated",
            revision=row.revision,
            scope={"bot_id": bot_id},
            payload={field: value},
        )
        return (await self._hydrate_bots([row]))[0]

    # ==================== Project Authorization (`bot_projects`) ====================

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
        if await self._projects.get(project_id) is None:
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

    # ==================== Bot Deletion Policy (D6) ====================

    async def delete(
        self,
        bot_id: str,
        *,
        mode: BotDeleteMode = "archive",
        reassign_to_bot_id: str | None = None,
        allow_orphan_archive: bool = False,
        expected_revision: int | None = None,
    ) -> DeleteBotResult:
        """按 D6 策略删除 Bot：默认软归档 `archive`；硬删 `hard` 必须显式移交或确认孤儿归档。"""
        if mode == "archive":
            return await self._archive_bot(bot_id, expected_revision=expected_revision)
        return await self._hard_delete_bot(
            bot_id,
            reassign_to_bot_id=reassign_to_bot_id,
            allow_orphan_archive=allow_orphan_archive,
            expected_revision=expected_revision,
        )

    async def _archive_bot(self, bot_id: str, *, expected_revision: int | None) -> DeleteBotResult:
        now = self._db.now()
        async with self._db.uow() as uow:
            existing = await uow.session.get(BotRow, bot_id)
            if existing is None:
                raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
            target_rev = existing.revision if expected_revision is None else expected_revision
            archived_ts = existing.archived_at or now
            row = await _update_bot_with_revision(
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

        self._emit_global(
            "bot",
            bot_id,
            "updated",
            revision=row.revision,
            scope={"bot_id": bot_id},
            payload={"archived_at": archived_ts, "enabled": False, "paused": True, "mode": "archive"},
        )
        return DeleteBotResult(
            bot_id=bot_id,
            mode="archive",
            hard_deleted=False,
            bot_archived=True,
            orphan_archived=False,
            archived_at=archived_ts,
        )

    async def _hard_delete_bot(
        self,
        bot_id: str,
        *,
        reassign_to_bot_id: str | None,
        allow_orphan_archive: bool,
        expected_revision: int | None,
    ) -> DeleteBotResult:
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
            result = await self._hard_delete_with_reassign(
                bot_id,
                target_bot_id=reassign_to_bot_id,
                expected_revision=expected_revision,
            )
        else:
            result = await self._hard_delete_orphan_archive(
                bot_id,
                expected_revision=expected_revision,
            )

        if result.hard_deleted:
            paths = self._layout.bot_paths(bot_id)
            await asyncio.to_thread(shutil.rmtree, paths.root, True)
            self._memory.forget_bot(bot_id)
            self._emit_global(
                "bot",
                bot_id,
                "deleted",
                scope={"bot_id": bot_id},
                payload={
                    "mode": "hard",
                    "hard_deleted": True,
                    "reassign_to_bot_id": reassign_to_bot_id,
                },
            )
        else:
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
        return result

    async def _check_hard_delete_preconditions_in_tx(
        self,
        session: AsyncSession,
        bot_id: str,
        *,
        expected_revision: int | None,
    ) -> BotRow:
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

    async def _hard_delete_with_reassign(
        self,
        bot_id: str,
        *,
        target_bot_id: str,
        expected_revision: int | None,
    ) -> DeleteBotResult:
        now = self._db.now()
        async with self._db.uow() as uow:
            await self._check_hard_delete_preconditions_in_tx(uow.session, bot_id, expected_revision=expected_revision)
            target = await uow.session.get(BotRow, target_bot_id)
            if target is None:
                raise ResourceNotFoundError(entity="bot", entity_id=target_bot_id)
            if target.archived_at is not None:
                raise BotArchivedError(
                    f"Reassignment target bot '{target_bot_id}' is archived.",
                    details={"reassign_to_bot_id": target_bot_id},
                )

            reassigned_projects = _rowcount_of(
                await uow.session.execute(
                    update(ProjectRow)
                    .where(ProjectRow.default_bot_id == bot_id)
                    .values(default_bot_id=target_bot_id, revision=ProjectRow.revision + 1, updated_at=now)
                )
            )
            reassigned_connectors = _rowcount_of(
                await uow.session.execute(
                    update(ConnectorRow)
                    .where(ConnectorRow.default_bot_id == bot_id)
                    .values(default_bot_id=target_bot_id, revision=ConnectorRow.revision + 1, updated_at=now)
                )
            )
            reassigned_worktrees = _rowcount_of(
                await uow.session.execute(
                    update(WorktreeRow)
                    .where(WorktreeRow.owner_bot_id == bot_id)
                    .values(owner_bot_id=target_bot_id, revision=WorktreeRow.revision + 1, updated_at=now)
                )
            )
            reassigned_workflows = _rowcount_of(
                await uow.session.execute(
                    update(WorkflowRow)
                    .where(WorkflowRow.bot_id == bot_id)
                    .values(bot_id=target_bot_id, revision=WorkflowRow.revision + 1, updated_at=now)
                )
            )
            # 原 Bot 的 Home Chat 归档后再移交，避免触发 target_bot 的 uq_sessions_bot_home 唯一约束冲突
            archived_homes = _rowcount_of(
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
            reassigned_other_sessions = _rowcount_of(
                await uow.session.execute(
                    update(SessionRow)
                    .where(SessionRow.bot_id == bot_id, SessionRow.session_kind != "home")
                    .values(bot_id=target_bot_id, revision=SessionRow.revision + 1, updated_at=now)
                )
            )
            reassigned_runs = _rowcount_of(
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

    async def _hard_delete_orphan_archive(
        self,
        bot_id: str,
        *,
        expected_revision: int | None,
    ) -> DeleteBotResult:
        now = self._db.now()
        async with self._db.uow() as uow:
            existing = await self._check_hard_delete_preconditions_in_tx(
                uow.session, bot_id, expected_revision=expected_revision
            )
            # 显式解除外部引用（绝不隐式篡改为其他随机 Bot）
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

            has_history = await self._bot_has_historical_audit_in_tx(uow.session, bot_id)
            deleted_session_ids: list[str] = []
            if not has_history:
                deleted_session_ids = list(
                    (await uow.session.execute(select(SessionRow.id).where(SessionRow.bot_id == bot_id)))
                    .scalars()
                    .all()
                )
                await uow.session.execute(delete(SessionRow).where(SessionRow.bot_id == bot_id))
                await uow.session.execute(delete(BotRow).where(BotRow.id == bot_id))
                uow.track("bot", "deleted", bot_id, scope={"bot_id": bot_id}, patch={"mode": "hard"})
            else:
                archived_sessions = _rowcount_of(
                    await uow.session.execute(
                        update(SessionRow)
                        .where(SessionRow.bot_id == bot_id, SessionRow.archived_at.is_(None))
                        .values(archived_at=now, revision=SessionRow.revision + 1, updated_at=now)
                    )
                )
                archived_ts = existing.archived_at or now
                existing.handle = _tombstone_handle(bot_id)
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
                return DeleteBotResult(
                    bot_id=bot_id,
                    mode="hard",
                    hard_deleted=False,
                    bot_archived=True,
                    orphan_archived=True,
                    archived_at=archived_ts,
                    archived_session_count=archived_sessions,
                )

        await self._unlink_session_files(deleted_session_ids)
        return DeleteBotResult(
            bot_id=bot_id,
            mode="hard",
            hard_deleted=True,
            bot_archived=False,
            orphan_archived=False,
        )

    @staticmethod
    async def _bot_has_historical_audit_in_tx(session: AsyncSession, bot_id: str) -> bool:
        run_count = int(
            (
                await session.execute(select(func.count()).select_from(RunRow).where(RunRow.bot_id == bot_id))
            ).scalar_one()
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

    # ==================== Internal Helpers ====================

    async def _unlink_session_files(self, session_ids: Sequence[str]) -> None:
        for sid in session_ids:
            try:
                session_file = self._session_journal.store.path(sid)
                await asyncio.to_thread(session_file.unlink, True)
            except Exception:  # noqa: BLE001  # 清理空会话磁盘文件失败仅记录告警，不阻断删除主流程
                logger.warning("Failed to unlink session file during cleanup session_id={}", sid)

    async def _rollback_created_bot(self, *, bot_id: str, home_session_id: str, bot_root: Path) -> None:
        """回滚新建 Bot 在 Home Session `.v4.jsonl` 初始化失败后的 SQLite 记录与磁盘产物。"""
        try:
            async with self._db.uow() as uow:
                await uow.session.execute(delete(SessionRow).where(SessionRow.id == home_session_id))
                await uow.session.execute(delete(BotProjectRow).where(BotProjectRow.bot_id == bot_id))
                await uow.session.execute(delete(BotRow).where(BotRow.id == bot_id))
        except Exception:  # noqa: BLE001  # 回滚失败仅记录异常，绝不掩盖原始初始化错误
            logger.exception("Failed to rollback SQLite rows bot_id={} home_session_id={}", bot_id, home_session_id)

        await self._unlink_session_files((home_session_id,))

        try:
            await asyncio.to_thread(shutil.rmtree, bot_root, True)
        except Exception:  # noqa: BLE001  # 目录清理失败仅记录异常，绝不掩盖原始初始化错误
            logger.exception("Failed to cleanup bot directory bot_root={}", bot_root)

    async def _ensure_projects_exist(self, project_ids: Sequence[str]) -> None:
        if not project_ids:
            return
        async with self._db.read_session() as session:
            existing_ids = set(
                (await session.execute(select(ProjectRow.id).where(ProjectRow.id.in_(project_ids)))).scalars().all()
            )
        for pid in project_ids:
            if pid not in existing_ids:
                raise ResourceNotFoundError(entity="project", entity_id=pid)

    async def _insert_bot_and_home_session(
        self,
        *,
        bot_id: str,
        home_session_id: str,
        handle: str,
        payload: CreateBotInput,
        soul_etag: str,
        project_ids: Sequence[str],
        now: str,
    ) -> BotRow:
        async with self._db.uow() as uow:
            row = BotRow(
                id=bot_id,
                handle=handle,
                display_name=payload.display_name,
                role=payload.role,
                icon=payload.icon,
                color=payload.color,
                avatar_ref=payload.avatar_ref,
                enabled=int(payload.enabled),
                paused=int(payload.paused),
                muted=int(payload.muted),
                default_harness_id=payload.default_harness_id,
                default_model=payload.default_model,
                fallback_model=payload.fallback_model,
                default_effort=payload.default_effort,
                default_fast=int(payload.default_fast),
                default_permission_mode=payload.default_permission_mode,
                computer_target=payload.computer_target,
                who_can_ask=payload.who_can_ask,
                tools_config_json=_dumps_json(payload.tools_config.model_dump(mode="json")),
                allowed_skills_json=_dumps_json(list(payload.allowed_skills)),
                patrol_config_json=_dumps_json(payload.patrol_config.model_dump(mode="json")),
                mem_tidy_config_json=_dumps_json(payload.mem_tidy_config.model_dump(mode="json")),
                notify_prefs_json=_dumps_json(payload.notify_prefs.model_dump(mode="json")),
                soul_revision=soul_etag,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            # 先刷盘 bots 主行，确保 PRAGMA foreign_keys=ON 下子表外键插入顺序确定
            await uow.session.flush()
            for pid in project_ids:
                uow.session.add(BotProjectRow(bot_id=bot_id, project_id=pid, access_role="member", created_at=now))
            home_session = SessionRow(
                id=home_session_id,
                session_kind="home",
                bot_id=bot_id,
                harness_id=payload.default_harness_id,
                ephemeral=0,
                title=payload.display_name,
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(home_session)
            await uow.session.flush()
            uow.track("bot", "created", bot_id, scope={"bot_id": bot_id}, revision=1, patch={"handle": handle})
            uow.track(
                "session",
                "created",
                home_session_id,
                scope={"bot_id": bot_id, "session_id": home_session_id},
                revision=1,
                patch={"session_kind": "home", "title": payload.display_name},
            )
            return row

    @staticmethod
    def _validate_non_null_updates(payload: UpdateBotInput, fields_set: set[str]) -> None:
        for field in fields_set:
            if field in _NON_NULLABLE_UPDATE_FIELDS and getattr(payload, field) is None:
                raise BotServiceError(
                    f"Field '{field}' cannot be null.",
                    details={"field": field},
                )

    @staticmethod
    def _build_update_values(
        payload: UpdateBotInput,
        fields_set: set[str],
    ) -> tuple[dict[str, Any], dict[str, JsonValue], str | None]:
        values: dict[str, Any] = {}
        patch: dict[str, JsonValue] = {}
        new_handle: str | None = None

        scalar_fields = (
            "handle",
            "display_name",
            "role",
            "icon",
            "color",
            "avatar_ref",
            "default_harness_id",
            "default_model",
            "fallback_model",
            "default_effort",
            "default_permission_mode",
            "computer_target",
            "who_can_ask",
        )
        for field in scalar_fields:
            if field in fields_set:
                val = getattr(payload, field)
                if field == "handle" and isinstance(val, str):
                    val = validate_bot_handle(val)
                    new_handle = val
                values[field] = val
                patch[field] = val

        for bool_field in ("enabled", "paused", "muted", "default_fast"):
            if bool_field in fields_set:
                bval = bool(getattr(payload, bool_field))
                values[bool_field] = int(bval)
                patch[bool_field] = bval

        if "allowed_skills" in fields_set and payload.allowed_skills is not None:
            skills_list = list(payload.allowed_skills)
            values["allowed_skills_json"] = _dumps_json(skills_list)
            patch["allowed_skills"] = list(skills_list)

        json_model_fields = (
            ("tools_config", "tools_config_json"),
            ("patrol_config", "patrol_config_json"),
            ("mem_tidy_config", "mem_tidy_config_json"),
            ("notify_prefs", "notify_prefs_json"),
        )
        for attr, col in json_model_fields:
            if attr in fields_set:
                model_val = getattr(payload, attr)
                if model_val is not None:
                    dumped = cast(dict[str, JsonValue], model_val.model_dump(mode="json"))
                    values[col] = _dumps_json(dumped)
                    patch[attr] = dumped

        return values, patch, new_handle

    @staticmethod
    async def _reconcile_bot_projects_in_tx(
        session: AsyncSession,
        bot_id: str,
        desired_project_ids: Sequence[str],
        now: str,
    ) -> None:
        desired = set(desired_project_ids)
        existing_rows = list(
            (await session.execute(select(BotProjectRow).where(BotProjectRow.bot_id == bot_id))).scalars().all()
        )
        existing_ids = {r.project_id for r in existing_rows}
        to_remove = existing_ids - desired
        if to_remove:
            await session.execute(
                delete(BotProjectRow).where(
                    BotProjectRow.bot_id == bot_id,
                    BotProjectRow.project_id.in_(to_remove),
                )
            )
        for pid in desired_project_ids:
            if pid not in existing_ids:
                session.add(BotProjectRow(bot_id=bot_id, project_id=pid, access_role="member", created_at=now))

    async def _hydrate_bots(self, rows: Sequence[BotRow]) -> list[BotView]:
        if not rows:
            return []
        bot_ids = [row.id for row in rows]
        maps = await self._load_hydration_maps(bot_ids)
        return [self._row_to_view(row, maps) for row in rows]

    async def _load_hydration_maps(self, bot_ids: Sequence[str]) -> _HydrationMaps:
        async with self._db.read_session() as session:
            grant_rows = (
                (
                    await session.execute(
                        select(BotProjectRow)
                        .where(BotProjectRow.bot_id.in_(bot_ids))
                        .order_by(BotProjectRow.created_at.asc())
                    )
                )
                .scalars()
                .all()
            )
            grants_by_bot: dict[str, list[BotProjectGrant]] = {}
            for gr in grant_rows:
                grants_by_bot.setdefault(gr.bot_id, []).append(
                    BotProjectGrant(
                        bot_id=gr.bot_id,
                        project_id=gr.project_id,
                        access_role=cast(ProjectAccessRole, gr.access_role),
                        created_at=gr.created_at,
                    )
                )

            home_rows = (
                await session.execute(
                    select(SessionRow.bot_id, SessionRow.id).where(
                        SessionRow.bot_id.in_(bot_ids),
                        SessionRow.session_kind == "home",
                        SessionRow.archived_at.is_(None),
                    )
                )
            ).all()
            home_by_bot = {str(r[0]): str(r[1]) for r in home_rows}

            active_runs_rows = (
                await session.execute(
                    select(RunRow.bot_id, func.count())
                    .where(RunRow.bot_id.in_(bot_ids), RunRow.status.in_(("running", "waiting_for_user")))
                    .group_by(RunRow.bot_id)
                )
            ).all()
            active_runs_by_bot = {str(r[0]): int(r[1]) for r in active_runs_rows}

            inbox_rows = (
                await session.execute(
                    select(InboxItemRow.bot_id, func.count())
                    .where(InboxItemRow.bot_id.in_(bot_ids), InboxItemRow.state == "pending")
                    .group_by(InboxItemRow.bot_id)
                )
            ).all()
            pending_inbox_by_bot = {str(r[0]): int(r[1]) for r in inbox_rows}

            unread_rows = (
                await session.execute(
                    select(SessionRow.bot_id, func.count())
                    .where(
                        SessionRow.bot_id.in_(bot_ids),
                        SessionRow.archived_at.is_(None),
                        SessionRow.ephemeral == 0,
                        SessionRow.latest_seq > SessionRow.last_read_seq,
                    )
                    .group_by(SessionRow.bot_id)
                )
            ).all()
            unread_sessions_by_bot = {str(r[0]): int(r[1]) for r in unread_rows}

            run_activity_rows = (
                await session.execute(
                    select(
                        RunRow.bot_id, func.max(func.coalesce(RunRow.ended_at, RunRow.started_at, RunRow.created_at))
                    )
                    .where(RunRow.bot_id.in_(bot_ids))
                    .group_by(RunRow.bot_id)
                )
            ).all()
            last_active_by_bot: dict[str, str] = {str(r[0]): str(r[1]) for r in run_activity_rows}

            sess_activity_rows = (
                await session.execute(
                    select(SessionRow.bot_id, func.max(SessionRow.updated_at))
                    .where(SessionRow.bot_id.in_(bot_ids), SessionRow.latest_seq > 0)
                    .group_by(SessionRow.bot_id)
                )
            ).all()
            for bot_key, ts in sess_activity_rows:
                b_id = str(bot_key)
                ts_str = str(ts)
                prev = last_active_by_bot.get(b_id)
                if prev is None or ts_str > prev:
                    last_active_by_bot[b_id] = ts_str

            sched_rows = (
                await session.execute(
                    select(WorkflowRow.bot_id, func.min(WorkflowRow.next_fire_at))
                    .where(
                        WorkflowRow.bot_id.in_(bot_ids),
                        WorkflowRow.enabled == 1,
                        WorkflowRow.next_fire_at.is_not(None),
                    )
                    .group_by(WorkflowRow.bot_id)
                )
            ).all()
            next_sched_by_bot = {str(r[0]): str(r[1]) for r in sched_rows if r[1] is not None}

        return _HydrationMaps(
            grants_by_bot=grants_by_bot,
            home_by_bot=home_by_bot,
            active_runs_by_bot=active_runs_by_bot,
            pending_inbox_by_bot=pending_inbox_by_bot,
            unread_sessions_by_bot=unread_sessions_by_bot,
            last_active_by_bot=last_active_by_bot,
            next_sched_by_bot=next_sched_by_bot,
        )

    @staticmethod
    def _row_to_view(row: BotRow, maps: _HydrationMaps) -> BotView:
        grants = tuple(maps.grants_by_bot.get(row.id, ()))
        is_schedulable = bool(row.enabled) and not bool(row.paused) and row.archived_at is None
        runtime_summary = BotRuntimeSummary(
            active_run_count=maps.active_runs_by_bot.get(row.id, 0),
            pending_inbox_count=maps.pending_inbox_by_bot.get(row.id, 0),
            unread_session_count=maps.unread_sessions_by_bot.get(row.id, 0),
            last_active_at=maps.last_active_by_bot.get(row.id),
            next_scheduled_at=maps.next_sched_by_bot.get(row.id) if is_schedulable else None,
        )
        return BotView(
            id=row.id,
            handle=row.handle,
            display_name=row.display_name,
            role=row.role,
            icon=row.icon,
            color=row.color,
            avatar_ref=row.avatar_ref,
            enabled=bool(row.enabled),
            paused=bool(row.paused),
            muted=bool(row.muted),
            archived_at=row.archived_at,
            default_harness_id=row.default_harness_id,
            default_model=row.default_model,
            fallback_model=row.fallback_model,
            default_effort=row.default_effort,
            default_fast=bool(row.default_fast),
            default_permission_mode=cast(BotPermissionMode, row.default_permission_mode),
            computer_target=cast(ComputerTarget, row.computer_target),
            who_can_ask=cast(WhoCanAskMode, row.who_can_ask),
            tools_config=BotToolsConfig.model_validate(_parse_json_dict(row.tools_config_json)),
            allowed_skills=_parse_json_str_list(row.allowed_skills_json),
            patrol_config=BotPatrolConfig.model_validate(_parse_json_dict(row.patrol_config_json)),
            mem_tidy_config=BotMemoryTidyConfig.model_validate(_parse_json_dict(row.mem_tidy_config_json)),
            notify_prefs=BotNotifyPrefs.model_validate(_parse_json_dict(row.notify_prefs_json)),
            project_ids=tuple(g.project_id for g in grants),
            projects=grants,
            home_session_id=maps.home_by_bot.get(row.id),
            soul_revision=row.soul_revision,
            revision=row.revision,
            created_at=row.created_at,
            updated_at=row.updated_at,
            runtime_summary=runtime_summary,
        )


__all__ = ["BotRegistry"]
