# pyright: strict
"""Ello v2 统一 Session 控制面 FastAPI 路由工厂（纯 string、UTC ISO 8601、extra='forbid'）。"""

from __future__ import annotations

import hmac
from collections.abc import AsyncIterator, Sequence
from typing import Annotated, Any

from fastapi import APIRouter, Depends, FastAPI, Header, Query, Request, Response, status
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse, StreamingResponse
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer
from loguru import logger

from ello.core.errors import DomainError, ServerDrainingError
from ello.core.lifespan import LifespanCoordinator
from ello.db.v2_schema import SessionKind
from ello.realtime.hub import RealtimeHub
from ello.services.runs import SessionOperationError
from ello.services.sessions import (
    ForkRequest,
    ForkResponse,
    HandoverRequest,
    HandoverResponse,
    MergeSideChatRequest,
    MergeSideChatResponse,
    MessageIngressRequest,
    MessageIngressResponse,
    PromoteSessionRequest,
    QueueItemPatchRequest,
    QueueItemResponse,
    QueueListResponse,
    RecordBranchMode,
    RestoreRequest,
    RestoreResponse,
    ResumeSessionRequest,
    ResumeSessionResponse,
    RewindRequest,
    RewindResponse,
    SessionCreateRequest,
    SessionListResponse,
    SessionManager,
    SessionPatchRequest,
    SessionRecordsResponse,
    SessionResponse,
    StopSessionResponse,
)
from ello_agent.errors import InvalidParameterError


async def _handle_domain_error(request: Request, exc: Exception) -> JSONResponse:
    if isinstance(exc, DomainError):
        envelope = exc.to_envelope()
        code = envelope["error"]["code"]
        logger.warning("HTTP {} {} -> {} {}", request.method, request.url.path, exc.http_status, code)
        return JSONResponse(status_code=exc.http_status, content=envelope)
    return JSONResponse(
        status_code=status.HTTP_500_INTERNAL_SERVER_ERROR,
        content={
            "error": {
                "code": "INTERNAL_ERROR",
                "message": "Internal server error.",
                "retryable": False,
                "details": {},
            }
        },
    )


async def _handle_invalid_parameter(request: Request, exc: Exception) -> JSONResponse:
    message = str(exc) if isinstance(exc, InvalidParameterError) else "Invalid request parameter."
    logger.warning("HTTP {} {} -> 400 INVALID_PARAMETER", request.method, request.url.path)
    return JSONResponse(
        status_code=status.HTTP_400_BAD_REQUEST,
        content={
            "error": {
                "code": "INVALID_PARAMETER",
                "message": message,
                "retryable": False,
                "details": {},
            }
        },
    )


async def _handle_validation_error(request: Request, exc: Exception) -> JSONResponse:
    raw_errors: list[Any] = list(exc.errors()) if isinstance(exc, RequestValidationError) else []
    errors = jsonable_encoder(
        raw_errors,
        custom_encoder={BaseException: str},
    )
    logger.warning("HTTP {} {} -> 422 VALIDATION_ERROR ({} errors)", request.method, request.url.path, len(raw_errors))
    return JSONResponse(
        status_code=status.HTTP_422_UNPROCESSABLE_CONTENT,
        content={
            "error": {
                "code": "VALIDATION_ERROR",
                "message": "Request validation failed.",
                "retryable": False,
                "details": {"errors": errors},
            }
        },
    )


_bearer_scheme = HTTPBearer(auto_error=False)


def require_v2_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(_bearer_scheme)],
) -> None:
    """默认 fail-closed Bearer Token 鉴权与停机写排水门禁（零 v1 Shell 依赖）。"""
    if request.method == "OPTIONS":
        return
    raw_expected = getattr(request.app.state, "token", None)
    if isinstance(raw_expected, str):
        expected_bytes = raw_expected.encode("utf-8")
    elif isinstance(raw_expected, (bytes, bytearray)):
        expected_bytes = bytes(raw_expected)
    else:
        expected_bytes = b""
    if not expected_bytes or credentials is None or credentials.scheme.lower() != "bearer":
        raise SessionOperationError("UNAUTHORIZED", "Unauthorized.", http_status=status.HTTP_401_UNAUTHORIZED)
    if not hmac.compare_digest(credentials.credentials.encode("utf-8"), expected_bytes):
        raise SessionOperationError("UNAUTHORIZED", "Unauthorized.", http_status=status.HTTP_401_UNAUTHORIZED)
    lifespan = getattr(request.app.state, "lifespan", None)
    if isinstance(lifespan, LifespanCoordinator) and lifespan.is_draining and request.method not in ("GET", "HEAD"):
        raise ServerDrainingError()


