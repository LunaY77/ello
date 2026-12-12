# pyright: strict
"""`/v1/bots/{id}/soul`、`/v1/bots/{id}/memory/*` 与 `/v1/projects/{pid}/memory/*` FastAPI ASGI 契约测试。"""

from __future__ import annotations

import asyncio
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from datetime import UTC, datetime, timedelta
from pathlib import Path

from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient

from ello.api.deps import get_bot_registry, get_memory_coordinator, require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.bots import router as bots_router
from ello.api.v1.memory import router as memory_router
from ello.core.database import Database
from ello.core.uris import bot_memory_uri, project_memory_uri
from ello.services.bots import BotRegistry
from ello.services.memory import MemoryCoordinator, TidyContext, TidyPlan
from ello.services.realtime import RealtimeHub
from ello.services.workspace.repository import ProjectRepository
from ello_agent.memory import MemoryType, TopicDraft


class _Clock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 1, 16, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        ts = self.current
        self.current = ts + timedelta(seconds=1)
        return ts


class _StubPlanner:
    async def plan(self, context: TidyContext) -> TidyPlan:
        return TidyPlan(
            sessions_scanned=3,
            adds=(
                TopicDraft(
                    name="tidy-added",
                    description="Added during HTTP tidy",
                    type=MemoryType.PROJECT,
                    body="Created by stub planner.",
                ),
            ),
            updates=tuple(
                TopicDraft(
                    name=t.name,
                    description=f"Tidied {t.name}",
                    type=t.type,
                    body=f"Tidied content for {t.name}.",
                )
                for t in context.auto_topics
            )
            + tuple(
                TopicDraft(
                    name=t.name,
                    description="Attempted manual touch",
                    type=t.type,
                    body="Should be skipped.",
                    maintenance="manual",
                )
                for t in context.manual_topics
            ),
        )


@asynccontextmanager
async def _memory_client(
    tmp_path: Path,
) -> AsyncGenerator[tuple[AsyncClient, Database, RealtimeHub, MemoryCoordinator]]:
    db = Database(tmp_path, _Clock())
    await db.init()
    hub = RealtimeHub()
    coord = MemoryCoordinator(db, tmp_path, realtime=hub, planner=_StubPlanner())
    registry = BotRegistry(db, tmp_path, realtime=hub, memory_coordinator=coord)
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    app.dependency_overrides[get_bot_registry] = lambda: registry
    app.dependency_overrides[get_memory_coordinator] = lambda: coord
    app.include_router(bots_router, prefix="/v1")
    app.include_router(memory_router, prefix="/v1")
    transport = ASGITransport(app=app)
    async with AsyncClient(transport=transport, base_url="http://test") as client:
        try:
            yield client, db, hub, coord
        finally:
            await hub.close()
            await db.close()


async def test_memory_api_soul_etag_and_topic_crud(tmp_path: Path) -> None:
    async with _memory_client(tmp_path) as (client, db, _hub, _coord):
        bot = (
            await client.post(
                "/v1/bots",
                json={
                    "name": "mem-bot",
                },
            )
        ).json()
        bot_id = bot["id"]

        # GET / PUT SOUL.md + ETag 409
        soul = (await client.get(f"/v1/bots/{bot_id}/soul")).json()
        assert len(soul["etag"]) == 16

        bad_soul = await client.put(
            f"/v1/bots/{bot_id}/soul",
            json={"content": "# Updated\n", "expected_etag": "0000000000000000"},
        )
        assert bad_soul.status_code == 409
        assert bad_soul.json()["error"]["code"] == "ETAG_CONFLICT"

        # extra="forbid" 拒绝未知字段
        extra_soul = await client.put(
            f"/v1/bots/{bot_id}/soul",
            json={"content": "# Updated\n", "expected_etag": soul["etag"], "unknown": True},
        )
        assert extra_soul.status_code == 422
        assert extra_soul.json()["error"]["code"] == "VALIDATION_ERROR"

        ok_soul = await client.put(
            f"/v1/bots/{bot_id}/soul",
            json={"content": "# Updated Persona\n", "expected_etag": soul["etag"]},
        )
        assert ok_soul.status_code == 200
        assert ok_soul.json()["etag"] != soul["etag"]

        # Bot topic CRUD + maintenance: manual + 游标分页
        t1 = (
            await client.put(
                f"/v1/bots/{bot_id}/memory/coding-prefs",
                json={
                    "description": "Coding preferences",
                    "type": "feedback",
                    "body": "Use strict typing.",
                    "expected_revision": None,
                    "maintenance": "auto",
                },
            )
        ).json()
        assert t1["uri"] == bot_memory_uri(bot_id, "coding-prefs")

        t2 = (
            await client.put(
                f"/v1/bots/{bot_id}/memory/manual-playbook",
                json={
                    "description": "Manual playbook",
                    "type": "reference",
                    "body": "Keep manual untouched.",
                    "expected_revision": None,
                    "maintenance": "manual",
                },
            )
        ).json()
        assert t2["maintenance"] == "manual"

        page1 = (await client.get(f"/v1/bots/{bot_id}/memory?limit=1")).json()
        assert len(page1["items"]) == 1
        assert page1["has_more"] is True
        page2 = (await client.get(f"/v1/bots/{bot_id}/memory?limit=1&cursor={page1['next_cursor']}")).json()
        assert len(page2["items"]) == 1
        assert page2["has_more"] is False

        # 项目共享记忆路由与目录层次验证
        proj = await ProjectRepository(db).create(name="ello", root_path=str(tmp_path / "repo"))
        pt = await client.put(
            f"/v1/projects/{proj.id}/memory/deploy-guide",
            json={
                "description": "Deployment checklist",
                "type": "project",
                "body": "Run make check first.",
                "expected_revision": None,
            },
        )
        assert pt.status_code == 200
        assert pt.json()["uri"] == project_memory_uri(proj.id, "deploy-guide")
        assert (tmp_path / "projects" / proj.id / "memory" / "deploy-guide.md").is_file()

        del_pt = await client.delete(
            f"/v1/projects/{proj.id}/memory/deploy-guide?expected_revision={pt.json()['revision']}"
        )
        assert del_pt.status_code == 204


