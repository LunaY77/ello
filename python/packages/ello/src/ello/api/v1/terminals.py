# pyright: strict
"""工作区真 PTY 终端与活跃监听端口 FastAPI REST / WebSocket 路由。"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
from collections.abc import Callable, Coroutine, Mapping, Sequence
from typing import Annotated, Any, cast

from fastapi import (
    APIRouter,
    Body,
    Depends,
    Path,
    Query,
    Request,
    Response,
    WebSocket,
    WebSocketDisconnect,
    params,
    status,
)
from fastapi.encoders import jsonable_encoder
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastapi.routing import APIRoute
from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue, TypeAdapter, ValidationError, field_validator

from ello.core.errors import DomainError, ResourceNotFoundError
from ello.realtime.ws import (
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_NORMAL,
    WS_CLOSE_UNAUTHORIZED,
    ManagedWebSocket,
    TokenVerifier,
    WebSocketAuthError,
    WebSocketCapacityError,
    WebSocketDrainingError,
    WebSocketManager,
    extract_ws_token,
    verify_ws_token,
)
from ello.workspace.ports import ListeningPort, PortScanner
from ello.workspace.pty import (
    ALLOWED_SIGNAL_NAMES,
    DEFAULT_COLS,
    DEFAULT_ROWS,
    MAX_COLS,
    MAX_ROWS,
    MIN_COLS,
    MIN_ROWS,
    PtyError,
    PtyExitedError,
    PtyManager,
    PtySession,
    PtyStreamItem,
    TerminalSignalName,
    TerminalSnapshot,
)

from ..deps import require_auth

WS_CLOSE_TERMINAL_NOT_FOUND = 4404
_REPLAY_CHUNK_BYTES = 16 * 1024

_JSON_OBJECT_ADAPTER: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])

type PtyManagerProvider = PtyManager | Callable[[Request | WebSocket], PtyManager]
type PortScannerProvider = PortScanner | Callable[[Request], PortScanner]
type WsManagerProvider = WebSocketManager | Callable[[WebSocket], WebSocketManager]


class CreateTerminalRequest(BaseModel):
    """创建工作区 PTY 终端的严格请求体。"""

    model_config = ConfigDict(extra="forbid")

    cwd: str | None = None
    cols: int = Field(default=DEFAULT_COLS, ge=MIN_COLS, le=MAX_COLS)
    rows: int = Field(default=DEFAULT_ROWS, ge=MIN_ROWS, le=MAX_ROWS)
    shell: str | None = None
    title: str | None = Field(default=None, max_length=120)

    @field_validator("cwd", "shell")
    @classmethod
    def _reject_null_bytes(cls, value: str | None) -> str | None:
        if value is not None and "\x00" in value:
            raise ValueError("Path value must not contain null bytes.")
        return value

    @field_validator("title")
    @classmethod
    def _validate_title(cls, value: str | None) -> str | None:
        if value is None:
            return None
        stripped = value.strip()
        if not stripped:
            raise ValueError("title must not be blank.")
        return stripped


class ResizeTerminalRequest(BaseModel):
    """调整 PTY 终端行列尺寸的严格请求体。"""

    model_config = ConfigDict(extra="forbid")

    cols: int = Field(ge=MIN_COLS, le=MAX_COLS)
    rows: int = Field(ge=MIN_ROWS, le=MAX_ROWS)


class SignalTerminalRequest(BaseModel):
    """向 PTY 终端投递 POSIX 信号的严格请求体。"""

    model_config = ConfigDict(extra="forbid")

    signal: str = Field(min_length=1, max_length=32)

    @field_validator("signal")
    @classmethod
    def _validate_signal(cls, value: str) -> str:
        normalized = value.strip().upper()
        if normalized not in ALLOWED_SIGNAL_NAMES:
            allowed = ", ".join(sorted(ALLOWED_SIGNAL_NAMES))
            raise ValueError(f"Unsupported signal '{value}'. Allowed signals: {allowed}.")
        return normalized


class TerminalListResponse(BaseModel):
    """工作区 PTY 终端列表响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    items: list[TerminalSnapshot]
    next_cursor: str | None = None
    has_more: bool = False


class DeleteTerminalResponse(BaseModel):
    """终止并移除 PTY 终端的响应载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    deleted: bool = True
    terminal: TerminalSnapshot


class SignalTerminalResponse(BaseModel):
    """向 PTY 终端投递信号后的响应载荷。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    signal: TerminalSignalName
    terminal: TerminalSnapshot


