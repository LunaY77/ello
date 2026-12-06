# pyright: strict
"""统一收件箱 FastAPI 路由 ASGI 测试：多维筛选、游标分页、extra=forbid、Idempotency-Key 与 409 冲突。"""

from __future__ import annotations

import asyncio
from datetime import UTC, datetime, timedelta
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import httpx
from fastapi import APIRouter, FastAPI

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.inbox import router as default_inbox_router
from ello.core.database import Database
from ello.services.bots import BotRepository
from ello.services.inbox import (
    BrowserHandoffInboxPayload,
    ChoiceInboxPayload,
    ChoiceOption,
    CmdInboxPayload,
    DurableResumeEvent,
    InboxItemView,
    InboxService,
)
from ello.services.realtime.hub import RealtimeHub
from ello.services.sessions import SessionRepository


class _Clock:
    def __init__(self) -> None:
        self.now = datetime(2026, 12, 1, 14, 0, tzinfo=UTC)

    def tick(self, seconds: int = 1) -> None:
        self.now += timedelta(seconds=seconds)

    def __call__(self) -> datetime:
        return self.now


class _RecordingResumePort:
    def __init__(self) -> None:
        self.events: list[DurableResumeEvent] = []

    async def dispatch_approval_resume(self, event: DurableResumeEvent) -> None:
        self.events.append(event)


def _build_asgi_app(service: InboxService) -> FastAPI:
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    v1 = APIRouter(prefix="/v1")
    v1.include_router(default_inbox_router)
    app.include_router(v1)
    app.state.inbox_service = service
    return app


async def test_inbox_api_list_filters_cursor_pagination_and_get(tmp_path: Path) -> None:
    clock = _Clock()
    db = Database(tmp_path, clock)
    try:
        await db.init()
        bot_a = await BotRepository(db).create(handle="bot-a", display_name="Bot A")
        bot_b = await BotRepository(db).create(handle="bot-b", display_name="Bot B")
        sess_a = await SessionRepository(db).create(session_kind="home", bot_id=bot_a.id, harness_id="native")
        service = InboxService(db)

        created_ids: list[str] = []
        for idx in range(5):
            clock.tick(1)
            item = await service.create_item(
                kind="cmd" if idx % 2 == 0 else "choice",
                bot_id=bot_a.id if idx < 4 else bot_b.id,
                session_id=sess_a.id if idx < 3 else None,
                title=f"Item {idx}",
                payload=(
                    CmdInboxPayload(tool="bash", command_or_args=f"git push {idx}")
                    if idx % 2 == 0
                    else ChoiceInboxPayload(
                        question=f"Q{idx}",
                        options=(ChoiceOption(id="a", label="A", recommended=True),),
                    )
                ),
            )
            created_ids.append(item.id)

        app = _build_asgi_app(service)
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1. 多页游标遍历，确保不重不漏且按创建时间倒序
            collected: list[str] = []
            cursor: str | None = None
            while True:
                params: dict[str, Any] = {"limit": 2, "state": "pending"}
                if cursor is not None:
                    params["cursor"] = cursor
                resp = await client.get("/v1/inbox", params=params)
                assert resp.status_code == 200
                body = resp.json()
                collected.extend(entry["id"] for entry in body["items"])
                if not body["has_more"]:
                    assert body["next_cursor"] is None
                    break
                cursor = body["next_cursor"]
                assert isinstance(cursor, str)
            assert collected == list(reversed(created_ids))

            # 2. 多维筛选（kind / bot_id / session_id）
            filtered = await client.get(
                "/v1/inbox",
                params={"kind": "cmd", "bot_id": bot_a.id, "session_id": sess_a.id},
            )
            assert filtered.status_code == 200
            assert [it["id"] for it in filtered.json()["items"]] == [created_ids[2], created_ids[0]]

            # 3. 非法 cursor 返回 400
            bad_cur = await client.get("/v1/inbox", params={"cursor": "!!!not-base64!!!"})
            assert bad_cur.status_code == 400

            # 4. GET /v1/inbox/{item_id} 正常返回与 404 信封
            detail = await client.get(f"/v1/inbox/{created_ids[0]}")
            assert detail.status_code == 200
            assert detail.json()["id"] == created_ids[0]
            assert detail.json()["args_hash"] is not None

            missing = await client.get("/v1/inbox/inb_does_not_exist")
            assert missing.status_code == 404
            assert missing.json()["error"]["code"] == "RESOURCE_NOT_FOUND"
    finally:
        await db.close()


