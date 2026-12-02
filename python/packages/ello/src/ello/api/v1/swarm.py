# pyright: strict
"""Swarm 任务与 Bot Mailbox 只读查询 FastAPI 路由骨架（供 `#23` 总装配直接挂载）。"""

from __future__ import annotations

from collections.abc import Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Depends, Path, Query, Request
from pydantic import BaseModel, ConfigDict

from ello.core.errors import DomainError
from ello.db.v2_schema import BotMessageKind, BotMessageStatus, SwarmTaskStatus
from ello.services.swarm import BotMessageView, MailboxService, SwarmService, SwarmTaskView

from ..deps import require_auth
from ..errors import Fault, JSONResponse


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


def get_swarm_service(request: Request) -> SwarmService:
    """从 `app.state.swarm_service` 解析 Swarm 服务实例。"""
    service = getattr(request.app.state, "swarm_service", None)
    if not isinstance(service, SwarmService):
        raise Fault(503, "B2012", "Swarm service is not configured on app.state.")
    return service


def get_mailbox_service(request: Request) -> MailboxService:
    """从 `app.state.mailbox_service` 解析 Bot Mailbox 服务实例。"""
    service = getattr(request.app.state, "mailbox_service", None)
    if not isinstance(service, MailboxService):
        raise Fault(503, "B2012", "Mailbox service is not configured on app.state.")
    return service


def _parse_offset_cursor(cursor: str | None) -> int:
    if cursor is None or not cursor.strip():
        return 0
    try:
        offset = int(cursor.strip())
    except ValueError as exc:
        raise Fault(400, "A0004", f"Invalid pagination cursor: {cursor!r}") from exc
    if offset < 0:
        raise Fault(400, "A0004", "Pagination cursor must be >= 0.")
    return offset


def _domain_error_response(exc: DomainError) -> JSONResponse:
    return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())


async def _list_swarm_tasks(
    swarm_id: Annotated[str, Path(min_length=1)],
    service: Annotated[SwarmService, Depends(get_swarm_service)],
    status: Annotated[SwarmTaskStatus | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> SwarmTaskListResponse | JSONResponse:
    """只读分页查询指定 Swarm 下的全部任务（内容已脱敏）。"""
    offset = _parse_offset_cursor(cursor)
    try:
        rows = await service.list_tasks(swarm_id, status=status, limit=limit + 1, offset=offset)
    except DomainError as exc:
        return _domain_error_response(exc)
    has_more = len(rows) > limit
    page = rows[:limit]
    next_cursor = str(offset + limit) if has_more else None
    return SwarmTaskListResponse(items=page, next_cursor=next_cursor, has_more=has_more)


async def _list_swarm_messages(
    swarm_id: Annotated[str, Path(min_length=1)],
    service: Annotated[MailboxService, Depends(get_mailbox_service)],
    thread_id: Annotated[str | None, Query()] = None,
    kind: Annotated[BotMessageKind | None, Query()] = None,
    status: Annotated[BotMessageStatus | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> SwarmMessageListResponse | JSONResponse:
    """只读分页查询指定 Swarm 下的 Bot Mailbox 消息流水（内容已脱敏）。"""
    offset = _parse_offset_cursor(cursor)
    try:
        rows = await service.list_swarm_messages(
            swarm_id,
            thread_id=thread_id,
            kind=kind,
            status=status,
            limit=limit + 1,
            offset=offset,
        )
    except DomainError as exc:
        return _domain_error_response(exc)
    has_more = len(rows) > limit
    page = rows[:limit]
    next_cursor = str(offset + limit) if has_more else None
    return SwarmMessageListResponse(items=page, next_cursor=next_cursor, has_more=has_more)


def create_swarm_router(
    *,
    prefix: str = "/swarms",
    dependencies: Sequence[Any] = (),
) -> APIRouter:
    """构造只读 Swarm 任务与 Bot Mailbox 查询 FastAPI 路由器。"""
    swarm_router = APIRouter(prefix=prefix, tags=["swarm"], dependencies=list(dependencies))
    swarm_router.add_api_route(
        "/{swarm_id}/tasks",
        _list_swarm_tasks,
        methods=["GET"],
        response_model=SwarmTaskListResponse,
    )
    swarm_router.add_api_route(
        "/{swarm_id}/messages",
        _list_swarm_messages,
        methods=["GET"],
        response_model=SwarmMessageListResponse,
    )
    return swarm_router


router = create_swarm_router(dependencies=[Depends(require_auth)])

__all__ = [
    "SwarmMessageListResponse",
    "SwarmTaskListResponse",
    "create_swarm_router",
    "get_mailbox_service",
    "get_swarm_service",
    "router",
]
