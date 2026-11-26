"""会话管理、消息入站、记录分页、图片下载、SSE 流式输出与待发送队列路由。"""

import asyncio
import base64
import json
from collections.abc import AsyncIterator
from typing import Annotated, Any, cast
from weakref import WeakValueDictionary

from fastapi import APIRouter, Depends, Path, Query, Request, Response
from sse_starlette.event import ServerSentEvent
from sse_starlette.sse import EventSourceResponse

from ello.repositories import EventRepository, OutboxRepository, SessionRepository
from ello.services.attachments import save_attachment
from ello.services.shell import Shell
from ello_agent.images import MAX_IMAGE_BYTES, decode_data_url, sniff_image_type
from ello_agent.session import SessionRecord

from ..deps import (
    get_event_repo,
    get_outbox_repo,
    get_session_repo,
    get_shell,
    require_auth,
)
from ..errors import ErrorResponse, Fault
from ..pagination import decode_pair_cursor, encode_cursor
from ..schemas import (
    AppEventResponse,
    MessageAcceptedResponse,
    MessageCreateRequest,
    NewMessageAcceptedResponse,
    RecordsResponse,
    SessionCreateRequest,
    SessionItem,
    SessionListResponse,
    SessionOutboxListResponse,
    SessionPatchRequest,
)
from ..serializers import serialize_outbox

router = APIRouter(tags=["sessions"], dependencies=[Depends(require_auth)])


async def _require_session(session_repo: SessionRepository, sid: str) -> dict[str, Any]:
    row = await session_repo.get_view(sid)
    if row is None:
        raise Fault(404, "B2001", "Session not found")
    return row


def _decode_attachments(payload: MessageCreateRequest) -> list[tuple[bytes, str, str | None]]:
    pending: list[tuple[bytes, str, str | None]] = []
    for image in payload.images:
        try:
            raw = base64.b64decode(image.data, validate=True)
        except ValueError as exc:
            raise Fault(400, "A0004", "Invalid image data") from exc
        media = sniff_image_type(raw)
        if not media or media != image.media_type or len(raw) > MAX_IMAGE_BYTES:
            raise Fault(400, "A0004", "Invalid image attachment")
        pending.append((raw, f"image.{media.split('/')[1]}", media))

    for file_item in payload.files:
        try:
            raw = base64.b64decode(file_item.data, validate=True)
        except ValueError as exc:
            raise Fault(400, "A0004", "Invalid file data") from exc
        pending.append((raw, file_item.name, None))
    return pending


