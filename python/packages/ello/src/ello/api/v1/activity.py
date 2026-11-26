"""任务、定时器、跨会话待发送队列与变更长轮询路由。"""

import asyncio
from typing import Annotated, Any

from fastapi import APIRouter, Depends, Path, Query

from ello.db import Database
from ello.repositories import ChangeRepository, EventRepository, OutboxRepository, RunRepository, TimerRepository
from ello.services.shell import Shell
from ello.services.timers import TimerConflict

from ..deps import (
    get_change_repo,
    get_db,
    get_event_repo,
    get_outbox_repo,
    get_run_repo,
    get_shell,
    get_timer_repo,
    require_auth,
)
from ..errors import ErrorResponse, Fault
from ..pagination import decode_int_cursor, decode_pair_cursor, encode_cursor
from ..schemas import (
    ChangesResponse,
    OutboxListResponse,
    OutboxResolveRequest,
    OutboxWithSessionItem,
    RunCancelResponse,
    RunListResponse,
    TimerCancelResponse,
    TimerItem,
    TimerListResponse,
    TimerPatchRequest,
)
from ..serializers import serialize_outbox, serialize_timer

router = APIRouter(tags=["activity"], dependencies=[Depends(require_auth)])

_RUN_STATUSES = frozenset({"running", "completed", "failed", "cancelled", "interrupted"})
_TIMER_STATUSES = frozenset({"active", "paused", "done", "cancelled"})
_TIMER_KINDS = frozenset({"followup", "schedule"})
_OUTBOX_KINDS = frozenset({"reply", "message", "proactive", "notice", "approval"})
_OUTBOX_STATUSES = frozenset({"pending", "sent", "dead", "uncertain", "cancelled"})


def _parse_timer_statuses(raw: list[str] | None) -> list[str] | None:
    if not raw:
        return None
    values: list[str] = []
    for item in raw:
        for part in item.split(","):
            token = part.strip()
            if not token or token not in _TIMER_STATUSES:
                raise Fault(400, "A0004", "Invalid timer status")
            values.append(token)
    return values


