# pyright: strict
"""HostBridge、ExecutionHostRegistry 与 ExecutionHostRouter 单元测试。"""

from __future__ import annotations

import asyncio
import json
from pathlib import Path
from typing import cast

import pytest
from pydantic import JsonValue, ValidationError

from ello.core.lifespan import LifespanCoordinator
from ello.services.browser import AgentBrowserDriver, HeadlessBrowserPool
from ello.services.host_bridge import (
    DesktopHostUnavailableError,
    ExecutionHostRegistry,
    ExecutionHostRouter,
    HostBridge,
    HostBridgeConfig,
    HostLeaseMetadata,
)
from ello.services.realtime import (
    WS_CLOSE_GOING_AWAY,
    WS_CLOSE_UNAUTHORIZED,
    RealtimeHub,
    WebSocketAuthError,
    WebSocketDrainingError,
    WebSocketManager,
)

from ._fakes import FakeClock, FakeCommandRunner, FakeMonotonic, FakeWebSocketTransport


async def test_host_bridge_ws_register_heartbeat_rpc_and_disconnect_cleanup() -> None:
    """验证 WS 注册、心跳保活、双向 JSON-RPC 2.0 路由、超时淘汰与断开自动注销。"""
    clock = FakeClock()
    mono = FakeMonotonic(100.0)
    hub = RealtimeHub(ws_token="bridge-secret", monotonic_clock=mono)  # noqa: S106
    cfg = HostBridgeConfig(heartbeat_timeout_sec=30.0, rpc_timeout_sec=5.0)
    registry = ExecutionHostRegistry(config=cfg, hub=hub, clock=clock, monotonic_clock=mono)
    bridge = HostBridge(ws_manager=hub.ws, registry=registry, config=cfg, hub=hub)

    transport = FakeWebSocketTransport()

    # 模拟桌面端自动响应服务端发出的 browser.ping RPC
    def _auto_reply(raw: str) -> None:
        msg = json.loads(raw)
        if msg.get("jsonrpc") == "2.0" and msg.get("method") == "browser.ping":
            transport.push_json({"jsonrpc": "2.0", "id": msg["id"], "result": {"pong": True, "via": "desktop"}})

    transport.set_on_send(_auto_reply)

    serve_task = asyncio.create_task(
        bridge.serve_connection(
            transport,
            headers={"Authorization": "Bearer bridge-secret"},
            enable_heartbeat=False,
        )
    )

    try:
        # 1. 发送 host.register（含 capabilities 与 cdp_ws_url）
        transport.push_json(
            {
                "jsonrpc": "2.0",
                "id": 1,
                "method": "host.register",
                "params": {
                    "host_id": "macbook-pro-1",
                    "capabilities": ["webview_browser", "design_mode", "macos_computer_use"],
                    "cdp_ws_url": "ws://127.0.0.1:9222/devtools/browser/abc",
                    "lease": {"lease_id": "lease_1", "electron_version": "33.0.0", "platform": "darwin"},
                },
            }
        )
        for _ in range(50):
            if transport.sent_text:
                break
            await asyncio.sleep(0.01)

        reg_reply = json.loads(transport.sent_text[-1])
        assert reg_reply["id"] == 1
        assert reg_reply["result"]["status"] == "registered"
        assert registry.host_count == 1

        host = registry.get("macbook-pro-1")
        assert host is not None
        assert host.cdp_ws_url == "ws://127.0.0.1:9222/devtools/browser/abc"
        assert host.has_capability("webview_browser")
        assert host.has_capability("macos_computer_use")

        # 2. 服务端反向调用桌面端 JSON-RPC
        rpc_res = await bridge.call_host("macbook-pro-1", "browser.ping", {"x": 1})
        assert rpc_res == {"pong": True, "via": "desktop"}

        # 3. 推进单调时钟并发送 host.heartbeat 刷新存活态
        mono.advance(20.0)
        clock.tick(20.0)
        transport.push_json(
            {
                "jsonrpc": "2.0",
                "id": 2,
                "method": "host.heartbeat",
                "params": {"host_id": "macbook-pro-1"},
            }
        )
        for _ in range(50):
            if any(json.loads(t).get("id") == 2 for t in transport.sent_text):
                break
            await asyncio.sleep(0.01)
        assert registry.is_alive("macbook-pro-1") is True

        # 4. 校验 browser.event 严禁 browser_page_id（决策 A2）
        transport.push_json(
            {
                "jsonrpc": "2.0",
                "id": 3,
                "method": "browser.event",
                "params": {"event": "browser.tab_updated", "browser_page_id": "bpage_legacy"},
            }
        )
        for _ in range(50):
            if any(json.loads(t).get("id") == 3 for t in transport.sent_text):
                break
            await asyncio.sleep(0.01)
        err_reply = next(json.loads(t) for t in transport.sent_text if json.loads(t).get("id") == 3)
        assert "error" in err_reply
        assert "browser_tab_id" in err_reply["error"]["message"]

        # 5. 超时检测：超过 heartbeat_timeout_sec (30s) 后判定离线
        mono.advance(35.0)
        assert registry.is_alive("macbook-pro-1") is False
        assert registry.get("macbook-pro-1") is None

        # 6. 断开连接自动清理注册表与 WS 管理器
        transport.push_eof()
        await asyncio.wait_for(serve_task, timeout=2.0)
        assert registry.host_count == 0
        assert hub.ws.active_count == 0
    finally:
        if not serve_task.done():
            serve_task.cancel()
        await bridge.close()
        await hub.close()


