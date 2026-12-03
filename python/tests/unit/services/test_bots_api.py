# pyright: strict
"""`/v1/bots/*` FastAPI ASGI 契约测试（CRUD、handle 重命名、乐观锁 409、extra='forbid' 与 D6 删除策略）。"""

from __future__ import annotations

from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from datetime import UTC, datetime, timedelta
from pathlib import Path

from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient

from ello.api.deps import get_bot_registry, require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.bots import router as bots_router
from ello.core.database import Database
from ello.services.bots import BotRegistry
from ello.services.realtime import RealtimeHub
from ello.services.runs import RunRepository
from ello.services.sessions import SessionRepository
from ello.services.workspace.repository import ProjectRepository


class _Clock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 1, 12, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        ts = self.current
        self.current = ts + timedelta(seconds=1)
        return ts


@asynccontextmanager
async def _bots_client(tmp_path: Path) -> AsyncGenerator[tuple[AsyncClient, Database, RealtimeHub, BotRegistry]]:
    db = Database(tmp_path, _Clock(), strict_slow_tx=True)
    await db.init()
    hub = RealtimeHub()
    registry = BotRegistry(db, tmp_path, realtime=hub)
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    app.dependency_overrides[get_bot_registry] = lambda: registry
    app.include_router(bots_router, prefix="/v1")
    transport = ASGITransport(app=app)
    async with AsyncClient(transport=transport, base_url="http://test") as client:
        try:
            yield client, db, hub, registry
        finally:
            await hub.close()
            await db.close()


async def test_bots_api_crud_rename_conflict_and_projects(tmp_path: Path) -> None:
    async with _bots_client(tmp_path) as (client, db, _hub, _registry):
        proj = await ProjectRepository(db).create(name="ello", root_path=str(tmp_path / "repo"))

        # 创建 Bot（纯 string 字段，无 LocalizedText）
        resp = await client.post(
            "/v1/bots",
            json={
                "handle": "dev-lead",
                "display_name": "Dev Lead",
                "role": "Lead software architect",
                "default_permission_mode": "accept_edits",
                "who_can_ask": "owner_only",
                "default_harness_id": "codex",
                "default_model": "gpt-5.3-codex",
                "fallback_model": "gpt-5-mini",
                "default_effort": "high",
                "default_fast": False,
                "allowed_skills": ["refactor"],
            },
        )
        assert resp.status_code == 201
        created = resp.json()
        bot_id = created["id"]
        assert bot_id.startswith("bot_")
        assert created["handle"] == "dev-lead"
        assert isinstance(created["role"], str)
        assert created["created_at"].endswith("Z")
        assert created["runtime_summary"]["active_run_count"] == 0

        # extra="forbid" 拒绝非法/只读字段
        bad_patch = await client.patch(
            f"/v1/bots/{bot_id}",
            json={"expected_revision": 1, "runtime_summary": {"active_run_count": 3}},
        )
        assert bad_patch.status_code == 422
        assert bad_patch.json()["error"]["code"] == "VALIDATION_ERROR"

        # handle 重命名 + 配置更新
        patched = await client.patch(
            f"/v1/bots/{bot_id}",
            json={
                "expected_revision": 1,
                "handle": "arch-lead",
                "default_permission_mode": "smart_auto",
                "allowed_skills": ["refactor", "review"],
            },
        )
        assert patched.status_code == 200
        assert patched.json()["id"] == bot_id
        assert patched.json()["handle"] == "arch-lead"
        assert patched.json()["revision"] == 2

        # 过期 expected_revision 返回 409 REVISION_CONFLICT
        conflict = await client.patch(
            f"/v1/bots/{bot_id}",
            json={"expected_revision": 1, "display_name": "Stale"},
        )
        assert conflict.status_code == 409
        err = conflict.json()["error"]
        assert err["code"] == "REVISION_CONFLICT"
        assert err["details"]["expected_revision"] == 1
        assert err["details"]["current_revision"] == 2

        # pause / resume / mute / unmute
        assert (await client.post(f"/v1/bots/{bot_id}/pause")).json()["paused"] is True
        assert (await client.post(f"/v1/bots/{bot_id}/resume")).json()["paused"] is False
        assert (await client.post(f"/v1/bots/{bot_id}/mute")).json()["muted"] is True
        assert (await client.post(f"/v1/bots/{bot_id}/unmute")).json()["muted"] is False

        # 项目授权 CRUD
        grant_resp = await client.put(
            f"/v1/bots/{bot_id}/projects/{proj.id}",
            json={"access_role": "readonly"},
        )
        assert grant_resp.status_code == 200
        assert grant_resp.json()["access_role"] == "readonly"

        list_proj = await client.get(f"/v1/bots/{bot_id}/projects")
        assert list_proj.status_code == 200
        assert [p["project_id"] for p in list_proj.json()["items"]] == [proj.id]

        detail = await client.get(f"/v1/bots/{bot_id}")
        assert detail.status_code == 200
        assert detail.json()["memory_stats"]["topic_count"] == 0
        assert detail.json()["project_ids"] == [proj.id]

        del_proj = await client.delete(f"/v1/bots/{bot_id}/projects/{proj.id}")
        assert del_proj.status_code == 204
        assert (await client.get(f"/v1/bots/{bot_id}/projects")).json()["items"] == []