async def test_inbox_api_resolve_idempotency_forbid_extra_and_409_conflicts(tmp_path: Path) -> None:
    clock = _Clock()
    db = Database(tmp_path, clock)
    resume_port = _RecordingResumePort()
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="dev-api", display_name="Dev API")
        sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")
        service = InboxService(db, durable_resume=resume_port)

        item = await service.create_item(
            kind="cmd",
            bot_id=bot.id,
            session_id=sess.id,
            title="Push branch",
            payload=CmdInboxPayload(
                tool="edit",
                command_or_args={"file_path": ".env"},
                read_version="rev-7",
            ),
        )

        app = _build_asgi_app(service)
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1. extra="forbid" 拒绝未知字段
            extra_resp = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                json={"kind": "cmd", "decision": "allow", "unexpected_field": 123},
            )
            assert extra_resp.status_code == 422

            # 2. 空 Idempotency-Key 拒绝 400
            empty_idem = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "   "},
                json={"kind": "cmd", "decision": "allow"},
            )
            assert empty_idem.status_code == 400

            # 2b. 高危类型缺少 Idempotency-Key 拒绝 400 IDEMPOTENCY_KEY_REQUIRED
            missing_idem = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                json={"kind": "cmd", "decision": "allow", "expected_args_hash": item.args_hash},
            )
            assert missing_idem.status_code == 400
            assert missing_idem.json()["error"]["code"] == "IDEMPOTENCY_KEY_REQUIRED"

            # 2c. 高危类型缺少 expected_args_hash 拒绝 400 EXPECTED_ARGS_HASH_REQUIRED
            missing_hash = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-missing-hash"},
                json={"kind": "cmd", "decision": "allow"},
            )
            assert missing_hash.status_code == 400
            assert missing_hash.json()["error"]["code"] == "EXPECTED_ARGS_HASH_REQUIRED"

            # 3. 错误 args_hash 返回 409 INBOX_HASH_MISMATCH
            bad_hash = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-bad-hash"},
                json={
                    "kind": "cmd",
                    "decision": "allow",
                    "expected_args_hash": "f" * 64,
                },
            )
            assert bad_hash.status_code == 409
            assert bad_hash.json()["error"]["code"] == "INBOX_HASH_MISMATCH"

            # 4. 错误 kind 返回 400 INBOX_INVALID_RESOLUTION
            wrong_kind = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                json={"kind": "fail", "action": "ignore"},
            )
            assert wrong_kind.status_code == 400
            assert wrong_kind.json()["error"]["code"] == "INBOX_INVALID_RESOLUTION"

            # 5. 错误 expected_revision 返回 409 REVISION_CONFLICT
            stale_rev = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-stale-rev"},
                json={
                    "kind": "cmd",
                    "decision": "allow",
                    "expected_args_hash": item.args_hash,
                    "expected_revision": 42,
                },
            )
            assert stale_rev.status_code == 409
            assert stale_rev.json()["error"]["code"] == "REVISION_CONFLICT"

            # 6. 带 Idempotency-Key 首次成功决议，重复同 Key 同体幂等重放 200
            valid_body = {
                "kind": "cmd",
                "decision": "allow",
                "remember_scope": "once",
                "expected_args_hash": item.args_hash,
                "expected_revision": item.revision,
                "note": "approved via API",
            }
            first = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-resolve-001"},
                json=valid_body,
            )
            assert first.status_code == 200
            assert first.json()["item"]["state"] == "resolved"
            assert first.json()["outcome"] == "approved"
            assert first.json()["resumed_via"] == "durable_resume"
            assert len(resume_port.events) == 1
            assert resume_port.events[0].read_version == "rev-7"

            replay = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-resolve-001"},
                json=valid_body,
            )
            assert replay.status_code == 200
            assert replay.json() == first.json()
            assert len(resume_port.events) == 1

            # 7. 同 Idempotency-Key 不同请求体返回 409 IDEMPOTENCY_CONFLICT
            idem_conflict = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-resolve-001"},
                json={"kind": "cmd", "decision": "deny", "expected_args_hash": item.args_hash},
            )
            assert idem_conflict.status_code == 409
            assert idem_conflict.json()["error"]["code"] == "IDEMPOTENCY_CONFLICT"

            # 8. 已处理条目不带匹配幂等键再次提交返回 409 INBOX_ALREADY_RESOLVED
            already = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                headers={"Idempotency-Key": "idem-already-resolved"},
                json={"kind": "cmd", "decision": "allow", "expected_args_hash": item.args_hash},
            )
            assert already.status_code == 409
            assert already.json()["error"]["code"] == "INBOX_ALREADY_RESOLVED"
    finally:
        await db.close()