def register_v2_exception_handlers(app: FastAPI) -> None:
    """在 FastAPI 应用上注册 v2 领域错误与校验异常的统一错误信封处理器。"""
    app.add_exception_handler(DomainError, _handle_domain_error)
    app.add_exception_handler(InvalidParameterError, _handle_invalid_parameter)
    app.add_exception_handler(RequestValidationError, _handle_validation_error)


def _register_crud_routes(router: APIRouter, manager: SessionManager) -> None:
    @router.get("/sessions", response_model=SessionListResponse)
    async def list_sessions(
        bot_id: str | None = None,
        project_id: str | None = None,
        worktree_id: str | None = None,
        session_kind: SessionKind | None = None,
        include_ephemeral: bool = False,
        include_archived: bool = False,
        unread_only: bool = False,
        q: str | None = None,
        cursor: str | None = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
    ) -> SessionListResponse:
        return await manager.list_sessions(
            bot_id=bot_id,
            project_id=project_id,
            worktree_id=worktree_id,
            session_kind=session_kind,
            include_ephemeral=include_ephemeral,
            include_archived=include_archived,
            unread_only=unread_only,
            q=q,
            cursor=cursor,
            limit=limit,
        )

    @router.post("/sessions", response_model=SessionResponse, status_code=status.HTTP_201_CREATED)
    async def create_session(
        body: SessionCreateRequest,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> SessionResponse:
        return await manager.create_session(body, idempotency_key=idempotency_key)

    @router.get("/sessions/{sid}", response_model=SessionResponse)
    async def get_session(sid: str) -> SessionResponse:
        return await manager.get_session(sid)

    @router.patch("/sessions/{sid}", response_model=SessionResponse)
    async def patch_session(sid: str, body: SessionPatchRequest) -> SessionResponse:
        return await manager.patch_session(sid, body)

    @router.delete("/sessions/{sid}", status_code=status.HTTP_204_NO_CONTENT)
    async def delete_session(sid: str) -> Response:
        await manager.delete_session(sid)
        return Response(status_code=status.HTTP_204_NO_CONTENT)


def _register_records_and_stream_routes(
    router: APIRouter,
    manager: SessionManager,
    realtime: RealtimeHub | None,
) -> None:
    @router.get("/sessions/{sid}/records", response_model=SessionRecordsResponse)
    async def list_records(
        sid: str,
        after_seq: Annotated[int | None, Query(ge=0)] = None,
        before_seq: Annotated[int | None, Query(ge=0)] = None,
        cursor: str | None = None,
        limit: Annotated[int, Query(ge=1, le=200)] = 50,
        branch: RecordBranchMode = "active",
    ) -> SessionRecordsResponse:
        return await manager.list_records(
            sid,
            after_seq=after_seq,
            before_seq=before_seq,
            cursor=cursor,
            limit=limit,
            branch=branch,
        )

    @router.get("/sessions/{sid}/stream")
    async def stream_session(
        sid: str,
        last_event_id_header: Annotated[str | None, Header(alias="Last-Event-ID")] = None,
        last_event_id_query: Annotated[str | None, Query(alias="last_event_id")] = None,
    ) -> StreamingResponse:
        await manager.get_session(sid)
        hub = realtime
        if hub is None:
            raise SessionOperationError(
                "STREAM_UNAVAILABLE",
                "RealtimeHub is not attached to this router.",
                http_status=503,
                retryable=True,
            )
        cursor = last_event_id_header if last_event_id_header is not None else last_event_id_query

        async def _events() -> AsyncIterator[str]:
            async for frame in hub.stream_session_sse(sid, last_event_id=cursor):
                yield frame

        return StreamingResponse(
            _events(),
            media_type="text/event-stream",
            headers={
                "Cache-Control": "no-cache",
                "X-Accel-Buffering": "no",
            },
        )


def _register_messaging_and_queue_routes(router: APIRouter, manager: SessionManager) -> None:
    @router.post(
        "/sessions/{sid}/messages",
        response_model=MessageIngressResponse,
        status_code=status.HTTP_202_ACCEPTED,
    )
    async def send_message(
        sid: str,
        body: MessageIngressRequest,
        idempotency_key: Annotated[str | None, Header(alias="Idempotency-Key")] = None,
    ) -> MessageIngressResponse:
        return await manager.send_message(sid, body, idempotency_key=idempotency_key)

    @router.get("/sessions/{sid}/queue", response_model=QueueListResponse)
    async def list_queue(sid: str) -> QueueListResponse:
        return await manager.list_queue(sid)

    @router.patch("/sessions/{sid}/queue/{qid}", response_model=QueueItemResponse)
    async def patch_queue_item(sid: str, qid: str, body: QueueItemPatchRequest) -> QueueItemResponse:
        return await manager.patch_queue_item(sid, qid, body)

    @router.delete("/sessions/{sid}/queue/{qid}", status_code=status.HTTP_204_NO_CONTENT)
    async def delete_queue_item(sid: str, qid: str) -> Response:
        await manager.delete_queue_item(sid, qid)
        return Response(status_code=status.HTTP_204_NO_CONTENT)

    @router.post("/sessions/{sid}/queue/{qid}/promote", response_model=QueueItemResponse)
    async def promote_queue_item(sid: str, qid: str) -> QueueItemResponse:
        return await manager.promote_queue_item(sid, qid)


def _register_control_and_topology_routes(router: APIRouter, manager: SessionManager) -> None:
    @router.post("/sessions/{sid}/stop", response_model=StopSessionResponse)
    async def stop_session(sid: str) -> StopSessionResponse:
        return await manager.stop_session(sid)

    @router.post("/sessions/{sid}/cancel", response_model=StopSessionResponse)
    async def cancel_session(sid: str) -> StopSessionResponse:
        return await manager.stop_session(sid)

    @router.post(
        "/sessions/{sid}/resume",
        response_model=ResumeSessionResponse,
        status_code=status.HTTP_202_ACCEPTED,
    )
    async def resume_session(sid: str, body: ResumeSessionRequest | None = None) -> ResumeSessionResponse:
        return await manager.resume_session(sid, body or ResumeSessionRequest())

    @router.post("/sessions/{sid}/rewind", response_model=RewindResponse)
    async def rewind_session(sid: str, body: RewindRequest) -> RewindResponse:
        return await manager.rewind_session(sid, body)

    @router.post("/sessions/{sid}/restore", response_model=RestoreResponse)
    async def restore_session(sid: str, body: RestoreRequest) -> RestoreResponse:
        return await manager.restore_session(sid, body)

    @router.post("/sessions/{sid}/fork", response_model=ForkResponse, status_code=status.HTTP_201_CREATED)
    async def fork_session(sid: str, body: ForkRequest) -> ForkResponse:
        return await manager.fork_session(sid, body)

    @router.post("/sessions/{sid}/promote", response_model=SessionResponse)
    async def promote_session(sid: str, body: PromoteSessionRequest | None = None) -> SessionResponse:
        return await manager.promote_session(sid, body or PromoteSessionRequest())

    @router.post("/sessions/{sid}/side-chats/{side_id}/merge", response_model=MergeSideChatResponse)
    async def merge_side_chat(
        sid: str,
        side_id: str,
        body: MergeSideChatRequest | None = None,
    ) -> MergeSideChatResponse:
        return await manager.merge_side_chat(sid, side_id, body or MergeSideChatRequest())

    @router.post("/sessions/{sid}/handover", response_model=HandoverResponse)
    async def handover_session(sid: str, body: HandoverRequest) -> HandoverResponse:
        return await manager.handover_session(sid, body)


def create_sessions_v2_router(
    session_manager: SessionManager,
    *,
    realtime: RealtimeHub | None = None,
    prefix: str = "/v1",
    dependencies: Sequence[Any] | None = None,
) -> APIRouter:
    """构造完整的 Ello v2 统一 Session 控制面 `APIRouter`（默认绑定 fail-closed Bearer 鉴权）。"""
    effective_deps = [Depends(require_v2_auth)] if dependencies is None else list(dependencies)
    router = APIRouter(prefix=prefix, tags=["sessions-v2"], dependencies=effective_deps)
    _register_crud_routes(router, session_manager)
    _register_records_and_stream_routes(router, session_manager, realtime)
    _register_messaging_and_queue_routes(router, session_manager)
    _register_control_and_topology_routes(router, session_manager)
    return router


__all__ = ["create_sessions_v2_router", "register_v2_exception_handlers", "require_v2_auth"]
