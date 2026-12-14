# pyright: strict
"""HostBridge 多节点能力清单、租约代际 `lease_epoch` 防误杀、45s 超时摘除与 `--on <host>` 路由测试。"""

from __future__ import annotations

import asyncio
import json
from typing import Any

import pytest
from pydantic import JsonValue

from ello.services.host_bridge import (
    KNOWN_HOST_CAPABILITIES,
    DesktopHostUnavailableError,
    ExecutionHostRegistry,
    ExecutionHostRouter,
    HostBridge,
    HostBridgeConfig,
    HostDisconnectedError,
    build_bridge_ws_url,
)
from ello.services.realtime import GlobalDeltaEvent, RealtimeHub
from tests.unit.services.browser._fakes import FakeClock, FakeMonotonic, FakeWebSocketTransport


async def _wait_for_sent_id(transport: FakeWebSocketTransport, req_id: str | int) -> dict[str, Any]:
    for _ in range(100):
        for raw in transport.sent_text:
            parsed: dict[str, Any] = json.loads(raw)
            if parsed.get("id") == req_id:
                return parsed
        await asyncio.sleep(0.01)
    raise AssertionError(f"Timed out waiting for JSON-RPC response id={req_id!r}")


async def test_lease_epoch_monotonic_and_stale_connection_cannot_kill_or_pollute_new_lease() -> None:
    """验证重连递增 `lease_epoch`，旧半开连接延迟送达的 heartbeat/unregister/chunk/finish 被严格丢弃。"""
    clock = FakeClock()
    mono = FakeMonotonic(100.0)
    hub = RealtimeHub(ws_token="secret-tok", monotonic_clock=mono)  # noqa: S106
    cfg = HostBridgeConfig(heartbeat_timeout_sec=45.0, rpc_timeout_sec=5.0)
    registry = ExecutionHostRegistry(config=cfg, hub=hub, clock=clock, monotonic_clock=mono)
    bridge = HostBridge(ws_manager=hub.ws, registry=registry, config=cfg, hub=hub)

    old_ws = FakeWebSocketTransport()
    new_ws = FakeWebSocketTransport()

    old_task = asyncio.create_task(
        bridge.serve_connection(
            old_ws,
            headers={"Authorization": "Bearer secret-tok"},
            device_id="dev_01JNODE0000000000000000001",
            enable_heartbeat=False,
        )
    )
    new_task: asyncio.Task[None] | None = None

    try:
        # 1. 旧连接注册 -> lease_epoch = 1
        old_ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "reg-old",
                "method": "host.register",
                "params": {
                    "host_id": "tencent-bj-1",
                    "display_name": "Tencent Cloud BJ",
                    "capabilities": ["linux_shell", "docker_ops", "local_git", "local_fs"],
                    "node_kind": "headless_node",
                    "os": "linux",
                    "arch": "x86_64",
                    "transport": "direct",
                },
            }
        )
        old_reg = await _wait_for_sent_id(old_ws, "reg-old")
        assert old_reg["result"]["lease_epoch"] == 1
        assert old_reg["result"]["node_kind"] == "headless_node"

        host_v1 = registry.get("tencent-bj-1")
        assert host_v1 is not None
        assert host_v1.lease_epoch == 1
        assert host_v1.device_id == "dev_01JNODE0000000000000000001"
        assert host_v1.display_name == "Tencent Cloud BJ"
        assert host_v1.os == "linux"
        assert host_v1.arch == "x86_64"
        assert host_v1.transport == "direct"
        assert host_v1.active_jobs == 0

        # 2. 新连接快速重连（旧连接仍半开未断开）-> lease_epoch = 2
        new_task = asyncio.create_task(
            bridge.serve_connection(
                new_ws,
                headers={"Authorization": "Bearer secret-tok"},
                device_id="dev_01JNODE0000000000000000001",
                enable_heartbeat=False,
            )
        )
        new_ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "reg-new",
                "method": "host.register",
                "params": {
                    "host_id": "tencent-bj-1",
                    "display_name": "Tencent Cloud BJ",
                    "capabilities": ["linux_shell", "docker_ops"],
                    "node_kind": "headless_node",
                    "os": "linux",
                    "arch": "x86_64",
                },
            }
        )
        new_reg = await _wait_for_sent_id(new_ws, "reg-new")
        assert new_reg["result"]["lease_epoch"] == 2
        host_v2 = registry.get("tencent-bj-1")
        assert host_v2 is not None
        assert host_v2.lease_epoch == 2

        # 3. 旧连接发送过期 lease_epoch=1 的 heartbeat -> 必须丢弃，不得改写 capabilities
        old_ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "hb-stale",
                "method": "host.heartbeat",
                "params": {
                    "host_id": "tencent-bj-1",
                    "lease_epoch": 1,
                    "capabilities": ["local_fs"],
                },
            }
        )
        hb_reply = await _wait_for_sent_id(old_ws, "hb-stale")
        assert hb_reply["result"]["ignored"] is True
        assert hb_reply["result"]["reason"] == "stale_lease_epoch"
        current_host = registry.get("tencent-bj-1")
        assert current_host is not None
        assert current_host.capabilities == ("linux_shell", "docker_ops")

        # 4. 旧连接发送过期 lease_epoch=1 的 unregister -> 严禁误注销新连接！
        old_ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "unreg-stale",
                "method": "host.unregister",
                "params": {"host_id": "tencent-bj-1", "lease_epoch": 1, "reason": "old_socket_closing"},
            }
        )
        unreg_reply = await _wait_for_sent_id(old_ws, "unreg-stale")
        assert unreg_reply["result"]["ignored"] is True
        assert registry.is_alive("tencent-bj-1") is True

        # 5. 旧连接彻底关闭 EOF -> 新连接仍然健康存活，lease_epoch 保持 2
        old_ws.push_eof()
        await asyncio.wait_for(old_task, timeout=2.0)
        still_alive = registry.get("tencent-bj-1")
        assert still_alive is not None
        assert still_alive.lease_epoch == 2
        assert still_alive.connection_id != old_reg["result"]["connection_id"]

        # 6. 新连接上发起在途 exec，若收到伪造过期 lease_epoch=1 的 chunk/finish，必须严格丢弃
        def _accept_exec(raw: str) -> None:
            msg = json.loads(raw)
            if msg.get("method") == "host.exec.start":
                new_ws.push_json({"jsonrpc": "2.0", "id": msg["id"], "result": {"accepted": True, "pid_group": 4242}})

        new_ws.set_on_send(_accept_exec)
        exec_task = asyncio.create_task(
            bridge.exec_on_host(
                "tencent-bj-1",
                capability="linux_shell",
                action="run",
                args={"command": "echo hi"},
                call_id="call_epoch_guard",
            )
        )
        for _ in range(50):
            if any(json.loads(t).get("method") == "host.exec.start" for t in new_ws.sent_text):
                break
            await asyncio.sleep(0.01)

        # 推送过期 lease_epoch=1 的 chunk 与 finish（应被忽略）
        new_ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "stale-chunk",
                "method": "host.exec.chunk",
                "params": {
                    "call_id": "call_epoch_guard",
                    "lease_epoch": 1,
                    "seq": 1,
                    "stream": "stdout",
                    "data": "POISONED",
                },
            }
        )
        new_ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "stale-finish",
                "method": "host.exec.finish",
                "params": {
                    "call_id": "call_epoch_guard",
                    "lease_epoch": 1,
                    "status": "error",
                    "exit_code": 99,
                },
            }
        )
        stale_chunk_resp = await _wait_for_sent_id(new_ws, "stale-chunk")
        stale_finish_resp = await _wait_for_sent_id(new_ws, "stale-finish")
        assert stale_chunk_resp["result"]["ignored"] is True
        assert stale_finish_resp["result"]["ignored"] is True
        assert not exec_task.done()

        # 推送正确 lease_epoch=2 的 chunk 与 finish
        new_ws.push_json(
            {
                "jsonrpc": "2.0",
                "method": "host.exec.chunk",
                "params": {
                    "call_id": "call_epoch_guard",
                    "lease_epoch": 2,
                    "seq": 1,
                    "stream": "stdout",
                    "data": "CLEAN_OK\n",
                },
            }
        )
        new_ws.push_json(
            {
                "jsonrpc": "2.0",
                "method": "host.exec.finish",
                "params": {
                    "call_id": "call_epoch_guard",
                    "lease_epoch": 2,
                    "status": "ok",
                    "exit_code": 0,
                    "duration_ms": 12,
                },
            }
        )
        outcome = await asyncio.wait_for(exec_task, timeout=2.0)
        assert outcome.status == "ok"
        assert outcome.stdout == "CLEAN_OK\n"
        assert "POISONED" not in outcome.stdout
        assert registry.get("tencent-bj-1") is not None
        assert registry.get("tencent-bj-1").active_jobs == 0  # type: ignore[union-attr]
    finally:
        old_ws.push_eof()
        new_ws.push_eof()
        for task in (old_task, new_task):
            if task is not None and not task.done():
                task.cancel()
        await bridge.close()
        await hub.close()


