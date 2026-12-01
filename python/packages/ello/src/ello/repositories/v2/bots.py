"""Bot 与 Bot-Project 授权表 v2 数据访问仓储。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Any

from sqlalchemy import delete, select

from ello.core.errors import ResourceNotFoundError
from ello.db.v2_database import V2Database
from ello.db.v2_models import BotProjectRow, BotRow
from ello.db.v2_schema import (
    ID_PREFIX_BOT,
    BotPermissionMode,
    ComputerTarget,
    ProjectAccessRole,
    WhoCanAskMode,
    generate_id,
)

from ._base import UNSET, Unset, UnsetType, dumps_json, rowcount_of, update_with_revision


class BotRepository:
    """封装 `bots` 表的强类型异步读写、乐观锁更新与软/硬删除。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

    async def get(self, bot_id: str) -> BotRow | None:
        """按不可变主键查询 Bot。"""
        async with self.db.read_session() as session:
            return await session.get(BotRow, bot_id)

    async def get_by_handle(self, handle: str) -> BotRow | None:
        """按唯一可变 handle 查询 Bot。"""
        async with self.db.read_session() as session:
            stmt = select(BotRow).where(BotRow.handle == handle)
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

    async def create(
        self,
        *,
        handle: str,
        display_name: str,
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
    ) -> BotRow:
        """创建 Bot 记录并登记 `bot.created` 增量变更。"""
        now = self.db.now()
        bid = bot_id or generate_id(ID_PREFIX_BOT)
        async with self.db.uow() as uow:
            row = BotRow(
                id=bid,
                handle=handle,
                display_name=display_name,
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
                revision=1,
                created_at=now,
                updated_at=now,
            )
            uow.session.add(row)
            await uow.session.flush()
            uow.track("bot", "created", bid, scope={"bot_id": bid}, revision=1, patch={"handle": handle})
            return row

    async def update(
        self,
        bot_id: str,
        *,
        expected_revision: int,
        handle: str | Unset = UNSET,
        display_name: str | Unset = UNSET,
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
    ) -> BotRow:
        """按乐观锁 `expected_revision` 更新 Bot 配置字段。"""
        values: dict[str, Any] = {"updated_at": self.db.now()}
        patch: dict[str, Any] = {}
        scalar_updates: dict[str, Any] = {
            "handle": handle,
            "display_name": display_name,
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
        }
        for key, val in scalar_updates.items():
            if not isinstance(val, UnsetType):
                values[key] = val
                patch[key] = val
        bool_updates: dict[str, bool | Unset] = {
            "enabled": enabled,
            "paused": paused,
            "muted": muted,
            "default_fast": default_fast,
        }
        for key, val in bool_updates.items():
            if not isinstance(val, UnsetType):
                values[key] = int(val)
                patch[key] = val
        if not isinstance(tools_config, UnsetType):
            values["tools_config_json"] = dumps_json(tools_config)
            patch["tools_config"] = tools_config
        if not isinstance(allowed_skills, UnsetType):
            skills_list = list(allowed_skills)
            values["allowed_skills_json"] = dumps_json(skills_list)
            patch["allowed_skills"] = skills_list
        if not isinstance(patrol_config, UnsetType):
            values["patrol_config_json"] = dumps_json(patrol_config)
            patch["patrol_config"] = patrol_config
        if not isinstance(mem_tidy_config, UnsetType):
            values["mem_tidy_config_json"] = dumps_json(mem_tidy_config)
            patch["mem_tidy_config"] = mem_tidy_config
        if not isinstance(notify_prefs, UnsetType):
            values["notify_prefs_json"] = dumps_json(notify_prefs)
            patch["notify_prefs"] = notify_prefs

        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=BotRow,
                pk_attr=BotRow.id,
                rev_attr=BotRow.revision,
                entity_name="bot",
                entity_id=bot_id,
                expected_revision=expected_revision,
                values=values,
            )
            uow.track("bot", "updated", bot_id, scope={"bot_id": bot_id}, revision=row.revision, patch=patch)
            return row

    async def archive(self, bot_id: str, *, expected_revision: int) -> BotRow:
        """软停用归档 Bot（默认安全删除模式）。"""
        now = self.db.now()
        async with self.db.uow() as uow:
            row = await update_with_revision(
                uow.session,
                model=BotRow,
                pk_attr=BotRow.id,
                rev_attr=BotRow.revision,
                entity_name="bot",
                entity_id=bot_id,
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


class BotProjectRepository:
    """封装 `bot_projects` 表的 Bot-Project 授权读写。"""

    def __init__(self, db: V2Database) -> None:
        self.db = db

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


__all__ = ["BotProjectRepository", "BotRepository"]
