"""App 的会话、记录、变化通知和逐字接口。"""

import asyncio
import base64
import hmac
import json
from typing import Any
from uuid import UUID, uuid4

from loguru import logger
from starlette.applications import Starlette
from starlette.exceptions import HTTPException
from starlette.middleware import Middleware
from starlette.middleware.cors import CORSMiddleware
from starlette.requests import Request
from starlette.responses import JSONResponse as StarletteJSONResponse
from starlette.responses import Response, StreamingResponse
from starlette.routing import Route
from starlette.types import ASGIApp, Receive, Scope, Send

from ello.services.attachments import save_attachment
from ello.services.shell import Shell
from ello_agent.images import MAX_IMAGE_BYTES, decode_data_url, sniff_image_type

MAX_BODY = 25 * 1024 * 1024


class JSONResponse(StarletteJSONResponse):
    media_type = "application/json; charset=utf-8"


class Fault(HTTPException):
    def __init__(self, status: int = 400, code: str = "A0004", detail: str = "Invalid request"):
        super().__init__(status, detail)
        self.code = code


def error(status: int, code: str, message: str) -> JSONResponse:
    return JSONResponse({"error": {"code": code, "message": message, "details": {}}}, status)


class Gate:
    def __init__(self, app: ASGIApp, token: str, shell: Shell):
        self.app, self.token, self.shell = app, token.encode(), shell

    async def __call__(self, scope: Scope, receive: Receive, send: Send):
        if scope["type"] == "http" and scope["method"] != "OPTIONS":
            auth = dict(scope["headers"]).get(b"authorization", b"")
            if not auth.startswith(b"Bearer ") or not hmac.compare_digest(auth[7:], self.token):
                await error(401, "A0009" if auth else "A0005", "Unauthorized")(scope, receive, send)
                return
            if self.shell.worker.stopping and scope["method"] not in ("GET", "HEAD"):
                await error(503, "B2011", "Shutting down")(scope, receive, send)
                return
        if scope["type"] == "http":
            request_id = dict(scope["headers"]).get(b"x-request-id", b"").decode(errors="ignore") or uuid4().hex[:12]
            with logger.contextualize(request_id=request_id):
                await self.app(scope, receive, send)
            return
        await self.app(scope, receive, send)


async def body(r: Request) -> dict[str, Any]:
    length = r.headers.get("content-length")
    if length is not None and integer(length, 0) > MAX_BODY:
        raise Fault(413, "A0004", "Request too large")
    buf = bytearray()
    async for part in r.stream():
        if len(buf) + len(part) > MAX_BODY:
            raise Fault(413, "A0004", "Request too large")
        buf.extend(part)
    try:
        value = json.loads(buf)
        if isinstance(value, dict):
            return value
    except (ValueError, RecursionError):
        pass
    raise Fault()


def integer(value: str | None, default: int, maximum: int = 2**63 - 1, minimum: int = 0) -> int:
    try:
        result = default if value is None else int(value)
        if minimum <= result <= maximum:
            return result
    except ValueError:
        pass
    raise Fault()


VIEW = """SELECT s.*, t.name AS timer_name, EXISTS(SELECT 1 FROM routes WHERE channel='feishu' AND session_id=s.id)
AS is_feishu_current,(SELECT id FROM runs WHERE session_id=s.id AND status='running' LIMIT 1) AS running_run_id,
COALESCE((SELECT status FROM runs WHERE session_id=s.id ORDER BY started_at DESC,rowid DESC LIMIT 1),
(SELECT 'cancelled' FROM events WHERE session_id=s.id AND kind='delegation.task' AND status='done'
AND run_id IS NULL LIMIT 1)) AS last_run_status,
(SELECT count(*) FROM sessions c WHERE c.parent_id=s.id) AS child_count FROM sessions s
LEFT JOIN timers t ON t.id=s.timer_id"""


def view(row) -> dict[str, Any]:
    item = dict(row)
    del item["harness_ref"]
    item["is_feishu_current"] = bool(item["is_feishu_current"])
    return item


