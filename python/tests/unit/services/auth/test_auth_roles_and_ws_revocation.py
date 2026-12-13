# pyright: strict
"""双通道鉴权、角色权限硬隔离、Global SSE 设备事件与吊销即时 4401 踢断 WS 测试。"""

from __future__ import annotations

import asyncio
import json
import secrets
from pathlib import Path
from typing import Any

import httpx
import pytest
from starlette.testclient import TestClient
from starlette.websockets import WebSocketDisconnect

from ello.api.auth import authenticate_ws_credentials
from ello.assembly import Paths, build_runtime
from ello.core.settings import ElloConfig
from ello.main import create_app
from ello.services.auth import parse_pairing_uri
from ello.services.realtime.ws_protocol import is_default_ws_token_verifier


def _make_config() -> ElloConfig:
    return ElloConfig.model_validate(
        {
            "api": {
                "host": "127.0.0.1",
                "port": 8765,
                "pairing_address": "http://100.64.12.8:8765",
            },
            "models": {
                "source": "config",
                "roles": {"primary": "local"},
                "profiles": {
                    "local": {
                        "api_model": "local-test",
                        "base_url": "http://127.0.0.1:9999/v1",
                    }
                },
            },
        }
    )


async def _issue_device_token(
    client: httpx.AsyncClient,
    admin_token: str,
    *,
    role: str,
    device_name: str,
    platform: str,
    host_id: str | None = None,
) -> tuple[str, str]:
    create_resp = await client.post(
        "/v1/pairing/codes",
        headers={"Authorization": f"Bearer {admin_token}"},
        json={"role": role, "label": device_name},
    )
    assert create_resp.status_code == 201
    uri = create_resp.json()["uri"]
    parsed = parse_pairing_uri(uri)

    payload: dict[str, object] = {
        "code": parsed.code,
        "challenge": secrets.token_urlsafe(16),
        "device_name": device_name,
        "platform": platform,
    }
    if host_id is not None:
        payload["host_id"] = host_id
    exchange_resp = await client.post("/v1/pairing/exchange", json=payload)
    assert exchange_resp.status_code == 200
    body = exchange_resp.json()
    return str(body["device_id"]), str(body["device_token"])


async def test_role_isolation_legacy_token_and_device_events(tmp_path: Path) -> None:
    """验证旧 `api.token` 100% 兼容、`ui_client` 与 `execution_node` 权限硬隔离、以及 `device.*` 全局事件。"""
    admin_token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_config(), api_token=admin_token, configure_logs=False)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        app = create_app(runtime, admin_token)
        transport = httpx.ASGITransport(app=app, client=("100.64.1.2", 50001))
        async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
            # 1. 保留现有 api.token 零破坏
            assert (
                await client.get("/v1/health", headers={"Authorization": f"Bearer {admin_token}"})
            ).status_code == 200
            assert (
                await client.get("/v1/bootstrap", headers={"Authorization": f"Bearer {admin_token}"})
            ).status_code == 200

            # 2. 订阅 GlobalEventBus 捕获 device.created / device.updated / device.revoked
            sub = runtime.realtime_hub.global_bus.subscribe()
            try:
                ui_id, ui_token = await _issue_device_token(
                    client, admin_token, role="ui_client", device_name="Mac UI", platform="macos"
                )
                node_id, node_token = await _issue_device_token(
                    client,
                    admin_token,
                    role="execution_node",
                    device_name="Cloud Node",
                    platform="linux",
                    host_id="cloud-bj-1",
                )

                # 3. ui_client 允许访问管理接口、重命名设备与申请 UI 流票据，但禁止申请 host_bridge 流票据
                assert (
                    await client.get("/v1/devices", headers={"Authorization": f"Bearer {ui_token}"})
                ).status_code == 200
                rename_resp = await client.patch(
                    f"/v1/devices/{node_id}",
                    headers={"Authorization": f"Bearer {ui_token}"},
                    json={"name": "Tencent Cloud BJ"},
                )
                assert rename_resp.status_code == 200
                assert rename_resp.json()["name"] == "Tencent Cloud BJ"
                # 设备列表绝不暴露 token_hash 或明文 Token
                devices_resp = await client.get("/v1/devices", headers={"Authorization": f"Bearer {ui_token}"})
                raw_json = json.dumps(devices_resp.json())
                assert "token_hash" not in raw_json
                assert ui_token not in raw_json
                assert node_token not in raw_json

                ui_ticket_ok = await client.post(
                    "/v1/auth/stream-ticket",
                    headers={"Authorization": f"Bearer {ui_token}"},
                )
                assert ui_ticket_ok.status_code == 200
                ui_ticket_forbidden = await client.post(
                    "/v1/auth/stream-ticket",
                    params={"channel": "host_bridge"},
                    headers={"Authorization": f"Bearer {ui_token}"},
                )
                assert ui_ticket_forbidden.status_code == 403

                # 4. execution_node 禁止访问管理接口（Bot/Session/Settings/Pairing/Devices/Events）
                for method, path in (
                    ("GET", "/v1/bots"),
                    ("GET", "/v1/sessions"),
                    ("GET", "/v1/settings"),
                    ("GET", "/v1/devices"),
                    ("GET", "/v1/bootstrap"),
                    ("POST", "/v1/pairing/codes"),
                    ("GET", "/v1/events/stream"),
                ):
                    forbidden_resp = await client.request(
                        method,
                        path,
                        headers={"Authorization": f"Bearer {node_token}"},
                        json={"role": "ui_client"} if method == "POST" else None,
                    )
                    assert forbidden_resp.status_code == 403, f"Expected 403 on {method} {path}"

                # execution_node 仅允许申请 host_bridge 通道短票据，且不能用该票据订阅 /v1/events/stream
                node_ticket_resp = await client.post(
                    "/v1/auth/stream-ticket",
                    headers={"Authorization": f"Bearer {node_token}"},
                )
                assert node_ticket_resp.status_code == 200
                node_ticket = node_ticket_resp.json()["ticket"]
                node_events_resp = await client.get("/v1/events/stream", params={"ticket": node_ticket})
                assert node_events_resp.status_code == 403

                node_bad_channel = await client.post(
                    "/v1/auth/stream-ticket",
                    params={"channel": "events"},
                    headers={"Authorization": f"Bearer {node_token}"},
                )
                assert node_bad_channel.status_code == 403

                # 5. 吊销设备后，旧 Token 立即 401，另一台正常设备不受影响
                del_resp = await client.delete(
                    f"/v1/devices/{ui_id}",
                    headers={"Authorization": f"Bearer {admin_token}"},
                )
                assert del_resp.status_code == 204
                revoked_check = await client.get("/v1/devices", headers={"Authorization": f"Bearer {ui_token}"})
                assert revoked_check.status_code == 401

                # 校验 GlobalEventBus 已依次收到 device.created / device.updated / device.revoked
                seen_events: list[str] = []
                for _ in range(10):
                    try:
                        item = await asyncio.wait_for(anext(sub), timeout=0.5)
                    except (TimeoutError, StopAsyncIteration):
                        break
                    if getattr(item, "entity", None) == "device":
                        seen_events.append(str(item.event))
                assert "device.created" in seen_events
                assert "device.updated" in seen_events
                assert "device.revoked" in seen_events
            finally:
                sub.close()
    finally:
        await runtime.close()


