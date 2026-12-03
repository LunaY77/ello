# pyright: strict
"""`/v1/connectors/*` FastAPI ASGI 端到端测试（401/403/409/422/503、Secret-Ref 不回显与全量 CRUD）。"""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from pathlib import Path
from types import SimpleNamespace

import httpx
from fastapi import APIRouter, FastAPI

from ello.api.errors import register_exception_handlers
from ello.api.v1.connectors import router as default_connectors_router
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.services.bots import BotRepository
from ello.services.connectors import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ConnectorConfig,
    ConnectorContext,
    ConnectorManager,
    DeliveryReceipt,
    InMemoryVaultBackend,
    OutboundPayload,
    PluggableSecretStore,
    SecretStore,
    utc_now_iso,
)
from ello.services.realtime.hub import RealtimeHub


class _ApiClock:
    def __init__(self) -> None:
        self.current = datetime(2026, 12, 2, 4, 0, 0, tzinfo=UTC)

    def __call__(self) -> datetime:
        self.current += timedelta(milliseconds=10)
        return self.current


class _AsgiAdapter:
    kind = "demo_im"
    chunk_limit = 4000
    dedupe_window: timedelta | None = None

    def __init__(self, config: ConnectorConfig, secrets: SecretStore) -> None:
        self.config = config
        self.secrets = secrets
        self.connected = False

    async def connect(self, ctx: ConnectorContext) -> None:
        self.connected = True

    async def disconnect(self) -> None:
        self.connected = False

    async def health(self) -> AdapterHealth:
        return AdapterHealth(
            state="connected" if self.connected else "disconnected",
            ready=self.connected,
            checked_at=utc_now_iso(),
        )

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        return DeliveryReceipt(external_message_id="ext_1")

    async def probe(self) -> AdapterProbeResult:
        resolved = await self.secrets.resolve(self.config.secret_ref)
        return AdapterProbeResult(
            ok=bool(resolved),
            kind=self.kind,
            latency_ms=2,
            detail="probe_ok" if resolved else None,
            error=None if resolved else "missing_secret",
            capabilities=("dm",),
        )


class _AsgiFactory:
    kind = "demo_im"

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> _AsgiAdapter:
        return _AsgiAdapter(config, secrets)


def _build_asgi_app(
    manager: ConnectorManager,
    lifespan: LifespanCoordinator,
    *,
    token: bytes = b"connectors-v2-secret-token",
) -> FastAPI:
    app = FastAPI()
    v1 = APIRouter(prefix="/v1")
    v1.include_router(default_connectors_router)
    app.include_router(v1)
    register_exception_handlers(app)
    app.state.connector_manager = manager
    app.state.lifespan = lifespan
    app.state.token = token
    app.state.shell = SimpleNamespace(worker=SimpleNamespace(stopping=False))
    return app


