# pyright: strict
"""全局增量事件流与兜底轮询路由（`GET /v1/events/stream`、`GET /v1/events/changes`）。"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator, Callable, Sequence
from typing import Annotated, Any, cast

from fastapi import APIRouter, Depends, Header, Query, Request
from fastapi.responses import StreamingResponse
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.db.v2_database import V2Database
from ello.db.v2_models import ChangeEventRow
from ello.realtime import RealtimeHub
from ello.repositories.v2.system import ChangeEventRepository

from ..deps import require_auth, require_stream_auth
from ..errors import Fault

type RealtimeHubProvider = RealtimeHub | Callable[[], RealtimeHub]
type V2DbProvider = V2Database | Callable[[], V2Database]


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


def _decode_json_dict(raw: str | None) -> dict[str, JsonValue] | None:
    if raw is None:
        return None
    try:
        loaded = json.loads(raw)
    except ValueError:
        return None
    if isinstance(loaded, dict):
        return cast(dict[str, JsonValue], loaded)
    return None


def _row_to_item(row: ChangeEventRow) -> ChangeEventItem:
    return ChangeEventItem(
        seq=row.seq,
        entity=row.entity,
        action=row.action,
        entity_id=row.entity_id,
        scope=_decode_json_dict(row.scope_json) or {},
        revision=row.revision,
        patch=_decode_json_dict(row.patch_json),
        created_at=row.created_at,
    )


def _parse_after_cursor(header_val: str | None, query_val: int | None) -> int | None:
    if header_val is not None and header_val.strip():
        try:
            parsed = int(header_val.strip())
            if parsed >= 0:
                return parsed
        except ValueError:
            return None
    return query_val


def _resolve_realtime_hub(request: Request, provider: RealtimeHubProvider | None) -> RealtimeHub:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "realtime_hub", None)
    if isinstance(direct, RealtimeHub):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_hub = getattr(cp, "realtime_hub", None)
    if isinstance(cp_hub, RealtimeHub):
        return cp_hub
    raise Fault(503, "SERVICE_UNAVAILABLE", "RealtimeHub is not configured on app.state.")


def _resolve_v2_db(request: Request, provider: V2DbProvider | None) -> V2Database | None:
    if provider is not None:
        return provider() if callable(provider) else provider
    direct = getattr(request.app.state, "v2_db", None)
    if isinstance(direct, V2Database):
        return direct
    cp = getattr(request.app.state, "control_plane", None)
    cp_db = getattr(cp, "db", None)
    return cp_db if isinstance(cp_db, V2Database) else None


async def _iter_global_sse_frames(
    hub: RealtimeHub,
    cursor: int | None,
) -> AsyncIterator[str]:
    logger.debug("Global SSE subscriber attached after_seq={}", cursor)
    async for frame in hub.stream_global_sse(last_event_id=cursor):
        yield frame


def create_events_router(
    *,
    realtime_hub: RealtimeHubProvider | None = None,
    db: V2DbProvider | None = None,
    prefix: str = "",
    dependencies: Sequence[Any] | None = None,
    stream_dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造全局增量 SSE（`GET /v1/events/stream`）与兜底拉取（`GET /v1/events/changes`）路由。"""
    http_deps = list(dependencies) if dependencies is not None else []
    sse_deps = list(stream_dependencies) if stream_dependencies is not None else http_deps
    api_router = APIRouter(prefix=prefix, tags=["events"])

    @api_router.get("/events/changes", response_model=ChangeEventsResponse, dependencies=http_deps)
    async def list_changes(
        request: Request,
        after: Annotated[int, Query(ge=0)] = 0,
        limit: Annotated[int, Query(ge=1, le=500)] = 200,
    ) -> ChangeEventsResponse:
        """按自增序号增量拉取 `change_events`（供非流式调用方与离线补偿）。"""
        v2_db = _resolve_v2_db(request, db)
        if v2_db is None:
            raise Fault(503, "SERVICE_UNAVAILABLE", "V2Database is not configured on app.state.")
        repo = ChangeEventRepository(v2_db)
        earliest = await repo.earliest_seq()
        latest = await repo.latest_seq()
        resync_required = after > 0 and earliest is not None and earliest > after + 1
        rows = await repo.list_after(after, limit=limit + 1)
        has_more = len(rows) > limit
        page = rows[:limit]
        return ChangeEventsResponse(
            items=tuple(_row_to_item(row) for row in page),
            latest_seq=latest,
            has_more=has_more,
            resync_required=resync_required,
        )

    @api_router.get("/events/stream", dependencies=sse_deps)
    async def stream_events(
        request: Request,
        last_event_id_header: Annotated[str | None, Header(alias="Last-Event-ID")] = None,
        after: Annotated[int | None, Query(ge=0)] = None,
    ) -> StreamingResponse:
        """全局增量 Delta SSE 流，支持 `Last-Event-ID` 断点续传、窗口裁剪重同步与心跳。"""
        hub = _resolve_realtime_hub(request, realtime_hub)
        cursor = _parse_after_cursor(last_event_id_header, after)
        return StreamingResponse(
            _iter_global_sse_frames(hub, cursor),
            media_type="text/event-stream",
            headers={
                "Cache-Control": "no-cache",
                "X-Accel-Buffering": "no",
            },
        )

    return api_router


router = create_events_router(
    dependencies=[Depends(require_auth)],
    stream_dependencies=[Depends(require_stream_auth)],
)

__all__ = [
    "ChangeEventItem",
    "ChangeEventsResponse",
    "RealtimeHubProvider",
    "V2DbProvider",
    "create_events_router",
    "router",
]
