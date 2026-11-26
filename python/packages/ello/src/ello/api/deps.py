"""FastAPI 依赖注入：Bearer 鉴权、停机写门禁、Shell/Database/UoW 与仓储。"""

import hmac
from collections.abc import AsyncIterator
from typing import Annotated, cast

from fastapi import Depends, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from ello.db import Database, UnitOfWork
from ello.repositories import (
    ApprovalRepository,
    ChangeRepository,
    EventRepository,
    OutboxRepository,
    RunRepository,
    SessionRepository,
    TimerRepository,
)
from ello.services.shell import Shell

from .errors import Fault

bearer_scheme = HTTPBearer(auto_error=False)


def get_shell(request: Request) -> Shell:
    """从应用状态获取 Shell 实例。"""
    return cast(Shell, request.app.state.shell)


def get_db(shell: Annotated[Shell, Depends(get_shell)]) -> Database:
    """获取控制面异步数据库实例。"""
    return shell.db


async def get_uow(db: Annotated[Database, Depends(get_db)]) -> AsyncIterator[UnitOfWork]:
    """为写操作请求提供受追踪的异步工作单元。"""
    async with db.uow() as uow:
        yield uow


def require_auth(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> None:
    """校验 Bearer Token 与停机写门禁。"""
    if request.method == "OPTIONS":
        return
    expected_token = cast(bytes, request.app.state.token)
    if credentials is None or credentials.scheme.lower() != "bearer":
        raw_auth = request.headers.get("authorization", "")
        raise Fault(401, "A0009" if raw_auth else "A0005", "Unauthorized")
    if not hmac.compare_digest(credentials.credentials.encode(), expected_token):
        raise Fault(401, "A0009", "Unauthorized")
    shell = get_shell(request)
    if shell.worker.stopping and request.method not in ("GET", "HEAD"):
        raise Fault(503, "B2011", "Shutting down")


def get_session_repo(db: Annotated[Database, Depends(get_db)]) -> SessionRepository:
    """构造 SessionRepository。"""
    return SessionRepository(db)


def get_event_repo(db: Annotated[Database, Depends(get_db)]) -> EventRepository:
    """构造 EventRepository。"""
    return EventRepository(db)


def get_outbox_repo(db: Annotated[Database, Depends(get_db)]) -> OutboxRepository:
    """构造 OutboxRepository。"""
    return OutboxRepository(db)


def get_change_repo(db: Annotated[Database, Depends(get_db)]) -> ChangeRepository:
    """构造 ChangeRepository。"""
    return ChangeRepository(db)


def get_approval_repo(db: Annotated[Database, Depends(get_db)]) -> ApprovalRepository:
    """构造 ApprovalRepository。"""
    return ApprovalRepository(db)


def get_run_repo(db: Annotated[Database, Depends(get_db)]) -> RunRepository:
    """构造 RunRepository。"""
    return RunRepository(db)


def get_timer_repo(db: Annotated[Database, Depends(get_db)]) -> TimerRepository:
    """构造 TimerRepository。"""
    return TimerRepository(db)