async def test_bots_api_d6_delete_modes_and_pagination(tmp_path: Path) -> None:
    async with _bots_client(tmp_path) as (client, db, _hub, _registry):
        b1 = (await client.post("/v1/bots", json={"handle": "bot-one", "display_name": "One"})).json()
        b2 = (await client.post("/v1/bots", json={"handle": "bot-two", "display_name": "Two"})).json()
        b3 = (await client.post("/v1/bots", json={"handle": "bot-three", "display_name": "Three"})).json()

        # 游标分页
        p1 = (await client.get("/v1/bots?limit=2")).json()
        assert len(p1["items"]) == 2
        assert p1["has_more"] is True
        p2 = (await client.get(f"/v1/bots?limit=2&cursor={p1['next_cursor']}")).json()
        assert len(p2["items"]) == 1
        assert p2["has_more"] is False

        # 默认 DELETE 走 archive 软停用
        arch = await client.delete(f"/v1/bots/{b1['id']}")
        assert arch.status_code == 200
        assert arch.json()["mode"] == "archive"
        assert arch.json()["hard_deleted"] is False
        assert arch.json()["bot_archived"] is True

        # mode=hard 缺省无显式策略被 400 拒绝
        rejected = await client.delete(f"/v1/bots/{b2['id']}?mode=hard")
        assert rejected.status_code == 400
        assert rejected.json()["error"]["code"] == "BOT_DELETE_POLICY_VIOLATION"

        # 存在活跃 Run 时 mode=hard 被 409 RUN_ACTIVE 拒绝
        sess = await SessionRepository(db).create(session_kind="project", bot_id=b2["id"], harness_id="native")
        run = await RunRepository(db).create(
            session_id=sess.id,
            bot_id=b2["id"],
            harness_id="native",
            trigger_kind="user",
            status="running",
        )
        busy = await client.delete(f"/v1/bots/{b2['id']}?mode=hard&reassign_to_bot_id={b3['id']}")
        assert busy.status_code == 409
        assert busy.json()["error"]["code"] == "RUN_ACTIVE"

        # 完成后显式移交硬删成功
        await RunRepository(db).update_status(run.id, status="completed")
        hard_ok = await client.delete(f"/v1/bots/{b2['id']}?mode=hard&reassign_to_bot_id={b3['id']}")
        assert hard_ok.status_code == 200
        assert hard_ok.json()["hard_deleted"] is True
        assert hard_ok.json()["reassign_to_bot_id"] == b3["id"]
        assert (await client.get(f"/v1/bots/{b2['id']}")).status_code == 404


async def test_bots_router_supports_dependency_overrides_custom_prefix_and_dependencies(tmp_path: Path) -> None:
    from fastapi import Depends, Header, HTTPException

    async def _require_header(x_caller_id: str | None = Header(default=None)) -> None:
        if x_caller_id != "ok":
            raise HTTPException(status_code=401, detail="Unauthorized")

    db = Database(tmp_path, _Clock(), strict_slow_tx=True)
    await db.init()
    hub = RealtimeHub()
    registry = BotRegistry(db, tmp_path, realtime=hub)
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    app.dependency_overrides[get_bot_registry] = lambda: registry
    app.include_router(bots_router, prefix="/custom", dependencies=[Depends(_require_header)])
    async with AsyncClient(transport=ASGITransport(app=app), base_url="http://test") as client:
        try:
            assert (await client.get("/custom/bots")).status_code == 401
            ok = await client.get("/custom/bots", headers={"x-caller-id": "ok"})
            assert ok.status_code == 200
            assert ok.json() == {"items": [], "next_cursor": None, "has_more": False}
        finally:
            await hub.close()
            await db.close()


async def test_bots_api_value_error_returns_422_and_archived_bot_patch_returns_409(tmp_path: Path) -> None:
    async with _bots_client(tmp_path) as (client, _db, _hub, _registry):
        # 空白 display_name 触发 @field_validator ValueError，必须返回 422 VALIDATION_ERROR 而非 500
        blank_create = await client.post("/v1/bots", json={"handle": "valid-bot", "display_name": "   "})
        assert blank_create.status_code == 422
        err_create = blank_create.json()["error"]
        assert err_create["code"] == "VALIDATION_ERROR"
        assert isinstance(err_create["details"]["errors"], list)

        created = (await client.post("/v1/bots", json={"handle": "valid-bot", "display_name": "Valid Bot"})).json()
        bot_id = created["id"]

        blank_patch = await client.patch(
            f"/v1/bots/{bot_id}",
            json={"expected_revision": 1, "display_name": "   "},
        )
        assert blank_patch.status_code == 422
        assert blank_patch.json()["error"]["code"] == "VALIDATION_ERROR"

        # 归档 Bot 后禁止 PATCH 改回 enabled=True 或改写配置（409 BOT_ARCHIVED）
        archived = await client.delete(f"/v1/bots/{bot_id}")
        assert archived.status_code == 200
        patch_archived = await client.patch(
            f"/v1/bots/{bot_id}",
            json={"expected_revision": 2, "enabled": True, "paused": False},
        )
        assert patch_archived.status_code == 409
        assert patch_archived.json()["error"]["code"] == "BOT_ARCHIVED"
