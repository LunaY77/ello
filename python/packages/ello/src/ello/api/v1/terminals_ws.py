# pyright: strict
"""工作区 PTY 终端双向 WebSocket 通道（`WS /v1/terminals/{tid}/ws`）。"""

from __future__ import annotations

import asyncio
import contextlib
import inspect
from collections.abc import Mapping
from typing import Annotated, cast

from fastapi import APIRouter, Path, WebSocket, WebSocketDisconnect
from pydantic import JsonValue, TypeAdapter, ValidationError

from ello.core.errors import ResourceNotFoundError
from ello.core.logging import log
from ello.core.runtime import AppRuntime
from ello.schemas.terminals import ResizeTerminalRequest, SignalTerminalRequest
from ello.services.realtime.ws import (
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
from ello.services.workspace.pty import PtyError, PtyExitedError, PtyManager, PtySession, PtyStreamItem

WS_CLOSE_TERMINAL_NOT_FOUND = 4404
_REPLAY_CHUNK_BYTES = 16 * 1024
_JSON_OBJECT_ADAPTER: TypeAdapter[dict[str, JsonValue]] = TypeAdapter(dict[str, JsonValue])
_FALLBACK_WS_MANAGER = WebSocketManager()

router = APIRouter(tags=["terminals"])


def _resolve_pty_manager(websocket: WebSocket) -> PtyManager | None:
    runtime = getattr(websocket.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime.modules.pty_manager
    candidate = getattr(websocket.app.state, "pty_manager", None)
    return candidate if isinstance(candidate, PtyManager) else None


def _resolve_ws_manager(websocket: WebSocket) -> WebSocketManager:
    runtime = getattr(websocket.app.state, "runtime", None)
    if isinstance(runtime, AppRuntime):
        return runtime.resources.realtime_hub.ws
    candidate = getattr(websocket.app.state, "ws_manager", None)
    if isinstance(candidate, WebSocketManager):
        return candidate
    hub = getattr(websocket.app.state, "realtime_hub", None)
    hub_ws = getattr(hub, "ws", None) if hub is not None else None
    return hub_ws if isinstance(hub_ws, WebSocketManager) else _FALLBACK_WS_MANAGER


async def _evaluate_verifier(verifier: TokenVerifier, presented: str | None) -> bool:
    result = verifier(presented)
    if inspect.isawaitable(result):
        return bool(await result)
    return bool(result)


def _resolve_ws_auth_source(websocket: WebSocket) -> tuple[TokenVerifier | None, str | bytes | None]:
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
            if item.kind != "output":
                await managed.send_json({"type": "exit", "code": item.exit_code})
                return
            if item.data:
                await managed.send_bytes(item.data)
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


async def _dispatch_ws_frame(
    message: Mapping[str, object],
    managed: ManagedWebSocket,
    session: PtySession,
) -> bool:
    msg_type = message.get("type")
    if msg_type == "websocket.disconnect":
        return False
    if msg_type != "websocket.receive":
        return True
    managed.record_activity()
    raw_bytes = message.get("bytes")
    if isinstance(raw_bytes, bytes):
        with contextlib.suppress(PtyExitedError):
            await session.write(raw_bytes)
        return True
    raw_text = message.get("text")
    if isinstance(raw_text, str):
        await _handle_inbound_text(raw_text, managed, session)
    return True


async def _pump_ws_to_pty(
    websocket: WebSocket,
    managed: ManagedWebSocket,
    session: PtySession,
) -> None:
    try:
        while not managed.is_closed:
            message = await websocket.receive()
            if not await _dispatch_ws_frame(message, managed, session):
                return
    except (WebSocketDisconnect, RuntimeError, OSError):
        return


async def _accept_terminal_ws(
    websocket: WebSocket,
    *,
    tid: str,
    manager: PtyManager,
    ws_manager: WebSocketManager,
    enable_ws_heartbeat: bool,
) -> tuple[ManagedWebSocket, PtySession] | None:
    if ws_manager.is_draining or manager.is_draining:
        await _close_ws_silently(websocket, WS_CLOSE_GOING_AWAY, "Server draining")
        return None

    presented = extract_ws_token(dict(websocket.headers), dict(websocket.query_params))
    verifier, expected_token = _resolve_ws_auth_source(websocket)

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


async def _run_duplex_pumps(
    websocket: WebSocket,
    managed: ManagedWebSocket,
    session: PtySession,
    queue: asyncio.Queue[PtyStreamItem],
) -> None:
    out_task = asyncio.create_task(_pump_pty_to_ws(queue, managed), name=f"pty-ws-out:{session.id}")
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

        await _run_duplex_pumps(websocket, managed, session, sub.queue)
    except (WebSocketDisconnect, RuntimeError, OSError) as exc:
        log.debug(
            "PTY WebSocket 会话断开连接，终端保持存活",
            event_name="terminal_ws_disconnected",
            terminal_id=session.id,
            error=str(exc),
        )
    finally:
        sub.close()
        await ws_manager.disconnect(managed.connection_id, code=WS_CLOSE_NORMAL)


@router.websocket("/terminals/{tid}/ws")
async def terminal_websocket(
    websocket: WebSocket,
    tid: Annotated[str, Path(min_length=1)],
) -> None:
    """真 PTY 双向 WebSocket 通道：常时令牌鉴权、128KB 环形回放、实时输入输出与断连保活。"""
    active_ws_manager = _resolve_ws_manager(websocket)
    manager = _resolve_pty_manager(websocket)
    if manager is None:
        await _close_ws_silently(websocket, WS_CLOSE_GOING_AWAY, "PTY manager unavailable")
        return

    enable_heartbeat = bool(getattr(websocket.app.state, "ws_enable_heartbeat", True))
    accepted = await _accept_terminal_ws(
        websocket,
        tid=tid,
        manager=manager,
        ws_manager=active_ws_manager,
        enable_ws_heartbeat=enable_heartbeat,
    )
    if accepted is None:
        return
    managed, session = accepted
    await _stream_terminal_session(websocket, managed, session, active_ws_manager)


__all__ = ["WS_CLOSE_TERMINAL_NOT_FOUND", "router"]
