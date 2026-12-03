# pyright: strict
"""全局增量事件流与兜底轮询 HTTP DTO（`/v1/events/changes`、`/v1/events/stream`）。"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, JsonValue


class ChangeEventItem(BaseModel):
    """单条全局实体增量变更记录（纯 string、UTC ISO 8601）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    seq: int = Field(ge=1)
    entity: str
    action: str
    entity_id: str
    scope: dict[str, JsonValue] = Field(default_factory=dict)
    revision: int | None = None
    patch: dict[str, JsonValue] | None = None
    created_at: str


class ChangeEventsResponse(BaseModel):
    """`GET /v1/events/changes` 增量拉取兜底响应。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: tuple[ChangeEventItem, ...]
    latest_seq: int = Field(ge=0)
    has_more: bool
    resync_required: bool = False


__all__ = [
    "ChangeEventItem",
    "ChangeEventsResponse",
]
