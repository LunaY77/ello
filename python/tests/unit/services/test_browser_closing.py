# pyright: strict
"""Browser Use 收口单元测试：IME USER_TYPING_BUSY 避让、18 类接力闭环与 chrome-devtools-mcp 配置生成。"""

from __future__ import annotations

import json
from collections.abc import Awaitable, Callable
from pathlib import Path

import httpx
import pytest
from pydantic import JsonValue
from typer.testing import CliRunner

from ello.api.internal import (
    InternalBridgeDependencies,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.cli.agent_cli import bridge_transport_override
from ello.cli.serve import app as root_cli_app
from ello.core.database import Database
from ello.services.bots import BotRepository
from ello.services.bots.models import BotToolsConfig
from ello.services.browser import (
    AgentBrowserDriver,
    BrowserActionRequest,
    BrowserExecutionContext,
    BrowserService,
    BrowserTabView,
    HeadlessBrowserPool,
    SubprocessResult,
    build_chrome_devtools_mcp_config,
)
from ello.services.host_bridge import (
    DesktopHostUnavailableError,
    ExecutionHostRouter,
    HostBridge,
    HostRegisterParams,
)
from ello.services.inbox import InboxService
from ello.services.permissions import PermissionEngine
from ello.services.realtime.ws import JsonRpcParams, WebSocketManager
from ello.services.sessions.repository import SessionRepository


class _StubRunner:
    def __init__(self, output_payload: dict[str, object] | None = None) -> None:
        self._payload = output_payload or {"ok": True, "output": "done"}
        self.calls: list[list[str]] = []

    async def run(
        self,
        argv: list[str],
        *,
        stdin_data: bytes | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        _ = (stdin_data, timeout)
        self.calls.append(list(argv))
        return SubprocessResult(returncode=0, stdout=json.dumps(self._payload), stderr="")

    async def close(self) -> None:
        return None


class _FakeConn:
    def __init__(
        self,
        connection_id: str,
        handler: Callable[[str, JsonRpcParams], Awaitable[JsonValue]],
    ) -> None:
        self.connection_id = connection_id
        self.is_closed = False
        self.metadata: dict[str, object] = {}
        self._handler = handler

    async def rpc_call(
        self,
        method: str,
        params: JsonRpcParams = None,
        *,
        timeout: float | None = None,
    ) -> JsonValue:
        _ = timeout
        return await self._handler(method, params)


@pytest.mark.asyncio
async def test_browser_action_returns_user_typing_busy_when_ime_composing(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    ws_manager = WebSocketManager()
    bridge = HostBridge(ws_manager=ws_manager)

    async def _rpc_handler(method: str, params: JsonRpcParams) -> JsonValue:
        _ = params
        if method == "browser.tabs.input_state":
            return {
                "browser_tab_id": "btab_ime01",
                "busy": True,
                "reason": "ime_composing",
                "composing": True,
                "retry_after_ms": 1500,
            }
        return {"ok": True}

    bridge.registry.register(
        HostRegisterParams(
            host_id="host_ime01",
            capabilities=("webview_browser",),
            cdp_ws_url="ws://127.0.0.1:45555/cdp/btab_ime01?token=" + "a" * 64,
        ),
        _FakeConn("conn_ime01", _rpc_handler),  # type: ignore[arg-type]
    )
    runner = _StubRunner()
    driver = AgentBrowserDriver(runner=runner)  # type: ignore[arg-type]
    service = BrowserService(
        db=db,
        router=ExecutionHostRouter(bridge),
        driver=driver,
        headless_pool=HeadlessBrowserPool(ello_home=tmp_path, driver=driver),
        permission_engine=PermissionEngine(),
        inbox_service=InboxService(db),
    )
    try:
        profile = await service.create_profile(name="default", profile_id="default")
        tab = await service.create_tab(
            profile_id=profile.id,
            url="http://localhost:5173",
            browser_tab_id="btab_ime01",
        )
        res = await service.execute_action(
            tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e1"),
            ctx=BrowserExecutionContext(
                session_permission_mode="smart_auto",
            ),
        )
        assert res.ok is False
        assert res.error_code == "USER_TYPING_BUSY"
        assert res.paused_for_handoff is False
        assert runner.calls == []
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_handoff_notifies_desktop_host_and_resume_wakes_session(tmp_path: Path) -> None:
    db = Database(tmp_path)
    await db.init()
    ws_manager = WebSocketManager()
    bridge = HostBridge(ws_manager=ws_manager)
    desktop_rpcs: list[tuple[str, JsonRpcParams]] = []

    async def _rpc_handler(method: str, params: JsonRpcParams) -> JsonValue:
        desktop_rpcs.append((method, params))
        if method == "browser.tabs.input_state":
            return {"busy": False}
        return {"ok": True}

    bridge.registry.register(
        HostRegisterParams(
            host_id="host_ho01",
            capabilities=("webview_browser",),
            cdp_ws_url="ws://127.0.0.1:45556/cdp/btab_ho01?token=" + "b" * 64,
        ),
        _FakeConn("conn_ho01", _rpc_handler),  # type: ignore[arg-type]
    )
    runner = _StubRunner(
        {
            "ok": True,
            "url": "https://example.com/2fa",
            "title": "Two-Factor Verification",
            "output": "Enter the 6-digit code from your authenticator app",
        }
    )
    driver = AgentBrowserDriver(runner=runner)  # type: ignore[arg-type]
    woken: list[tuple[str, str]] = []

    async def _on_resumed(tab: BrowserTabView, action: str, note: str | None) -> None:
        _ = note
        woken.append((tab.browser_tab_id, action))

    inbox = InboxService(db)
    service = BrowserService(
        db=db,
        router=ExecutionHostRouter(bridge),
        driver=driver,
        headless_pool=HeadlessBrowserPool(ello_home=tmp_path, driver=driver),
        permission_engine=PermissionEngine(),
        inbox_service=inbox,
        on_handoff_resumed=_on_resumed,
    )
    try:
        bot = await BotRepository(db).create(name="BrowserBot", bot_id="bot_browser_ho")
        profile = await service.create_profile(name="default", profile_id="default")
        tab = await service.create_tab(
            profile_id=profile.id,
            url="http://localhost:5173",
            browser_tab_id="btab_ho01",
        )
        res = await service.execute_action(
            tab.browser_tab_id,
            BrowserActionRequest(action="click", ref="@e2"),
            ctx=BrowserExecutionContext(
                bot_id=bot.id,
                session_permission_mode="smart_auto",
            ),
        )
        assert res.paused_for_handoff is True
        assert res.handoff_inbox_item_id is not None
        assert any(m == "browser.handoff_required" for m, _ in desktop_rpcs)

        # Resume resolves inbox item, increments control_epoch, and restores agent ownership
        before_epoch = (await service.get_tab(tab.browser_tab_id)).control_epoch
        resumed_tab, resolved_id = await service.resume_handoff(tab.browser_tab_id, action="completed")
        assert resolved_id == res.handoff_inbox_item_id
        assert resumed_tab.handoff_active is False
        assert resumed_tab.control_owner == "agent"
        assert resumed_tab.control_epoch > before_epoch

        # Manual takeover + resume (no pending inbox item) invokes on_handoff_resumed wake callback
        await service.takeover_handoff(tab.browser_tab_id, reason="manual_edit")
        resumed_again, _ = await service.resume_handoff(tab.browser_tab_id, action="completed")
        assert resumed_again.control_owner == "agent"
        assert woken == [("btab_ho01", "completed")]
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_devtools_mcp_config_generator_route_and_cli(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    token_hex = "c" * 64
    cdp_url = f"ws://127.0.0.1:46123/cdp/btab_dt01?token={token_hex}"
    cfg = build_chrome_devtools_mcp_config("btab_dt01", cdp_url, host_id="host_dt01")
    assert cfg.read_only is True
    assert cfg.command == "npx"
    assert "--wsEndpoint" in cfg.args
    assert cdp_url in cfg.args
    assert token_hex not in cfg.redacted_cdp_ws_url

    with pytest.raises(ValueError, match="non-loopback"):
        build_chrome_devtools_mcp_config("btab_dt01", "ws://evil.example.com:9222/cdp/btab_dt01")

    db = Database(tmp_path)
    await db.init()
    ws_manager = WebSocketManager()
    bridge = HostBridge(ws_manager=ws_manager)

    async def _rpc_handler(method: str, params: JsonRpcParams) -> JsonValue:
        _ = params
        if method == "browser.tabs.cdp_endpoint":
            return {"browser_tab_id": "btab_dt01", "cdp_ws_url": cdp_url}
        return {"ok": True}

    bridge.registry.register(
        HostRegisterParams(host_id="host_dt01", capabilities=("webview_browser",)),
        _FakeConn("conn_dt01", _rpc_handler),  # type: ignore[arg-type]
    )
    driver = AgentBrowserDriver(runner=_StubRunner())  # type: ignore[arg-type]
    service = BrowserService(
        db=db,
        router=ExecutionHostRouter(bridge),
        driver=driver,
        headless_pool=HeadlessBrowserPool(ello_home=tmp_path, driver=driver),
        permission_engine=PermissionEngine(),
        inbox_service=InboxService(db),
    )
    try:
        bot = await BotRepository(db).create(name="DevToolsBot", bot_id="bot_dt_1")
        bot_other = await BotRepository(db).create(name="OtherBot", bot_id="bot_dt_other")
        session_repo = SessionRepository(db)
        ses_dt_1 = await session_repo.create(
            bot_id=bot.id,
            session_id="ses_dt_1",
            session_kind="home",
            harness_id="native",
        )
        ses_other = await session_repo.create(
            bot_id=bot_other.id,
            session_id="ses_other",
            session_kind="home",
            harness_id="native",
        )
        profile = await service.create_profile(name="default", profile_id="default")
        await service.create_tab(
            profile_id=profile.id,
            session_id=ses_dt_1.id,
            url="http://localhost:5173",
            browser_tab_id="btab_dt01",
        )
        await service.create_tab(
            profile_id=profile.id,
            session_id=ses_other.id,
            url="http://localhost:5173/secret",
            browser_tab_id="btab_other",
        )
        await service.create_tab(
            profile_id=profile.id,
            session_id=None,
            url="http://localhost:5173/unbound",
            browser_tab_id="btab_unbound",
        )

        tokens = RunTokenRegistry()
        issued = tokens.issue(
            run_id="run_dt_1",
            session_id="ses_dt_1",
            bot_id="bot_dt_1",
            tools_config=BotToolsConfig(browser=True),
        )
        bridge_app = create_internal_bridge_app(InternalBridgeDependencies(token_registry=tokens, browser_port=service))
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=bridge_app),
            base_url="http://127.0.0.1:18799",
        ) as client:
            # Same-session tab succeeds AND preserves the single-tab scoped ?token=<hex> uncorrupted
            resp = await client.post(
                "/internal/v1/browser/devtools_config",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={"browser_tab_id": "btab_dt01"},
            )
            assert resp.status_code == 200
            body = resp.json()
            assert body["ok"] is True
            assert body["data"]["read_only"] is True
            assert body["data"]["browser_tab_id"] == "btab_dt01"
            assert body["data"]["cdp_ws_url"] == cdp_url
            assert cdp_url in body["data"]["args"]
            assert "[REDACTED" not in body["data"]["cdp_ws_url"]
            assert token_hex not in body["data"]["redacted_cdp_ws_url"]

            # Cross-session tab -> strictly 403 Forbidden
            cross_resp = await client.post(
                "/internal/v1/browser/devtools_config",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={"browser_tab_id": "btab_other"},
            )
            assert cross_resp.status_code == 403
            assert cross_resp.json()["details"]["reason_code"] == "BROWSER_TAB_SESSION_MISMATCH"

            # Unbound tab (session_id=None) -> also strictly 403 Forbidden
            unbound_resp = await client.post(
                "/internal/v1/browser/devtools_config",
                headers={"Authorization": f"Bearer {issued.token}"},
                json={"browser_tab_id": "btab_unbound"},
            )
            assert unbound_resp.status_code == 403

        # CLI invocation
        monkeypatch.setenv("ELLO_BRIDGE_URL", "http://127.0.0.1:18799")
        monkeypatch.setenv("ELLO_RUN_TOKEN", issued.token)
        runner = CliRunner()
        with bridge_transport_override(
            httpx.MockTransport(
                lambda _req: httpx.Response(
                    200,
                    json={"ok": True, "action": "devtools_config", "data": cfg.model_dump(mode="json")},
                )
            )
        ):
            cli_res = runner.invoke(root_cli_app, ["browser", "devtools-config", "--tab-id", "btab_dt01", "--json"])
            assert cli_res.exit_code == 0, cli_res.stdout
            assert json.loads(cli_res.stdout)["data"]["read_only"] is True

        # Offline host -> 503 DesktopHostUnavailableError
        bridge.registry.unregister("host_dt01")
        with pytest.raises(DesktopHostUnavailableError) as exc_info:
            await service.get_devtools_mcp_config("btab_dt01")
        assert exc_info.value.http_status == 503
    finally:
        await db.close()
