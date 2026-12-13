# pyright: strict
"""可插拔连接器控制面 HTTP DTO（`/v1/connectors/*`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field

from ello.services.connectors import (
    AdapterProbeResult,
    BotAclEntryView,
    ConnectorView,
    CreateConnectorInput,
    UpdateConnectorInput,
    WhitelistMemberInput,
    WhitelistMemberView,
)
from ello.services.github.models import GitHubConnectorStatusView


class GitHubWebhookResponse(BaseModel):
    """直连 GitHub Webhook 接入响应（`POST /v1/connectors/{cid}/webhooks/github`）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    accepted: bool
    duplicate: bool = False
    delivery_id: str
    github_event: str
    emitted_count: int = Field(default=0, ge=0)


class ConnectorListResponse(BaseModel):
    """连接器游标分页列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[ConnectorView, ...]
    next_cursor: str | None = None
    has_more: bool = False


class WhitelistListResponse(BaseModel):
    """连接器白名单成员列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[WhitelistMemberView, ...]


class BotAclGrantRequest(BaseModel):
    """为连接器授予指定 Bot 路由访问权限的严格请求体。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    bot_id: str = Field(min_length=1, max_length=64)


class BotAclListResponse(BaseModel):
    """连接器已授权 Bot 列表响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[BotAclEntryView, ...]


__all__ = [
    "AdapterProbeResult",
    "BotAclEntryView",
    "BotAclGrantRequest",
    "BotAclListResponse",
    "ConnectorListResponse",
    "ConnectorView",
    "CreateConnectorInput",
    "GitHubConnectorStatusView",
    "GitHubWebhookResponse",
    "UpdateConnectorInput",
    "WhitelistListResponse",
    "WhitelistMemberInput",
    "WhitelistMemberView",
]