async def test_connectors_api_auth_crud_lifecycle_whitelist_acl_and_errors(tmp_path: Path) -> None:
    """全面验证默认路由 401 鉴权、CRUD、热启停/重连/探针、白名单、Bot ACL、403 合规、409 冲突、422 校验与 503 排水。"""
    db = Database(tmp_path, _ApiClock())
    hub = RealtimeHub()
    lifespan = LifespanCoordinator(shutdown_grace_sec=5.0)
    registry = AdapterRegistry()
    registry.register(_AsgiFactory())
    secrets = PluggableSecretStore(vault=InMemoryVaultBackend())
    token_str = "connectors-v2-secret-token"  # noqa: S105  # 离线 ASGI 单测专用 Bearer 令牌
    auth_headers = {"Authorization": f"Bearer {token_str}"}

    try:
        await db.init()
        bots = BotRepository(db)
        native_bot = await bots.create(
            handle="api-native",
            display_name="API Native",
            default_harness_id="native",
            who_can_ask="whitelist",
        )
        agy_shared_bot = await bots.create(
            handle="api-agy-shared",
            display_name="AGY Shared",
            default_harness_id="agy",
            who_can_ask="whitelist",
        )

        manager = ConnectorManager(db, registry, secrets=secrets, realtime=hub, lifespan=lifespan)
        app = _build_asgi_app(manager, lifespan, token=token_str.encode("utf-8"))
        transport = httpx.ASGITransport(app=app)

        async with httpx.AsyncClient(transport=transport, base_url="http://test") as client:
            # 1) 401 未鉴权 / 错误令牌拦截
            no_auth = await client.get("/v1/connectors")
            assert no_auth.status_code == 401
            bad_auth = await client.get("/v1/connectors", headers={"Authorization": "Bearer wrong"})
            assert bad_auth.status_code == 401

            # 2) 422 extra="forbid" 未知字段与 model_validator ValueError (jsonable_encoder 正常序列化)
            extra_field_resp = await client.post(
                "/v1/connectors",
                headers=auth_headers,
                json={"kind": "demo_im", "name": "Bad", "connection_state": "connected"},
            )
            assert extra_field_resp.status_code == 422
            assert extra_field_resp.json()["error"]["code"] == "VALIDATION_ERROR"

            dual_secret_resp = await client.post(
                "/v1/connectors",
                headers=auth_headers,
                json={
                    "kind": "demo_im",
                    "name": "DualSecret",
                    "app_secret": "plain-secret-1",
                    "secret_ref": "env:SOME_VAR",
                },
            )
            assert dual_secret_resp.status_code == 422
            assert dual_secret_resp.json()["error"]["code"] == "VALIDATION_ERROR"
            assert isinstance(dual_secret_resp.json()["error"]["details"]["errors"], list)

            # 3) 201 创建连接器，验证 Secret-Ref 不回显明文
            secret_plaintext = "write-only-connector-secret-xyz"  # noqa: S105  # 离线单测模拟写入密钥
            create_resp = await client.post(
                "/v1/connectors",
                headers=auth_headers,
                json={
                    "kind": "demo_im",
                    "name": "Demo Primary",
                    "app_id": "app_demo",
                    "app_secret": secret_plaintext,
                    "default_bot_id": native_bot.id,
                },
            )
            assert create_resp.status_code == 201
            body = create_resp.json()
            cid = body["id"]
            expected_source = "keyring"
            assert body["has_secret"] is True
            assert body["secret_source"] == expected_source
            assert body["connection_state"] == "disconnected"
            assert secret_plaintext not in create_resp.text

            # 4) GET 列表与详情
            list_resp = await client.get("/v1/connectors", headers=auth_headers)
            assert list_resp.status_code == 200
            assert len(list_resp.json()["items"]) == 1
            assert secret_plaintext not in list_resp.text

            detail_resp = await client.get(f"/v1/connectors/{cid}", headers=auth_headers)
            assert detail_resp.status_code == 200
            assert detail_resp.json()["id"] == cid

            # 5) 409 乐观锁冲突与正常 PATCH
            stale_patch = await client.patch(
                f"/v1/connectors/{cid}",
                headers=auth_headers,
                json={"expected_revision": 99, "name": "Stale"},
            )
            assert stale_patch.status_code == 409
            assert stale_patch.json()["error"]["code"] == "REVISION_CONFLICT"

            ok_patch = await client.patch(
                f"/v1/connectors/{cid}",
                headers=auth_headers,
                json={"expected_revision": 1, "name": "Demo Renamed"},
            )
            assert ok_patch.status_code == 200
            assert ok_patch.json()["revision"] == 2
            assert ok_patch.json()["name"] == "Demo Renamed"

            # 6) 生命周期操作：start / probe / reconnect / stop
            start_resp = await client.post(f"/v1/connectors/{cid}/start", headers=auth_headers)
            assert start_resp.status_code == 200
            assert start_resp.json()["connection_state"] == "connected"

            probe_resp = await client.post(f"/v1/connectors/{cid}/probe", headers=auth_headers)
            assert probe_resp.status_code == 200
            assert probe_resp.json()["ok"] is True

            reconnect_resp = await client.post(f"/v1/connectors/{cid}/reconnect", headers=auth_headers)
            assert reconnect_resp.status_code == 200
            assert reconnect_resp.json()["connection_state"] == "connected"

            stop_resp = await client.post(f"/v1/connectors/{cid}/stop", headers=auth_headers)
            assert stop_resp.status_code == 200
            assert stop_resp.json()["connection_state"] == "disconnected"

            # 7) 白名单 CRUD
            wl_add = await client.post(
                f"/v1/connectors/{cid}/whitelist",
                headers=auth_headers,
                json={"peer_id": "peer_a", "peer_kind": "dm", "display_name": "Alice"},
            )
            assert wl_add.status_code == 201
            wl_list = await client.get(f"/v1/connectors/{cid}/whitelist", headers=auth_headers)
            assert wl_list.status_code == 200
            assert [m["peer_id"] for m in wl_list.json()["items"]] == ["peer_a"]

            wl_del = await client.delete(f"/v1/connectors/{cid}/whitelist/peer_a", headers=auth_headers)
            assert wl_del.status_code == 204

            # 8) Bot ACL 与个人订阅 CLI 403 TOS_VIOLATION 合规拦截
            acl_blocked = await client.post(
                f"/v1/connectors/{cid}/bot-acl",
                headers=auth_headers,
                json={"bot_id": agy_shared_bot.id},
            )
            assert acl_blocked.status_code == 403
            assert acl_blocked.json()["error"]["code"] == "TOS_VIOLATION"

            acl_list = await client.get(f"/v1/connectors/{cid}/bot-acl", headers=auth_headers)
            assert acl_list.status_code == 200
            assert [entry["bot_id"] for entry in acl_list.json()["items"]] == [native_bot.id]

            acl_revoke = await client.delete(f"/v1/connectors/{cid}/bot-acl/{native_bot.id}", headers=auth_headers)
            assert acl_revoke.status_code == 204
            acl_grant = await client.put(f"/v1/connectors/{cid}/bot-acl/{native_bot.id}", headers=auth_headers)
            assert acl_grant.status_code == 200

            # 9) 503 LifespanCoordinator.is_draining 停机写排水拦截（读接口仍可用）
            await lifespan.shutdown()
            assert lifespan.is_draining is True

            draining_post = await client.post(f"/v1/connectors/{cid}/start", headers=auth_headers)
            assert draining_post.status_code == 503
            assert draining_post.json()["error"]["code"] == "SERVER_DRAINING"

            draining_get = await client.get(f"/v1/connectors/{cid}", headers=auth_headers)
            assert draining_get.status_code == 200
    finally:
        await hub.close()
        await db.close()
