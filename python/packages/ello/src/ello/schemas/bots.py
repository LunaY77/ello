# pyright: strict
"""多 Bot 控制面 HTTP DTO（`/v1/bots/*`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field

from ello.models.enums import ProjectAccessRole
from ello.services.bots import (
    BotDeleteMode,
    BotDetailView,
    BotPage,
    BotProjectGrant,
    BotView,
    CreateBotInput,
    DeleteBotResult,
    UpdateBotInput,
)
from ello.services.sessions import HomeSessionResetRequest, HomeSessionResetResponse


class BotActionRequest(BaseModel):
    """Bot 状态切换动作（pause / resume / mute / unmute）可选乐观锁请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    expected_revision: int | None = Field(default=None, ge=1)


class BotProjectGrantRequest(BaseModel):
    """为 Bot 授予或更新项目访问权限的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    access_role: ProjectAccessRole = "member"


class BotProjectListResponse(BaseModel):
    """指定 Bot 获权访问的项目列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[BotProjectGrant, ...]


__all__ = [
    "BotActionRequest",
    "BotDeleteMode",
    "BotDetailView",
    "BotPage",
    "BotProjectGrant",
    "BotProjectGrantRequest",
    "BotProjectListResponse",
    "BotView",
    "CreateBotInput",
    "DeleteBotResult",
    "HomeSessionResetRequest",
    "HomeSessionResetResponse",
    "ProjectAccessRole",
    "UpdateBotInput",
]
