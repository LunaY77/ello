"""运行、定时器和跨会话的发件箱视图。"""

import base64
import json
from typing import Literal

from starlette.requests import Request
from starlette.routing import Route

from ello.services.permissions import AlreadyAnswered
from ello.services.shell import Shell
from ello.services.timers import TimerConflict

from .api import Fault, JSONResponse, body, integer

_APPROVALS = (
    "SELECT a.id,a.session_id,s.title AS session_title,a.call_id,a.tool,a.arguments,a.summary,a.status,"
    "a.decided_via,a.result,a.created_at,a.updated_at FROM approvals a JOIN sessions s ON s.id=a.session_id"
)
_TIMER = "id,kind,name,prompt,cron,timezone,next_fire_at,status,created_by,session_id,last_fired_at,skipped,created_at"
_OUTBOX = "id,kind,channel,text,status,not_before,attempts,error,created_at,sent_at,run_id,session_id"


def proactive_routes(shell: Shell) -> list[Route]:
    sql = shell.db.sql

    def timer(row):
        return dict(row) | dict(next_fire_local=shell.timers.local(row))

    def run(row):
        kinds = sql.execute("SELECT kind FROM events WHERE run_id=? GROUP BY kind ORDER BY min(id)", (row["id"],))
        return dict(row) | dict(
            attended=bool(row["attended"]),
            usage=json.loads(row["usage"]) if row["usage"] else None,
            trigger_kinds=[r[0] for r in kinds],
        )

    def outbox(row):
        parts = sql.execute(
            "SELECT part,status,sending_at,sent_at FROM outbox_parts WHERE outbox_id=? ORDER BY part", (row["id"],)
        )
        return dict(row) | dict(parts=[dict(p) for p in parts])

    def page(r, select, filters, columns, project):
        q = r.query_params
        clauses, args = [], []
        for field, (column, allowed) in filters.items():
            if field in q:
                if allowed and q[field] not in allowed.split():
                    raise Fault()
                clauses.append(f"{column}=?")
                args.append(q[field])
        if cursor := q.get("cursor"):
            try:
                values = base64.b64decode(cursor, altchars=b"-_", validate=True).decode().split("|")
                if len(values) != len(columns):
                    raise ValueError()
                if len(columns) == 1:
                    integer(values[0], 0)
            except ValueError:
                raise Fault() from None
            clauses.append("(" + ",".join(columns) + ")<(" + ",".join("?" for _ in columns) + ")")
            args.extend(values)
        limit = integer(q.get("limit"), 50, 200, 1)
        where = " WHERE " + " AND ".join(clauses) if clauses else ""
        rows = sql.execute(
            select + where + " ORDER BY " + ",".join(col + " DESC" for col in columns) + " LIMIT ?", (*args, limit + 1)
        ).fetchall()
        cur = None
        if len(rows) > limit:
            last = rows[limit - 1]
            cur = base64.urlsafe_b64encode("|".join(str(last[c.split(".")[-1]]) for c in columns).encode()).decode()
        return JSONResponse(dict(items=[project(row) for row in rows[:limit]], next_cursor=cur))

    async def approvals(r: Request):
        return page(
            r,
            _APPROVALS,
            {"status": ("a.status", "pending allowed denied executing executed failed uncertain")},
            ("a.id",),
            dict,
        )

    async def answer(r: Request):
        aid = integer(r.path_params["aid"], 0)
        data = await body(r)
        if set(data) != {"decision"} or data["decision"] not in ("allow", "deny"):
            raise Fault()
        try:
            shell.approvals.answer(aid, data["decision"] == "allow", "app")
        except KeyError:
            raise Fault(404, "A0007", "审批编号不存在") from None
        except AlreadyAnswered:
            raise Fault(409, "B2013", "审批已经回答") from None
        return JSONResponse(dict(sql.execute(_APPROVALS + " WHERE a.id=?", (aid,)).fetchone()))

    async def runs(r: Request):
        return page(
            r,
            "SELECT r.id,r.session_id,s.title AS session_title,r.agent,r.harness,r.status,r.attempt,r.attended,"
            "r.error_code,r.error_message,r.usage,r.started_at,r.ended_at FROM runs r "
            "JOIN sessions s ON s.id=r.session_id",
            {
                "status": ("r.status", "running completed failed cancelled interrupted"),
                "session": ("r.session_id", None),
            },
            ("r.started_at", "r.id"),
            run,
        )

    async def cancel(r: Request):
        rid = r.path_params["rid"]
        row = sql.execute("SELECT status FROM runs WHERE id=?", (rid,)).fetchone()
        if not row:
            raise Fault(404, "A0007", "Run not found")
        if row[0] != "running" or not await shell.worker.cancel(rid):
            raise Fault(409, "A0006", "Run already ended")
        return JSONResponse(dict(cancelled=True))

    async def timers(r: Request):
        return page(
            r,
            "SELECT " + _TIMER + " FROM timers",
            {"status": ("status", "active paused done cancelled"), "kind": ("kind", "followup schedule")},
            ("id",),
            timer,
        )

    async def change(r: Request):
        tid = integer(r.path_params["tid"], 0)
        status: Literal["cancelled", "paused", "active"] = "cancelled"
        if r.method == "PATCH":
            data = await body(r)
            if set(data) != {"status"} or data["status"] not in ("paused", "active"):
                raise Fault()
            status = data["status"]
        try:
            shell.timers.change(tid, status)
        except KeyError:
            raise Fault(404, "A0007", "Timer not found") from None
        except TimerConflict as exc:
            raise Fault(409, "A0006", str(exc)) from None
        if status == "cancelled":
            return JSONResponse(dict(id=tid, status=status))
        return JSONResponse(timer(sql.execute("SELECT " + _TIMER + " FROM timers WHERE id=?", (tid,)).fetchone()))

    async def messages(r: Request):
        return page(
            r,
            "SELECT " + _OUTBOX + " FROM outbox",
            {
                "kind": ("kind", "reply message proactive notice approval"),
                "status": ("status", "pending sent dead uncertain cancelled"),
            },
            ("id",),
            outbox,
        )

    return [
        Route("/v1/approvals", approvals),
        Route("/v1/approvals/{aid}", answer, methods=["POST"]),
        Route("/v1/runs", runs),
        Route("/v1/runs/{rid}/cancel", cancel, methods=["POST"]),
        Route("/v1/timers", timers),
        Route("/v1/timers/{tid}", change, methods=["PATCH", "DELETE"]),
        Route("/v1/outbox", messages),
    ]