def test_ws_host_bridge_role_isolation_and_instant_4401_revocation(tmp_path: Path) -> None:
    """验证 `ui_client` 拒连 `WS /v1/hosts/bridge`（4403），`execution_node` 吊销后立即收到 `4401 Device revoked`。"""
    admin_token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_config(), api_token=admin_token, configure_logs=False)
    runtime.ws_enable_heartbeat = False
    app = create_app(runtime, admin_token, manage_lifespan=True)

    with TestClient(app) as raw_client:
        client: Any = raw_client
        # 签发 ui_client 与 execution_node 两台设备
        ui_uri = str(
            client.post(
                "/v1/pairing/codes",
                headers={"Authorization": f"Bearer {admin_token}"},
                json={"role": "ui_client"},
            ).json()["uri"]
        )
        ui_code = parse_pairing_uri(ui_uri).code
        ui_ex: dict[str, Any] = client.post(
            "/v1/pairing/exchange",
            json={
                "code": ui_code,
                "challenge": secrets.token_urlsafe(16),
                "device_name": "UI Mac",
                "platform": "macos",
            },
        ).json()
        ui_token = str(ui_ex["device_token"])

        node_uri = str(
            client.post(
                "/v1/pairing/codes",
                headers={"Authorization": f"Bearer {admin_token}"},
                json={"role": "execution_node"},
            ).json()["uri"]
        )
        node_code = parse_pairing_uri(node_uri).code
        node_ex: dict[str, Any] = client.post(
            "/v1/pairing/exchange",
            json={
                "code": node_code,
                "challenge": secrets.token_urlsafe(16),
                "device_name": "Node Linux",
                "platform": "linux",
                "host_id": "node-linux-1",
            },
        ).json()
        node_id = str(node_ex["device_id"])
        node_token = str(node_ex["device_token"])

        # 1. ui_client 禁止连入 WS /v1/hosts/bridge（关闭码 4403）
        with (
            pytest.raises(WebSocketDisconnect) as ui_ws_exc,
            client.websocket_connect("/v1/hosts/bridge", headers={"Authorization": f"Bearer {ui_token}"}),
        ):
            pass
        assert ui_ws_exc.value.code == 4403

        # 2. execution_node 可正常连入 WS /v1/hosts/bridge 并注册宿主，设备列表可见在线态与能力
        with client.websocket_connect("/v1/hosts/bridge", headers={"Authorization": f"Bearer {node_token}"}) as ws:
            ws.send_text(
                json.dumps(
                    {
                        "jsonrpc": "2.0",
                        "id": "reg-1",
                        "method": "host.register",
                        "params": {
                            "host_id": "node-linux-1",
                            "capabilities": ["webview_browser"],
                        },
                    }
                )
            )
            reg_reply: dict[str, Any] = json.loads(ws.receive_text())
            assert reg_reply["result"]["status"] == "registered"

            devices_list: list[dict[str, Any]] = client.get(
                "/v1/devices",
                headers={"Authorization": f"Bearer {admin_token}"},
            ).json()["items"]
            node_item = next(item for item in devices_list if item["id"] == node_id)
            assert node_item["online"] is True
            assert node_item["host_id"] == "node-linux-1"
            assert "webview_browser" in node_item["capabilities"]

            # 3. 吊销该执行节点设备：活跃 WS 必须立即收到 4401 Device revoked 并断开
            revoke_resp: Any = client.delete(
                f"/v1/devices/{node_id}",
                headers={"Authorization": f"Bearer {admin_token}"},
            )
            assert revoke_resp.status_code == 204

            with pytest.raises(WebSocketDisconnect) as revoked_ws_exc:
                ws.receive_text()
            assert revoked_ws_exc.value.code == 4401

        # 4. 吊销后再次尝试使用旧 node_token 连接必须被 4401 拒绝
        with (
            pytest.raises(WebSocketDisconnect) as retry_ws_exc,
            client.websocket_connect("/v1/hosts/bridge", headers={"Authorization": f"Bearer {node_token}"}),
        ):
            pass
        assert retry_ws_exc.value.code == 4401


