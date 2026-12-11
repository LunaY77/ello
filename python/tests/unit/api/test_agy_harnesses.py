# pyright: strict
"""`/v1/harnesses/agy/*` 7 大端点 FastAPI ASGI 契约测试。"""

from __future__ import annotations

import asyncio
import sys
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from pathlib import Path

from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient

from ello.api.deps import get_harness_registry, get_realtime_hub, require_auth
from ello.api.errors import register_exception_handlers
from ello.api.v1.harnesses import router as harnesses_router
from ello.services.harness import AgyHarness, HarnessRegistry
from ello.services.realtime import RealtimeHub

VALID_OAUTH_URL = (
    "https://accounts.google.com/o/oauth2/v2/auth"
    "?client_id=123&response_type=code"
    "&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback"
    "&state=state_xyz"
)


def _write_script(path: Path, body: str) -> Path:
    path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
    path.chmod(0o700)
    return path


@asynccontextmanager
async def _harnesses_client(tmp_path: Path) -> AsyncGenerator[tuple[AsyncClient, AgyHarness]]:
    gemini_dir = tmp_path / "gemini"
    gemini_dir.mkdir()
    (gemini_dir / "settings.json").write_text("{}", encoding="utf-8")

    usage_payload = {
        "conversation_id": "",
        "status": "SUCCESS",
        "num_turns": 0,
        "command": {
            "name": "usage",
            "data": {
                "groups": [
                    {
                        "name": "Gemini Models",
                        "buckets": [
                            {
                                "id": "gemini-weekly",
                                "name": "Weekly Limit Remaining",
                                "window": "weekly",
                                "remaining_fraction": 0.75,
                                "reset_time": "2026-12-17T00:00:00Z",
                            }
                        ],
                    }
                ]
            },
        },
    }
    script = _write_script(
        tmp_path / "fake_agy_api.py",
        f"""
import json, sys, time
if "--version" in sys.argv:
    print("agy 1.5.24")
    sys.exit(0)
if "--login" in sys.argv:
    print("Visit: {VALID_OAUTH_URL}", flush=True)
    line = sys.stdin.readline().strip()
    sys.exit(0 if line == "4/0OK_CODE" else 1)
if "/usage" in sys.argv:
    print(json.dumps({usage_payload!r}), flush=True)
    sys.exit(0)
sys.exit(1)
""",
    )
    hub = RealtimeHub()
    agy = AgyHarness(
        binary=str(script),
        isolated_gemini_dir=gemini_dir,
        prefer_acp=False,
        register_global_quota=False,
    )
    registry = HarnessRegistry((agy,), realtime_hub=hub)
    app = FastAPI()
    register_exception_handlers(app)
    app.dependency_overrides[require_auth] = lambda: None
    app.dependency_overrides[get_harness_registry] = lambda: registry
    app.dependency_overrides[get_realtime_hub] = lambda: hub
    app.include_router(harnesses_router, prefix="/v1")
    transport = ASGITransport(app=app)
    try:
        async with AsyncClient(transport=transport, base_url="http://test") as client:
            yield client, agy
    finally:
        await registry.aclose()


async def test_agy_seven_endpoints_contract(tmp_path: Path) -> None:
    async with _harnesses_client(tmp_path) as (client, agy):
        # 1. GET /v1/harnesses/agy/auth/status
        res_status = await client.get("/v1/harnesses/agy/auth/status")
        assert res_status.status_code == 200
        assert res_status.json()["flow"] is None

        # 2. POST /v1/harnesses/agy/auth/login
        res_login = await client.post("/v1/harnesses/agy/auth/login", json={"intent": "sign_in"})
        assert res_login.status_code == 200
        flow_id = res_login.json()["flow_id"]
        assert flow_id.startswith("agy_login_")

        for _ in range(50):
            st = (await client.get("/v1/harnesses/agy/auth/status")).json()
            if st["flow"] and st["flow"]["phase"] == "waiting":
                break
            await asyncio.sleep(0.02)

        # 3. POST /v1/harnesses/agy/auth/complete (bad code -> 400)
        res_bad = await client.post(
            "/v1/harnesses/agy/auth/complete",
            json={"flow_id": flow_id, "code_or_url": "https://evil.example/cb?code=1"},
        )
        assert res_bad.status_code == 400

        # POST /v1/harnesses/agy/auth/complete (valid code -> verifying -> signedIn)
        res_ok = await client.post(
            "/v1/harnesses/agy/auth/complete",
            json={"flow_id": flow_id, "code_or_url": "4/0OK_CODE"},
        )
        assert res_ok.status_code == 200
        assert res_ok.json()["phase"] == "verifying"

        # 4. POST /v1/harnesses/agy/auth/cancel
        res_login2 = await client.post("/v1/harnesses/agy/auth/login", json={"intent": "change_account"})
        flow_id2 = res_login2.json()["flow_id"]
        res_cancel = await client.post("/v1/harnesses/agy/auth/cancel", json={"flow_id": flow_id2})
        assert res_cancel.status_code == 200
        assert res_cancel.json()["phase"] == "cancelled"

        # 5. POST /v1/harnesses/agy/circuit-breaker/reset
        agy.circuit_breaker.trip(reason="test tos")
        assert agy.circuit_breaker.is_open is True
        res_reset = await client.post("/v1/harnesses/agy/circuit-breaker/reset")
        assert res_reset.status_code == 200
        assert res_reset.json()["circuit_breaker"]["state"] == "closed"
        assert agy.circuit_breaker.is_open is False

        # 6. GET /v1/harnesses/agy/quota
        res_quota = await client.get("/v1/harnesses/agy/quota")
        assert res_quota.status_code == 200
        quota_body = res_quota.json()
        assert quota_body["status"] == "ok"
        assert quota_body["most_constrained_percent"] == 25
        assert len(quota_body["buckets"]) == 1

        # 7. POST /v1/harnesses/agy/quota/refresh
        res_refresh = await client.post("/v1/harnesses/agy/quota/refresh")
        assert res_refresh.status_code == 200
        assert res_refresh.json()["status"] == "ok"
