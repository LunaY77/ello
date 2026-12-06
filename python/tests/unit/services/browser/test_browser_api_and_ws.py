# pyright: strict
"""FastAPI `/v1/browser/*` 与 `WS /v1/hosts/bridge` ASGI/WS 集成测试（401/403/422/503 全覆盖）。"""

from __future__ import annotations

import json
from pathlib import Path
from types import SimpleNamespace
from typing import Any, cast

import httpx
import pytest
from fastapi import APIRouter, FastAPI
from starlette.testclient import TestClient
from starlette.websockets import WebSocketDisconnect

from ello.api.deps import require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.browser import router as default_browser_router
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.bots import BotRepository
from ello.services.browser import AgentBrowserDriver, BrowserService, HeadlessBrowserPool
from ello.services.host_bridge import ExecutionHostRouter, HostBridge
from ello.services.inbox import InboxService
from ello.services.permissions import PermissionEngine
from ello.services.realtime import WS_CLOSE_GOING_AWAY, WS_CLOSE_UNAUTHORIZED, RealtimeHub
from ello.services.sessions import SessionRepository
from ello_agent.secrets import MappingSecretResolver

from ._fakes import FakeClock, FakeCommandRunner


async def _setup_app(
    tmp_path: Path,
    *,
    use_default_auth_router: bool = True,
    token: bytes = b"browser-test-secret",
) -> tuple[FastAPI, Database, RealtimeHub, LifespanCoordinator, FakeCommandRunner, str, str]:
    clock = FakeClock()
    db = Database(tmp_path, clock)
    await db.init()
    bot = await BotRepository(db).create(handle="web-bot", display_name="Web Bot")
    sess = await SessionRepository(db).create(session_kind="home", bot_id=bot.id, harness_id="native")

    lifespan = LifespanCoordinator(shutdown_grace_sec=5.0)
    hub = RealtimeHub(ws_token=token)
    bridge = HostBridge(ws_manager=hub.ws, hub=hub, lifespan=lifespan)
    router = ExecutionHostRouter(bridge)
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner, redactor=hub.redactor)
    pool = HeadlessBrowserPool(ello_home=tmp_path, driver=driver)
    inbox = InboxService(db, hub=hub)
    service = BrowserService(
        db=db,
        router=router,
        driver=driver,
        headless_pool=pool,
        permission_engine=PermissionEngine(),
        inbox_service=inbox,
        hub=hub,
        secret_resolver=MappingSecretResolver({"keyring:demo": "DemoSecret#123"}),
    )

    app = FastAPI()
    register_exception_handlers(app)
    v1 = APIRouter(prefix="/v1")
    v1.include_router(default_browser_router)
    app.include_router(v1)
    if not use_default_auth_router:
        app.dependency_overrides[require_auth] = lambda: None
    app.state.browser_service = service
    app.state.host_bridge = bridge
    app.state.lifespan = lifespan
    app.state.token = token
    app.state.ws_enable_heartbeat = False
    app.state.shell = SimpleNamespace(worker=SimpleNamespace(stopping=False))
    return app, db, hub, lifespan, runner, bot.id, sess.id


