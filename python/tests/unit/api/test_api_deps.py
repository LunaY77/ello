"""api/deps.py 集中式依赖图、Annotated Depends 别名与鉴权/排水门禁单元测试。"""

from __future__ import annotations

import secrets
from pathlib import Path

import httpx
from fastapi import FastAPI

from ello.api.deps import (
    AuthDep,
    BotRegistryDep,
    BrowserServiceDep,
    DatabaseDep,
    InboxServiceDep,
    LifespanDep,
    MailboxServiceDep,
    RunSchedulerDep,
    RuntimeDep,
    SessionManagerDep,
    SettingsDep,
    StreamAuthDep,
    SwarmServiceDep,
    UsageServiceDep,
    WorkflowEngineDep,
)
from ello.api.errors import register_exception_handlers
from ello.assembly import Paths
from ello.core.runtime import AppRuntime, bind_runtime_state, build_runtime
from ello.core.settings import ElloConfig

_TEST_CONFIG = """
[models.roles]
primary = "flash"

[models.profiles.flash]
base_url = "https://example.invalid/v1"
api_model = "flash-model"
"""


def _make_runtime(tmp_path: Path, *, api_key_value: str | None = None) -> AppRuntime:
    home = tmp_path / "home"
    home.mkdir(parents=True, exist_ok=True)
    cfg_path = home / "config.toml"
    cfg_path.write_text(_TEST_CONFIG, encoding="utf-8")
    cfg_path.chmod(0o600)
    paths = Paths(home)
    bearer = api_key_value if api_key_value is not None else secrets.token_hex(8)
    return build_runtime(paths, config=ElloConfig.load(cfg_path), api_token=bearer, configure_logs=False)


async def test_centralized_deps_derive_from_app_runtime(tmp_path: Path) -> None:
    bearer = secrets.token_hex(8)
    runtime = _make_runtime(tmp_path, api_key_value=bearer)
    app = FastAPI()
    register_exception_handlers(app)
    bind_runtime_state(app.state, runtime, token=bearer)

    @app.get("/inspect")
    async def inspect_deps(
        rt: RuntimeDep,
        settings: SettingsDep,
        db: DatabaseDep,
        lifespan: LifespanDep,
        bots: BotRegistryDep,
        sessions: SessionManagerDep,
        scheduler: RunSchedulerDep,
        inbox: InboxServiceDep,
        workflows: WorkflowEngineDep,
        browser: BrowserServiceDep,
        swarm: SwarmServiceDep,
        mailbox: MailboxServiceDep,
        usage: UsageServiceDep,
    ) -> dict[str, bool]:
        return {
            "runtime": rt is runtime,
            "settings": settings is runtime.settings,
            "db": db is runtime.resources.database,
            "lifespan": lifespan is runtime.lifespan,
            "bots": bots is runtime.modules.bot_registry,
            "sessions": sessions is runtime.modules.session_manager,
            "scheduler": scheduler is runtime.modules.scheduler,
            "inbox": inbox is runtime.modules.inbox_service,
            "workflows": workflows is runtime.modules.workflow_engine,
            "browser": browser is runtime.modules.browser_service,
            "swarm": swarm is runtime.modules.swarm_service,
            "mailbox": mailbox is runtime.modules.mailbox_service,
            "usage": usage is runtime.modules.usage_service,
        }

    try:
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            resp = await client.get("/inspect")
            assert resp.status_code == 200
            assert all(resp.json().values())
    finally:
        await runtime.close()


async def test_get_runtime_returns_503_when_unconfigured() -> None:
    app = FastAPI()
    register_exception_handlers(app)

    @app.get("/needs-runtime")
    async def needs_runtime(_rt: RuntimeDep) -> dict[str, str]:
        return {"ok": "true"}

    transport = httpx.ASGITransport(app=app)
    async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
        resp = await client.get("/needs-runtime")
        assert resp.status_code == 503
        assert resp.json()["error"]["code"] == "SERVICE_UNAVAILABLE"


async def test_auth_draining_and_stream_ticket_dependencies(tmp_path: Path) -> None:
    bearer = secrets.token_hex(8)
    runtime = _make_runtime(tmp_path, api_key_value=bearer)
    app = FastAPI()
    register_exception_handlers(app)
    bind_runtime_state(app.state, runtime, token=bearer)

    @app.get("/protected")
    async def protected_get(_auth: AuthDep) -> dict[str, str]:
        return {"ok": "get"}

    @app.post("/protected")
    async def protected_post(_auth: AuthDep) -> dict[str, str]:
        return {"ok": "post"}

    @app.get("/stream")
    async def stream_endpoint(_auth: StreamAuthDep) -> dict[str, str]:
        return {"ok": "stream"}

    try:
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 无凭据 -> 401 MISSING_AUTH
            r_missing = await client.get("/protected")
            assert r_missing.status_code == 401
            assert r_missing.json()["error"]["code"] == "MISSING_AUTH"

            # 错误凭据 -> 401 UNAUTHORIZED
            r_wrong = await client.get("/protected", headers={"Authorization": "Bearer wrong"})
            assert r_wrong.status_code == 401
            assert r_wrong.json()["error"]["code"] == "UNAUTHORIZED"

            # 正确凭据 -> 200
            auth_headers = {"Authorization": f"Bearer {bearer}"}
            assert (await client.post("/protected", headers=auth_headers)).status_code == 200

            # 一次性短票据流鉴权
            ticket, _ = runtime.resources.stream_tickets.issue()
            assert (await client.get(f"/stream?ticket={ticket}")).status_code == 200
            assert (await client.get(f"/stream?ticket={ticket}")).status_code == 401

            # 停机排水阶段：GET 仍放行，写请求返回 503 SERVER_DRAINING
            app.state.draining = True
            assert (await client.get("/protected", headers=auth_headers)).status_code == 200
            r_draining = await client.post("/protected", headers=auth_headers)
            assert r_draining.status_code == 503
            assert r_draining.json()["error"]["code"] == "SERVER_DRAINING"
    finally:
        await runtime.close()