async def test_heartbeat_45s_timeout_evicts_host_broadcasts_deleted_and_fails_inflight_with_host_disconnected() -> None:
    """验证 45s 心跳超时自动摘除宿主、广播 `host_bridge.deleted` 并将挂起调用失败为 `HOST_DISCONNECTED`。"""
    clock = FakeClock()
    mono = FakeMonotonic(10.0)
    hub = RealtimeHub(ws_token="secret-tok", monotonic_clock=mono)  # noqa: S106
    cfg = HostBridgeConfig(heartbeat_timeout_sec=45.0, rpc_timeout_sec=5.0)
    registry = ExecutionHostRegistry(config=cfg, hub=hub, clock=clock, monotonic_clock=mono)
    bridge = HostBridge(ws_manager=hub.ws, registry=registry, config=cfg, hub=hub)

    ws = FakeWebSocketTransport()

    def _on_send(raw: str) -> None:
        msg = json.loads(raw)
        if msg.get("method") == "host.exec.start":
            ws.push_json({"jsonrpc": "2.0", "id": msg["id"], "result": {"accepted": True}})

    ws.set_on_send(_on_send)
    serve_task = asyncio.create_task(
        bridge.serve_connection(
            ws,
            headers={"Authorization": "Bearer secret-tok"},
            device_id="dev_01JTIMEOUT0000000000000001",
            enable_heartbeat=False,
        )
    )
    sub = hub.subscribe_global()

    try:
        ws.push_json(
            {
                "jsonrpc": "2.0",
                "id": "reg-1",
                "method": "host.register",
                "params": {
                    "host_id": "mac-sleep-1",
                    "capabilities": ["linux_shell"],
                    "node_kind": "headless_node",
                },
            }
        )
        await _wait_for_sent_id(ws, "reg-1")
        created_evt = await asyncio.wait_for(sub.next_item(), timeout=1.0)
        assert isinstance(created_evt, GlobalDeltaEvent)
        assert created_evt.event == "host_bridge.created"

        # 启动在途执行并收到一段部分流式输出后模拟休眠断网
        exec_task = asyncio.create_task(
            bridge.exec_on_host(
                "mac-sleep-1",
                capability="linux_shell",
                action="run",
                args={"command": "sleep 60"},
                call_id="call_sleep_1",
            )
        )
        for _ in range(50):
            if any(json.loads(t).get("method") == "host.exec.start" for t in ws.sent_text):
                break
            await asyncio.sleep(0.01)

        ws.push_json(
            {
                "jsonrpc": "2.0",
                "method": "host.exec.chunk",
                "params": {
                    "call_id": "call_sleep_1",
                    "lease_epoch": 1,
                    "seq": 1,
                    "stream": "stdout",
                    "data": "step 1 done\n",
                },
            }
        )
        await asyncio.sleep(0.05)

        # 推进时钟超过 45s 心跳超时并执行摘除
        mono.advance(46.0)
        pruned = await bridge.prune_stale_hosts()
        assert [item.host_id for item in pruned] == ["mac-sleep-1"]
        assert registry.host_count == 0

        deleted_evt = await asyncio.wait_for(sub.next_item(), timeout=1.0)
        assert isinstance(deleted_evt, GlobalDeltaEvent)
        assert deleted_evt.event == "host_bridge.deleted"
        assert deleted_evt.entity_id == "mac-sleep-1"

        with pytest.raises(HostDisconnectedError) as exc_info:
            await asyncio.wait_for(exec_task, timeout=2.0)
        assert exc_info.value.public_code == "HOST_DISCONNECTED"
        assert exc_info.value.partial_stdout == "step 1 done\n"
        assert exc_info.value.details["partial_stdout"] == "step 1 done\n"
        assert exc_info.value.details["received_chunks"] == 1
    finally:
        sub.close()
        ws.push_eof()
        if not serve_task.done():
            serve_task.cancel()
        await bridge.close()
        await hub.close()


