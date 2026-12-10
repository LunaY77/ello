# pyright: strict
"""Swarm 任务与 Bot Mailbox 只读查询 FastAPI 路由（`/v1/swarms/*`）。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Depends, Path, Query

from ello.api.deps import MailboxServiceDep, SwarmServiceDep, require_auth
from ello.core.errors import InvalidRequestError
from ello.models.enums import BotMessageKind, BotMessageStatus, SwarmTaskStatus
from ello.schemas.swarm import SwarmMessageListResponse, SwarmTaskListResponse


def _parse_offset_cursor(cursor: str | None) -> int:
    if cursor is None or not cursor.strip():
        return 0
    try:
        offset = int(cursor.strip())
    except ValueError as exc:
        raise InvalidRequestError(f"Invalid pagination cursor: {cursor!r}") from exc
    if offset < 0:
        raise InvalidRequestError("Pagination cursor must be >= 0.")
    return offset


router = APIRouter(prefix="/swarms", tags=["swarm"], dependencies=[Depends(require_auth)])


@router.get("/{swarm_id}/tasks", response_model=SwarmTaskListResponse)
async def list_swarm_tasks(
    swarm_id: Annotated[str, Path(min_length=1)],
    service: SwarmServiceDep,
    status: Annotated[SwarmTaskStatus | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> SwarmTaskListResponse:
    """只读分页查询指定 Swarm 下的全部任务（内容已脱敏）。"""
    offset = _parse_offset_cursor(cursor)
    rows = await service.list_tasks(swarm_id, status=status, limit=limit + 1, offset=offset)
    has_more = len(rows) > limit
    page = rows[:limit]
    next_cursor = str(offset + limit) if has_more else None
    return SwarmTaskListResponse(items=page, next_cursor=next_cursor, has_more=has_more)


@router.get("/{swarm_id}/messages", response_model=SwarmMessageListResponse)
async def list_swarm_messages(
    swarm_id: Annotated[str, Path(min_length=1)],
    service: MailboxServiceDep,
    thread_id: Annotated[str | None, Query()] = None,
    kind: Annotated[BotMessageKind | None, Query()] = None,
    status: Annotated[BotMessageStatus | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> SwarmMessageListResponse:
    """只读分页查询指定 Swarm 下的 Bot Mailbox 消息流水（内容已脱敏）。"""
    offset = _parse_offset_cursor(cursor)
    rows = await service.list_swarm_messages(
        swarm_id,
        thread_id=thread_id,
        kind=kind,
        status=status,
        limit=limit + 1,
        offset=offset,
    )
    has_more = len(rows) > limit
    page = rows[:limit]
    next_cursor = str(offset + limit) if has_more else None
    return SwarmMessageListResponse(items=page, next_cursor=next_cursor, has_more=has_more)


__all__ = ["router"]
