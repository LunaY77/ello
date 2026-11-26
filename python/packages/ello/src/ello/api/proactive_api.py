"""运行、定时器和跨会话的发件箱视图。"""

import base64
from typing import Any, Literal

from starlette.requests import Request
from starlette.routing import Route

from ello.db import OutboxPart, OutboxRow, Timer
from ello.repositories import ApprovalRepository, EventRepository, OutboxRepository, RunRepository, TimerRepository
from ello.services.permissions import AlreadyAnswered
from ello.services.shell import Shell
from ello.services.timers import TimerConflict

from .api import Fault, JSONResponse, body, integer


def _serialize_outbox_with_parts(row: OutboxRow, parts: list[OutboxPart]) -> dict[str, Any]:
    return {
        "id": row.id,
        "kind": row.kind,
        "channel": row.channel,
        "text": row.text,
        "status": row.status,
        "not_before": row.not_before,
        "attempts": row.attempts,
        "error": row.error,
        "created_at": row.created_at,
        "sent_at": row.sent_at,
        "run_id": row.run_id,
        "session_id": row.session_id,
        "parts": [
            {"part": p.part, "status": p.status, "sending_at": p.sending_at, "sent_at": p.sent_at} for p in parts
        ],
    }


def _serialize_timer(row: Timer, shell: Shell) -> dict[str, Any]:
    return {
        "id": row.id,
        "kind": row.kind,
        "name": row.name,
        "prompt": row.prompt,
        "cron": row.cron,
        "timezone": row.timezone,
        "next_fire_at": row.next_fire_at,
        "status": row.status,
        "created_by": row.created_by,
        "session_id": row.session_id,
        "last_fired_at": row.last_fired_at,
        "skipped": row.skipped,
        "created_at": row.created_at,
        "next_fire_local": shell.timers.local(row),
    }


def _decode_cursor_parts(cursor: str | None, count: int) -> list[str] | None:
    if not cursor:
        return None
    try:
        values = base64.b64decode(cursor, altchars=b"-_", validate=True).decode().split("|")
    except ValueError:
        raise Fault() from None
    if len(values) != count:
        raise Fault()
    return values


def _decode_int_cursor(cursor: str | None) -> int | None:
    values = _decode_cursor_parts(cursor, 1)
    return integer(values[0], 0) if values is not None else None


def _decode_pair_cursor(cursor: str | None) -> tuple[str, str] | None:
    values = _decode_cursor_parts(cursor, 2)
    return (values[0], values[1]) if values is not None else None


def _encode_cursor(*parts: object) -> str:
    return base64.urlsafe_b64encode("|".join(str(p) for p in parts).encode()).decode()