async def test_inbox_api_post_resolve_wakes_inline_suspended_coroutine(tmp_path: Path) -> None:
    """端到端 ASGI 联调：HTTP `POST /v1/inbox/{id}/resolve` 直接唤醒挂起中的热路径协程。"""
    db = Database(tmp_path, _Clock())
    hub = RealtimeHub()
    try:
        await db.init()
        bot = await BotRepository(db).create(handle="browser-bot", display_name="Browser Bot")
        sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")
        service = InboxService(db, hub=hub)
        app = _build_asgi_app(service)

        created_event = asyncio.Event()
        holder: list[InboxItemView] = []

        def _capture(view: InboxItemView) -> None:
            holder.append(view)
            created_event.set()

        suspended = asyncio.create_task(
            service.suspend_and_wait(
                kind="browser_handoff",
                bot_id=bot.id,
                session_id=sess.id,
                title="Need CAPTCHA handoff",
                payload=BrowserHandoffInboxPayload(
                    reason="captcha",
                    browser_tab_id="btab_asgi_1",
                    origin="https://target.example.com",
                    instruction="Please complete CAPTCHA",
                ),
                on_created=_capture,
            )
        )

        await asyncio.wait_for(created_event.wait(), timeout=2.0)
        item = holder[0]

        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            resp = await client.post(
                f"/v1/inbox/{item.id}/resolve",
                json={
                    "kind": "browser_handoff",
                    "action": "completed",
                    "expected_args_hash": item.args_hash,
                    "note": "done",
                },
            )
            assert resp.status_code == 200
            assert resp.json()["resumed_via"] == "inline"
            assert resp.json()["outcome"] == "approved"

        resumed = await asyncio.wait_for(suspended, timeout=2.0)
        assert resumed.resumed_via == "inline"
        assert resumed.outcome == "approved"
        assert resumed.item.id == item.id
    finally:
        await hub.close()
        await db.close()


async def test_default_inbox_router_requires_bearer_auth(tmp_path: Path) -> None:
    """模块级默认 `router` 强制绑定 `Depends(require_auth)`，未携带有效 Bearer Token 返回 401。"""
    db = Database(tmp_path, _Clock())
    try:
        await db.init()
        service = InboxService(db)
        app = FastAPI()
        v1 = APIRouter(prefix="/v1")
        v1.include_router(default_inbox_router)
        app.include_router(v1)
        register_exception_handlers(app)
        app.state.inbox_service = service
        app.state.token = b"secret-inbox-token"
        app.state.shell = SimpleNamespace(worker=SimpleNamespace(stopping=False))

        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            no_auth = await client.get("/v1/inbox")
            assert no_auth.status_code == 401

            bad_auth = await client.get("/v1/inbox", headers={"Authorization": "Bearer wrong-token"})
            assert bad_auth.status_code == 401

            ok_auth = await client.get("/v1/inbox", headers={"Authorization": "Bearer secret-inbox-token"})
            assert ok_auth.status_code == 200
            assert ok_auth.json() == {"items": [], "next_cursor": None, "has_more": False}
    finally:
        await db.close()