async def test_memory_api_tidy_202_and_undo_scopes(tmp_path: Path) -> None:
    async with _memory_client(tmp_path) as (client, _db, hub, coord):
        bot = (
            await client.post(
                "/v1/bots",
                json={
                    "name": "tidy-api",
                },
            )
        ).json()
        bot_id = bot["id"]

        await client.put(
            f"/v1/bots/{bot_id}/memory/auto-note",
            json={
                "description": "Auto note",
                "type": "user",
                "body": "Original auto body.",
                "expected_revision": None,
                "maintenance": "auto",
            },
        )
        await client.put(
            f"/v1/bots/{bot_id}/memory/manual-note",
            json={
                "description": "Manual note",
                "type": "user",
                "body": "Original manual body.",
                "expected_revision": None,
                "maintenance": "manual",
            },
        )
        before_memory_md = (tmp_path / "bots" / bot_id / "MEMORY.md").read_text(encoding="utf-8")

        # 触发异步 tidy 返回 202 Accepted（ASGI BackgroundTasks 在返回前完成）
        trigger = await client.post(f"/v1/bots/{bot_id}/memory/tidy")
        assert trigger.status_code == 202
        run_id = trigger.json()["tidy_run_id"]
        assert run_id.startswith("mtr_")

        # 查询审计详情与分页历史
        runs_page = (await client.get(f"/v1/bots/{bot_id}/memory/tidy-runs")).json()
        assert len(runs_page["items"]) == 1
        detail = (await client.get(f"/v1/bots/{bot_id}/memory/tidy-runs/{run_id}")).json()
        assert detail["status"] == "completed"
        assert detail["sessions_scanned"] == 3
        assert detail["diff_summary"]["adds"] == [bot_memory_uri(bot_id, "tidy-added")]
        assert any(
            entry["uri"] == bot_memory_uri(bot_id, "manual-note") and entry["reason_code"] == "maintenance_manual"
            for entry in detail["diff_summary"]["skipped"]
        )
        assert (await client.get(f"/v1/bots/{bot_id}/memory/manual-note")).json()["body"] == "Original manual body."

        # 经 API 执行 scope="full" 一键撤回 + 校验 Global SSE
        sub = hub.subscribe_global()
        undo_resp = await client.post(
            f"/v1/bots/{bot_id}/memory/tidy-runs/{run_id}/undo",
            json={"scope": "full"},
        )
        assert undo_resp.status_code == 200
        undo_data = undo_resp.json()
        assert undo_data["status"] == "undone"
        assert undo_data["scope"] == "full"
        assert undo_data["memory_md_restored"] is True
        assert bot_memory_uri(bot_id, "tidy-added") in undo_data["deleted_topics"]
        assert bot_memory_uri(bot_id, "auto-note") in undo_data["restored_topics"]
        assert (tmp_path / "bots" / bot_id / "MEMORY.md").read_text(encoding="utf-8") == before_memory_md
        assert (await client.get(f"/v1/bots/{bot_id}/memory/auto-note")).json()["body"] == "Original auto body."
        assert (await client.get(f"/v1/bots/{bot_id}/memory/tidy-added")).status_code == 404

        ev = await sub.next_item()
        assert ev is not None and hasattr(ev, "event") and ev.event == "memory_tidy.undone"
        sub.close()

        # 重复撤回返回 409 TIDY_RUN_STATE_CONFLICT
        again = await client.post(
            f"/v1/bots/{bot_id}/memory/tidy-runs/{run_id}/undo",
            json={"scope": "index_only"},
        )
        assert again.status_code == 409
        assert again.json()["error"]["code"] == "TIDY_RUN_STATE_CONFLICT"

        # index_only 撤回路径验证
        run2 = await coord.run_tidy(bot_id)
        undo_idx = await client.post(
            f"/v1/bots/{bot_id}/memory/tidy-runs/{run2.id}/undo",
            json={"scope": "index_only"},
        )
        assert undo_idx.status_code == 200
        assert undo_idx.json()["scope"] == "index_only"
        assert undo_idx.json()["memory_md_restored"] is True
        assert (await client.get(f"/v1/bots/{bot_id}/memory/tidy-added")).status_code == 200

        # 非法请求体返回 422 VALIDATION_ERROR 且不会序列化崩溃
        bad_topic = await client.put(
            f"/v1/bots/{bot_id}/memory/bad-input",
            json={"description": "", "type": "user", "body": "", "extra_field": 1},
        )
        assert bad_topic.status_code == 422
        assert bad_topic.json()["error"]["code"] == "VALIDATION_ERROR"

        # 并发双发 HTTP undo：严格 1 次 200、1 次 409
        run3 = await coord.run_tidy(bot_id)
        r_a, r_b = await asyncio.gather(
            client.post(f"/v1/bots/{bot_id}/memory/tidy-runs/{run3.id}/undo", json={"scope": "full"}),
            client.post(f"/v1/bots/{bot_id}/memory/tidy-runs/{run3.id}/undo", json={"scope": "full"}),
        )
        assert sorted([r_a.status_code, r_b.status_code]) == [200, 409]
        loser = r_a if r_a.status_code == 409 else r_b
        assert loser.json()["error"]["code"] == "TIDY_RUN_STATE_CONFLICT"
