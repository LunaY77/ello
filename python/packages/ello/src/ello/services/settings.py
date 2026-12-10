# pyright: strict
"""全局偏好设置持久化与乐观锁更新服务（基于 `app_settings` 表）。"""

from __future__ import annotations

import json
from collections.abc import Sequence
from typing import Any, cast

from pydantic import JsonValue

from ello.core.database import Database
from ello.core.errors import RevisionConflictError
from ello.core.logging import log
from ello.models import AppSettingRow
from ello.schemas.settings import AppSettingsPatchRequest, AppSettingsView
from ello.services.settings_repository import AppSettingRepository

_SETTINGS_META_KEY = "settings.meta"
_FOLLOW_UP_BEHAVIOR_KEY = "follow_up_behavior"

_SETTING_FIELDS: tuple[str, ...] = (
    "continue_threads_after_restart",
    "ghost_suggestions_enabled",
    "suppress_notifications_while_focused",
    "default_delivery_mode",
    "noise_reduction_mode",
    "keep_awake",
    "quit_hold",
    "strip_agent_coauthors",
    "fallback_model",
    "default_permission_mode",
    "max_global_runs",
    "max_runs_per_bot",
    "max_background_runs",
)


def _decode_json(raw: str) -> object:
    try:
        return json.loads(raw)
    except ValueError:
        return None


def _encode_json(value: object) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


class AppSettingsService:
    """基于 `app_settings` 表的全局偏好设置读写与原子乐观锁服务。"""

    def __init__(self, db: Database) -> None:
        self._db = db
        self._repo = AppSettingRepository(db)

    async def get_settings(self) -> AppSettingsView:
        """读取当前全部全局设置并组装强类型视图。"""
        rows = await self._repo.list_all()
        return self._assemble_view(rows)

    async def patch_settings(self, patch: AppSettingsPatchRequest) -> AppSettingsView:
        """在单次 `BEGIN IMMEDIATE` 事务内校验 `expected_revision` 并原子更新全局设置。"""
        raw_changes = patch.model_dump(exclude_unset=True, exclude={"expected_revision"})
        changes: dict[str, JsonValue] = {
            key: cast(JsonValue, value) for key, value in raw_changes.items() if key in _SETTING_FIELDS
        }
        now = self._db.now()

        async with self._db.uow() as uow:
            meta_row = await uow.session.get(AppSettingRow, _SETTINGS_META_KEY)
            current_rev = meta_row.revision if meta_row is not None else 1
            if patch.expected_revision != current_rev:
                raise RevisionConflictError(
                    entity="app_settings",
                    entity_id="global",
                    expected_revision=patch.expected_revision,
                    current_revision=current_rev,
                )

            next_rev = current_rev + 1
            if meta_row is None:
                meta_row = AppSettingRow(
                    key=_SETTINGS_META_KEY,
                    value_json=_encode_json({"schema_version": 2}),
                    revision=next_rev,
                    updated_at=now,
                )
                uow.session.add(meta_row)
            else:
                meta_row.revision = next_rev
                meta_row.updated_at = now

            write_items: dict[str, JsonValue] = dict(changes)
            if "default_delivery_mode" in changes and changes["default_delivery_mode"] in ("steer", "queue"):
                # 同步写入 RunScheduler 读取的 follow_up_behavior 键，确保调度器热生效
                write_items[_FOLLOW_UP_BEHAVIOR_KEY] = changes["default_delivery_mode"]

            for key, value in write_items.items():
                existing = await uow.session.get(AppSettingRow, key)
                encoded = _encode_json(value)
                if existing is not None:
                    existing.value_json = encoded
                    existing.revision += 1
                    existing.updated_at = now
                else:
                    uow.session.add(
                        AppSettingRow(
                            key=key,
                            value_json=encoded,
                            revision=1,
                            updated_at=now,
                        )
                    )

            await uow.session.flush()
            uow.track(
                "settings",
                "updated",
                "global",
                revision=next_rev,
                patch=changes,
            )

        log.info(
            "更新全局偏好设置",
            event_name="app_settings_updated",
            revision=next_rev,
            keys=sorted(changes),
        )
        return await self.get_settings()

    @staticmethod
    def _assemble_view(rows: Sequence[AppSettingRow]) -> AppSettingsView:
        by_key = {row.key: row for row in rows}
        meta = by_key.get(_SETTINGS_META_KEY)
        revision = meta.revision if meta is not None else 1
        updated_at = meta.updated_at if meta is not None else None

        values: dict[str, Any] = {}
        for field_name in _SETTING_FIELDS:
            row = by_key.get(field_name)
            if row is not None:
                decoded = _decode_json(row.value_json)
                if decoded is not None or field_name == "fallback_model":
                    values[field_name] = decoded

        if "default_delivery_mode" not in values:
            follow_up = by_key.get(_FOLLOW_UP_BEHAVIOR_KEY)
            if follow_up is not None:
                decoded_fu = _decode_json(follow_up.value_json)
                if decoded_fu in ("steer", "queue"):
                    values["default_delivery_mode"] = decoded_fu

        return AppSettingsView.model_validate(
            {
                **values,
                "revision": revision,
                "updated_at": updated_at,
            }
        )


__all__ = ["AppSettingsService"]
