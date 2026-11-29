"""角色定义列表、原始运行记录与会话取消路由。"""

import asyncio
import contextlib
from typing import Annotated, Any

from fastapi import APIRouter, Depends, Query

from ello.agents import BUILTIN
from ello.harness.raw import page
from ello.repositories import SessionRepository
from ello.services.shell import Shell
from ello_agent.errors import ModelConfigError

from ..deps import get_session_repo, get_shell, require_auth
from ..errors import ErrorResponse, Fault
from ..schemas import AgentListResponse, RawRecordsResponse, SessionCancelResponse

router = APIRouter(tags=["delegations"], dependencies=[Depends(require_auth)])


@router.get("/agents", response_model=AgentListResponse)
async def list_agents(shell: Annotated[Shell, Depends(get_shell)]) -> dict[str, Any]:
    """列出全部已加载 Agent 定义及解析后的默认模型。"""
    catalog = shell.assembly.agents
    resolver = shell.config.models.resolver(shell.home)
    items: list[dict[str, Any]] = []
    for name, definition in catalog.definitions.items():
        resolved: str | None = None
        if definition.model:
            with contextlib.suppress(ValueError, OSError, ModelConfigError):
                resolved = (await resolver.resolve(definition.model)).name
        path = catalog.paths[name]
        origin = "builtin" if path.parent == BUILTIN else "user"
        dumped = definition.model_dump(
            mode="json",
            include={"name", "description", "harness", "boundary", "grants", "model", "tools", "delegable"},
        )
        items.append({**dumped, "origin": origin, "path": str(path), "resolved_model": resolved})
    return {"items": items}


@router.get(
    "/sessions/{sid}/raw",
    response_model=RawRecordsResponse,
    responses={404: {"model": ErrorResponse}},
)
async def get_session_raw_records(
    sid: str,
    shell: Annotated[Shell, Depends(get_shell)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
    after: Annotated[int, Query(ge=-1)] = -1,
    limit: Annotated[int, Query(ge=1, le=1000)] = 200,
) -> dict[str, Any]:
    """分页读取外部 Harness 会话的 .raw.jsonl 原始输出。"""
    row = await session_repo.get(sid)
    if row is None:
        raise Fault(404, "B2001", "Session not found")
    if not row.raw_format:
        raise Fault(404, "A0007", "没有原始记录")
    path = shell.assembly.sessions.path(row.id).with_suffix(".raw.jsonl")
    return await asyncio.to_thread(page, path, after, limit, raw_format=row.raw_format)


@router.post(
    "/sessions/{sid}/cancel",
    response_model=SessionCancelResponse,
    responses={404: {"model": ErrorResponse}},
)
async def cancel_session_run(
    sid: str,
    shell: Annotated[Shell, Depends(get_shell)],
    session_repo: Annotated[SessionRepository, Depends(get_session_repo)],
) -> dict[str, bool]:
    """取消指定会话当前正在执行的运行。"""
    row = await session_repo.get(sid)
    if row is None:
        raise Fault(404, "B2001", "Session not found")
    return {"cancelled": bool(await shell.worker.cancel_session(row.id))}
