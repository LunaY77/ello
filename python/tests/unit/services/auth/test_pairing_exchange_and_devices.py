# pyright: strict
"""配对码原子单次消费、并发防重放、IP 限流 429、统一 401 错码与 Device Token 脱敏测试。"""

from __future__ import annotations

import asyncio
import secrets
from collections.abc import AsyncGenerator
from contextlib import asynccontextmanager
from datetime import UTC, datetime, timedelta
from pathlib import Path

import httpx
import pytest
from sqlalchemy import select
from sqlalchemy.ext.asyncio import AsyncSession

from ello.assembly import Paths, build_runtime
from ello.core.database import Database
from ello.core.errors import InvalidRequestError, PairingCodeInvalidError, RateLimitedError
from ello.core.settings import ElloConfig
from ello.main import create_app
from ello.models.device import PairedDeviceRow
from ello.schemas.devices import CreatePairingCodeRequest, DevicePatchRequest, PairingExchangeRequest
from ello.services.auth import (
    DeviceAuthService,
    PairingExchangeRateLimiter,
    ServerIdentityStore,
    compute_code_hash,
    parse_pairing_uri,
    verify_pairing_exchange_signature,
)
from ello.services.realtime.redaction import InMemorySecretRegistry, SecretRedactor


def _make_test_config(*, pairing_address: str | None = "http://100.64.12.8:8765") -> ElloConfig:
    return ElloConfig.model_validate(
        {
            "api": {
                "host": "127.0.0.1",
                "port": 8765,
                "pairing_address": pairing_address,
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


async def test_pairing_exchange_concurrent_single_use_and_uniform_401(tmp_path: Path) -> None:
    """并发重放同一配对码仅 1 次成功，其余及过期/无效/已作废/非法 challenge 均统一返回 401 PAIRING_CODE_INVALID。"""
    current_time = [datetime(2026, 12, 13, 12, 0, 0, tzinfo=UTC)]
    db = Database(tmp_path, clock=lambda: current_time[0])
    await db.init()
    try:
        registry = InMemorySecretRegistry()
        redactor = SecretRedactor(registry=registry)
        identity_store = ServerIdentityStore(tmp_path / "server_identity.json", redactor=redactor)
        service = DeviceAuthService(
            db,
            identity_store,
            redactor=redactor,
            endpoint_provider=lambda: "http://100.64.12.8:8765",
            rate_limiter=PairingExchangeRateLimiter(max_requests=100, window_sec=60.0),
        )

        created = await service.create_pairing_code(
            CreatePairingCodeRequest(role="ui_client", label="MacBook Pro", ttl_seconds=300)
        )
        parsed = parse_pairing_uri(created.uri)
        assert parsed.endpoint == "http://100.64.12.8:8765"
        assert parsed.role == "ui_client"

        # 8 个并发换发请求竞争同一配对码：BEGIN IMMEDIATE 事务内必须仅有 1 个成功
        async def _attempt(idx: int) -> str:
            challenge = secrets.token_urlsafe(16)
            try:
                exchanged = await service.exchange_pairing_code(
                    PairingExchangeRequest(
                        code=parsed.code,
                        challenge=challenge,
                        device_name=f"Mac-{idx}",
                        platform="macos",
                    ),
                    client_ip=f"100.64.0.{idx + 1}",
                )
            except PairingCodeInvalidError as exc:
                assert exc.http_status == 401
                assert exc.public_code == "PAIRING_CODE_INVALID"
                return "rejected"
            else:
                assert verify_pairing_exchange_signature(
                    server_public_key=exchanged.server_public_key,
                    expected_fingerprint=parsed.fingerprint,
                    challenge=challenge,
                    server_id=exchanged.server_id,
                    device_id=exchanged.device_id,
                    code_sha256_hex=compute_code_hash(parsed.code),
                    challenge_signature=exchanged.challenge_signature,
                )
                assert exchanged.device_token.startswith("ello_dev_")
                # Token 必须自动注册至脱敏器，绝不泄漏明文
                assert exchanged.device_token not in redactor.redact_text(f"leak={exchanged.device_token}")
                return exchanged.device_id

        outcomes = await asyncio.gather(*(_attempt(i) for i in range(8)))
        winners = [item for item in outcomes if item != "rejected"]
        assert len(winners) == 1
        assert outcomes.count("rejected") == 7

        # 数据库内仅存 HMAC-SHA256 哈希，不存明文 Token
        async with db.read_session() as session:
            row = (await session.execute(select(PairedDeviceRow).where(PairedDeviceRow.id == winners[0]))).scalar_one()
            assert not row.token_hash.startswith("ello_dev_")
            assert len(row.token_hash) == 64

        # 过期配对码统一返回 401 PAIRING_CODE_INVALID
        expiring = await service.create_pairing_code(CreatePairingCodeRequest(role="execution_node", ttl_seconds=60))
        expiring_parsed = parse_pairing_uri(expiring.uri)
        current_time[0] += timedelta(seconds=61)
        with pytest.raises(PairingCodeInvalidError) as exc_expired:
            await service.exchange_pairing_code(
                PairingExchangeRequest(
                    code=expiring_parsed.code,
                    challenge=secrets.token_urlsafe(16),
                    device_name="Cloud",
                    platform="linux",
                ),
                client_ip="100.64.1.10",
            )
        assert exc_expired.value.http_status == 401
        assert exc_expired.value.public_code == "PAIRING_CODE_INVALID"

        # 手动作废的配对码也统一返回 401 PAIRING_CODE_INVALID
        to_revoke = await service.create_pairing_code(CreatePairingCodeRequest(role="ui_client", ttl_seconds=300))
        to_revoke_parsed = parse_pairing_uri(to_revoke.uri)
        await service.revoke_pairing_code(to_revoke.pair_id)
        with pytest.raises(PairingCodeInvalidError) as exc_revoked:
            await service.exchange_pairing_code(
                PairingExchangeRequest(
                    code=to_revoke_parsed.code,
                    challenge=secrets.token_urlsafe(16),
                    device_name="Phone",
                    platform="android",
                ),
                client_ip="100.64.1.11",
            )
        assert exc_revoked.value.public_code == "PAIRING_CODE_INVALID"

        # 非法格式配对码与非法 challenge 均统一返回 401 PAIRING_CODE_INVALID
        for bad_code, bad_challenge in (
            ("not-a-valid-code", secrets.token_urlsafe(16)),
            (secrets.token_urlsafe(16), "bad-challenge"),
            ("", ""),
        ):
            with pytest.raises(PairingCodeInvalidError) as exc_bad:
                await service.exchange_pairing_code(
                    PairingExchangeRequest(
                        code=bad_code,
                        challenge=bad_challenge,
                        device_name="Bad",
                        platform="web",
                    ),
                    client_ip="100.64.1.12",
                )
            assert exc_bad.value.public_code == "PAIRING_CODE_INVALID"
    finally:
        await db.close()


async def test_pairing_exchange_rate_limit_ignores_spoofed_xff(tmp_path: Path) -> None:
    """`POST /v1/pairing/exchange` 严格按真实来源 IP 5 次/分钟限流返回 429，伪造 X-Forwarded-For 无法绕过。"""
    now_mono = [100.0]
    limiter = PairingExchangeRateLimiter(max_requests=5, window_sec=60.0, monotonic=lambda: now_mono[0])
    for _ in range(5):
        limiter.check_and_record("100.64.9.9")
    with pytest.raises(RateLimitedError) as exc_429:
        limiter.check_and_record("100.64.9.9")
    assert exc_429.value.http_status == 429
    assert exc_429.value.public_code == "RATE_LIMITED"
    # 其他 IP 不受影响；窗口过期后恢复
    limiter.check_and_record("100.64.9.10")
    now_mono[0] += 61.0
    limiter.check_and_record("100.64.9.9")

    # 通过完整 FastAPI 路由端到端验证伪造 X-Forwarded-For 无法绕过 5 次/分钟限流
    token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_test_config(), api_token=token, configure_logs=False)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        app = create_app(runtime, token)
        transport = httpx.ASGITransport(app=app, client=("100.64.2.5", 43210))
        async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
            for idx in range(5):
                resp = await client.post(
                    "/v1/pairing/exchange",
                    json={
                        "code": secrets.token_urlsafe(16),
                        "challenge": secrets.token_urlsafe(16),
                        "device_name": "Attacker",
                        "platform": "linux",
                    },
                    headers={"X-Forwarded-For": f"100.64.88.{idx}"},
                )
                assert resp.status_code == 401
                assert resp.json()["error"]["code"] == "PAIRING_CODE_INVALID"

            # 第 6 次即便继续伪造新的 X-Forwarded-For，仍因真实对端 IP 命中 429
            blocked = await client.post(
                "/v1/pairing/exchange",
                json={
                    "code": secrets.token_urlsafe(16),
                    "challenge": secrets.token_urlsafe(16),
                    "device_name": "Attacker",
                    "platform": "linux",
                },
                headers={"X-Forwarded-For": "100.64.99.99"},
            )
            assert blocked.status_code == 429
            assert blocked.json()["error"]["code"] == "RATE_LIMITED"
    finally:
        await runtime.close()


async def test_device_revocation_cache_resurrection_race_is_blocked(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """确定性复现「读库未命中 -> 并发 revoke_device -> 旧读返回」竞态，断言已吊销 Token 绝不被缓存复活。"""
    db = Database(tmp_path)
    await db.init()
    try:
        identity_store = ServerIdentityStore(tmp_path / "server_identity.json")
        service = DeviceAuthService(db, identity_store)

        created = await service.create_pairing_code(
            CreatePairingCodeRequest(role="ui_client", label="Race Device", ttl_seconds=300)
        )
        exchanged = await service.exchange_pairing_code(
            PairingExchangeRequest(
                code=parse_pairing_uri(created.uri).code,
                challenge=secrets.token_urlsafe(16),
                device_name="Race Device",
                platform="macos",
            ),
            client_ip="100.64.7.1",
        )
        device_id = exchanged.device_id
        device_token = exchanged.device_token

        # 清空缓存制造读库未命中
        service.clear_cache()

        orig_read_session = db.read_session
        read_completed = asyncio.Event()
        revoke_completed = asyncio.Event()
        intercepted = False

        @asynccontextmanager
        async def _racing_read_session() -> AsyncGenerator[AsyncSession]:
            nonlocal intercepted
            if not intercepted:
                intercepted = True
                async with orig_read_session() as session:
                    yield session
                # 已拿到未吊销的旧 PairedDeviceRow，暂停在 _cache_put() 之前等待并发吊销完成
                read_completed.set()
                await revoke_completed.wait()
                return
            async with orig_read_session() as session:
                yield session

        monkeypatch.setattr(db, "read_session", _racing_read_session)

        auth_task = asyncio.create_task(service.authenticate_device_token(device_token, client_ip="100.64.7.1"))
        await asyncio.wait_for(read_completed.wait(), timeout=3.0)

        # 在旧读尚未回填缓存前并发吊销设备
        await service.revoke_device(device_id)
        revoke_completed.set()

        # 旧读返回不得回填缓存，也不得放行已吊销 Token
        assert await asyncio.wait_for(auth_task, timeout=3.0) is None
        assert await service.authenticate_device_token(device_token, client_ip="100.64.7.1") is None
        assert await service.is_device_active(device_id) is False
    finally:
        await db.close()


async def test_patch_device_blank_name_returns_422_and_service_rejects_400(tmp_path: Path) -> None:
    """`PATCH /v1/devices/{device_id}` 纯空白 `name` 必须返回 422（服务层防御性抛 400），绝不触发 500。"""
    token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_test_config(), api_token=token, configure_logs=False)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        created = await runtime.device_auth_service.create_pairing_code(
            CreatePairingCodeRequest(role="ui_client", label="Original Mac")
        )
        exchanged = await runtime.device_auth_service.exchange_pairing_code(
            PairingExchangeRequest(
                code=parse_pairing_uri(created.uri).code,
                challenge=secrets.token_urlsafe(16),
                device_name="Original Mac",
                platform="macos",
            ),
            client_ip="100.64.8.1",
        )
        device_id = exchanged.device_id

        app = create_app(runtime, token)
        transport = httpx.ASGITransport(app=app, client=("100.64.8.1", 53000))
        async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
            for blank_name in ("   ", "\t\n  "):
                resp = await client.patch(
                    f"/v1/devices/{device_id}",
                    headers={"Authorization": f"Bearer {token}"},
                    json={"name": blank_name},
                )
                assert resp.status_code == 422
                assert resp.json()["error"]["code"] == "VALIDATION_ERROR"

            # 合法名称带首尾空格时应自动归一化并成功返回 200
            ok_resp = await client.patch(
                f"/v1/devices/{device_id}",
                headers={"Authorization": f"Bearer {token}"},
                json={"name": "  Trimmed Mac  "},
            )
            assert ok_resp.status_code == 200
            assert ok_resp.json()["name"] == "Trimmed Mac"

        # 绕过 Schema 校验直接调用服务层时也必须抛出 400 InvalidRequestError，绝不抛裸 ValueError
        bypassed_req = DevicePatchRequest.model_construct(name="   ")
        with pytest.raises(InvalidRequestError) as exc_400:
            await runtime.device_auth_service.rename_device(device_id, bypassed_req)
        assert exc_400.value.http_status == 400
        assert exc_400.value.public_code == "INVALID_REQUEST"
    finally:
        await runtime.close()