def _write_attachments(
    shell: Shell,
    pending: list[tuple[bytes, str, str | None]],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    stamp = shell.db.clock().astimezone(shell.zone).strftime("%Y%m%d-%H%M%S")
    images: list[dict[str, Any]] = []
    files: list[dict[str, Any]] = []
    for raw, name, media in pending:
        path, saved_name = save_attachment(shell.home, stamp, name, raw)
        if media:
            images.append({"path": path, "media_type": media})
        else:
            files.append({"path": path, "name": saved_name, "size": len(raw)})
    return images, files


async def _ingest_message(
    request: Request,
    shell: Shell,
    event_repo: EventRepository,
    payload: MessageCreateRequest,
    sid: str | None,
) -> tuple[int, bool, str]:
    external = str(payload.client_id)
    pending = _decode_attachments(payload)
    prior = await event_repo.get_by_source_external("app", external)
    if prior is not None:
        return prior.id, True, prior.session_id

    # 仅对相同 client_id 串行化以防并发重复写盘，跨会话与不同消息完全并发执行。
    locks = cast(WeakValueDictionary[str, asyncio.Lock], request.app.state.message_locks)
    lock = locks.get(external)
    if lock is None:
        lock = asyncio.Lock()
        locks[external] = lock

    async with lock:
        prior = await event_repo.get_by_source_external("app", external)
        if prior is not None:
            return prior.id, True, prior.session_id
        images, files = await asyncio.to_thread(_write_attachments, shell, pending) if pending else ([], [])
        async with shell.db.uow():
            target_sid = sid or await shell.inbox.create_session()
            eid = await shell.inbox.write(
                "app",
                external,
                "owner.message",
                target_sid,
                {
                    "channel": "app",
                    "text": payload.text,
                    "images": images,
                    "files": files,
                    "reply_to": None,
                    "quoted": None,
                    "carried": [],
                },
            )
            if eid is None:
                existing = await event_repo.get_by_source_external("app", external)
                if existing is not None:
                    return existing.id, True, existing.session_id
                raise Fault(500, "A0001", "Failed to persist event")
            return eid, False, target_sid


async def _serialize_record(
    record: SessionRecord,
    sid: str,
    event_repo: EventRepository,
) -> dict[str, Any]:
    item = record.model_dump(mode="json", exclude_none=True)
    data = item["data"].get("item", {})
    raw_parts = data.get("content", data.get("output"))
    if isinstance(raw_parts, list):
        parts = cast(list[dict[str, Any]], raw_parts)
        for idx, part in enumerate(parts):
            if part.get("type") == "input_image":
                parts[idx] = {"type": "input_image", "image_ref": f"{record.seq}:{idx}"}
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
    return item


@router.get("/sessions", response_model=SessionListResponse)
async def list_sessions(
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
    parent: Annotated[str | None, Query()] = "root",
    timer: Annotated[int | None, Query(ge=0)] = None,
    agent: Annotated[str | None, Query()] = None,
    cursor: Annotated[str | None, Query()] = None,
    limit: Annotated[int, Query(ge=1, le=200)] = 50,
) -> dict[str, Any]:
    """分页查询会话聚合视图列表。"""
    decoded_cursor = decode_pair_cursor(cursor)
    rows = await session_repo.list_views(
        parent=parent,
        timer_id=timer,
        agent=agent,
        cursor=decoded_cursor,
        limit=limit,
    )
    items = rows[:limit]
    next_cur = encode_cursor(items[-1]["updated_at"], items[-1]["id"]) if len(rows) > limit else None
    return {"items": items, "next_cursor": next_cur}


@router.post("/sessions", status_code=201, response_model=SessionItem)
async def create_session(
    shell: Annotated[Shell, Depends(get_shell)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
    payload: SessionCreateRequest | None = None,
) -> dict[str, Any]:
    """新建主助手会话。"""
    title = payload.title if payload is not None else None
    sid = await shell.inbox.create_session(title)
    return await _require_session(session_repo, sid)


@router.post(
    "/sessions/new-message",
    status_code=202,
    response_model=NewMessageAcceptedResponse,
)
async def create_session_with_message(
    request: Request,
    payload: MessageCreateRequest,
    shell: Annotated[Shell, Depends(get_shell)],
    event_repo: Annotated[EventRepository, Depends(get_event_repo)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> dict[str, Any]:
    """原子创建主助手会话并写入首条消息。"""
    eid, duplicate, sid = await _ingest_message(request, shell, event_repo, payload, None)
    return {"event_id": eid, "duplicate": duplicate, "session": await _require_session(session_repo, sid)}


@router.get(
    "/sessions/{sid}",
    response_model=SessionItem,
    responses={404: {"model": ErrorResponse}},
)
async def get_session(
    sid: str,
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> dict[str, Any]:
    """获取单会话聚合视图。"""
    return await _require_session(session_repo, sid)


@router.patch(
    "/sessions/{sid}",
    response_model=SessionItem,
    responses={403: {"model": ErrorResponse}, 404: {"model": ErrorResponse}},
)
async def patch_session(
    sid: str,
    payload: SessionPatchRequest,
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> dict[str, Any]:
    """修改会话标题；子会话只读返回 403。"""
    item = await _require_session(session_repo, sid)
    if item["parent_id"] is not None:
        raise Fault(403, "A0006", "Child session is read-only")
    await session_repo.update_title(sid, payload.title)
    return await _require_session(session_repo, sid)


@router.post(
    "/sessions/{sid}/messages",
    status_code=202,
    response_model=MessageAcceptedResponse,
    responses={403: {"model": ErrorResponse}, 404: {"model": ErrorResponse}},
)
async def post_session_message(
    sid: str,
    request: Request,
    payload: MessageCreateRequest,
    shell: Annotated[Shell, Depends(get_shell)],
    event_repo: Annotated[EventRepository, Depends(get_event_repo)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> dict[str, Any]:
    """向已有会话发送消息；子会话返回 403。"""
    item = await _require_session(session_repo, sid)
    if item["parent_id"] is not None:
        raise Fault(403, "A0006", "Child session is read-only")
    eid, duplicate, _ = await _ingest_message(request, shell, event_repo, payload, sid)
    return {"event_id": eid, "duplicate": duplicate}


@router.get(
    "/events/{eid}",
    response_model=AppEventResponse,
    responses={404: {"model": ErrorResponse}},
)
async def get_app_event(
    eid: Annotated[int, Path(ge=0)],
    event_repo: Annotated[EventRepository, Depends(get_event_repo)],
) -> dict[str, Any]:
    """查询 App 发送的事件状态。"""
    row = await event_repo.get_app_event(eid)
    if row is None:
        raise Fault(404, "A0007", "Event not found")
    return row


@router.get(
    "/sessions/{sid}/records",
    response_model=RecordsResponse,
    responses={404: {"model": ErrorResponse}},
)
async def get_session_records(
    sid: str,
    request: Request,
    shell: Annotated[Shell, Depends(get_shell)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
    event_repo: Annotated[EventRepository, Depends(get_event_repo)],
    after: Annotated[int, Query(ge=-1)] = -1,
    before: Annotated[int, Query(ge=0)] = 2**63 - 1,
    limit: Annotated[int, Query(ge=1, le=1000)] = 200,
) -> dict[str, Any]:
    """分页读取会话 JSONL v3 记录，并将内联图片替换为 image_ref。"""
    await _require_session(session_repo, sid)
    rows = await shell.worker.records(sid)
    subset = rows[after + 1 : before]
    chosen = subset[:limit] if "after" in request.query_params else subset[-limit:]
    serialized = [await _serialize_record(record, sid, event_repo) for record in chosen]
    return {
        "records": serialized,
        "first_seq": chosen[0].seq if chosen else None,
        "last_seq": chosen[-1].seq if chosen else None,
        "has_more_before": bool(chosen and chosen[0].seq > 0),
        "has_more_after": bool(chosen and chosen[-1].seq < len(rows) - 1),
    }


@router.get(
    "/sessions/{sid}/images/{seq}/{index}",
    responses={404: {"model": ErrorResponse}},
)
async def get_session_image(
    sid: str,
    seq: Annotated[int, Path(ge=0)],
    index: Annotated[int, Path(ge=0)],
    shell: Annotated[Shell, Depends(get_shell)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> Response:
    """按 seq 与 part index 下载原始二进制图片。"""
    await _require_session(session_repo, sid)
    rows = await shell.worker.records(sid)
    if seq >= len(rows):
        raise Fault(404, "A0007", "Image not found")
    item = rows[seq].model_dump(mode="json", exclude_none=True)
    data = item["data"].get("item", {})
    raw_parts = data.get("content", data.get("output"))
    if not isinstance(raw_parts, list):
        raise Fault(404, "A0007", "Image not found")
    parts = cast(list[dict[str, Any]], raw_parts)
    if index >= len(parts):
        raise Fault(404, "A0007", "Image not found")
    part = parts[index]
    if part.get("type") != "input_image":
        raise Fault(404, "A0007", "Image not found")
    decoded = decode_data_url(str(part.get("image_url", "")))
    if decoded is None:
        raise Fault(404, "A0007", "Image not found")
    return Response(content=decoded[1], media_type=decoded[0])


@router.get(
    "/sessions/{sid}/stream",
    responses={404: {"model": ErrorResponse}},
)
async def stream_session_drafts(
    sid: str,
    shell: Annotated[Shell, Depends(get_shell)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> EventSourceResponse:
    """SSE 流式输出（text/event-stream），每 15 秒发送保活心跳。"""
    await _require_session(session_repo, sid)

    async def _frames() -> AsyncIterator[ServerSentEvent]:
        with shell.drafts.subscribe(sid) as queue:
            while not shell.worker.stopping:
                try:
                    data = await asyncio.wait_for(queue.get(), timeout=1.0)
                except TimeoutError:
                    continue
                yield ServerSentEvent(event=str(data["event"]), data=json.dumps(data, ensure_ascii=False))

    return EventSourceResponse(
        _frames(),
        ping=15,
        headers={"X-Accel-Buffering": "no", "Cache-Control": "no-cache"},
    )


@router.get(
    "/sessions/{sid}/outbox",
    response_model=SessionOutboxListResponse,
    responses={404: {"model": ErrorResponse}},
)
async def get_session_outbox(
    sid: str,
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
    outbox_repo: Annotated[OutboxRepository, Depends(get_outbox_repo)],
) -> dict[str, Any]:
    """按 ID 升序返回指定会话的全部待发送队列记录及分片。"""
    await _require_session(session_repo, sid)
    rows = await outbox_repo.list_for_session(sid)
    return {"items": [serialize_outbox(row, parts) for row, parts in rows]}
