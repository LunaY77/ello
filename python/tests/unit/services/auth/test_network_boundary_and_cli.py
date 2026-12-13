# pyright: strict
"""Tailscale / LAN / Loopback 网络边界防绕过、监听地址校验与 `ello devices` CLI 测试。"""

from __future__ import annotations

import asyncio
import json
import secrets
from pathlib import Path

import httpx
import pytest
from typer.testing import CliRunner

from ello.assembly import Paths, build_runtime
from ello.cli.serve import _validate_listen_host  # pyright: ignore[reportPrivateUsage]
from ello.cli.serve import app as cli_app
from ello.core.settings import ElloConfig
from ello.main import create_app
from ello.middleware import is_allowed_source_ip
from ello.schemas.devices import CreatePairingCodeRequest, PairingExchangeRequest
from ello.services.auth import normalize_pairing_endpoint, parse_pairing_uri


def _make_config(*, allow_public: bool = False, refuse_public: bool = False) -> ElloConfig:
    return ElloConfig.model_validate(
        {
            "api": {
                "host": "127.0.0.1",
                "port": 8765,
                "allow_public": allow_public,
                "refuse_public": refuse_public,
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


@pytest.mark.parametrize(
    "ip",
    [
        "127.0.0.1",
        "127.255.255.1",
        "::1",
        "::ffff:127.0.0.1",
        "10.0.0.1",
        "172.16.5.4",
        "192.168.1.50",
        "169.254.10.20",
        "fe80::1%eth0",
        "fc00::1",
        "fd12:3456::1",
        "100.64.0.1",
        "100.127.255.254",
        "::ffff:100.64.12.8",
        "fd7a:115c:a1e0::1234",
    ],
)
def test_allowed_source_ips_loopback_lan_and_tailscale(ip: str) -> None:
    """自动放行 Loopback、LAN 与 Tailscale（含 IPv4-mapped IPv6 与 IPv6 Zone ID）。"""
    assert is_allowed_source_ip(ip) is True


@pytest.mark.parametrize(
    "ip",
    [
        "8.8.8.8",
        "1.1.1.1",
        "100.128.0.1",  # 紧邻 Tailscale CGNAT 上界之外的公网地址
        "172.32.0.1",
        "::ffff:8.8.8.8",
        "::ffff:203.0.113.5",
        "2001:4860:4860::8888",
        "not-an-ip",
        "",
    ],
)
def test_public_and_invalid_source_ips_blocked_by_default(ip: str) -> None:
    """默认拒绝全部公网地址（含 IPv4-mapped IPv6）与非法 IP；`refuse_public` 优先于 `allow_public`。"""
    assert is_allowed_source_ip(ip) is False
    assert is_allowed_source_ip(ip, allow_public=True, refuse_public=True) is False


def test_validate_listen_host_and_pairing_endpoint_normalization() -> None:
    """校验监听地址策略与 `--pairing-address` 归一化逻辑。"""
    _validate_listen_host("127.0.0.1", False)
    _validate_listen_host("localhost", False)
    _validate_listen_host("100.64.12.8", False)
    _validate_listen_host("fd7a:115c:a1e0::1", False)
    _validate_listen_host("192.168.1.20", False)
    _validate_listen_host("0.0.0.0", False)  # noqa: S104
    _validate_listen_host("203.0.113.10", False, allow_public=True, refuse_public=False)

    with pytest.raises(ValueError, match="公网"):
        _validate_listen_host("203.0.113.10", False)
    with pytest.raises(ValueError, match="公网"):
        _validate_listen_host("203.0.113.10", True, allow_public=True, refuse_public=True)

    assert normalize_pairing_endpoint("100.64.12.8:8765") == "http://100.64.12.8:8765"
    assert normalize_pairing_endpoint("100.64.12.8", fallback_port=9000) == "http://100.64.12.8:9000"
    assert normalize_pairing_endpoint("win-brain.tailnet.ts.net:8765") == "http://win-brain.tailnet.ts.net:8765"
    assert normalize_pairing_endpoint("https://win-brain.tailnet.ts.net/") == "https://win-brain.tailnet.ts.net"
    assert normalize_pairing_endpoint("fd7a:115c:a1e0::1", fallback_port=8765) == "http://[fd7a:115c:a1e0::1]:8765"
    assert normalize_pairing_endpoint(None, fallback_host="0.0.0.0", fallback_port=8765) == "http://127.0.0.1:8765"  # noqa: S104


async def test_network_boundary_middleware_blocks_public_and_ignores_spoofed_headers(tmp_path: Path) -> None:
    """来源边界中间件放行 Tailscale，拒绝公网及伪造 X-Forwarded-For，并严格遵守 `--refuse-public` 硬开关。"""
    token = secrets.token_hex(16)
    runtime = build_runtime(Paths(tmp_path), config=_make_config(), api_token=token, configure_logs=False)
    await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        app = create_app(runtime, token)

        # Tailscale IPv4 与 IPv4-mapped IPv6 放行
        for allowed_ip in ("100.64.12.8", "::ffff:100.64.12.8", "fd7a:115c:a1e0::9"):
            transport = httpx.ASGITransport(app=app, client=(allowed_ip, 51000))
            async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
                resp = await client.get("/v1/health", headers={"Authorization": f"Bearer {token}"})
                assert resp.status_code == 200

        # 公网 IP 即使伪造 X-Forwarded-For / X-Real-IP 也必须返回 403
        for blocked_ip in ("8.8.8.8", "::ffff:8.8.8.8"):
            transport = httpx.ASGITransport(app=app, client=(blocked_ip, 51000))
            async with httpx.AsyncClient(transport=transport, base_url="http://testserver") as client:
                resp = await client.get(
                    "/v1/health",
                    headers={
                        "Authorization": f"Bearer {token}",
                        "X-Forwarded-For": "127.0.0.1, 100.64.12.8",
                        "X-Real-IP": "127.0.0.1",
                    },
                )
                assert resp.status_code == 403
                assert resp.json()["error"]["code"] == "FORBIDDEN"
    finally:
        await runtime.close()

    # allow_public=True 放行公网，但同时开启 refuse_public=True 时必须硬拒绝
    runtime_public = build_runtime(
        Paths(tmp_path / "pub"),
        config=_make_config(allow_public=True, refuse_public=False),
        api_token=token,
        configure_logs=False,
    )
    await runtime_public.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        app_pub = create_app(runtime_public, token)
        transport_pub = httpx.ASGITransport(app=app_pub, client=("8.8.8.8", 52000))
        async with httpx.AsyncClient(transport=transport_pub, base_url="http://testserver") as client:
            resp = await client.get("/v1/health", headers={"Authorization": f"Bearer {token}"})
            assert resp.status_code == 200
    finally:
        await runtime_public.close()

    runtime_refuse = build_runtime(
        Paths(tmp_path / "refuse"),
        config=_make_config(allow_public=True, refuse_public=True),
        api_token=token,
        configure_logs=False,
    )
    await runtime_refuse.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
    try:
        app_refuse = create_app(runtime_refuse, token)
        transport_refuse = httpx.ASGITransport(app=app_refuse, client=("8.8.8.8", 52000))
        async with httpx.AsyncClient(transport=transport_refuse, base_url="http://testserver") as client:
            resp = await client.get("/v1/health", headers={"Authorization": f"Bearer {token}"})
            assert resp.status_code == 403
    finally:
        await runtime_refuse.close()


def test_cli_devices_list_and_revoke(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    """验证 `ello devices list` 与 `ello devices revoke <device_id>` CLI 子命令工作正常。"""
    (tmp_path / "config.toml").write_text(
        """[api]
port = 18999
[models.roles]
primary = "local"
[models.profiles.local]
api_model = "local"
base_url = "http://127.0.0.1:9999/v1"
""",
        encoding="utf-8",
    )
    monkeypatch.setenv("ELLO_HOME", str(tmp_path))

    async def _seed_device() -> str:
        runtime = build_runtime(Paths(tmp_path), api_token=secrets.token_hex(16), configure_logs=False)
        await runtime.start(start_internal_bridge=False, start_workflows=False, start_connectors=False)
        try:
            created = await runtime.device_auth_service.create_pairing_code(
                CreatePairingCodeRequest(role="ui_client", label="Pixel 9")
            )
            exchanged = await runtime.device_auth_service.exchange_pairing_code(
                PairingExchangeRequest(
                    code=parse_pairing_uri(created.uri).code,
                    challenge=secrets.token_urlsafe(16),
                    device_name="Pixel 9",
                    platform="android",
                ),
                client_ip="100.64.5.6",
            )
            return exchanged.device_id
        finally:
            await runtime.close()

    device_id = asyncio.run(_seed_device())

    runner = CliRunner()
    list_res = runner.invoke(cli_app, ["devices", "list", "--json"])
    assert list_res.exit_code == 0, list_res.output
    listed = json.loads(list_res.output)
    assert len(listed["items"]) == 1
    assert listed["items"][0]["id"] == device_id

    revoke_res = runner.invoke(cli_app, ["devices", "revoke", device_id, "--json"])
    assert revoke_res.exit_code == 0, revoke_res.output
    revoked_payload = json.loads(revoke_res.output)
    assert revoked_payload["ok"] is True

    list_after = runner.invoke(cli_app, ["devices", "list", "--json"])
    assert list_after.exit_code == 0
    assert json.loads(list_after.output)["items"] == []
