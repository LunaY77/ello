# pyright: strict
"""全局设置控制面服务与 HTTP 路由（`GET /v1/settings`、`PATCH /v1/settings`）。"""

from __future__ import annotations

import json
from collections.abc import Callable, Sequence
from typing import Any, Literal, cast

from fastapi import APIRouter, Depends, Request
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.core.errors import RevisionConflictError
from ello.db.v2_database import V2Database
from ello.db.v2_models import AppSettingRow
from ello.db.v2_schema import SessionPermissionMode
from ello.repositories.v2.system import AppSettingRepository

from ..deps import require_auth
from ..errors import Fault

type DefaultDeliveryMode = Literal["steer", "queue"]
type NoiseReductionMode = Literal["off", "balanced", "strict"]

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


class AppSettingsView(BaseModel):
    """全局控制面偏好设置只读视图（含乐观锁版本号 `revision`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    continue_threads_after_restart: bool = False
    ghost_suggestions_enabled: bool = True
    suppress_notifications_while_focused: bool = True
    default_delivery_mode: DefaultDeliveryMode = "steer"
    noise_reduction_mode: NoiseReductionMode = "balanced"
    keep_awake: bool = False
    quit_hold: bool = False
    strip_agent_coauthors: bool = True
    fallback_model: str | None = None
    default_permission_mode: SessionPermissionMode = "accept_edits"
    max_global_runs: int = Field(default=6, ge=1, le=64)
    max_runs_per_bot: int = Field(default=3, ge=1, le=32)
    max_background_runs: int = Field(default=2, ge=1, le=16)
    revision: int = Field(default=1, ge=1)
    updated_at: str | None = None


class AppSettingsPatchRequest(BaseModel):
    """`PATCH /v1/settings` 严格更新请求体（禁止未声明字段，支持乐观锁 `expected_revision`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int = Field(ge=1)
    continue_threads_after_restart: bool | None = None
    ghost_suggestions_enabled: bool | None = None
    suppress_notifications_while_focused: bool | None = None
    default_delivery_mode: DefaultDeliveryMode | None = None
    noise_reduction_mode: NoiseReductionMode | None = None
    keep_awake: bool | None = None
    quit_hold: bool | None = None
    strip_agent_coauthors: bool | None = None
    fallback_model: str | None = None
    default_permission_mode: SessionPermissionMode | None = None
    max_global_runs: int | None = Field(default=None, ge=1, le=64)
    max_runs_per_bot: int | None = Field(default=None, ge=1, le=32)
    max_background_runs: int | None = Field(default=None, ge=1, le=16)


def _decode_json(raw: str) -> object:
    try:
        return json.loads(raw)
    except ValueError:
        return None


def _encode_json(value: object) -> str:
    return json.dumps(value, ensure_ascii=False, separators=(",", ":"))


class AppSettingsService:
    """基于 `app_settings` 表的全局偏好设置读写与原子乐观锁服务。"""

    def __init__(self, db: V2Database) -> None:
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

        logger.info("Updated app_settings revision={} keys={}", next_rev, sorted(changes))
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


type AppSettingsServiceProvider = AppSettingsService | Callable[[], AppSettingsService]


def _resolve_settings_service(
    request: Request,
    provider: AppSettingsServiceProvider | None,
) -> AppSettingsService:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "settings_service", None)
    if isinstance(direct, AppSettingsService):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_svc = getattr(cp, "settings_service", None)
    if isinstance(cp_svc, AppSettingsService):
        return cp_svc
    db = getattr(request.app.state, "v2_db", None)
    if isinstance(db, V2Database):
        created = AppSettingsService(db)
        request.app.state.settings_service = created
        return created
    raise Fault(503, "SERVICE_UNAVAILABLE", "AppSettingsService is not configured on app.state.")


def create_settings_router(
    *,
    settings_service: AppSettingsServiceProvider | None = None,
    prefix: str = "",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造可注入 `AppSettingsService` 的全局设置 FastAPI 路由。"""
    effective_deps = list(dependencies) if dependencies is not None else []
    api_router = APIRouter(prefix=prefix, tags=["settings"], dependencies=effective_deps)

    @api_router.get("/settings", response_model=AppSettingsView)
    async def get_settings(request: Request) -> AppSettingsView:
        """读取全局控制面偏好设置与当前乐观锁版本号。"""
        service = _resolve_settings_service(request, settings_service)
        return await service.get_settings()

    @api_router.patch("/settings", response_model=AppSettingsView)
    async def patch_settings(
        request: Request,
        body: AppSettingsPatchRequest,
    ) -> AppSettingsView:
        """按乐观锁 `expected_revision` 原子更新全局控制面偏好设置。"""
        service = _resolve_settings_service(request, settings_service)
        return await service.patch_settings(body)

    return api_router


router = create_settings_router(dependencies=[Depends(require_auth)])

__all__ = [
    "AppSettingsPatchRequest",
    "AppSettingsService",
    "AppSettingsServiceProvider",
    "AppSettingsView",
    "DefaultDeliveryMode",
    "NoiseReductionMode",
    "create_settings_router",
    "router",
]