def test_custom_ws_token_verifier_fallback_and_strict_4403_isolation(tmp_path: Path) -> None:
    """验证自定义 `ws_token_verifier` 仅在 4401 时回退放行，4403 角色/通道拒绝与默认校验器绝不绕过。"""
    admin_token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_config(), api_token=admin_token, configure_logs=False)
    runtime.ws_enable_heartbeat = False
    assert is_default_ws_token_verifier(runtime.ws_token_verifier) is True
    app = create_app(runtime, admin_token, manage_lifespan=True)

    with TestClient(app) as raw_client:
        client: Any = raw_client
        # 签发 ui_client 与 execution_node 设备凭据及各自合法流短票据
        ui_uri = str(
            client.post(
                "/v1/pairing/codes",
                headers={"Authorization": f"Bearer {admin_token}"},
                json={"role": "ui_client"},
            ).json()["uri"]
        )
        ui_ex: dict[str, Any] = client.post(
            "/v1/pairing/exchange",
            json={
                "code": parse_pairing_uri(ui_uri).code,
                "challenge": secrets.token_urlsafe(16),
                "device_name": "UI Client",
                "platform": "macos",
            },
        ).json()
        ui_token = str(ui_ex["device_token"])

        node_uri = str(
            client.post(
                "/v1/pairing/codes",
                headers={"Authorization": f"Bearer {admin_token}"},
                json={"role": "execution_node"},
            ).json()["uri"]
        )
        node_ex: dict[str, Any] = client.post(
            "/v1/pairing/exchange",
            json={
                "code": parse_pairing_uri(node_uri).code,
                "challenge": secrets.token_urlsafe(16),
                "device_name": "Exec Node",
                "platform": "linux",
                "host_id": "node-1",
            },
        ).json()
        node_token = str(node_ex["device_token"])

        # 1. 默认 ws_token_verifier 下：ui_client 持有效票据连 WS /v1/hosts/bridge 必须硬拒 4403（绝不回退默认校验器）
        ui_ticket = str(
            client.post(
                "/v1/auth/stream-ticket",
                headers={"Authorization": f"Bearer {ui_token}"},
            ).json()["ticket"]
        )
        with (
            pytest.raises(WebSocketDisconnect) as ui_bridge_exc,
            client.websocket_connect(f"/v1/hosts/bridge?ticket={ui_ticket}"),
        ):
            pass
        assert ui_bridge_exc.value.code == 4403

        # 2. execution_node 持设备 Token 或合法 host_bridge 票据连 WS /v1/terminals/{tid}/ws 必须硬拒 4403
        with (
            pytest.raises(WebSocketDisconnect) as node_term_tok_exc,
            client.websocket_connect(
                "/v1/terminals/term_dummy/ws",
                headers={"Authorization": f"Bearer {node_token}"},
            ),
        ):
            pass
        assert node_term_tok_exc.value.code == 4403

        node_ticket = str(
            client.post(
                "/v1/auth/stream-ticket",
                headers={"Authorization": f"Bearer {node_token}"},
            ).json()["ticket"]
        )
        with (
            pytest.raises(WebSocketDisconnect) as node_term_ticket_exc,
            client.websocket_connect(f"/v1/terminals/term_dummy/ws?ticket={node_ticket}"),
        ):
            pass
        assert node_term_ticket_exc.value.code == 4403

        # 3. 注入自定义非默认 ws_token_verifier：放行一次性 ticket_alpha_1，但 4403 绝不回退
        used_custom: set[str] = set()
        custom_calls: list[str | None] = []

        def _custom_verifier(presented: str | None) -> bool:
            custom_calls.append(presented)
            if presented != "ticket_alpha_1" or presented in used_custom:
                return False
            used_custom.add(presented)
            return True

        runtime._ws_token_verifier = _custom_verifier  # pyright: ignore[reportPrivateUsage]
        assert is_default_ws_token_verifier(runtime.ws_token_verifier) is False

        # 自定义单次短票据通过 terminal WS 鉴权（端点不存在返回 4404 而非 4401，证明已过鉴权且仅调用一次）
        with (
            pytest.raises(WebSocketDisconnect) as custom_ok_exc,
            client.websocket_connect("/v1/terminals/term_missing/ws?ticket=ticket_alpha_1"),
        ):
            pass
        assert custom_ok_exc.value.code == 4404
        assert custom_calls == ["ticket_alpha_1"]

        # 重放同一 ticket_alpha_1 被自定义校验器拒绝（4401）
        with (
            pytest.raises(WebSocketDisconnect) as custom_replay_exc,
            client.websocket_connect("/v1/terminals/term_missing/ws?ticket=ticket_alpha_1"),
        ):
            pass
        assert custom_replay_exc.value.code == 4401
        assert custom_calls == ["ticket_alpha_1", "ticket_alpha_1"]

        # 即使换成恒放行的自定义校验器，4403 角色/通道硬拒绝也绝不回退调用它
        fallback_calls = 0

        def _always_allow(_presented: str | None) -> bool:
            nonlocal fallback_calls
            fallback_calls += 1
            return True

        runtime._ws_token_verifier = _always_allow  # pyright: ignore[reportPrivateUsage]

        ui_ticket_2 = str(
            client.post(
                "/v1/auth/stream-ticket",
                headers={"Authorization": f"Bearer {ui_token}"},
            ).json()["ticket"]
        )
        with (
            pytest.raises(WebSocketDisconnect) as ui_bridge_exc_2,
            client.websocket_connect(f"/v1/hosts/bridge?ticket={ui_ticket_2}"),
        ):
            pass
        assert ui_bridge_exc_2.value.code == 4403

        node_ticket_2 = str(
            client.post(
                "/v1/auth/stream-ticket",
                headers={"Authorization": f"Bearer {node_token}"},
            ).json()["ticket"]
        )
        with (
            pytest.raises(WebSocketDisconnect) as node_term_exc_2,
            client.websocket_connect(f"/v1/terminals/term_missing/ws?ticket={node_ticket_2}"),
        ):
            pass
        assert node_term_exc_2.value.code == 4403

        with (
            pytest.raises(WebSocketDisconnect) as node_term_tok_exc_2,
            client.websocket_connect(
                "/v1/terminals/term_missing/ws",
                headers={"Authorization": f"Bearer {node_token}"},
            ),
        ):
            pass
        assert node_term_tok_exc_2.value.code == 4403

        with (
            pytest.raises(WebSocketDisconnect) as ui_bridge_tok_exc_2,
            client.websocket_connect(
                "/v1/hosts/bridge",
                headers={"Authorization": f"Bearer {ui_token}"},
            ),
        ):
            pass
        assert ui_bridge_tok_exc_2.value.code == 4403

        # 四次 4403 角色/通道硬拒绝均不得触发自定义 ws_token_verifier 回退
        assert fallback_calls == 0


async def test_authenticate_ws_credentials_supports_async_custom_verifier_only_on_4401(tmp_path: Path) -> None:
    """直接验证 `authenticate_ws_credentials` 支持异步自定义 `ws_token_verifier` 且永不回退默认工厂。"""
    admin_token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_config(), api_token=admin_token, configure_logs=False)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:

        async def _async_verifier(presented: str | None) -> bool:
            return presented == "async_ticket_1"

        runtime._ws_token_verifier = _async_verifier  # pyright: ignore[reportPrivateUsage]
        principal, code, _ = await authenticate_ws_credentials(runtime, "async_ticket_1", channel="terminal")
        assert principal is not None
        assert code == 1000

        principal_bad, code_bad, _ = await authenticate_ws_credentials(runtime, "wrong_ticket", channel="terminal")
        assert principal_bad is None
        assert code_bad == 4401
    finally:
        await runtime.close()