async def test_host_bridge_auth_ticket_and_draining_gates() -> None:
    """验证常时 Bearer/ticket 鉴权拒绝无效令牌，以及 LifespanCoordinator 排水期拒绝新连接。"""
    lifespan = LifespanCoordinator(shutdown_grace_sec=5.0)
    ws_manager = WebSocketManager(default_token="valid-token")  # noqa: S106
    bridge = HostBridge(ws_manager=ws_manager, lifespan=lifespan)

    # 1. 错误 Token 被拒（WS 4401）
    bad_transport = FakeWebSocketTransport()
    with pytest.raises(WebSocketAuthError):
        await bridge.accept_connection(
            bad_transport,
            headers={"Authorization": "Bearer wrong-token"},
            enable_heartbeat=False,
        )
    assert bad_transport.accepted is False
    assert bad_transport.close_code == WS_CLOSE_UNAUTHORIZED

    # 2. 短票据 `?ticket=` 鉴权成功
    used_tickets = {"tk_one_time_123"}

    def _verify_ticket(presented: str | None) -> bool:
        if presented in used_tickets:
            used_tickets.remove(presented)
            return True
        return False

    ticket_transport = FakeWebSocketTransport()
    conn = await bridge.accept_connection(
        ticket_transport,
        query_params={"ticket": "tk_one_time_123"},
        verifier=_verify_ticket,
        enable_heartbeat=False,
    )
    assert ticket_transport.accepted is True
    await ws_manager.disconnect(conn.connection_id)

    # 3. 进入排水期后拒绝新连接（WS 1001）
    await lifespan.shutdown()
    drain_transport = FakeWebSocketTransport()
    with pytest.raises(WebSocketDrainingError):
        await bridge.accept_connection(
            drain_transport,
            headers={"Authorization": "Bearer valid-token"},
            enable_heartbeat=False,
        )
    assert drain_transport.close_code == WS_CLOSE_GOING_AWAY
    await ws_manager.close()


