# pyright: strict
"""全局增量事件流与兜底轮询路由（`GET /v1/events/stream`、`GET /v1/events/changes`）。"""

from __future__ import annotations

from collections.abc import AsyncIterator
from typing import Annotated

from fastapi import APIRouter, Depends, Header, Query
from fastapi.responses import StreamingResponse

from ello.api.deps import (
    DatabaseDep,
    DeviceAuthServiceDep,
    OptionalAuthPrincipalDep,
    RealtimeHubDep,
    require_auth,
    require_stream_auth,
)
from ello.core.logging import log
from ello.schemas.events import ChangeEventsResponse
from ello.services.auth import DeviceAuthService
from ello.services.realtime import ChangeEventRepository, RealtimeHub


def _parse_after_cursor(header_val: str | None, query_val: int | None) -> int | None:
    if header_val is not None and header_val.strip():
        try:
            parsed = int(header_val.strip())
            if parsed >= 0:
                return parsed
        except ValueError:
            return None
    return query_val


async def _iter_global_sse_frames(
    hub: RealtimeHub,
    cursor: int | None,
    *,
    device_auth: DeviceAuthService,
    device_id: str | None,
) -> AsyncIterator[str]:
    log.debug("全局 SSE 订阅建立", event_name="global_sse_attached", after_seq=cursor, device_id=device_id)
    with device_auth.track_sse_connection(device_id):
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
    return await ChangeEventRepository(db).list_changes_page(after=after, limit=limit)


@router.get("/events/stream", dependencies=[Depends(require_stream_auth)])
async def stream_events(
    hub: RealtimeHubDep,
    device_auth: DeviceAuthServiceDep,
    principal: OptionalAuthPrincipalDep,
    last_event_id_header: Annotated[str | None, Header(alias="Last-Event-ID")] = None,
    after: Annotated[int | None, Query(ge=0)] = None,
) -> StreamingResponse:
    """全局增量 Delta SSE 流，支持 `Last-Event-ID` 断点续传、窗口裁剪重同步与心跳。"""
    cursor = _parse_after_cursor(last_event_id_header, after)
    device_id = principal.device_id if principal is not None else None
    return StreamingResponse(
        _iter_global_sse_frames(hub, cursor, device_auth=device_auth, device_id=device_id),
        media_type="text/event-stream",
        headers={
            "Cache-Control": "no-cache",
            "X-Accel-Buffering": "no",
        },
    )


__all__ = ["router"]
