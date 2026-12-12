# pyright: strict
"""Bot 与 Bot-Project 授权表领域内聚数据访问仓储。"""

from __future__ import annotations

import json
from collections.abc import Sequence
from enum import Enum
from typing import Any

from sqlalchemy import and_, delete, or_, select, update
from sqlalchemy.exc import IntegrityError
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.database import Database
from ello.core.errors import ResourceNotFoundError, RevisionConflictError
from ello.models import BotFolderRow, BotProjectRow, BotRow, ProjectRow, SessionRow
from ello.models.enums import (
    ID_PREFIX_BOT,
    BotPermissionMode,
    ComputerTarget,
    ProjectAccessRole,
    WhoCanAskMode,
    generate_id,
)

from .errors import BotNameConflictError
from .models import CreateBotInput
from .naming import normalize_bot_name_key, validate_bot_name


class UnsetType(Enum):
    """区分字段“未传入（保持原值）”与“显式传入 None（清空）”的哨兵枚举类型。"""

    UNSET = "UNSET"


UNSET = UnsetType.UNSET
type Unset = UnsetType


def is_name_key_unique_violation(exc: IntegrityError) -> bool:
    """判断数据库唯一约束异常是否源于 `bots.name_key`（`uq_bots_name_key`）冲突。"""
    detail = str(getattr(exc, "orig", exc))
    return "bots.name_key" in detail or "uq_bots_name_key" in detail


def is_foreign_key_violation(exc: IntegrityError) -> bool:
    """判断数据库完整性异常是否源于外键约束冲突（例如并发删文件夹后 `bots.folder_id` 失效）。"""
    detail = str(getattr(exc, "orig", exc))
    return "FOREIGN KEY constraint failed" in detail or "fk_bots_folder_id_bot_folders" in detail


def dumps_json(value: Any) -> str:
    """将 Python 结构紧凑序列化为 UTF-8 JSON 字符串。"""
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


def rowcount_of(result: Any) -> int:
    """安全提取 SQLAlchemy 执行结果的受影响行数。"""
    raw = getattr(result, "rowcount", 0)
    return int(raw) if isinstance(raw, int) and raw > 0 else 0


async def update_bot_with_revision_in_tx(
    session: AsyncSession,
    *,
    bot_id: str,
    expected_revision: int,
    values: dict[str, Any],
) -> BotRow:
    """在既有写事务内按 `expected_revision` 乐观锁更新 Bot 行并自增 revision。"""
    stmt = (
        update(BotRow)
        .where(BotRow.id == bot_id, BotRow.revision == expected_revision)
        .values(**values, revision=expected_revision + 1)
    )
    result = await session.execute(stmt)
    if rowcount_of(result) == 0:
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


def _collect_repo_update_payload(
    *,
    now: str,
    name: str | Unset,
    scalar_updates: dict[str, Any],
    bool_updates: dict[str, bool | Unset],
    json_updates: tuple[tuple[str, str, Any], ...],
    allowed_skills: Sequence[str] | Unset,
) -> tuple[dict[str, Any], dict[str, Any], str]:
    values: dict[str, Any] = {"updated_at": now}
    patch: dict[str, Any] = {}
    cleaned_name = ""
    if not isinstance(name, UnsetType):
        cleaned_name = validate_bot_name(name)
        values["name"] = cleaned_name
        values["name_key"] = cleaned_name.casefold()
        patch["name"] = cleaned_name
    for key, val in scalar_updates.items():
        if not isinstance(val, UnsetType):
            values[key] = val
            patch[key] = val
    for key, val in bool_updates.items():
        if not isinstance(val, UnsetType):
            values[key] = int(val)
            patch[key] = val
    for patch_key, col_key, val in json_updates:
        if not isinstance(val, UnsetType):
            values[col_key] = dumps_json(val)
            patch[patch_key] = val
    if not isinstance(allowed_skills, UnsetType):
        skills_list = list(allowed_skills)
        values["allowed_skills_json"] = dumps_json(skills_list)
        patch["allowed_skills"] = skills_list
    return values, patch, cleaned_name