async def test_execution_host_router_desktop_fallback_and_computer_unavailable() -> None:
    """验证 browser_* 桌面优先/断线自动无头降级/显式 headless 路由，以及 computer_* 离线诚实报 503。"""
    mono = FakeMonotonic(10.0)
    ws_manager = WebSocketManager(default_token="tok", monotonic_clock=mono)  # noqa: S106
    registry = ExecutionHostRegistry(monotonic_clock=mono)
    bridge = HostBridge(ws_manager=ws_manager, registry=registry)
    router = ExecutionHostRouter(bridge)

    async def _headless_exec(method: str, params: dict[str, JsonValue]) -> JsonValue:
        return {"executed_by": "headless", "method": method, "url": params.get("url", "")}

    try:
        # 1. 无桌面在线 -> browser_* 无缝降级至 headless
        route, res = await router.dispatch_browser(
            "browser.open",
            {"url": "http://localhost:5173"},
            headless_executor=_headless_exec,
        )
        assert route.target == "headless"
        assert res == {"executed_by": "headless", "method": "browser.open", "url": "http://localhost:5173"}

        # 2. 无桌面在线 -> computer_* 诚实抛 DesktopHostUnavailableError（绝不伪造成功）
        with pytest.raises(DesktopHostUnavailableError) as exc_info:
            await router.dispatch_computer("computer.click", {"x": 10, "y": 20})
        assert exc_info.value.public_code == "DESKTOP_HOST_UNAVAILABLE"
        assert exc_info.value.to_envelope()["error"]["code"] == "DESKTOP_HOST_UNAVAILABLE"
        assert exc_info.value.http_status == 503

        # 3. 接入仅含 webview_browser 的桌面宿主
        transport = FakeWebSocketTransport()

        def _reply_browser(raw: str) -> None:
            msg = json.loads(raw)
            if msg.get("jsonrpc") == "2.0" and msg.get("method") == "browser.open":
                transport.push_json(
                    {"jsonrpc": "2.0", "id": msg["id"], "result": {"executed_by": "desktop", "ok": True}}
                )

        transport.set_on_send(_reply_browser)
        serve_task = asyncio.create_task(
            bridge.serve_connection(
                transport,
                headers={"Authorization": "Bearer tok"},
                enable_heartbeat=False,
            )
        )
        transport.push_json(
            {
                "jsonrpc": "2.0",
                "id": "r1",
                "method": "host.register",
                "params": {
                    "host_id": "desk-browser-only",
                    "capabilities": ["webview_browser"],
                    "cdp_ws_url": "ws://127.0.0.1:9333/devtools/browser/1",
                },
            }
        )
        for _ in range(50):
            if registry.is_alive("desk-browser-only"):
                break
            await asyncio.sleep(0.01)

        # 桌面在线 -> browser_* 走桌面
        route2, res2 = await router.dispatch_browser(
            "browser.open",
            {"url": "http://localhost:5173"},
            headless_executor=_headless_exec,
        )
        assert route2.target == "desktop"
        assert route2.host_id == "desk-browser-only"
        assert res2 == {"executed_by": "desktop", "ok": True}

        # session.computer_target == "headless" 或后台工作流 -> 即使桌面在线也走 headless
        assert router.resolve_browser_route(computer_target="headless").target == "headless"
        assert router.resolve_browser_route(is_background_workflow=True).target == "headless"

        # 宿主未宣告 macos_computer_use -> computer_* 仍诚实报 DESKTOP_HOST_UNAVAILABLE
        with pytest.raises(DesktopHostUnavailableError):
            await router.dispatch_computer("computer.state", {})

        # 4. 桌面端断开 -> browser_* 立即无缝降级至 headless
        transport.push_eof()
        await asyncio.wait_for(serve_task, timeout=2.0)

        route3, res3 = await router.dispatch_browser(
            "browser.open",
            {"url": "http://localhost:5173"},
            headless_executor=_headless_exec,
        )
        assert route3.target == "headless"
        assert cast(dict[str, JsonValue], res3)["executed_by"] == "headless"
    finally:
        await bridge.close()
        await ws_manager.close()


async def test_lifespan_shutdown_orders_host_bridge_and_headless_pool(tmp_path: Path) -> None:
    """验证 LifespanCoordinator 按固定顺序关闭 HostBridge(20) 与 HeadlessBrowserPool(40)。"""
    lifespan = LifespanCoordinator(shutdown_grace_sec=5.0)
    ws_manager = WebSocketManager(default_token="tok")  # noqa: S106
    bridge = HostBridge(ws_manager=ws_manager)
    runner = FakeCommandRunner()
    driver = AgentBrowserDriver(runner=runner)
    pool = HeadlessBrowserPool(ello_home=tmp_path, driver=driver)

    bridge.register_with_lifespan(lifespan)
    pool.register_with_lifespan(lifespan)

    report = await lifespan.shutdown()
    assert "host_bridge" in report.closed_subsystems
    assert "headless_browser_pool" in report.closed_subsystems
    assert report.closed_subsystems.index("host_bridge") < report.closed_subsystems.index("headless_browser_pool")
    assert pool.is_closed is True
    assert runner.closed is True
    await ws_manager.close()


def test_host_lease_metadata_rejects_browser_page_id() -> None:
    """验证 HostLeaseMetadata 遵循 A2 裁决拒绝 `browser_page_id` 与未知字段。"""
    with pytest.raises(ValidationError):
        HostLeaseMetadata.model_validate({"browser_page_id": "bpage_1"})