class ListeningPortListResponse(BaseModel):
    """工作区活跃监听 TCP 端口列表响应信封。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    worktree_id: str
    items: list[ListeningPort]
    next_cursor: str | None = None
    has_more: bool = False


def _validation_error_response(exc: RequestValidationError) -> JSONResponse:
    encoded_errors = jsonable_encoder(exc.errors())
    return JSONResponse(
        status_code=status.HTTP_422_UNPROCESSABLE_CONTENT,
        content={
            "error": {
                "code": "VALIDATION_ERROR",
                "message": "Request validation failed.",
                "retryable": False,
                "details": {"errors": encoded_errors},
            }
        },
    )


class _TerminalsV2Route(APIRoute):
    """将领域异常、PTY 异常与 Pydantic 422 校验错误统一翻译为 v2 错误信封。"""

    def get_route_handler(self) -> Callable[[Request], Coroutine[Any, Any, Response]]:
        original_handler = super().get_route_handler()

        async def _wrapped(request: Request) -> Response:
            try:
                return await original_handler(request)
            except DomainError as exc:
                return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())
            except PtyError as exc:
                return JSONResponse(status_code=exc.http_status, content=exc.to_envelope())
            except RequestValidationError as exc:
                return _validation_error_response(exc)

        return _wrapped


def _resolve_pty_manager(conn: Request | WebSocket, provider: PtyManagerProvider | None) -> PtyManager:
    if isinstance(provider, PtyManager):
        return provider
    if callable(provider):
        return provider(conn)
    candidate = getattr(conn.app.state, "pty_manager", None)
    if isinstance(candidate, PtyManager):
        return candidate
    raise PtyError("PTY manager is not configured on application state.")


def _resolve_port_scanner(
    request: Request,
    provider: PortScannerProvider | None,
    *,
    required: bool,
) -> PortScanner | None:
    if isinstance(provider, PortScanner):
        return provider
    if callable(provider):
        return provider(request)
    candidate = getattr(request.app.state, "port_scanner", None)
    if isinstance(candidate, PortScanner):
        return candidate
    if required:
        raise PtyError("Port scanner is not configured on application state.")
    return None


def _resolve_ws_manager(
    websocket: WebSocket,
    provider: WsManagerProvider | None,
    fallback: WebSocketManager,
) -> WebSocketManager:
    if isinstance(provider, WebSocketManager):
        return provider
    if callable(provider):
        return provider(websocket)
    candidate = getattr(websocket.app.state, "ws_manager", None)
    if isinstance(candidate, WebSocketManager):
        return candidate
    hub = getattr(websocket.app.state, "realtime_hub", None)
    hub_ws = getattr(hub, "ws", None) if hub is not None else None
    if isinstance(hub_ws, WebSocketManager):
        return hub_ws
    return fallback


async def _evaluate_verifier(verifier: TokenVerifier, presented: str | None) -> bool:
    result = verifier(presented)
    if inspect.isawaitable(result):
        return bool(await result)
    return bool(result)


def _resolve_ws_auth_source(
    websocket: WebSocket,
    ws_token_verifier: TokenVerifier | None,
    ws_token: str | bytes | None,
) -> tuple[TokenVerifier | None, str | bytes | None]:
    if ws_token_verifier is not None:
        return ws_token_verifier, None
    if ws_token is not None:
        return None, ws_token
    state_verifier = getattr(websocket.app.state, "ws_token_verifier", None)
    if callable(state_verifier):
        return cast(TokenVerifier, state_verifier), None
    state_token = getattr(websocket.app.state, "token", None)
    if isinstance(state_token, (str, bytes)):
        return None, state_token
    return None, None


async def _close_ws_silently(websocket: WebSocket, code: int, reason: str) -> None:
    with contextlib.suppress(OSError, RuntimeError):
        await websocket.close(code=code, reason=reason)


def _parse_json_object(raw_text: str) -> dict[str, JsonValue] | None:
    try:
        return _JSON_OBJECT_ADAPTER.validate_json(raw_text)
    except ValidationError:
        return None


async def _send_replay_chunks(managed: ManagedWebSocket, replay_bytes: bytes) -> None:
    if not replay_bytes:
        return
    view = memoryview(replay_bytes)
    for offset in range(0, len(view), _REPLAY_CHUNK_BYTES):
        await managed.send_bytes(bytes(view[offset : offset + _REPLAY_CHUNK_BYTES]))


async def _handle_ws_json_control(
    payload: Mapping[str, JsonValue],
    managed: ManagedWebSocket,
    session: PtySession,
) -> None:
    msg_type = payload.get("type")
    if msg_type == "resize":
        try:
            req = ResizeTerminalRequest.model_validate({key: val for key, val in payload.items() if key != "type"})
            await session.resize(req.cols, req.rows)
        except (ValidationError, PtyError) as exc:
            await managed.send_json({"type": "error", "code": "INVALID_RESIZE", "message": str(exc)})
        return

    if msg_type == "signal":
        try:
            req = SignalTerminalRequest.model_validate({key: val for key, val in payload.items() if key != "type"})
            await session.send_signal(req.signal)
        except (ValidationError, PtyError) as exc:
            await managed.send_json({"type": "error", "code": "INVALID_SIGNAL", "message": str(exc)})
        return

    if msg_type == "input":
        raw_data = payload.get("data")
        if not isinstance(raw_data, str):
            await managed.send_json(
                {"type": "error", "code": "INVALID_INPUT", "message": "input frame requires string 'data'."}
            )
            return
        with contextlib.suppress(PtyExitedError):
            await session.write(raw_data)
        return

    await managed.send_json(
        {"type": "error", "code": "INVALID_FRAME", "message": f"Unsupported control message type: {msg_type!r}"}
    )


async def _pump_pty_to_ws(queue: asyncio.Queue[PtyStreamItem], managed: ManagedWebSocket) -> None:
    try:
        while not managed.is_closed:
            item = await queue.get()
            if item.kind == "output":
                if item.data:
                    await managed.send_bytes(item.data)
            else:
                await managed.send_json({"type": "exit", "code": item.exit_code})
                return
    except (WebSocketDisconnect, RuntimeError, OSError):
        return


async def _handle_inbound_text(raw_text: str, managed: ManagedWebSocket, session: PtySession) -> None:
    if await managed.handle_control_text(raw_text):
        return
    if raw_text.startswith("{"):
        parsed = _parse_json_object(raw_text)
        if parsed is not None and "type" in parsed:
            await _handle_ws_json_control(parsed, managed, session)
            return
    with contextlib.suppress(PtyExitedError):
        await session.write(raw_text)


async def _pump_ws_to_pty(
    websocket: WebSocket,
    managed: ManagedWebSocket,
    session: PtySession,
) -> None:
    try:
        while not managed.is_closed:
            message = await websocket.receive()
            msg_type = message.get("type")
            if msg_type == "websocket.disconnect":
                return
            if msg_type != "websocket.receive":
                continue
            managed.record_activity()
            raw_bytes = message.get("bytes")
            if isinstance(raw_bytes, bytes):
                with contextlib.suppress(PtyExitedError):
                    await session.write(raw_bytes)
                continue
            raw_text = message.get("text")
            if isinstance(raw_text, str):
                await _handle_inbound_text(raw_text, managed, session)
    except (WebSocketDisconnect, RuntimeError, OSError):
        return


async def _accept_terminal_ws(
    websocket: WebSocket,
    *,
    tid: str,
    manager: PtyManager,
    ws_manager: WebSocketManager,
    ws_token_verifier: TokenVerifier | None,
    ws_token: str | bytes | None,
    enable_ws_heartbeat: bool,
) -> tuple[ManagedWebSocket, PtySession] | None:
    if ws_manager.is_draining or manager.is_draining:
        await _close_ws_silently(websocket, WS_CLOSE_GOING_AWAY, "Server draining")
        return None

    presented = extract_ws_token(dict(websocket.headers), dict(websocket.query_params))
    verifier, expected_token = _resolve_ws_auth_source(websocket, ws_token_verifier, ws_token)

    if verifier is not None or expected_token is not None:
        if verifier is not None:
            authorized = await _evaluate_verifier(verifier, presented)
        elif expected_token is not None:
            authorized = verify_ws_token(presented, expected_token)
        else:
            authorized = False
        if not authorized:
            await _close_ws_silently(websocket, WS_CLOSE_UNAUTHORIZED, "Unauthorized")
            return None
        try:
            session = manager.get_session(tid)
        except ResourceNotFoundError:
            await _close_ws_silently(websocket, WS_CLOSE_TERMINAL_NOT_FOUND, "Terminal not found")
            return None
        try:
            managed = await ws_manager.accept(
                websocket,
                channel="terminal",
                presented_token=presented,
                verifier=lambda _tok: True,
                metadata={"terminal_id": tid, "worktree_id": session.worktree_id},
                enable_heartbeat=enable_ws_heartbeat,
            )
        except (WebSocketAuthError, WebSocketDrainingError, WebSocketCapacityError):
            return None
        return managed, session

    try:
        managed = await ws_manager.accept(
            websocket,
            channel="terminal",
            presented_token=presented,
            metadata={"terminal_id": tid},
            enable_heartbeat=enable_ws_heartbeat,
        )
    except (WebSocketAuthError, WebSocketDrainingError, WebSocketCapacityError):
        return None

    try:
        session = manager.get_session(tid)
    except ResourceNotFoundError:
        await ws_manager.disconnect(
            managed.connection_id,
            code=WS_CLOSE_TERMINAL_NOT_FOUND,
            reason="Terminal not found",
        )
        return None
    managed.metadata["worktree_id"] = session.worktree_id
    return managed, session


async def _stream_terminal_session(
    websocket: WebSocket,
    managed: ManagedWebSocket,
    session: PtySession,
    ws_manager: WebSocketManager,
) -> None:
    sub = session.subscribe()
    try:
        await _send_replay_chunks(managed, sub.replay_bytes)
        await managed.send_json(
            {
                "type": "replay_done",
                "terminal_id": session.id,
                "cols": session.cols,
                "rows": session.rows,
                "status": session.status,
            }
        )
        if sub.exited:
            await managed.send_json({"type": "exit", "code": sub.exit_code})
            return

        out_task = asyncio.create_task(_pump_pty_to_ws(sub.queue, managed), name=f"pty-ws-out:{session.id}")
        in_task = asyncio.create_task(_pump_ws_to_pty(websocket, managed, session), name=f"pty-ws-in:{session.id}")
        try:
            done, pending = await asyncio.wait({out_task, in_task}, return_when=asyncio.FIRST_COMPLETED)
            for task in pending:
                task.cancel()
            if pending:
                await asyncio.gather(*pending, return_exceptions=True)
            await asyncio.gather(*done, return_exceptions=True)
        finally:
            for task in (out_task, in_task):
                if not task.done():
                    task.cancel()
            await asyncio.gather(out_task, in_task, return_exceptions=True)
    except (WebSocketDisconnect, RuntimeError, OSError) as exc:
        logger.debug("PTY WebSocket 会话 {} 断开连接（PTY 保持存活）: {}", session.id, exc)
    finally:
        sub.close()
        await ws_manager.disconnect(managed.connection_id, code=WS_CLOSE_NORMAL)


def _build_http_terminals_router(
    *,
    pty_manager: PtyManagerProvider | None,
    port_scanner: PortScannerProvider | None,
    dependencies: Sequence[params.Depends] | None,
) -> APIRouter:
    http_router = APIRouter(
        route_class=_TerminalsV2Route,
        dependencies=list(dependencies) if dependencies is not None else [],
    )

    @http_router.post(
        "/worktrees/{wid}/terminals",
        response_model=TerminalSnapshot,
        status_code=status.HTTP_201_CREATED,
    )
    async def create_terminal(
        request: Request,
        wid: Annotated[str, Path(min_length=1)],
        payload: Annotated[CreateTerminalRequest | None, Body()] = None,
    ) -> TerminalSnapshot:
        """在指定 Worktree 下创建真实 POSIX PTY 终端。"""
        body = payload if payload is not None else CreateTerminalRequest()
        manager = _resolve_pty_manager(request, pty_manager)
        snapshot = await manager.create_terminal(
            wid,
            cwd=body.cwd,
            cols=body.cols,
            rows=body.rows,
            shell=body.shell,
            title=body.title,
        )
        scanner = _resolve_port_scanner(request, port_scanner, required=False)
        if scanner is not None:
            scanner.invalidate(wid)
        return snapshot

    @http_router.get("/worktrees/{wid}/terminals", response_model=TerminalListResponse)
    async def list_terminals(
        request: Request,
        wid: Annotated[str, Path(min_length=1)],
        include_exited: Annotated[bool, Query()] = False,
    ) -> TerminalListResponse:
        """列举指定 Worktree 下活跃 PTY 终端及前台子进程元数据。"""
        manager = _resolve_pty_manager(request, pty_manager)
        items = await manager.list_terminals(wid, include_exited=include_exited)
        return TerminalListResponse(items=items, next_cursor=None, has_more=False)

    @http_router.delete("/terminals/{tid}", response_model=DeleteTerminalResponse)
    async def delete_terminal(
        request: Request,
        tid: Annotated[str, Path(min_length=1)],
    ) -> DeleteTerminalResponse:
        """按进程组优雅终止（SIGHUP -> SIGTERM -> SIGKILL）并销毁指定 PTY 终端。"""
        manager = _resolve_pty_manager(request, pty_manager)
        snapshot = await manager.delete_terminal(tid)
        scanner = _resolve_port_scanner(request, port_scanner, required=False)
        if scanner is not None:
            scanner.invalidate(snapshot.worktree_id)
        return DeleteTerminalResponse(deleted=True, terminal=snapshot)

    @http_router.post("/terminals/{tid}/resize", response_model=TerminalSnapshot)
    async def resize_terminal(
        request: Request,
        tid: Annotated[str, Path(min_length=1)],
        payload: ResizeTerminalRequest,
    ) -> TerminalSnapshot:
        """通过 TIOCSWINSZ 实时调整指定 PTY 终端的行列尺寸。"""
        manager = _resolve_pty_manager(request, pty_manager)
        return await manager.resize_terminal(tid, cols=payload.cols, rows=payload.rows)

    @http_router.post("/terminals/{tid}/signal", response_model=SignalTerminalResponse)
    async def signal_terminal(
        request: Request,
        tid: Annotated[str, Path(min_length=1)],
        payload: SignalTerminalRequest,
    ) -> SignalTerminalResponse:
        """向指定 PTY 终端投递 POSIX 信号（如 SIGINT / SIGTERM）。"""
        manager = _resolve_pty_manager(request, pty_manager)
        delivered, snapshot = await manager.send_signal(tid, payload.signal)
        return SignalTerminalResponse(signal=delivered, terminal=snapshot)

    @http_router.get("/worktrees/{wid}/ports", response_model=ListeningPortListResponse)
    async def list_worktree_ports(
        request: Request,
        wid: Annotated[str, Path(min_length=1)],
        refresh: Annotated[bool, Query()] = False,
    ) -> ListeningPortListResponse:
        """返回指定 Worktree PTY 及后代进程树当前监听的活跃 TCP 端口列表。"""
        scanner = _resolve_port_scanner(request, port_scanner, required=True)
        if scanner is None:
            raise PtyError("Port scanner is not configured on application state.")
        items = await scanner.scan_worktree(wid, force_refresh=refresh)
        return ListeningPortListResponse(worktree_id=wid, items=items, next_cursor=None, has_more=False)

    return http_router


def create_terminals_router(
    *,
    pty_manager: PtyManagerProvider | None = None,
    port_scanner: PortScannerProvider | None = None,
    ws_manager: WsManagerProvider | None = None,
    ws_token_verifier: TokenVerifier | None = None,
    ws_token: str | bytes | None = None,
    prefix: str = "",
    dependencies: Sequence[params.Depends] | None = None,
    enable_ws_heartbeat: bool = True,
) -> APIRouter:
    """构造工作区 PTY 终端 REST/WebSocket 与活跃监听端口发现路由工厂。"""
    fallback_ws_manager = WebSocketManager()
    outer = APIRouter(prefix=prefix, tags=["terminals"])
    outer.include_router(
        _build_http_terminals_router(
            pty_manager=pty_manager,
            port_scanner=port_scanner,
            dependencies=dependencies,
        )
    )

    @outer.websocket("/terminals/{tid}/ws")
    async def terminal_websocket(
        websocket: WebSocket,
        tid: Annotated[str, Path(min_length=1)],
    ) -> None:
        """真 PTY 双向 WebSocket 通道：常时令牌鉴权、128KB 环形回放、实时输入输出与断连保活。"""
        active_ws_manager = _resolve_ws_manager(websocket, ws_manager, fallback_ws_manager)
        try:
            manager = _resolve_pty_manager(websocket, pty_manager)
        except PtyError:
            await _close_ws_silently(websocket, WS_CLOSE_GOING_AWAY, "PTY manager unavailable")
            return

        accepted = await _accept_terminal_ws(
            websocket,
            tid=tid,
            manager=manager,
            ws_manager=active_ws_manager,
            ws_token_verifier=ws_token_verifier,
            ws_token=ws_token,
            enable_ws_heartbeat=enable_ws_heartbeat,
        )
        if accepted is None:
            return
        managed, session = accepted
        await _stream_terminal_session(websocket, managed, session, active_ws_manager)

    return outer


router = create_terminals_router(dependencies=[Depends(require_auth)])

__all__ = [
    "WS_CLOSE_TERMINAL_NOT_FOUND",
    "CreateTerminalRequest",
    "DeleteTerminalResponse",
    "ListeningPortListResponse",
    "ResizeTerminalRequest",
    "SignalTerminalRequest",
    "SignalTerminalResponse",
    "TerminalListResponse",
    "create_terminals_router",
    "router",
]
