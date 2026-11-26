"""供控制台查看角色、读取原始记录和取消当前运行。"""

import asyncio
import contextlib

from starlette.requests import Request
from starlette.routing import Route

from ello.agents import BUILTIN
from ello.harness.raw import page
from ello.repositories import SessionRepository
from ello.services.shell import Shell
from ello_agent.errors import ModelConfigError

from .api import Fault, JSONResponse, integer


def delegation_routes(shell: Shell) -> list[Route]:
    sessions = SessionRepository(shell.db)

    async def session(r: Request):
        row = await sessions.get(r.path_params["sid"])
        if row is None:
            raise Fault(404, "B2001", "Session not found")
        return row

    async def cancel(r: Request):
        row = await session(r)
        return JSONResponse(dict(cancelled=bool(await shell.worker.cancel_session(row.id))))

    async def raw(r: Request):
        row = await session(r)
        if not row.raw_format:
            raise Fault(404, "A0007", "没有原始记录")
        path = shell.assembly.sessions.path(row.id).with_suffix(".raw.jsonl")
        after = integer(r.query_params.get("after"), -1, minimum=-1)
        limit = integer(r.query_params.get("limit"), 200, 1000, 1)
        return JSONResponse(await asyncio.to_thread(page, path, after, limit))

    async def agents(r: Request):
        catalog = shell.assembly.agents
        items = []
        for name, d in catalog.definitions.items():
            resolved = None
            if d.model:
                with contextlib.suppress(ValueError, OSError, ModelConfigError):
                    resolved = (await shell.config.models.resolver(shell.home).resolve(d.model)).name
            path = catalog.paths[name]
            items.append(
                d.model_dump(
                    mode="json",
                    include={"name", "description", "harness", "boundary", "grants", "model", "tools", "delegable"},
                )
                | dict(origin="builtin" if path.parent == BUILTIN else "user", path=str(path), resolved_model=resolved)
            )
        return JSONResponse(dict(items=items))

    return [
        Route("/v1/agents", agents),
        Route("/v1/sessions/{sid}/raw", raw),
        Route("/v1/sessions/{sid}/cancel", cancel, methods=["POST"]),
    ]
