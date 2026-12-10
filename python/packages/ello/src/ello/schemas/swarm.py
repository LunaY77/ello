# pyright: strict
"""Swarm 任务与 Bot Mailbox 只读查询 HTTP DTO（`/v1/swarms/*`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict

from ello.models.enums import BotMessageKind, BotMessageStatus, SwarmTaskStatus
from ello.services.swarm import BotMessageView, SwarmTaskView


class SwarmTaskListResponse(BaseModel):
    """`GET /v1/swarms/{swarm_id}/tasks` 游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[SwarmTaskView]
    next_cursor: str | None = None
    has_more: bool = False


class SwarmMessageListResponse(BaseModel):
    """`GET /v1/swarms/{swarm_id}/messages` 游标分页响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[BotMessageView]
    next_cursor: str | None = None
    has_more: bool = False


__all__ = [
    "BotMessageKind",
    "BotMessageStatus",
    "SwarmMessageListResponse",
    "SwarmTaskListResponse",
    "SwarmTaskStatus",
]
