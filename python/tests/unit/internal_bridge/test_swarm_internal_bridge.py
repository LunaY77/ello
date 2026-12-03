# pyright: strict
"""Internal Agent Bridge Swarm/Mail 子路由越权防护、409 STALE_DISPATCH 与 `/v1/swarms/*` 只读路由测试。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime
from pathlib import Path

import httpx
from fastapi import FastAPI

from ello.api.internal import (
    InternalBridgeDependencies,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.api.v1.swarm import create_swarm_router
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator, RunTaskRegistry
from ello.services.bots import BotRepository
from ello.services.realtime.hub import RealtimeHub, RealtimeHubConfig
from ello.services.realtime.session_bus import HarnessId
from ello.services.runs import (
    HarnessCapabilitiesView,
    HarnessExecutionRequest,
    HarnessRunOutcome,
    RunExecutionContext,
    RunInputItem,
    RunScheduler,
    SessionJournal,
)
from ello.services.sessions import SessionRepository
from ello.services.swarm import MailboxService, SwarmService
from ello_agent.session import DagJsonlSessionStore


class _NoopHandle:
    def __init__(self, run_id: str) -> None:
        self.run_id = run_id
        self.pid: int | None = None

    async def wait(self) -> HarnessRunOutcome:
        return HarnessRunOutcome(status="completed", assistant_text="ok")

    async def steer(self, item: RunInputItem) -> bool:
        _ = item
        return True

    async def cancel(self) -> None:
        return None

    async def force_kill(self) -> None:
        return None


class _NoopRunner:
    def capabilities(self, harness_id: HarnessId) -> HarnessCapabilitiesView:
        _ = harness_id
        return HarnessCapabilitiesView(live_steer=True)

    async def start(self, request: HarnessExecutionRequest, ctx: RunExecutionContext) -> _NoopHandle:
        _ = ctx
        return _NoopHandle(request.run_id)


async def test_internal_bridge_swarm_mail_security_and_stale_dispatch(tmp_path: Path) -> None:
    """验证 /internal/v1/swarm 与 /internal/v1/mail 鉴权、防身份冒充/跨 Swarm 越权与 409 STALE_DISPATCH。"""
    db = Database(tmp_path / "home", clock=lambda: datetime(2026, 12, 2, 8, 0, tzinfo=UTC))
    await db.init()
    store = DagJsonlSessionStore(tmp_path / "home" / "sessions")
    journal = SessionJournal(db, store)
    hub = RealtimeHub(config=RealtimeHubConfig(sse_heartbeat_interval=None))
    reg = RunTaskRegistry()
    lifespan = LifespanCoordinator(shutdown_grace_sec=2.0, registry=reg)
    scheduler = RunScheduler(
        db=db,
        journal=journal,
        runner=_NoopRunner(),
        realtime=hub,
        task_registry=reg,
    )
    swarm_svc = SwarmService(db=db, scheduler=scheduler, realtime=hub)
    mailbox_svc = MailboxService(db=db, scheduler=scheduler, realtime=hub)
    tokens = RunTokenRegistry()
    deps = InternalBridgeDependencies(
        token_registry=tokens,
        swarm_port=swarm_svc,
        mailbox_port=mailbox_svc,
        redactor=hub.redactor,
    )
    bridge_app = create_internal_bridge_app(deps)

    bot_repo = BotRepository(db)
    sess_repo = SessionRepository(db)

    try:
        coord = await bot_repo.create(handle="coord", display_name="Coord")
        w1 = await bot_repo.create(handle="w1", display_name="Worker 1")
        w2 = await bot_repo.create(handle="w2", display_name="Worker 2")
        intruder = await bot_repo.create(handle="intruder", display_name="Intruder")

        coord_sess = await sess_repo.create(session_kind="project", bot_id=coord.id, harness_id="native")
        await journal.init_session(coord_sess.id, cwd=str(tmp_path), agent="coord", model="gpt-5")
        intruder_sess = await sess_repo.create(
            session_kind="project",
            bot_id=intruder.id,
            harness_id="native",
            parent_call_id=f"swarm:swarm_other:{intruder.id}",
        )
        await journal.init_session(intruder_sess.id, cwd=str(tmp_path), agent="intruder", model="gpt-5")

        coord_tok = tokens.issue(run_id="run_coord", session_id=coord_sess.id, bot_id=coord.id)
        intruder_tok = tokens.issue(run_id="run_intr", session_id=intruder_sess.id, bot_id=intruder.id)

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=bridge_app, raise_app_exceptions=False),
            base_url="http://127.0.0.1",
        ) as client:
            # 1. 无 Token 返回 401
            unauth = await client.post("/internal/v1/swarm/status", json={})
            assert unauth.status_code == 401
            assert unauth.json()["error_code"] == "INVALID_RUN_TOKEN"

            # 2. 伪造 X-Ello-Bot-Id 头部冒充他人返回 403
            spoof_hdr = await client.post(
                "/internal/v1/swarm/status",
                json={},
                headers={
                    "Authorization": f"Bearer {coord_tok.token}",
                    "X-Ello-Bot-Id": w1.id,
                },
            )
            assert spoof_hdr.status_code == 403
            assert spoof_hdr.json()["error_code"] == "SWARM_SCOPE_FORBIDDEN"

            # 3. Coordinator 派发任务给 @w1
            r_spawn = await client.post(
                "/internal/v1/swarm/spawn",
                json={
                    "to": "@w1",
                    "title": "Check migrations",
                    "swarm_id": "swarm_bridge_1",
                    "dispatch_run": False,
                },
                headers={"Authorization": f"Bearer {coord_tok.token}"},
            )
            assert r_spawn.status_code == 200
            spawn_body = r_spawn.json()
            assert spawn_body["ok"] is True
            task_id = spawn_body["task"]["id"]
            d1_id = spawn_body["dispatch"]["id"]
            w1_sess_id = spawn_body["task"]["assigned_session_id"]

            # 4. 异 Swarm 成员越权改派任务 -> 403 SWARM_SCOPE_FORBIDDEN
            r_cross_reassign = await client.post(
                "/internal/v1/swarm/reassign",
                json={"task_id": task_id, "to": "@w2", "dispatch_run": False},
                headers={"Authorization": f"Bearer {intruder_tok.token}"},
            )
            assert r_cross_reassign.status_code == 403
            assert r_cross_reassign.json()["error_code"] == "SWARM_SCOPE_FORBIDDEN"

            # 5. Coordinator 合法改派给 @w2
            r_reassign = await client.post(
                "/internal/v1/swarm/reassign",
                json={"task_id": task_id, "to": "@w2", "reason": "timeout", "dispatch_run": False},
                headers={"Authorization": f"Bearer {coord_tok.token}"},
            )
            assert r_reassign.status_code == 200
            d2_id = r_reassign.json()["dispatch"]["id"]
            w2_sess_id = r_reassign.json()["task"]["assigned_session_id"]

            # 6. Worker 1 试图冒充 d2_id -> 403 SWARM_SCOPE_FORBIDDEN
            w1_tok = tokens.issue(run_id="run_w1", session_id=w1_sess_id, bot_id=w1.id, dispatch_id=d1_id)
            r_spoof_disp = await client.post(
                "/internal/v1/swarm/complete",
                json={"task_id": task_id, "dispatch_id": d2_id, "summary": "spoof"},
                headers={"Authorization": f"Bearer {w1_tok.token}"},
            )
            assert r_spoof_disp.status_code == 403
            assert r_spoof_disp.json()["error_code"] == "SWARM_SCOPE_FORBIDDEN"

            # 7. Worker 1 携带自身已过期 d1_id 上报 -> 409 STALE_DISPATCH
            r_stale = await client.post(
                "/internal/v1/swarm/complete",
                json={"task_id": task_id, "dispatch_id": d1_id, "summary": "late result"},
                headers={"Authorization": f"Bearer {w1_tok.token}"},
            )
            assert r_stale.status_code == 409
            assert r_stale.json()["error_code"] == "STALE_DISPATCH"

            # 8. Worker 2 携带权威 d2_id 成功完成任务
            w2_tok = tokens.issue(run_id="run_w2", session_id=w2_sess_id, bot_id=w2.id, dispatch_id=d2_id)
            r_ok = await client.post(
                "/internal/v1/swarm/complete",
                json={"task_id": task_id, "dispatch_id": d2_id, "summary": "done cleanly"},
                headers={"Authorization": f"Bearer {w2_tok.token}"},
            )
            assert r_ok.status_code == 200
            assert r_ok.json()["task"]["status"] == "completed"

            # 9. Mail 收发与防越权回复
            r_send = await client.post(
                "/internal/v1/mail/send",
                json={
                    "to": "@w2",
                    "body": "Review token sk-secret-1234567890abcdef",
                    "kind": "question",
                    "swarm_id": "swarm_bridge_1",
                    "wake_target": False,
                },
                headers={"Authorization": f"Bearer {coord_tok.token}"},
            )
            assert r_send.status_code == 200
            msg_id = r_send.json()["message"]["id"]
            assert "sk-secret-1234567890abcdef" not in str(r_send.json())

            # 非收件人（intruder）试图回复 -> 403
            r_bad_reply = await client.post(
                "/internal/v1/mail/reply",
                json={"reply_to_msg_id": msg_id, "body": "hijack"},
                headers={"Authorization": f"Bearer {intruder_tok.token}"},
            )
            assert r_bad_reply.status_code == 403
            assert r_bad_reply.json()["error_code"] == "SWARM_SCOPE_FORBIDDEN"

            # 收件人 @w2 读信并回复 -> 200
            r_inbox = await client.post(
                "/internal/v1/mail/inbox",
                json={"swarm_id": "swarm_bridge_1", "mark_consumed": False},
                headers={"Authorization": f"Bearer {w2_tok.token}"},
            )
            assert r_inbox.status_code == 200
            assert any(item["id"] == msg_id for item in r_inbox.json()["items"])

            r_reply = await client.post(
                "/internal/v1/mail/reply",
                json={"reply_to_msg_id": msg_id, "body": "Looks great"},
                headers={"Authorization": f"Bearer {w2_tok.token}"},
            )
            assert r_reply.status_code == 200
            assert r_reply.json()["message"]["reply_to_msg_id"] == msg_id

        # 10. 验证只读 /v1/swarms/{swarm_id}/tasks 与 /messages 路由（鉴权、分页与脱敏）
        from types import SimpleNamespace

        from ello.api.errors import register_exception_handlers
        from ello.api.v1.swarm import router as swarm_v1_router

        v1_app = FastAPI()
        register_exception_handlers(v1_app)
        v1_app.state.token = b"test-api-token"
        v1_app.state.shell = SimpleNamespace(worker=SimpleNamespace(stopping=False))
        v1_app.state.swarm_service = swarm_svc
        v1_app.state.mailbox_service = mailbox_svc

        v1_app.include_router(swarm_v1_router, prefix="/v1")
        assert create_swarm_router() is not None

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=v1_app, raise_app_exceptions=False),
            base_url="http://127.0.0.1",
        ) as v1_client:
            assert (await v1_client.get("/v1/swarms/swarm_bridge_1/tasks")).status_code == 401

            auth_hdr = {"Authorization": "Bearer test-api-token"}
            r_tasks = await v1_client.get("/v1/swarms/swarm_bridge_1/tasks", headers=auth_hdr)
            assert r_tasks.status_code == 200
            tasks_body = r_tasks.json()
            assert len(tasks_body["items"]) == 1
            assert tasks_body["items"][0]["id"] == task_id
            assert tasks_body["has_more"] is False

            r_msgs = await v1_client.get(
                "/v1/swarms/swarm_bridge_1/messages",
                params={"limit": 1},
                headers=auth_hdr,
            )
            assert r_msgs.status_code == 200
            msgs_page1 = r_msgs.json()
            assert len(msgs_page1["items"]) == 1
            assert msgs_page1["has_more"] is True
            assert msgs_page1["next_cursor"] == "1"
            assert "sk-secret-1234567890abcdef" not in str(msgs_page1)

            r_msgs_p2 = await v1_client.get(
                "/v1/swarms/swarm_bridge_1/messages",
                params={"limit": 10, "cursor": msgs_page1["next_cursor"]},
                headers=auth_hdr,
            )
            assert r_msgs_p2.status_code == 200
            assert "sk-secret-1234567890abcdef" not in str(r_msgs_p2.json())
            await asyncio.sleep(0)
    finally:
        mailbox_svc.close()
        await lifespan.shutdown()
        await hub.close()
        await db.close()