@router.get("/runs", response_model=RunListResponse)
async def list_runs(
    run_repo: Annotated[RunRepository, Depends(get_run_repo)],
    event_repo: Annotated[EventRepository, Depends(get_event_repo)],
    status: Annotated[str | None, Query()] = None,
    session: Annotated[str | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> dict[str, Any]:
    """分页查询运行记录视图，附带触发事件类型。"""
    if status is not None and status not in _RUN_STATUSES:
        raise Fault(400, "A0004", "Invalid run status")
    decoded_cursor = decode_pair_cursor(cursor)
    rows = await run_repo.list_views(status=status, session_id=session, cursor=decoded_cursor, limit=limit)
    items = rows[:limit]
    for item in items:
        item["trigger_kinds"] = await event_repo.list_kinds_for_run(item["id"])
    next_cur = encode_cursor(items[-1]["started_at"], items[-1]["id"]) if len(rows) > limit else None
    return {"items": items, "next_cursor": next_cur}


@router.post(
    "/runs/{rid}/cancel",
    response_model=RunCancelResponse,
    responses={404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def cancel_run(
    rid: str,
    shell: Annotated[Shell, Depends(get_shell)],
    run_repo: Annotated[RunRepository, Depends(get_run_repo)],
) -> dict[str, bool]:
    """取消指定运行；不存在返回 404，已结束返回 409。"""
    row = await run_repo.get(rid)
    if row is None:
        raise Fault(404, "A0007", "Run not found")
    if row.status != "running" or not await shell.worker.cancel(rid):
        raise Fault(409, "A0006", "Run already ended")
    return {"cancelled": True}


@router.get("/timers", response_model=TimerListResponse)
async def list_timers(
    shell: Annotated[Shell, Depends(get_shell)],
    timer_repo: Annotated[TimerRepository, Depends(get_timer_repo)],
    status: Annotated[list[str] | None, Query()] = None,
    kind: Annotated[str | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> dict[str, Any]:
    """分页查询定时器，支持多状态筛选（逗号分隔或重复参数）。"""
    statuses = _parse_timer_statuses(status)
    if kind is not None and kind not in _TIMER_KINDS:
        raise Fault(400, "A0004", "Invalid timer kind")
    decoded_cursor = decode_int_cursor(cursor)
    rows = await timer_repo.list_views(statuses=statuses, kind=kind, cursor=decoded_cursor, limit=limit)
    items = [serialize_timer(row, shell) for row in rows[:limit]]
    next_cur = encode_cursor(items[-1]["id"]) if len(rows) > limit else None
    return {"items": items, "next_cursor": next_cur}


@router.patch(
    "/timers/{tid}",
    response_model=TimerItem,
    responses={404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def patch_timer(
    tid: Annotated[int, Path(ge=0)],
    payload: TimerPatchRequest,
    shell: Annotated[Shell, Depends(get_shell)],
    timer_repo: Annotated[TimerRepository, Depends(get_timer_repo)],
) -> dict[str, Any]:
    """暂停或恢复定时器。"""
    try:
        await shell.timers.change(tid, payload.status)
    except KeyError as exc:
        raise Fault(404, "A0007", "Timer not found") from exc
    except TimerConflict as exc:
        raise Fault(409, "A0006", str(exc)) from exc
    row = await timer_repo.get(tid)
    if row is None:
        raise Fault(404, "A0007", "Timer not found")
    return serialize_timer(row, shell)


@router.delete(
    "/timers/{tid}",
    response_model=TimerCancelResponse,
    responses={404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def delete_timer(
    tid: Annotated[int, Path(ge=0)],
    shell: Annotated[Shell, Depends(get_shell)],
) -> dict[str, Any]:
    """取消定时器（行不删除，状态置为 cancelled）。"""
    try:
        await shell.timers.change(tid, "cancelled")
    except KeyError as exc:
        raise Fault(404, "A0007", "Timer not found") from exc
    except TimerConflict as exc:
        raise Fault(409, "A0006", str(exc)) from exc
    return {"id": tid, "status": "cancelled"}


@router.get("/outbox", response_model=OutboxListResponse)
async def list_outbox(
    outbox_repo: Annotated[OutboxRepository, Depends(get_outbox_repo)],
    kind: Annotated[str | None, Query()] = None,
    status: Annotated[str | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> dict[str, Any]:
    """分页查询跨会话待发送队列视图。"""
    if kind is not None and kind not in _OUTBOX_KINDS:
        raise Fault(400, "A0004", "Invalid outbox kind")
    if status is not None and status not in _OUTBOX_STATUSES:
        raise Fault(400, "A0004", "Invalid outbox status")
    decoded_cursor = decode_int_cursor(cursor)
    rows = await outbox_repo.list_views(kind=kind, status=status, cursor=decoded_cursor, limit=limit)
    items = [serialize_outbox(row, parts, include_session=True) for row, parts in rows[:limit]]
    next_cur = encode_cursor(items[-1]["id"]) if len(rows) > limit else None
    return {"items": items, "next_cursor": next_cur}


@router.post(
    "/outbox/{oid}/resolve",
    response_model=OutboxWithSessionItem,
    responses={404: {"model": ErrorResponse}, 409: {"model": ErrorResponse}},
)
async def resolve_outbox(
    oid: Annotated[int, Path(ge=0)],
    payload: OutboxResolveRequest,
    shell: Annotated[Shell, Depends(get_shell)],
    outbox_repo: Annotated[OutboxRepository, Depends(get_outbox_repo)],
) -> dict[str, Any]:
    """人工核对 uncertain 待发送队列记录（mark_sent 或 resend）。"""
    try:
        updated = await shell.outbox.resolve(oid, payload.action == "mark_sent")
    except KeyError as exc:
        raise Fault(404, "A0007", "Outbox entry not found") from exc
    if not updated:
        raise Fault(409, "A0006", "Delivery is not uncertain")
    pair = await outbox_repo.get_with_parts(oid)
    if pair is None:
        raise Fault(404, "A0007", "Outbox entry not found")
    return serialize_outbox(pair[0], pair[1], include_session=True)


@router.get("/changes", response_model=ChangesResponse)
async def poll_changes(
    db: Annotated[Database, Depends(get_db)],
    change_repo: Annotated[ChangeRepository, Depends(get_change_repo)],
    after: Annotated[int, Query(ge=0)] = 0,
    wait: Annotated[int, Query(ge=0, le=25)] = 25,
) -> dict[str, Any]:
    """长轮询控制面变更流水，按 (entity, entity_id) 去重返回最新变更。"""
    deadline = asyncio.get_running_loop().time() + wait
    while True:
        # 在查询 DB 前先捕获当前轮次的唤醒事件，避免查询期间 publish 丢失唤醒。
        changed = db.event_bus.changed
        lo, hi = await change_repo.get_bounds()
        reset = after != 0 and (after > hi or after < (lo - 1 if lo else hi))
        if reset or hi > after:
            rows = await change_repo.list_after(after) if after and not reset else []
            unique = {(row["entity"], row["entity_id"]): row for row in rows}
            return {
                "seq": rows[-1]["seq"] if rows else hi,
                "reset": reset,
                "changes": sorted(unique.values(), key=lambda change: change["seq"]),
            }
        try:
            async with asyncio.timeout_at(deadline):
                await changed.wait()
        except TimeoutError:
            return {"seq": hi, "reset": False, "changes": []}
