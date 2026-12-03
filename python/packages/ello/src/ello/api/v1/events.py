# pyright: strict
"""全局增量事件流与兜底轮询路由（`GET /v1/events/stream`、`GET /v1/events/changes`）。"""

from __future__ import annotations

import json
from collections.abc import AsyncIterator
from typing import Annotated, cast

from fastapi import APIRouter, Depends, Header, Query
from fastapi.responses import StreamingResponse
from pydantic import JsonValue

from ello.api.deps import DatabaseDep, RealtimeHubDep, require_auth, require_stream_auth
from ello.core.logging import log
from ello.models import ChangeEventRow
from ello.schemas.events import ChangeEventItem, ChangeEventsResponse
from ello.services.realtime import ChangeEventRepository, RealtimeHub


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


async def _iter_global_sse_frames(hub: RealtimeHub, cursor: int | None) -> AsyncIterator[str]:
    log.debug("全局 SSE 订阅建立", event_name="global_sse_attached", after_seq=cursor)
    async for frame in hub.stream_global_sse(last_event_id=cursor):
        yield frame


router = APIRouter(tags=["events"])


@router.get("/events/changes", response_model=ChangeEventsResponse, dependencies=[Depends(require_auth)])
async def list_changes(
    db: DatabaseDep,
    after: Annotated[int, Query(ge=0)] = 0,
    limit: Annotated[int, Query(ge=1, le=500)] = 200,
) -> ChangeEventsResponse:
    """按自增序号增量拉取 `change_events`（供非流式调用方与离线补偿）。"""
    repo = ChangeEventRepository(db)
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


@router.get("/events/stream", dependencies=[Depends(require_stream_auth)])
async def stream_events(
    hub: RealtimeHubDep,
    last_event_id_header: Annotated[str | None, Header(alias="Last-Event-ID")] = None,
    after: Annotated[int | None, Query(ge=0)] = None,
) -> StreamingResponse:
    """全局增量 Delta SSE 流，支持 `Last-Event-ID` 断点续传、窗口裁剪重同步与心跳。"""
    cursor = _parse_after_cursor(last_event_id_header, after)
    return StreamingResponse(
        _iter_global_sse_frames(hub, cursor),
        media_type="text/event-stream",
        headers={
            "Cache-Control": "no-cache",
            "X-Accel-Buffering": "no",
        },
    )


__all__ = ["router"]