def attachments(shell: Shell, data: dict[str, Any]) -> tuple[list, list]:
    stamp = shell.db.clock().astimezone(shell.zone).strftime("%Y%m%d-%H%M%S")
    images, files = [], []
    pending = []
    for key in ("images", "files"):
        items = data.get(key, [])
        if not isinstance(items, list):
            raise Fault()
        for item in items:
            if not isinstance(item, dict) or not isinstance(item.get("data"), str):
                raise Fault()
            try:
                raw = base64.b64decode(item["data"], validate=True)
            except ValueError:
                raise Fault() from None
            media = None
            if key == "images":
                media = sniff_image_type(raw)
                if not media or media != item.get("media_type") or len(raw) > MAX_IMAGE_BYTES:
                    raise Fault()
                name = "image." + media.split("/")[1]
            else:
                if not isinstance(item.get("name"), str):
                    raise Fault()
                name = item["name"]
            pending.append((raw, name, media))
    for raw, name, media in pending:
        path, name = save_attachment(shell.home, stamp, name, raw)
        if media:
            images.append(dict(path=path, media_type=media))
        else:
            files.append(dict(path=path, name=name, size=len(raw)))
    return images, files


def create_app(shell: Shell, token: str, extra_routes: tuple[Route, ...] = ()) -> Starlette:
    from .delegation_api import delegation_routes
    from .memory_api import memory_routes
    from .proactive_api import proactive_routes

    db, sql = shell.db, shell.db.sql

    def session(sid: str):
        row = sql.execute(VIEW + " WHERE s.id=?", (sid,)).fetchone()
        if not row:
            raise Fault(404, "B2001", "Session not found")
        return view(row)

    async def sessions(r: Request):
        if r.method == "POST":
            title = (await body(r)).get("title")
            if title is not None and (not isinstance(title, str) or not 1 <= len(title) <= 80):
                raise Fault()
            return JSONResponse(session(shell.inbox.create_session(title)), 201)
        q = r.query_params
        clauses, args = [], []
        for key, col in [("parent", "parent_id"), ("timer", "timer_id"), ("agent", "agent")]:
            val = q.get(key, "root" if key == "parent" else None)
            if key == "parent" and val == "root":
                clauses.append("s.parent_id IS NULL")
            elif val is not None:
                clauses.append(f"s.{col}=?")
                args.append(val)
        if cur := q.get("cursor"):
            try:
                timestamp, sid = base64.urlsafe_b64decode(cur).decode().split("|")
            except ValueError:
                raise Fault() from None
            clauses.append("(s.updated_at,s.id)<(?,?)")
            args.extend([timestamp, sid])
        limit = integer(q.get("limit"), 50, 200, 1)
        rows = sql.execute(
            VIEW + " WHERE " + " AND ".join(clauses) + " ORDER BY s.updated_at DESC,s.id DESC LIMIT ?",
            (*args, limit + 1),
        ).fetchall()
        items = [view(row) for row in rows[:limit]]
        cur = (
            base64.urlsafe_b64encode(f"{items[-1]['updated_at']}|{items[-1]['id']}".encode()).decode()
            if len(rows) > limit
            else None
        )
        return JSONResponse(dict(items=items, next_cursor=cur))

    async def detail(r: Request):
        sid = r.path_params["sid"]
        item = session(sid)
        if r.method == "PATCH":
            if item["parent_id"] is not None:
                raise Fault(403, "A0006", "Child session is read-only")
            title = (await body(r)).get("title")
            if not isinstance(title, str) or not 1 <= len(title) <= 80:
                raise Fault()
            with db.transaction():
                sql.execute("UPDATE sessions SET title=?,updated_at=utc_now() WHERE id=?", (title, sid))
            item = session(sid)
        return JSONResponse(item)

    message_lock = asyncio.Lock()

    async def message(r: Request):
        data = await body(r)
        external, text = data.get("client_id"), data.get("text", "")
        if not isinstance(external, str) or not isinstance(text, str):
            raise Fault()
        try:
            UUID(external)
        except ValueError:
            raise Fault() from None
        if not text.strip() and not data.get("images") and not data.get("files"):
            raise Fault()
        sid = r.path_params.get("sid")
        if sid and session(sid)["parent_id"] is not None:
            raise Fault(403, "A0006", "Child session is read-only")
        async with message_lock:
            prior = sql.execute(
                "SELECT id,session_id FROM events WHERE source='app' AND external_id=?", (external,)
            ).fetchone()
            if prior:
                eid, sid = prior
            else:
                images, files = await asyncio.to_thread(attachments, shell, data)
                with db.transaction():
                    sid = sid or shell.inbox.create_session()
                    eid = shell.inbox.write(
                        "app",
                        external,
                        "owner.message",
                        sid,
                        dict(
                            channel="app", text=text, images=images, files=files, reply_to=None, quoted=None, carried=[]
                        ),
                    )
        result = dict(event_id=eid, duplicate=bool(prior))
        if "sid" not in r.path_params:
            result["session"] = session(sid)
        return JSONResponse(result, 202)

    async def event(r: Request):
        eid = integer(r.path_params["eid"], 0)
        row = sql.execute(
            "SELECT id AS event_id,external_id AS client_id,session_id,kind,status,run_id,error "
            "FROM events WHERE id=? AND source='app'",
            (eid,),
        ).fetchone()
        if not row:
            raise Fault(404, "A0007", "Event not found")
        return JSONResponse(dict(row))

    async def records(r: Request):
        sid = r.path_params["sid"]
        session(sid)
        q = r.query_params
        after, before = integer(q.get("after"), -1, minimum=-1), integer(q.get("before"), 2**63 - 1)
        limit = integer(q.get("limit"), 200, 1000, 1)
        rows = await shell.worker.records(sid)
        image = "seq" in r.path_params
        index = -1
        if image:
            seq = integer(r.path_params["seq"], 0)
            index = integer(r.path_params["index"], 0)
            chosen = rows[seq : seq + 1]
        else:
            subset = rows[after + 1 : before]
            chosen = subset[:limit] if "after" in q else subset[-limit:]
        result = []
        for record in chosen:
            item = record.model_dump(mode="json", exclude_none=True)
            data = item["data"].get("item", {})
            parts = data.get("content", data.get("output"))
            if isinstance(parts, list):
                for i, p in enumerate(parts):
                    if p.get("type") == "input_image":
                        if image and i == index and (decoded := decode_data_url(p["image_url"])):
                            return Response(decoded[1], media_type=decoded[0])
                        parts[i] = dict(type="input_image", image_ref=f"{record.seq}:{i}")
            meta = item["data"].get("meta", {})
            ref = meta.get("input_id", "")
            if ref.startswith("event:") and ref[6:].isdigit():
                origin = sql.execute(
                    "SELECT id,kind,source,external_id,payload FROM events WHERE id=? AND session_id=?", (ref[6:], sid)
                ).fetchone()
                if origin:
                    meta["event"] = {
                        "id": origin["id"],
                        "kind": origin["kind"],
                        "source": origin["source"],
                        "external_id": origin["external_id"],
                        "payload": json.loads(origin["payload"]),
                    }
            result.append(item)
        if image:
            raise Fault(404, "A0007", "Image not found")
        return JSONResponse(
            dict(
                records=result,
                first_seq=chosen[0].seq if chosen else None,
                last_seq=chosen[-1].seq if chosen else None,
                has_more_before=bool(chosen and chosen[0].seq > 0),
                has_more_after=bool(chosen and chosen[-1].seq < len(rows) - 1),
            )
        )

    out_fields = "id,kind,channel,text,status,not_before,attempts,error,created_at,sent_at,run_id"

    def with_parts(row):
        parts = sql.execute(
            "SELECT part,status,sending_at,sent_at FROM outbox_parts WHERE outbox_id=? ORDER BY part", (row["id"],)
        )
        return dict(row) | dict(parts=[dict(p) for p in parts])

    async def outbox(r: Request):
        sid = r.path_params["sid"]
        session(sid)
        rows = sql.execute(f"SELECT {out_fields} FROM outbox WHERE session_id=? ORDER BY id", (sid,))
        return JSONResponse(dict(items=[with_parts(row) for row in rows]))

    async def resolve_outbox(r: Request):
        oid = integer(r.path_params["oid"], 0)
        action = (await body(r)).get("action")
        if action not in ("resend", "mark_sent"):
            raise Fault()
        try:
            updated = shell.outbox.resolve(oid, action == "mark_sent")
        except KeyError:
            raise Fault(404, "A0007", "Outbox entry not found") from None
        if not updated:
            raise Fault(409, "A0006", "Delivery is not uncertain")
        row = sql.execute(f"SELECT {out_fields},session_id FROM outbox WHERE id=?", (oid,)).fetchone()
        return JSONResponse(with_parts(row))

    async def changes(r: Request):
        after = integer(r.query_params.get("after"), 0)
        wait = integer(r.query_params.get("wait"), 25, 25)
        deadline = asyncio.get_running_loop().time() + wait
        while True:
            lo, hi = sql.execute("SELECT min(seq),max(seq) FROM changes").fetchone()
            hi = hi or (sql.execute("SELECT seq FROM sqlite_sequence WHERE name='changes'").fetchone() or [0])[0]
            reset = after != 0 and (after > hi or after < (lo - 1 if lo else hi))
            if reset or hi > after:
                rows = (
                    sql.execute(
                        "SELECT c.seq,c.entity,c.entity_id,r.session_id FROM changes c LEFT JOIN runs r "
                        "ON c.entity='run' AND c.entity_id=r.id WHERE c.seq>? ORDER BY c.seq LIMIT 500",
                        (after,),
                    ).fetchall()
                    if after and not reset
                    else []
                )
                unique = {(row["entity"], row["entity_id"]): dict(row) for row in rows}
                return JSONResponse(
                    dict(
                        seq=rows[-1]["seq"] if rows else hi,
                        reset=reset,
                        changes=sorted(unique.values(), key=lambda c: c["seq"]),
                    )
                )
            try:
                async with asyncio.timeout_at(deadline):
                    await db.changed.wait()
            except TimeoutError:
                return JSONResponse(dict(seq=hi, reset=False, changes=[]))

    async def stream(r: Request):
        sid = r.path_params["sid"]
        session(sid)

        async def frames():
            with shell.drafts.subscribe(sid) as queue:
                while not shell.worker.stopping:
                    try:
                        data = await asyncio.wait_for(queue.get(), 15)
                    except TimeoutError:
                        yield ": keep-alive\n\n"
                    else:
                        yield f"event: {data['event']}\ndata: {json.dumps(data, ensure_ascii=False)}\n\n"

        return StreamingResponse(
            frames(), media_type="text/event-stream", headers={"X-Accel-Buffering": "no", "Cache-Control": "no-cache"}
        )

    async def health(r: Request):
        return JSONResponse(shell.health())

    async def models(r: Request):
        return JSONResponse(shell.models)

    async def failure(r: Request, exc: Exception):
        if isinstance(exc, Fault):
            logger.warning("HTTP {} {} -> {} {}", r.method, r.url.path, exc.status_code, exc.code)
            return error(exc.status_code, exc.code, exc.detail)
        if isinstance(exc, HTTPException):
            logger.warning("HTTP {} {} -> {}", r.method, r.url.path, exc.status_code)
            return error(exc.status_code, "A0007", exc.detail)
        logger.exception("Unhandled HTTP error on {} {}", r.method, r.url.path)
        return error(500, "A0001", "Internal error")

    routes = [
        Route("/v1/" + p, f, methods=methods.split())
        for p, f, methods in [
            ("health", health, "GET"),
            ("models", models, "GET"),
            ("outbox/{oid}/resolve", resolve_outbox, "POST"),
            ("changes", changes, "GET"),
            ("events/{eid}", event, "GET"),
            ("sessions", sessions, "GET POST"),
            ("sessions/new-message", message, "POST"),
            ("sessions/{sid}", detail, "GET PATCH"),
            ("sessions/{sid}/messages", message, "POST"),
            ("sessions/{sid}/outbox", outbox, "GET"),
            ("sessions/{sid}/records", records, "GET"),
            ("sessions/{sid}/images/{seq}/{index}", records, "GET"),
            ("sessions/{sid}/stream", stream, "GET"),
        ]
    ]
    return Starlette(
        routes=[*routes, *proactive_routes(shell), *delegation_routes(shell), *memory_routes(shell), *extra_routes],
        exception_handlers={HTTPException: failure, Exception: failure},
        middleware=[
            Middleware(
                CORSMiddleware,
                allow_origins=shell.config.api.cors_origins,
                allow_methods=["GET", "POST", "PATCH", "PUT", "DELETE"],
                allow_headers=["Authorization", "Content-Type"],
            ),
            Middleware(Gate, token=token, shell=shell),
        ],
    )