class BotRepository:
    """封装 `bots` 表的强类型异步读写、游标分页、乐观锁更新与原子初始化。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def get(self, bot_id: str) -> BotRow | None:
        """按不可变主键查询 Bot。"""
        async with self.db.read_session() as session:
            return await session.get(BotRow, bot_id)

    async def get_by_name(self, name: str) -> BotRow | None:
        """按全 Unicode 大小写不敏感唯一 `name` 查询 Bot。"""
        name_key = normalize_bot_name_key(name)
        async with self.db.read_session() as session:
            stmt = select(BotRow).where(BotRow.name_key == name_key)
            return (await session.execute(stmt)).scalar_one_or_none()

    async def list(
        self,
        *,
        include_archived: bool = False,
        include_paused: bool = True,
        limit: int = 50,
    ) -> list[BotRow]:
        """查询 Bot 列表。"""
        async with self.db.read_session() as session:
            stmt = select(BotRow)
            if not include_archived:
                stmt = stmt.where(BotRow.archived_at.is_(None))
            if not include_paused:
                stmt = stmt.where(BotRow.paused == 0)
            stmt = stmt.order_by(BotRow.created_at.asc(), BotRow.id.asc()).limit(limit)
            return list((await session.execute(stmt)).scalars().all())

    async def list_page(
        self,
        *,
        include_archived: bool,
        include_paused: bool,
        cursor: tuple[str, str] | None,
        limit: int,
    ) -> list[BotRow]:
        """按 `(created_at ASC, id ASC)` 游标分页读取 `limit + 1` 条 Bot 行。"""
        async with self.db.read_session() as session:
            stmt = select(BotRow)
            if not include_archived:
                stmt = stmt.where(BotRow.archived_at.is_(None))
            if not include_paused:
                stmt = stmt.where(BotRow.paused == 0)
            if cursor is not None:
                cursor_created_at, cursor_id = cursor
                stmt = stmt.where(
                    or_(
                        BotRow.created_at > cursor_created_at,
                        and_(BotRow.created_at == cursor_created_at, BotRow.id > cursor_id),
                    )
                )
            stmt = stmt.order_by(BotRow.created_at.asc(), BotRow.id.asc()).limit(limit + 1)
            return list((await session.execute(stmt)).scalars().all())

    async def create(
        self,
        *,
        name: str,
        bot_id: str | None = None,
        role: str = "",
        icon: str = "code",
        color: str = "indigo",
        avatar_ref: str | None = None,
        enabled: bool = True,
        paused: bool = False,
        muted: bool = False,
        default_harness_id: str = "native",
        default_model: str | None = None,
        fallback_model: str | None = None,
        default_effort: str = "medium",
        default_fast: bool = False,
        default_permission_mode: BotPermissionMode = "inherit",
        computer_target: ComputerTarget = "local",
        who_can_ask: WhoCanAskMode = "owner_only",
        tools_config: dict[str, Any] | None = None,
        allowed_skills: Sequence[str] = (),
        patrol_config: dict[str, Any] | None = None,
        mem_tidy_config: dict[str, Any] | None = None,
        notify_prefs: dict[str, Any] | None = None,
        soul_revision: str = "",
        folder_id: str | None = None,
        folder_position: int = 0,
    ) -> BotRow:
        """创建 Bot 记录并登记 `bot.created` 增量变更。"""
        cleaned_name = validate_bot_name(name)
        name_key = cleaned_name.casefold()
        now = self.db.now()
        bid = bot_id or generate_id(ID_PREFIX_BOT)
        try:
            async with self.db.uow() as uow:
                if folder_id is not None and await uow.session.get(BotFolderRow, folder_id) is None:
                    raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id)
                row = BotRow(
                    id=bid,
                    name=cleaned_name,
                    name_key=name_key,
                    role=role,
                    icon=icon,
                    color=color,
                    avatar_ref=avatar_ref,
                    enabled=int(enabled),
                    paused=int(paused),
                    muted=int(muted),
                    default_harness_id=default_harness_id,
                    default_model=default_model,
                    fallback_model=fallback_model,
                    default_effort=default_effort,
                    default_fast=int(default_fast),
                    default_permission_mode=default_permission_mode,
                    computer_target=computer_target,
                    who_can_ask=who_can_ask,
                    tools_config_json=dumps_json(tools_config or {}),
                    allowed_skills_json=dumps_json(list(allowed_skills)),
                    patrol_config_json=dumps_json(patrol_config or {}),
                    mem_tidy_config_json=dumps_json(mem_tidy_config or {}),
                    notify_prefs_json=dumps_json(notify_prefs or {}),
                    soul_revision=soul_revision,
                    folder_id=folder_id,
                    folder_position=folder_position,
                    revision=1,
                    created_at=now,
                    updated_at=now,
                )
                uow.session.add(row)
                await uow.session.flush()
                uow.track("bot", "created", bid, scope={"bot_id": bid}, revision=1, patch={"name": cleaned_name})
                return row
        except IntegrityError as exc:
            if is_name_key_unique_violation(exc):
                raise BotNameConflictError(name=cleaned_name) from exc
            if folder_id is not None and is_foreign_key_violation(exc):
                raise ResourceNotFoundError(entity="bot_folder", entity_id=folder_id) from exc
            raise

    async def insert_with_home_session(
        self,
        *,
        bot_id: str,
        home_session_id: str,
        name: str,
        payload: CreateBotInput,
        soul_etag: str,
        project_ids: Sequence[str],
        now: str,
    ) -> BotRow:
        """在单一事务内插入 Bot 主行、初始项目授权与唯一 Home Chat 会话。"""
        cleaned_name = validate_bot_name(name)
        name_key = cleaned_name.casefold()
        try:
            async with self.db.uow() as uow:
                if payload.folder_id is not None and await uow.session.get(BotFolderRow, payload.folder_id) is None:
                    raise ResourceNotFoundError(entity="bot_folder", entity_id=payload.folder_id)
                row = BotRow(
                    id=bot_id,
                    name=cleaned_name,
                    name_key=name_key,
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
                    tools_config_json=dumps_json(payload.tools_config.model_dump(mode="json")),
                    allowed_skills_json=dumps_json(list(payload.allowed_skills)),
                    patrol_config_json=dumps_json(payload.patrol_config.model_dump(mode="json")),
                    mem_tidy_config_json=dumps_json(payload.mem_tidy_config.model_dump(mode="json")),
                    notify_prefs_json=dumps_json(payload.notify_prefs.model_dump(mode="json")),
                    soul_revision=soul_etag,
                    folder_id=payload.folder_id,
                    folder_position=payload.folder_position if payload.folder_id is not None else 0,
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
                    title=cleaned_name,
                    revision=1,
                    created_at=now,
                    updated_at=now,
                )
                uow.session.add(home_session)
                await uow.session.flush()
                uow.track("bot", "created", bot_id, scope={"bot_id": bot_id}, revision=1, patch={"name": cleaned_name})
                uow.track(
                    "session",
                    "created",
                    home_session_id,
                    scope={"bot_id": bot_id, "session_id": home_session_id},
                    revision=1,
                    patch={"session_kind": "home", "title": cleaned_name},
                )
                return row
        except IntegrityError as exc:
            if is_name_key_unique_violation(exc):
                raise BotNameConflictError(name=cleaned_name) from exc
            if payload.folder_id is not None and is_foreign_key_violation(exc):
                raise ResourceNotFoundError(entity="bot_folder", entity_id=payload.folder_id) from exc
            raise

    async def update(
        self,
        bot_id: str,
        *,
        expected_revision: int,
        name: str | Unset = UNSET,
        role: str | Unset = UNSET,
        icon: str | Unset = UNSET,
        color: str | Unset = UNSET,
        avatar_ref: str | Unset | None = UNSET,
        enabled: bool | Unset = UNSET,
        paused: bool | Unset = UNSET,
        muted: bool | Unset = UNSET,
        default_harness_id: str | Unset = UNSET,
        default_model: str | Unset | None = UNSET,
        fallback_model: str | Unset | None = UNSET,
        default_effort: str | Unset = UNSET,
        default_fast: bool | Unset = UNSET,
        default_permission_mode: BotPermissionMode | Unset = UNSET,
        computer_target: ComputerTarget | Unset = UNSET,
        who_can_ask: WhoCanAskMode | Unset = UNSET,
        tools_config: dict[str, Any] | Unset = UNSET,
        allowed_skills: Sequence[str] | Unset = UNSET,
        patrol_config: dict[str, Any] | Unset = UNSET,
        mem_tidy_config: dict[str, Any] | Unset = UNSET,
        notify_prefs: dict[str, Any] | Unset = UNSET,
        soul_revision: str | Unset = UNSET,
        folder_id: str | Unset | None = UNSET,
        folder_position: int | Unset = UNSET,
    ) -> BotRow:
        """按乐观锁 `expected_revision` 更新 Bot 配置字段。"""
        values, patch, cleaned_name_for_err = _collect_repo_update_payload(
            now=self.db.now(),
            name=name,
            scalar_updates={
                "role": role,
                "icon": icon,
                "color": color,
                "avatar_ref": avatar_ref,
                "default_harness_id": default_harness_id,
                "default_model": default_model,
                "fallback_model": fallback_model,
                "default_effort": default_effort,
                "default_permission_mode": default_permission_mode,
                "computer_target": computer_target,
                "who_can_ask": who_can_ask,
                "soul_revision": soul_revision,
                "folder_id": folder_id,
                "folder_position": folder_position,
            },
            bool_updates={
                "enabled": enabled,
                "paused": paused,
                "muted": muted,
                "default_fast": default_fast,
            },
            json_updates=(
                ("tools_config", "tools_config_json", tools_config),
                ("patrol_config", "patrol_config_json", patrol_config),
                ("mem_tidy_config", "mem_tidy_config_json", mem_tidy_config),
                ("notify_prefs", "notify_prefs_json", notify_prefs),
            ),
            allowed_skills=allowed_skills,
        )

        try:
            async with self.db.uow() as uow:
                row = await update_bot_with_revision_in_tx(
                    uow.session,
                    bot_id=bot_id,
                    expected_revision=expected_revision,
                    values=values,
                )
                uow.track("bot", "updated", bot_id, scope={"bot_id": bot_id}, revision=row.revision, patch=patch)
                return row
        except IntegrityError as exc:
            if is_name_key_unique_violation(exc):
                raise BotNameConflictError(name=cleaned_name_for_err) from exc
            raise

    async def archive(self, bot_id: str, *, expected_revision: int) -> BotRow:
        """软停用归档 Bot（默认安全删除模式）。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await update_bot_with_revision_in_tx(
                uow.session,
                bot_id=bot_id,
                expected_revision=expected_revision,
                values={"archived_at": now, "enabled": 0, "updated_at": now},
            )
            uow.track(
                "bot",
                "state_changed",
                bot_id,
                scope={"bot_id": bot_id},
                revision=row.revision,
                patch={"archived_at": now, "enabled": False},
            )
            return row

    async def delete_hard(self, bot_id: str) -> None:
        """物理删除 Bot 记录（受 sessions/runs 的 ON DELETE RESTRICT 保护）。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(delete(BotRow).where(BotRow.id == bot_id))
            if rowcount_of(result) == 0:
                raise ResourceNotFoundError(entity="bot", entity_id=bot_id)
            uow.track("bot", "deleted", bot_id, scope={"bot_id": bot_id})

    async def rollback_created_rows(self, *, bot_id: str, home_session_id: str) -> None:
        """回滚初始化失败后已提交的 Bot、授权与 Home Chat 数据库记录。"""
        async with self.db.uow() as uow:
            await uow.session.execute(delete(SessionRow).where(SessionRow.id == home_session_id))
            await uow.session.execute(delete(BotProjectRow).where(BotProjectRow.bot_id == bot_id))
            await uow.session.execute(delete(BotRow).where(BotRow.id == bot_id))


class BotProjectRepository:
    """封装 `bot_projects` 表的 Bot-Project 授权读写与目标 Project 存在性校验。"""

    def __init__(self, db: Database) -> None:
        self.db = db

    async def project_exists(self, project_id: str) -> bool:
        """判断指定 Project 是否存在。"""
        async with self.db.read_session() as session:
            return await session.get(ProjectRow, project_id) is not None

    async def ensure_projects_exist(self, project_ids: Sequence[str]) -> None:
        """批量校验目标 Project 列表全部存在，缺失首个即抛出 `ResourceNotFoundError`。"""
        if not project_ids:
            return
        async with self.db.read_session() as session:
            existing_ids = set(
                (await session.execute(select(ProjectRow.id).where(ProjectRow.id.in_(project_ids)))).scalars().all()
            )
        for pid in project_ids:
            if pid not in existing_ids:
                raise ResourceNotFoundError(entity="project", entity_id=pid)

    async def grant(self, bot_id: str, project_id: str, *, access_role: ProjectAccessRole = "member") -> BotProjectRow:
        """为 Bot 授予指定 Project 的访问权限（幂等更新角色）。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            existing = await uow.session.get(BotProjectRow, (bot_id, project_id))
            if existing is not None:
                existing.access_role = access_role
                await uow.session.flush()
                row = existing
            else:
                row = BotProjectRow(bot_id=bot_id, project_id=project_id, access_role=access_role, created_at=now)
                uow.session.add(row)
                await uow.session.flush()
            uow.track(
                "bot",
                "updated",
                bot_id,
                scope={"bot_id": bot_id, "project_id": project_id},
                patch={"project_access": {"project_id": project_id, "access_role": access_role}},
            )
            return row

    async def revoke(self, bot_id: str, project_id: str) -> bool:
        """撤销 Bot 对指定 Project 的访问权限。"""
        async with self.db.uow() as uow:
            result = await uow.session.execute(
                delete(BotProjectRow).where(BotProjectRow.bot_id == bot_id, BotProjectRow.project_id == project_id)
            )
            removed = rowcount_of(result) > 0
            if removed:
                uow.track("bot", "updated", bot_id, scope={"bot_id": bot_id, "project_id": project_id})
            return removed

    async def is_authorized(self, bot_id: str, project_id: str) -> bool:
        """判断 Bot 是否获准访问目标 Project。"""
        async with self.db.read_session() as session:
            return (await session.get(BotProjectRow, (bot_id, project_id))) is not None

    async def list_projects_for_bot(self, bot_id: str) -> list[BotProjectRow]:
        """列出指定 Bot 获权访问的全部 Project 授权记录。"""
        async with self.db.read_session() as session:
            stmt = select(BotProjectRow).where(BotProjectRow.bot_id == bot_id).order_by(BotProjectRow.created_at.asc())
            return list((await session.execute(stmt)).scalars().all())

    async def list_bots_for_project(self, project_id: str) -> list[BotProjectRow]:
        """列出获准访问指定 Project 的全部 Bot 授权记录。"""
        async with self.db.read_session() as session:
            stmt = (
                select(BotProjectRow)
                .where(BotProjectRow.project_id == project_id)
                .order_by(BotProjectRow.created_at.asc())
            )
            return list((await session.execute(stmt)).scalars().all())


__all__ = [
    "UNSET",
    "BotProjectRepository",
    "BotRepository",
    "Unset",
    "UnsetType",
    "dumps_json",
    "is_name_key_unique_violation",
    "rowcount_of",
    "update_bot_with_revision_in_tx",
]
