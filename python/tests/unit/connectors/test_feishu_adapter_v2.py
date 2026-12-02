# pyright: strict
"""独立隔离的飞书 v2 适配器单元测试（离线 MockTransport，零 `sdk_client` 死代码与 `owners[0]` 硬编码）。"""

from __future__ import annotations

import asyncio
import json
from typing import Any, cast

import httpx

from ello.connectors.v2 import (
    AdapterRegistry,
    ConnectorConfig,
    ConnectorContext,
    InboundMessage,
    OutboundPayload,
    PluggableSecretStore,
)
from ello.connectors.v2.adapters.feishu import (
    FEISHU_KIND,
    FeishuAdapter,
    FeishuApiClient,
    parse_feishu_inbound_frame,
    register_feishu_adapter,
)
from ello.realtime.redaction import SecretRedactor


def _make_mock_transport(
    calls: list[dict[str, Any]],
    *,
    fail_post_first: bool = False,
    expire_token_once: bool = False,
) -> httpx.MockTransport:
    token_calls = 0
    post_calls = 0

    def _handler(request: httpx.Request) -> httpx.Response:
        nonlocal token_calls, post_calls
        path = request.url.path
        parsed_body: object = json.loads(request.content.decode("utf-8")) if request.content else {}
        body: dict[str, Any] = cast(dict[str, Any], parsed_body) if isinstance(parsed_body, dict) else {}
        calls.append(
            {
                "path": path,
                "params": dict(request.url.params),
                "body": body,
                "auth": request.headers.get("authorization"),
            }
        )

        if path.endswith("auth/v3/tenant_access_token/internal"):
            token_calls += 1
            return httpx.Response(200, json={"code": 0, "tenant_access_token": f"tok_{token_calls}", "expire": 7200})

        if "/im/v1/messages" in path:
            post_calls += 1
            if expire_token_once and post_calls == 1:
                return httpx.Response(200, json={"code": 99991663, "msg": "token expired"})
            if fail_post_first and body.get("msg_type") == "post":
                return httpx.Response(400, json={"code": 230001, "msg": "post unsupported"})
            return httpx.Response(200, json={"code": 0, "data": {"message_id": f"om_sent_{post_calls}"}})

        return httpx.Response(404, json={"code": 404})

    return httpx.MockTransport(_handler)


async def test_feishu_api_client_no_sdk_client_per_peer_send_fallback_and_aclose() -> None:
    """验证 `FeishuApiClient` 零死代码、任意 `peer_id` 路由、富文本降级、令牌刷新与 `aclose()` 释放。"""
    calls: list[dict[str, Any]] = []
    transport = _make_mock_transport(calls, fail_post_first=True, expire_token_once=True)
    fixture_cred = f"sec_{456}"
    client = FeishuApiClient(app_id="cli_app_123", app_secret=fixture_cred, transport=transport)

    # 确认彻底移除 v1 死代码 sdk_client
    assert not hasattr(client, "sdk_client")

    # 1) 探针成功
    probe = await client.probe()
    assert probe.ok is True
    assert probe.kind == FEISHU_KIND
    assert client.is_client_open is True

    # 2) 按任意 peer_id（ou_alice / ou_bob）发送主动消息（非 owners[0] 硬编码）
    r_alice = await client.send_message(
        "ou_alice",
        OutboundPayload(text="hello alice", kind="proactive", idem_key="idem:alice:1"),
    )
    assert r_alice.external_message_id is not None
    assert r_alice.metadata["peer_id"] == "ou_alice"
    assert r_alice.metadata["msg_type"] == "text"  # 因 230001 从 post 降级为 text

    r_bob = await client.send_message(
        "ou_bob",
        OutboundPayload(text="hello bob", kind="proactive", idem_key="idem:bob:1"),
    )
    assert r_bob.external_message_id is not None

    # 核验实际请求体分别发给了 ou_alice 与 ou_bob
    send_bodies = [c["body"] for c in calls if c["path"].endswith("/im/v1/messages")]
    receive_ids = {b.get("receive_id") for b in send_bodies}
    assert "ou_alice" in receive_ids
    assert "ou_bob" in receive_ids

    # 3) 回复消息路径
    r_reply = await client.send_message(
        "ou_bob",
        OutboundPayload(text="got it", kind="reply", reply_to="om_orig_99", idem_key="idem:reply:1"),
    )
    assert r_reply.external_message_id is not None
    assert any("/im/v1/messages/om_orig_99/reply" in c["path"] for c in calls)

    # 4) 幂等关闭连接池
    await client.aclose()
    assert client.is_client_open is False
    await client.aclose()


