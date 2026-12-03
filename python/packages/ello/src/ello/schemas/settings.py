# pyright: strict
"""全局偏好设置 HTTP DTO（`GET /v1/settings`、`PATCH /v1/settings`）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from ello.models.enums import SessionPermissionMode

type DefaultDeliveryMode = Literal["steer", "queue"]
type NoiseReductionMode = Literal["off", "balanced", "strict"]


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


__all__ = [
    "AppSettingsPatchRequest",
    "AppSettingsView",
    "DefaultDeliveryMode",
    "NoiseReductionMode",
]
