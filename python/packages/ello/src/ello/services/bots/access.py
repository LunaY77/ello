# pyright: strict
"""Bot 项目授权同步、游标编解码、配置更新构造与批量只读运行态水合。"""

from __future__ import annotations

import base64
import json
from collections.abc import Sequence
from dataclasses import dataclass
from typing import Any, cast

from pydantic import JsonValue
from sqlalchemy import delete, func, select
from sqlalchemy.ext.asyncio import AsyncSession

from ello.core.database import Database
from ello.models import BotProjectRow, BotRow, InboxItemRow, RunRow, SessionRow, WorkflowRow
from ello.models.enums import BotPermissionMode, ComputerTarget, ProjectAccessRole, WhoCanAskMode

from .errors import BotServiceError, InvalidBotCursorError
from .models import (
    BotMemoryTidyConfig,
    BotNotifyPrefs,
    BotPatrolConfig,
    BotProjectGrant,
    BotRuntimeSummary,
    BotToolsConfig,
    BotView,
    UpdateBotInput,
)
from .naming import normalize_bot_name_key, validate_bot_name
from .repository import dumps_json, is_name_key_unique_violation

_NON_NULLABLE_UPDATE_FIELDS: frozenset[str] = frozenset(
    {
        "name",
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
        "folder_position",
    }
)


@dataclass(frozen=True, slots=True)
class BotHydrationMaps:
    """批量查询汇总的 Bot 项目授权与只读运行态统计映射。"""

    grants_by_bot: dict[str, list[BotProjectGrant]]
    home_by_bot: dict[str, str]
    active_runs_by_bot: dict[str, int]
    pending_inbox_by_bot: dict[str, int]
    unread_sessions_by_bot: dict[str, int]
    last_active_by_bot: dict[str, str]
    next_sched_by_bot: dict[str, str]


def encode_cursor(created_at: str, bot_id: str) -> str:
    """将 `(created_at, bot_id)` 编码为分页游标。"""
    raw = f"{created_at}|{bot_id}".encode()
    return base64.urlsafe_b64encode(raw).decode("ascii")


def decode_cursor(cursor: str | None) -> tuple[str, str] | None:
    """解码并校验 Bot 列表分页游标；格式非法抛出 `InvalidBotCursorError`。"""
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
    """容错解析 JSON 字典列。"""
    try:
        parsed: Any = json.loads(raw)
    except ValueError:
        return {}
    return cast(dict[str, Any], parsed) if isinstance(parsed, dict) else {}


def _parse_json_str_list(raw: str) -> tuple[str, ...]:
    """容错解析 JSON 字符串数组列。"""
    try:
        parsed: Any = json.loads(raw)
    except ValueError:
        return ()
    if not isinstance(parsed, list):
        return ()
    items = cast(list[Any], parsed)
    return tuple(item for item in items if isinstance(item, str))


def validate_non_null_updates(payload: UpdateBotInput, fields_set: set[str]) -> None:
    """拒绝把不可空配置字段显式 PATCH 为 null。"""
    for field in fields_set:
        if field in _NON_NULLABLE_UPDATE_FIELDS and getattr(payload, field) is None:
            raise BotServiceError(
                f"Field '{field}' cannot be null.",
                details={"field": field},
            )


def _apply_json_updates(
    payload: UpdateBotInput,
    fields_set: set[str],
    values: dict[str, Any],
    patch: dict[str, JsonValue],
) -> None:
    if "allowed_skills" in fields_set and payload.allowed_skills is not None:
        skills_list = list(payload.allowed_skills)
        values["allowed_skills_json"] = dumps_json(skills_list)
        patch["allowed_skills"] = list(skills_list)

    json_model_fields = (
        ("tools_config", "tools_config_json"),
        ("patrol_config", "patrol_config_json"),
        ("mem_tidy_config", "mem_tidy_config_json"),
        ("notify_prefs", "notify_prefs_json"),
    )
    for attr, col in json_model_fields:
        if attr not in fields_set:
            continue
        model_val = getattr(payload, attr)
        if model_val is not None:
            dumped = cast(dict[str, JsonValue], model_val.model_dump(mode="json"))
            values[col] = dumps_json(dumped)
            patch[attr] = dumped


def build_update_values(
    payload: UpdateBotInput,
    fields_set: set[str],
) -> tuple[dict[str, Any], dict[str, JsonValue], str | None]:
    """将 `UpdateBotInput` 转为 SQLite 列更新字典、事件 patch 与可能变更的新 `name`。"""
    values: dict[str, Any] = {}
    patch: dict[str, JsonValue] = {}
    new_name: str | None = None

    scalar_fields = (
        "name",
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
        "folder_id",
        "folder_position",
    )
    for field in scalar_fields:
        if field not in fields_set:
            continue
        val = getattr(payload, field)
        if field == "name" and isinstance(val, str):
            val = validate_bot_name(val)
            new_name = val
            values["name_key"] = normalize_bot_name_key(val)
        values[field] = val
        patch[field] = val

    if "folder_id" in fields_set and payload.folder_id is None and "folder_position" not in fields_set:
        values["folder_position"] = 0
        patch["folder_position"] = 0

    for bool_field in ("enabled", "paused", "muted", "default_fast"):
        if bool_field in fields_set:
            bval = bool(getattr(payload, bool_field))
            values[bool_field] = int(bval)
            patch[bool_field] = bval

    _apply_json_updates(payload, fields_set, values, patch)
    return values, patch, new_name


async def reconcile_bot_projects_in_tx(
    session: AsyncSession,
    bot_id: str,
    desired_project_ids: Sequence[str],
    now: str,
) -> None:
    """在写事务内全量对齐 Bot 授权项目集合。"""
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


async def load_hydration_maps(db: Database, bot_ids: Sequence[str]) -> BotHydrationMaps:
    """一次免锁快照读批量查询多个 Bot 的项目授权与只读运行态摘要（零 N+1 查询）。"""
    async with db.read_session() as session:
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
                select(RunRow.bot_id, func.max(func.coalesce(RunRow.ended_at, RunRow.started_at, RunRow.created_at)))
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

    return BotHydrationMaps(
        grants_by_bot=grants_by_bot,
        home_by_bot=home_by_bot,
        active_runs_by_bot=active_runs_by_bot,
        pending_inbox_by_bot=pending_inbox_by_bot,
        unread_sessions_by_bot=unread_sessions_by_bot,
        last_active_by_bot=last_active_by_bot,
        next_sched_by_bot=next_sched_by_bot,
    )


def row_to_view(row: BotRow, maps: BotHydrationMaps) -> BotView:
    """将 `BotRow` 与批量水合映射组装为对外只读 `BotView`。"""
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
        name=row.name,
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
        folder_id=row.folder_id,
        folder_position=row.folder_position,
        home_session_id=maps.home_by_bot.get(row.id),
        soul_revision=row.soul_revision,
        revision=row.revision,
        created_at=row.created_at,
        updated_at=row.updated_at,
        runtime_summary=runtime_summary,
    )


__all__ = [
    "BotHydrationMaps",
    "build_update_values",
    "decode_cursor",
    "encode_cursor",
    "is_name_key_unique_violation",
    "load_hydration_maps",
    "reconcile_bot_projects_in_tx",
    "row_to_view",
    "validate_non_null_updates",
]
