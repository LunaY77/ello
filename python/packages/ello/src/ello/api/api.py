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

from ello.db import OutboxPart, OutboxRow
from ello.repositories import ChangeRepository, EventRepository, OutboxRepository, SessionRepository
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


def _outbox_dict(row: OutboxRow, parts: list[OutboxPart], *, include_session: bool = False) -> dict[str, Any]:
    item: dict[str, Any] = {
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
        "parts": [
            {"part": p.part, "status": p.status, "sending_at": p.sending_at, "sent_at": p.sent_at} for p in parts
        ],
    }
    if include_session:
        item["session_id"] = row.session_id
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

    db = shell.db
    session_repo = SessionRepository(db)
    event_repo = EventRepository(db)
    outbox_repo = OutboxRepository(db)
    change_repo = ChangeRepository(db)

    async def session(sid: str):
        row = await session_repo.get_view(sid)
        if not row:
            raise Fault(404, "B2001", "Session not found")
        return row

    async def sessions(r: Request):
        if r.method == "POST":
            title = (await body(r)).get("title")
            if title is not None and (not isinstance(title, str) or not 1 <= len(title) <= 80):
                raise Fault()
            return JSONResponse(await session(await shell.inbox.create_session(title)), 201)
        q = r.query_params
        parent = q.get("parent", "root")
        timer_raw = q.get("timer")
        timer_id = integer(timer_raw, 0) if timer_raw is not None else None
        agent = q.get("agent")
        cursor_pair: tuple[str, str] | None = None
        if cur := q.get("cursor"):
            try:
                timestamp, sid = base64.urlsafe_b64decode(cur).decode().split("|")
            except ValueError:
                raise Fault() from None
            cursor_pair = (timestamp, sid)
        limit = integer(q.get("limit"), 50, 200, 1)
        rows = await session_repo.list_views(
            parent=parent, timer_id=timer_id, agent=agent, cursor=cursor_pair, limit=limit
        )
        items = rows[:limit]
        cur = (
            base64.urlsafe_b64encode(f"{items[-1]['updated_at']}|{items[-1]['id']}".encode()).decode()
            if len(rows) > limit
            else None
        )
        return JSONResponse(dict(items=items, next_cursor=cur))

    async def detail(r: Request):
        sid = r.path_params["sid"]
        item = await session(sid)
        if r.method == "PATCH":
            if item["parent_id"] is not None:
                raise Fault(403, "A0006", "Child session is read-only")
            title = (await body(r)).get("title")
            if not isinstance(title, str) or not 1 <= len(title) <= 80:
                raise Fault()
            await session_repo.update_title(sid, title)
            item = await session(sid)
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
        if sid and (await session(sid))["parent_id"] is not None:
            raise Fault(403, "A0006", "Child session is read-only")
        async with message_lock:
            prior = await event_repo.get_by_source_external("app", external)
            if prior is not None:
                eid, sid = prior.id, prior.session_id
            else:
                images, files = await asyncio.to_thread(attachments, shell, data)
                async with db.uow():
                    sid = sid or await shell.inbox.create_session()
                    eid = await shell.inbox.write(
                        "app",
                        external,
                        "owner.message",
                        sid,
                        dict(
                            channel="app", text=text, images=images, files=files, reply_to=None, quoted=None, carried=[]
                        ),
                    )
        result: dict[str, Any] = dict(event_id=eid, duplicate=prior is not None)
        if "sid" not in r.path_params and sid is not None:
            result["session"] = await session(sid)
        return JSONResponse(result, 202)

    async def event(r: Request):
        eid = integer(r.path_params["eid"], 0)
        row = await event_repo.get_app_event(eid)
        if not row:
            raise Fault(404, "A0007", "Event not found")
        return JSONResponse(row)

    async def records(r: Request):
        sid = r.path_params["sid"]
        await session(sid)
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
                origin = await event_repo.get_origin_event(int(ref[6:]), sid)
                if origin is not None:
                    meta["event"] = {
                        "id": origin.id,
                        "kind": origin.kind,
                        "source": origin.source,
                        "external_id": origin.external_id,
                        "payload": json.loads(origin.payload),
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

    async def outbox(r: Request):
        sid = r.path_params["sid"]
        await session(sid)
        rows = await outbox_repo.list_for_session(sid)
        return JSONResponse(dict(items=[_outbox_dict(row, parts) for row, parts in rows]))

    async def resolve_outbox(r: Request):
        oid = integer(r.path_params["oid"], 0)
        action = (await body(r)).get("action")
        if action not in ("resend", "mark_sent"):
            raise Fault()
        try:
            updated = await shell.outbox.resolve(oid, action == "mark_sent")
        except KeyError:
            raise Fault(404, "A0007", "Outbox entry not found") from None
        if not updated:
            raise Fault(409, "A0006", "Delivery is not uncertain")
        pair = await outbox_repo.get_with_parts(oid)
        if pair is None:
            raise Fault(404, "A0007", "Outbox entry not found")
        return JSONResponse(_outbox_dict(pair[0], pair[1], include_session=True))

    async def changes(r: Request):
        after = integer(r.query_params.get("after"), 0)
        wait = integer(r.query_params.get("wait"), 25, 25)
        deadline = asyncio.get_running_loop().time() + wait
        while True:
            lo, hi = await change_repo.get_bounds()
            reset = after != 0 and (after > hi or after < (lo - 1 if lo else hi))
            if reset or hi > after:
                rows = await change_repo.list_after(after) if after and not reset else []
                unique = {(row["entity"], row["entity_id"]): row for row in rows}
                return JSONResponse(
                    dict(
                        seq=rows[-1]["seq"] if rows else hi,
                        reset=reset,
                        changes=sorted(unique.values(), key=lambda c: c["seq"]),
                    )
                )
            try:
                async with asyncio.timeout_at(deadline):
                    await db.event_bus.wait()
            except TimeoutError:
                return JSONResponse(dict(seq=hi, reset=False, changes=[]))

    async def stream(r: Request):
        sid = r.path_params["sid"]
        await session(sid)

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
        return JSONResponse(await shell.health())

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