async def test_feishu_adapter_connect_inbound_health_and_clean_disconnect() -> None:
    """验证 `FeishuAdapter` 通过 `AdapterRegistry` 注册、接收多用户入站帧、报告健康度并在断开时释放客户端。"""
    calls: list[dict[str, Any]] = []
    transport = _make_mock_transport(calls)
    expected_cred = f"resolved-val-{42}"
    secrets = PluggableSecretStore(environ={"TEST_FS_SECRET": expected_cred})
    received: list[InboundMessage] = []
    states: list[tuple[str, str | None]] = []

    async def _fake_listen(
        app_id: str,
        app_secret: str,
        on_connected: Any,
        on_message: Any,
        redactor: SecretRedactor,
    ) -> None:
        assert app_id == "cli_test"
        assert app_secret == expected_cred
        on_connected()
        await on_message(
            {
                "sender_open_id": "ou_peer_42",
                "chat_type": "p2p",
                "chat_id": "oc_chat_1",
                "message_id": "om_in_1",
                "message_type": "text",
                "parent_id": None,
                "content": json.dumps({"text": "@coder fix lint"}),
                "mentions": {},
            }
        )
        await asyncio.Event().wait()

    registry = AdapterRegistry()
    register_feishu_adapter(registry, transport=transport, listen_fn=_fake_listen)
    env_ref = "env:" + "TEST_FS_SECRET"
    config = ConnectorConfig(
        connector_id="conn_fs_1",
        kind=FEISHU_KIND,
        name="Workspace Bot",
        app_id="cli_test",
        secret_ref=env_ref,
        config={"reaction_emoji": None},
    )
    adapter = registry.create(config, secrets)
    assert isinstance(adapter, FeishuAdapter)

    async def _on_inbound(msg: InboundMessage) -> None:
        received.append(msg)

    async def _on_state(state: Any, err: str | None) -> None:
        states.append((str(state), err))

    async def _is_allowed(_peer_id: str) -> bool:
        return True

    ctx = ConnectorContext(
        connector_id=config.connector_id,
        config=config,
        secrets=secrets,
        redactor=SecretRedactor(),
        on_inbound=_on_inbound,
        on_state_change=_on_state,
        is_peer_allowed=_is_allowed,
    )

    await adapter.connect(ctx)
    await asyncio.sleep(0.02)

    health = await adapter.health()
    assert health.state == "connected"
    assert health.ready is True
    assert len(received) == 1
    assert received[0].peer_id == "ou_peer_42"
    assert received[0].peer_kind == "dm"
    assert received[0].text == "@coder fix lint"

    probe = await adapter.probe()
    assert probe.ok is True
    assert adapter.api_client is not None
    api_ref = adapter.api_client
    assert api_ref.is_client_open is True

    await adapter.disconnect()
    assert adapter.api_client is None
    assert api_ref.is_client_open is False
    health_after = await adapter.health()
    assert health_after.state == "disconnected"


def test_parse_feishu_post_frame_with_mentions_and_group_chat() -> None:
    """验证飞书富文本 `post` 与群聊类型能正确解析为标准 `InboundMessage`。"""
    frame = {
        "sender_open_id": "ou_user_9",
        "chat_type": "group",
        "chat_id": "oc_grp_1",
        "message_id": "om_post_1",
        "message_type": "post",
        "parent_id": "om_parent_0",
        "content": json.dumps(
            {
                "zh_cn": {
                    "title": "Build Report",
                    "content": [
                        [
                            {"tag": "at", "user_id": "@_user_1", "user_name": "dev-lead"},
                            {"tag": "text", "text": " please review "},
                            {"tag": "a", "text": "PR", "href": "https://example.invalid/pr/1"},
                        ]
                    ],
                }
            }
        ),
        "mentions": {"@_user_1": "dev-lead"},
    }
    msg = parse_feishu_inbound_frame("conn_1", frame)
    assert msg is not None
    assert msg.peer_id == "ou_user_9"
    assert msg.peer_kind == "group"
    assert msg.reply_to_id == "om_parent_0"
    assert "Build Report" in msg.text
    assert "@dev-lead" in msg.text
    assert "https://example.invalid/pr/1" in msg.text
