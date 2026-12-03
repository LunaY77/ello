# pyright: strict
"""工作区真 PTY 终端与活跃监听端口 FastAPI REST / WebSocket 路由。"""

from __future__ import annotations

from typing import Annotated

from fastapi import APIRouter, Body, Depends, Path, Query, status

from ello.api.deps import OptionalPortScannerDep, PortScannerDep, PtyManagerDep, require_auth
from ello.schemas.terminals import (
    CreateTerminalRequest,
    DeleteTerminalResponse,
    ListeningPortListResponse,
    ResizeTerminalRequest,
    SignalTerminalRequest,
    SignalTerminalResponse,
    TerminalListResponse,
    TerminalSnapshot,
)

from .terminals_ws import WS_CLOSE_TERMINAL_NOT_FOUND
from .terminals_ws import router as ws_router

router = APIRouter(tags=["terminals"])
_http_router = APIRouter(dependencies=[Depends(require_auth)])


@_http_router.post(
    "/worktrees/{wid}/terminals",
    response_model=TerminalSnapshot,
    status_code=status.HTTP_201_CREATED,
)
async def create_terminal(
    wid: Annotated[str, Path(min_length=1)],
    manager: PtyManagerDep,
    scanner: OptionalPortScannerDep,
    payload: Annotated[CreateTerminalRequest | None, Body()] = None,
) -> TerminalSnapshot:
    """在指定 Worktree 下创建真实 POSIX PTY 终端。"""
    body = payload if payload is not None else CreateTerminalRequest()
    snapshot = await manager.create_terminal(
        wid,
        cwd=body.cwd,
        cols=body.cols,
        rows=body.rows,
        shell=body.shell,
        title=body.title,
    )
    if scanner is not None:
        scanner.invalidate(wid)
    return snapshot


@_http_router.get("/worktrees/{wid}/terminals", response_model=TerminalListResponse)
async def list_terminals(
    wid: Annotated[str, Path(min_length=1)],
    manager: PtyManagerDep,
    include_exited: Annotated[bool, Query()] = False,
) -> TerminalListResponse:
    """列举指定 Worktree 下活跃 PTY 终端及前台子进程元数据。"""
    items = await manager.list_terminals(wid, include_exited=include_exited)
    return TerminalListResponse(items=items, next_cursor=None, has_more=False)


@_http_router.delete("/terminals/{tid}", response_model=DeleteTerminalResponse)
async def delete_terminal(
    tid: Annotated[str, Path(min_length=1)],
    manager: PtyManagerDep,
    scanner: OptionalPortScannerDep,
) -> DeleteTerminalResponse:
    """按进程组优雅终止（SIGHUP -> SIGTERM -> SIGKILL）并销毁指定 PTY 终端。"""
    snapshot = await manager.delete_terminal(tid)
    if scanner is not None:
        scanner.invalidate(snapshot.worktree_id)
    return DeleteTerminalResponse(deleted=True, terminal=snapshot)


@_http_router.post("/terminals/{tid}/resize", response_model=TerminalSnapshot)
async def resize_terminal(
    tid: Annotated[str, Path(min_length=1)],
    payload: ResizeTerminalRequest,
    manager: PtyManagerDep,
) -> TerminalSnapshot:
    """通过 TIOCSWINSZ 实时调整指定 PTY 终端的行列尺寸。"""
    return await manager.resize_terminal(tid, cols=payload.cols, rows=payload.rows)


@_http_router.post("/terminals/{tid}/signal", response_model=SignalTerminalResponse)
async def signal_terminal(
    tid: Annotated[str, Path(min_length=1)],
    payload: SignalTerminalRequest,
    manager: PtyManagerDep,
) -> SignalTerminalResponse:
    """向指定 PTY 终端投递 POSIX 信号（如 SIGINT / SIGTERM）。"""
    delivered, snapshot = await manager.send_signal(tid, payload.signal)
    return SignalTerminalResponse(signal=delivered, terminal=snapshot)


@_http_router.get("/worktrees/{wid}/ports", response_model=ListeningPortListResponse)
async def list_worktree_ports(
    wid: Annotated[str, Path(min_length=1)],
    scanner: PortScannerDep,
    refresh: Annotated[bool, Query()] = False,
) -> ListeningPortListResponse:
    """返回指定 Worktree PTY 及后代进程树当前监听的活跃 TCP 端口列表。"""
    items = await scanner.scan_worktree(wid, force_refresh=refresh)
    return ListeningPortListResponse(worktree_id=wid, items=items, next_cursor=None, has_more=False)


router.include_router(_http_router)
router.include_router(ws_router)

__all__ = ["WS_CLOSE_TERMINAL_NOT_FOUND", "router"]