async def test_browser_api_auth_401_validation_422_l3_403_and_draining_503(tmp_path: Path) -> None:
    """验证默认路由 401 鉴权、422 extra=forbid/browser_page_id、403 L3/归属守卫与 503 draining 门禁。"""
    app, db, hub, lifespan, runner, bot_id, sess_id = await _setup_app(tmp_path, use_default_auth_router=True)
    headers = {"Authorization": "Bearer browser-test-secret"}

    try:
        transport = httpx.ASGITransport(app=app)
        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1. 401: 无 Token 或错误 Token
            assert (await client.get("/v1/browser/profiles")).status_code == 401
            assert (
                await client.get("/v1/browser/profiles", headers={"Authorization": "Bearer bad-token"})
            ).status_code == 401

            # 2. Profile CRUD 正常路径
            create_prof = await client.post(
                "/v1/browser/profiles",
                headers=headers,
                json={"name": "Work Profile", "scope_kind": "global"},
            )
            assert create_prof.status_code == 201
            profile_id = create_prof.json()["id"]
            assert profile_id.startswith("bprof_")

            list_prof = await client.get("/v1/browser/profiles", headers=headers)
            assert list_prof.status_code == 200
            assert len(list_prof.json()["items"]) == 1

            # 3. 422: extra="forbid" 与禁止字段 browser_page_id（经 jsonable_encoder 序列化）
            extra_resp = await client.post(
                "/v1/browser/profiles",
                headers=headers,
                json={"name": "Bad", "unknown_field": 123},
            )
            assert extra_resp.status_code == 422
            assert extra_resp.json()["error"]["code"] == "VALIDATION_ERROR"

            forbidden_page_id = await client.post(
                "/v1/browser/tabs",
                headers=headers,
                json={"profile_id": profile_id, "browser_page_id": "bpage_legacy"},
            )
            assert forbidden_page_id.status_code == 422
            assert forbidden_page_id.json()["error"]["code"] == "VALIDATION_ERROR"
            assert isinstance(forbidden_page_id.json()["error"]["details"]["errors"], list)

            # 4. Tab CRUD + snapshot?delta=true + action + batch + handoff/resume
            create_tab = await client.post(
                "/v1/browser/tabs",
                headers=headers,
                json={
                    "profile_id": profile_id,
                    "session_id": sess_id,
                    "url": "http://localhost:5173/dashboard",
                    "opened_by": "user",
                },
            )
            assert create_tab.status_code == 201
            tab_id = create_tab.json()["browser_tab_id"]
            assert tab_id.startswith("btab_")
            assert create_tab.json()["host_kind"] == "headless"

            # 5. 403: Bot 试图关闭用户标签页 -> TAB_OWNERSHIP_FORBIDDEN
            forbid_close = await client.delete(
                f"/v1/browser/tabs/{tab_id}",
                headers=headers,
                params={"actor": f"bot:{bot_id}"},
            )
            assert forbid_close.status_code == 403
            assert forbid_close.json()["error"]["code"] == "TAB_OWNERSHIP_FORBIDDEN"

            # 6. 403: L3 密码库访问即便在 full_access 下也硬阻断
            l3_resp = await client.post(
                f"/v1/browser/tabs/{tab_id}/action",
                headers=headers,
                json={
                    "action": "goto",
                    "url": "https://vault.bitwarden.com/#/vault",
                    "bot_id": bot_id,
                    "session_id": sess_id,
                    "session_permission_mode": "full_access",
                    "allow_full_access": True,
                },
            )
            assert l3_resp.status_code == 403
            assert l3_resp.json()["error"]["code"] == "HARD_BLOCKED_L3"

            # 7. Snapshot --delta 两轮验证压缩生效
            base_tree = "\n".join(f'- link "Item {i}" [ref=e{i}]' for i in range(1, 25))
            runner.enqueue_json({"ok": True, "url": "http://localhost:5173/dashboard", "snapshot": base_tree})
            snap1 = await client.get(f"/v1/browser/tabs/{tab_id}/snapshot", headers=headers, params={"delta": "true"})
            assert snap1.status_code == 200
            assert snap1.json()["is_delta"] is False

            runner.enqueue_json(
                {
                    "ok": True,
                    "url": "http://localhost:5173/dashboard",
                    "snapshot": base_tree + '\n- button "New" [ref=e25]',
                }
            )
            snap2 = await client.get(f"/v1/browser/tabs/{tab_id}/snapshot", headers=headers, params={"delta": "true"})
            assert snap2.status_code == 200
            assert snap2.json()["is_delta"] is True
            assert "[ref=e25]" in snap2.json()["snapshot"]
            assert snap2.json()["savings_ratio"] > 0.7

            # 8. Batch + Handoff + Handoff Resume（逐 step 持锁派发，每步各自返回结果）
            runner.enqueue_json({"results": [{"index": 0, "ok": True, "output": "filled"}]})
            runner.enqueue_json(
                {
                    "results": [
                        {
                            "index": 0,
                            "ok": True,
                            "url": "http://localhost:5173/checkout",
                            "output": "card prompt",
                            "signals": {"payment_checkout": True},
                        },
                    ]
                }
            )
            batch_resp = await client.post(
                f"/v1/browser/tabs/{tab_id}/batch",
                headers=headers,
                json={
                    "steps": [
                        {"action": "fill", "ref": "@e1", "secret_ref": {"secret_ref": "keyring:demo"}},
                        {"action": "click", "ref": "@e2"},
                    ],
                    "bail": True,
                    "bot_id": bot_id,
                    "session_id": sess_id,
                    "session_permission_mode": "smart_auto",
                },
            )
            assert batch_resp.status_code == 200
            batch_body = batch_resp.json()
            assert batch_body["paused_for_handoff"] is True
            assert batch_body["handoff_inbox_item_id"] is not None
            assert "DemoSecret#123" not in json.dumps(batch_body)

            resume_resp = await client.post(
                f"/v1/browser/tabs/{tab_id}/handoff/resume",
                headers=headers,
                json={"action": "completed", "note": "human approved payment"},
            )
            assert resume_resp.status_code == 200
            assert resume_resp.json()["tab"]["handoff_active"] is False
            assert resume_resp.json()["resolved_inbox_item_id"] == batch_body["handoff_inbox_item_id"]

            # 9. 503: LifespanCoordinator 进入排水态后拒绝请求并返回 SERVER_DRAINING
            await lifespan.shutdown()
            draining_resp = await client.get("/v1/browser/profiles", headers=headers)
            assert draining_resp.status_code == 503
            assert draining_resp.json()["error"]["code"] == "SERVER_DRAINING"
    finally:
        await hub.close()
        await db.close()