class _ProactiveHandlers:
    def __init__(self, shell: Shell) -> None:
        self.shell = shell
        db = shell.db
        self.approval_repo = ApprovalRepository(db)
        self.run_repo = RunRepository(db)
        self.event_repo = EventRepository(db)
        self.timer_repo = TimerRepository(db)
        self.outbox_repo = OutboxRepository(db)

    async def approvals(self, r: Request) -> JSONResponse:
        q = r.query_params
        status = q.get("status")
        allowed_statuses = ("pending", "allowed", "denied", "executing", "executed", "failed", "uncertain")
        if status is not None and status not in allowed_statuses:
            raise Fault()
        cursor = _decode_int_cursor(q.get("cursor"))
        limit = integer(q.get("limit"), 50, 200, 1)
        rows = await self.approval_repo.list_views(status=status, cursor=cursor, limit=limit)
        items = rows[:limit]
        next_cur = _encode_cursor(items[-1]["id"]) if len(rows) > limit else None
        return JSONResponse({"items": items, "next_cursor": next_cur})

    async def answer(self, r: Request) -> JSONResponse:
        aid = integer(r.path_params["aid"], 0)
        data = await body(r)
        if set(data) != {"decision"} or data["decision"] not in ("allow", "deny"):
            raise Fault()
        try:
            await self.shell.approvals.answer(aid, data["decision"] == "allow", "app")
        except KeyError:
            raise Fault(404, "A0007", "审批编号不存在") from None
        except AlreadyAnswered:
            raise Fault(409, "B2013", "审批已经回答") from None
        view = await self.approval_repo.get_view(aid)
        if view is None:
            raise Fault(404, "A0007", "审批编号不存在")
        return JSONResponse(view)

    async def runs(self, r: Request) -> JSONResponse:
        q = r.query_params
        status = q.get("status")
        if status is not None and status not in ("running", "completed", "failed", "cancelled", "interrupted"):
            raise Fault()
        session_id = q.get("session")
        cursor = _decode_pair_cursor(q.get("cursor"))
        limit = integer(q.get("limit"), 50, 200, 1)
        rows = await self.run_repo.list_views(status=status, session_id=session_id, cursor=cursor, limit=limit)
        items = rows[:limit]
        for item in items:
            item["trigger_kinds"] = await self.event_repo.list_kinds_for_run(item["id"])
        next_cur = _encode_cursor(items[-1]["started_at"], items[-1]["id"]) if len(rows) > limit else None
        return JSONResponse({"items": items, "next_cursor": next_cur})

    async def cancel(self, r: Request) -> JSONResponse:
        rid = r.path_params["rid"]
        row = await self.run_repo.get(rid)
        if row is None:
            raise Fault(404, "A0007", "Run not found")
        if row.status != "running" or not await self.shell.worker.cancel(rid):
            raise Fault(409, "A0006", "Run already ended")
        return JSONResponse({"cancelled": True})

    async def timers(self, r: Request) -> JSONResponse:
        q = r.query_params
        status = q.get("status")
        if status is not None and status not in ("active", "paused", "done", "cancelled"):
            raise Fault()
        kind = q.get("kind")
        if kind is not None and kind not in ("followup", "schedule"):
            raise Fault()
        cursor = _decode_int_cursor(q.get("cursor"))
        limit = integer(q.get("limit"), 50, 200, 1)
        rows = await self.timer_repo.list_views(status=status, kind=kind, cursor=cursor, limit=limit)
        items = [_serialize_timer(row, self.shell) for row in rows[:limit]]
        next_cur = _encode_cursor(items[-1]["id"]) if len(rows) > limit else None
        return JSONResponse({"items": items, "next_cursor": next_cur})

    async def change(self, r: Request) -> JSONResponse:
        tid = integer(r.path_params["tid"], 0)
        status: Literal["cancelled", "paused", "active"] = "cancelled"
        if r.method == "PATCH":
            data = await body(r)
            if set(data) != {"status"} or data["status"] not in ("paused", "active"):
                raise Fault()
            status = data["status"]
        try:
            await self.shell.timers.change(tid, status)
        except KeyError:
            raise Fault(404, "A0007", "Timer not found") from None
        except TimerConflict as exc:
            raise Fault(409, "A0006", str(exc)) from None
        if status == "cancelled":
            return JSONResponse({"id": tid, "status": status})
        row = await self.timer_repo.get(tid)
        if row is None:
            raise Fault(404, "A0007", "Timer not found")
        return JSONResponse(_serialize_timer(row, self.shell))

    async def messages(self, r: Request) -> JSONResponse:
        q = r.query_params
        kind = q.get("kind")
        if kind is not None and kind not in ("reply", "message", "proactive", "notice", "approval"):
            raise Fault()
        status = q.get("status")
        if status is not None and status not in ("pending", "sent", "dead", "uncertain", "cancelled"):
            raise Fault()
        cursor = _decode_int_cursor(q.get("cursor"))
        limit = integer(q.get("limit"), 50, 200, 1)
        rows = await self.outbox_repo.list_views(kind=kind, status=status, cursor=cursor, limit=limit)
        items = [_serialize_outbox_with_parts(row, parts) for row, parts in rows[:limit]]
        next_cur = _encode_cursor(items[-1]["id"]) if len(rows) > limit else None
        return JSONResponse({"items": items, "next_cursor": next_cur})


def proactive_routes(shell: Shell) -> list[Route]:
    """注册审批、运行、定时器与跨会话发件箱 HTTP 路由。"""
    h = _ProactiveHandlers(shell)
    return [
        Route("/v1/approvals", h.approvals),
        Route("/v1/approvals/{aid}", h.answer, methods=["POST"]),
        Route("/v1/runs", h.runs),
        Route("/v1/runs/{rid}/cancel", h.cancel, methods=["POST"]),
        Route("/v1/timers", h.timers),
        Route("/v1/timers/{tid}", h.change, methods=["PATCH", "DELETE"]),
        Route("/v1/outbox", h.messages),
    ]