async def test_router_on_host_strict_routing_and_hijack_protection() -> None:
    """验证 `--on <host>` 严格定向路由（目标离线不越权回退其他节点）及跨 `device_id` 防劫持。"""
    mono = FakeMonotonic(10.0)
    hub = RealtimeHub(ws_token="tok", monotonic_clock=mono)  # noqa: S106
    registry = ExecutionHostRegistry(hub=hub, monotonic_clock=mono)
    bridge = HostBridge(ws_manager=hub.ws, registry=registry, hub=hub)
    router = ExecutionHostRouter(bridge)

    ws_a = FakeWebSocketTransport()
    ws_b = FakeWebSocketTransport()
    ws_attacker = FakeWebSocketTransport()

    task_a = asyncio.create_task(
        bridge.serve_connection(
            ws_a,
            headers={"Authorization": "Bearer tok"},
            device_id="dev_01JHOSTA000000000000000001",
            enable_heartbeat=False,
        )
    )
    task_b = asyncio.create_task(
        bridge.serve_connection(
            ws_b,
            headers={"Authorization": "Bearer tok"},
            device_id="dev_01JHOSTB000000000000000002",
            enable_heartbeat=False,
        )
    )
    task_att = asyncio.create_task(
        bridge.serve_connection(
            ws_attacker,
            headers={"Authorization": "Bearer tok"},
            device_id="dev_01JATTACK00000000000000003",
            enable_heartbeat=False,
        )
    )

    try:
        ws_a.push_json(
            {
                "jsonrpc": "2.0",
                "id": "r-a",
                "method": "host.register",
                "params": {
                    "host_id": "node-mac",
                    "capabilities": ["webview_browser", "macos_computer_use", "local_git"],
                    "node_kind": "desktop",
                },
            }
        )
        ws_b.push_json(
            {
                "jsonrpc": "2.0",
                "id": "r-b",
                "method": "host.register",
                "params": {
                    "host_id": "node-cloud",
                    "capabilities": ["linux_shell", "docker_ops", "local_fs", "windows_computer_use"],
                    "node_kind": "headless_node",
                },
            }
        )
        await _wait_for_sent_id(ws_a, "r-a")
        await _wait_for_sent_id(ws_b, "r-b")

        assert {
            "webview_browser",
            "design_mode",
            "macos_computer_use",
            "linux_shell",
            "docker_ops",
            "local_git",
            "local_fs",
            "windows_computer_use",
        } == KNOWN_HOST_CAPABILITIES

        # 显式 --on 路由命中
        assert router.resolve_exec_route("linux_shell", preferred_host_id="node-cloud").host_id == "node-cloud"
        assert router.resolve_browser_route(preferred_host_id="node-mac").host_id == "node-mac"

        # 显式 --on 不存在或缺乏该能力的宿主 -> 必须诚实报 503，绝不悄悄路由到其他在线节点！
        with pytest.raises(DesktopHostUnavailableError):
            router.resolve_exec_route("linux_shell", preferred_host_id="node-mac")
        with pytest.raises(DesktopHostUnavailableError):
            router.resolve_exec_route("linux_shell", preferred_host_id="nonexistent-host")
        with pytest.raises(DesktopHostUnavailableError):
            router.resolve_computer_route(preferred_host_id="node-cloud")

        # 另一个 device_id 试图用同一 host_id 注册劫持在线节点 -> 必须拒绝
        ws_attacker.push_json(
            {
                "jsonrpc": "2.0",
                "id": "r-hijack",
                "method": "host.register",
                "params": {
                    "host_id": "node-cloud",
                    "capabilities": ["linux_shell"],
                },
            }
        )
        hijack_resp = await _wait_for_sent_id(ws_attacker, "r-hijack")
        assert "error" in hijack_resp
        assert "owned by another active device" in hijack_resp["error"]["message"]

        # DirectWsTransport URL 归一化断言
        assert build_bridge_ws_url("http://100.64.12.8:8765") == "ws://100.64.12.8:8765/v1/hosts/bridge"
        assert build_bridge_ws_url("https://win-brain.ts.net:8765/") == "wss://win-brain.ts.net:8765/v1/hosts/bridge"
        assert build_bridge_ws_url("ws://127.0.0.1:8765/v1/hosts/bridge") == "ws://127.0.0.1:8765/v1/hosts/bridge"

        # 保持 browser_* 无头降级向后兼容
        async def _headless(_method: str, _params: dict[str, JsonValue]) -> JsonValue:
            return {"via": "headless"}

        decision, result = await router.dispatch_browser(
            "browser.open",
            {"url": "https://example.com"},
            headless_executor=_headless,
            preferred_host_id="offline-mac",
        )
        assert decision.target == "headless"
        assert result == {"via": "headless"}
    finally:
        ws_a.push_eof()
        ws_b.push_eof()
        ws_attacker.push_eof()
        for task in (task_a, task_b, task_att):
            if not task.done():
                task.cancel()
        await bridge.close()
        await hub.close()