def test_ws_host_bridge_end_to_end_desktop_to_headless_fallback(tmp_path: Path) -> None:
    """使用 Starlette TestClient 验证真实 `WS /v1/hosts/bridge` 鉴权、注册、路由至桌面与断开自动降级无头。"""
    import asyncio

    app, db, hub, lifespan, runner, bot_id, sess_id = asyncio.run(
        _setup_app(tmp_path, use_default_auth_router=True, token=b"ws-secret-token")
    )
    auth_headers = {"Authorization": "Bearer ws-secret-token"}

    try:
        with TestClient(app) as raw_client:
            http_client = cast(httpx.Client, raw_client)
            # 1. 未授权 WS 连接被拒绝（4401）
            with (
                pytest.raises(WebSocketDisconnect) as exc_ws,
                raw_client.websocket_connect("/v1/hosts/bridge", headers={"Authorization": "Bearer wrong"}),
            ):
                pass
            assert exc_ws.value.code == WS_CLOSE_UNAUTHORIZED

            # 先建 Profile 和 Tab
            prof_resp = http_client.post(
                "/v1/browser/profiles",
                headers=auth_headers,
                json={"name": "WS Profile", "scope_kind": "global"},
            )
            assert prof_resp.status_code == 201
            profile_id: str = prof_resp.json()["id"]

            # 2. 建立受权 WS 连接并注册桌面宿主（带 cdp_ws_url）
            with raw_client.websocket_connect("/v1/hosts/bridge", headers=auth_headers) as ws:
                ws.send_json(
                    {
                        "jsonrpc": "2.0",
                        "id": "reg-1",
                        "method": "host.register",
                        "params": {
                            "host_id": "electron-mac-1",
                            "capabilities": ["webview_browser", "macos_computer_use"],
                            "cdp_ws_url": "ws://127.0.0.1:9444/devtools/browser/live",
                        },
                    }
                )
                reg_msg: dict[str, Any] = ws.receive_json()
                assert reg_msg["id"] == "reg-1"
                assert reg_msg["result"]["status"] == "registered"

                # GET /v1/hosts 看到在线宿主
                hosts_resp = http_client.get("/v1/hosts", headers=auth_headers)
                assert hosts_resp.status_code == 200
                assert len(hosts_resp.json()["items"]) == 1
                assert hosts_resp.json()["items"][0]["host_id"] == "electron-mac-1"

                # 桌面在线时创建 Tab 与执行动作 -> 路由至 desktop 且 driver 使用 --cdp
                tab_resp = http_client.post(
                    "/v1/browser/tabs",
                    headers=auth_headers,
                    json={
                        "profile_id": profile_id,
                        "session_id": sess_id,
                        "url": "http://localhost:5173",
                        "opened_by": f"bot:{bot_id}",
                    },
                )
                assert tab_resp.status_code == 201
                assert tab_resp.json()["host_kind"] == "desktop"
                tab_id: str = tab_resp.json()["browser_tab_id"]

                runner.enqueue_json({"ok": True, "output": "desktop-clicked", "url": "http://localhost:5173"})
                act_desktop = http_client.post(
                    f"/v1/browser/tabs/{tab_id}/action",
                    headers=auth_headers,
                    json={
                        "action": "click",
                        "ref": "@e1",
                        "bot_id": bot_id,
                        "session_id": sess_id,
                        "session_permission_mode": "smart_auto",
                    },
                )
                assert act_desktop.status_code == 200
                assert act_desktop.json()["host_kind"] == "desktop"
                assert "--cdp" in runner.calls[-1].argv

            # 3. 退出 with 块断开桌面 WS 后 -> GET /v1/hosts 为空，动作自动降级至 headless
            hosts_after = http_client.get("/v1/hosts", headers=auth_headers)
            assert hosts_after.status_code == 200
            assert hosts_after.json()["items"] == []

            runner.enqueue_json({"ok": True, "output": "headless-clicked", "url": "http://localhost:5173"})
            act_headless = http_client.post(
                f"/v1/browser/tabs/{tab_id}/action",
                headers=auth_headers,
                json={
                    "action": "click",
                    "ref": "@e2",
                    "bot_id": bot_id,
                    "session_id": sess_id,
                    "session_permission_mode": "smart_auto",
                },
            )
            assert act_headless.status_code == 200
            assert act_headless.json()["host_kind"] == "headless"
            assert "--headless" in runner.calls[-1].argv
            assert "--profile" in runner.calls[-1].argv

            # 4. 排水期 WS 被拒绝（1001）
            asyncio.run(lifespan.shutdown())
            with (
                pytest.raises(WebSocketDisconnect) as exc_drain,
                raw_client.websocket_connect("/v1/hosts/bridge", headers=auth_headers),
            ):
                pass
            assert exc_drain.value.code == WS_CLOSE_GOING_AWAY
    finally:
        asyncio.run(hub.close())
        asyncio.run(db.close())
