# pyright: strict
"""`ello node` CLI（join/start/status）、Ed25519 防冒充验签、4401 吊销即停、孤儿清场与 `--on <host>` 测试。"""

from __future__ import annotations

import asyncio
import json
import os
import stat
import subprocess
import sys
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

import httpx
import psutil
import pytest
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat
from fastapi import APIRouter, FastAPI
from typer.testing import CliRunner

from ello.api.errors import register_exception_handlers
from ello.api.internal import (
    InternalBridgeDependencies,
    RunTokenRegistry,
    create_internal_bridge_app,
)
from ello.api.v1.pairing import router as pairing_router
from ello.cli import app, bridge_transport_override
from ello.cli.node_cli import node_http_transport_override
from ello.core.database import Database
from ello.core.lifespan import LifespanCoordinator
from ello.schemas.devices import CreatePairingCodeRequest
from ello.services.auth import (
    DeviceAuthService,
    ServerIdentityStore,
    b64url_encode_nopad,
    compute_public_key_fingerprint,
    format_pairing_uri,
)
from ello.services.browser.models import BrowserTabView
from ello.services.host_bridge import (
    BridgeCloseError,
    NodeAgent,
    NodeConfig,
    NodeExecutor,
    join_node,
    load_node_config,
)
from ello.services.realtime import WS_CLOSE_UNAUTHORIZED
from tests.runtime_helpers import mount_test_runtime

runner = CliRunner()


class _ScriptedCloseTransport:
    """按预设序列模拟连接后被服务端关闭的传输替身（验证退避重连与 4401 即停）。"""

    def __init__(self, codes: list[int]) -> None:
        self._codes = list(codes)
        self._idx = 0

    def next_transport(self, _cfg: NodeConfig) -> Any:
        code = self._codes[min(self._idx, len(self._codes) - 1)]
        self._idx += 1

        class _SingleTransport:
            transport_kind = "direct"
            is_connected = False

            async def connect(self) -> None:
                if code == WS_CLOSE_UNAUTHORIZED:
                    raise BridgeCloseError(WS_CLOSE_UNAUTHORIZED, "Device revoked")
                self.is_connected = True

            async def send_text(self, _data: str) -> None:
                return None

            async def receive_text(self) -> str:
                self.is_connected = False
                raise BridgeCloseError(code, f"closed_{code}")

            async def close(self, code: int = 1000, reason: str = "") -> None:
                self.is_connected = False

        return _SingleTransport()


def _make_pairing_sync_transport(
    loop_runner: asyncio.Runner,
    db: Database,
    device_svc: DeviceAuthService,
) -> httpx.MockTransport:
    """将真实 `DeviceAuthService` 包装为同步 `httpx.MockTransport`（与建库共用同一事件循环）。"""
    api_app = FastAPI()
    register_exception_handlers(api_app)
    v1 = APIRouter(prefix="/v1")
    v1.include_router(pairing_router)
    api_app.include_router(v1)
    rt = mount_test_runtime(
        api_app,
        database=db,
        lifespan=LifespanCoordinator(shutdown_grace_sec=5.0),
        token=b"admin-tok",
    )
    rt.modules.device_auth_service = device_svc  # type: ignore[attr-defined]

    def _handler(request: httpx.Request) -> httpx.Response:
        async def _call() -> httpx.Response:
            async with httpx.AsyncClient(transport=httpx.ASGITransport(app=api_app), base_url="http://test") as client:
                resp = await client.request(
                    request.method,
                    str(request.url.path),
                    content=request.content,
                    headers=dict(request.headers),
                )
                return httpx.Response(
                    status_code=resp.status_code,
                    headers=list(resp.headers.multi_items()),
                    content=resp.content,
                )

        return loop_runner.run(_call())

    return httpx.MockTransport(_handler)


def test_node_join_ed25519_verification_status_and_no_sqlite(tmp_path: Path) -> None:
    """验证 `ello node join` 完整 Ed25519 验签落盘、`ello node status` 脱敏输出且零 SQLite 创建。"""
    brain_home = tmp_path / "brain"
    node_home = tmp_path / "node"
    brain_home.mkdir()
    node_home.mkdir()

    async def _create_pair() -> tuple[Database, DeviceAuthService, str, str]:
        db = Database(brain_home)
        await db.init()
        store = ServerIdentityStore(brain_home / "server_identity.json")
        svc = DeviceAuthService(db, store, endpoint_provider=lambda: "http://100.64.10.2:8765")
        pair = await svc.create_pairing_code(CreatePairingCodeRequest(role="execution_node", label="Cloud Node"))
        identity = svc.ensure_identity()
        return db, svc, pair.uri, identity.server_fingerprint

    config_path = node_home / "node.json"
    with asyncio.Runner() as loop_runner:
        db, svc, pair_uri, server_fp = loop_runner.run(_create_pair())
        try:
            transport = _make_pairing_sync_transport(loop_runner, db, svc)
            with node_http_transport_override(transport):
                res = runner.invoke(
                    app,
                    [
                        "node",
                        "join",
                        pair_uri,
                        "--name",
                        "Tencent BJ",
                        "--host-id",
                        "tencent-bj",
                        "--capability",
                        "linux_shell,docker_ops",
                        "--config",
                        str(config_path),
                        "--json",
                    ],
                )
            assert res.exit_code == 0, res.output
            body = json.loads(res.output)
            assert body["ok"] is True
            assert body["node"]["host_id"] == "tencent-bj"
            assert body["node"]["server_fingerprint"] == server_fp
            assert body["node"]["capabilities"] == ["linux_shell", "docker_ops"]
            assert "[REDACTED]" in body["node"]["device_token_preview"]

            # 确认落盘配置正确、不含 SQLite 文件，POSIX 下权限为 0600
            assert config_path.is_file()
            assert not (node_home / "ello.db").exists()
            if os.name == "posix":
                assert stat.S_IMODE(config_path.stat().st_mode) == 0o600

            loaded = load_node_config(config_path)
            assert loaded.device_token.startswith("ello_dev_")
            # CLI JSON 输出中绝对不能泄露完整明文 device_token
            assert loaded.device_token not in res.output

            # `ello node status` 必须脱敏展示，严禁回显明文 Token
            status_res = runner.invoke(app, ["node", "status", "--config", str(config_path), "--json"])
            assert status_res.exit_code == 0, status_res.output
            status_json = json.loads(status_res.output)
            assert status_json["configured"] is True
            assert status_json["host_id"] == "tencent-bj"
            assert loaded.device_token not in status_res.output
        finally:
            loop_runner.run(db.close())


def test_node_join_rejects_ui_role_expired_and_tampered_ed25519_signature(tmp_path: Path) -> None:
    """验证 `r=u` 角色拒绝、过期拒绝与 Ed25519 签名/公钥篡改拒绝，且失败后绝不写入 `node.json`。"""
    priv = Ed25519PrivateKey.generate()
    pub_bytes = priv.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)
    pub_b64 = b64url_encode_nopad(pub_bytes)
    fp = compute_public_key_fingerprint(pub_bytes)
    code = b64url_encode_nopad(os.urandom(16))
    future_exp = int((datetime.now(UTC) + timedelta(minutes=5)).timestamp())
    past_exp = int((datetime.now(UTC) - timedelta(minutes=5)).timestamp())

    config_path = tmp_path / "node.json"

    # 1. r=u（UI 客户端配对码）被直接拒绝，零网络请求，不落盘
    ui_uri = format_pairing_uri(
        endpoint="http://127.0.0.1:8765",
        code=code,
        fingerprint=fp,
        role="ui_client",
        expires_unix=future_exp,
    )
    with pytest.raises(ValueError, match="ui_client"):
        join_node(ui_uri, config_path=config_path)
    assert not config_path.exists()

    # 2. 已过期 URI 被本地拒绝，不落盘
    expired_uri = format_pairing_uri(
        endpoint="http://127.0.0.1:8765",
        code=code,
        fingerprint=fp,
        role="execution_node",
        expires_unix=past_exp,
    )
    with pytest.raises(ValueError, match="expired"):
        join_node(expired_uri, config_path=config_path)
    assert not config_path.exists()

    # 3. 攻击者照抄 fp 但伪造 challenge_signature -> 验签失败，绝不落盘
    valid_uri = format_pairing_uri(
        endpoint="http://127.0.0.1:8765",
        code=code,
        fingerprint=fp,
        role="execution_node",
        expires_unix=future_exp,
    )
    forged_sig = b64url_encode_nopad(b"\x00" * 64)
    spoof_transport = httpx.MockTransport(
        lambda _req: httpx.Response(
            200,
            json={
                "device_id": "dev_01JSPOOF000000000000000001",
                "device_token": "ello_dev_01JSPOOF000000000000000001.secretsecretsecretsecretsecretsecretsecret0",
                "role": "execution_node",
                "scopes": ["host:bridge"],
                "server_id": "srv_fake",
                "server_name": "Evil Brain",
                "server_public_key": pub_b64,
                "server_fingerprint": fp,
                "challenge_signature": forged_sig,
            },
        )
    )
    with pytest.raises(ValueError, match="Ed25519"):
        join_node(valid_uri, config_path=config_path, http_transport=spoof_transport)
    assert not config_path.exists()

    # 4. 攻击者替换公钥（与 fp 不匹配）-> 验签失败，绝不落盘
    evil_priv = Ed25519PrivateKey.generate()
    evil_pub_b64 = b64url_encode_nopad(evil_priv.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw))
    wrong_key_transport = httpx.MockTransport(
        lambda _req: httpx.Response(
            200,
            json={
                "device_id": "dev_01JSPOOF000000000000000002",
                "device_token": "ello_dev_01JSPOOF000000000000000002.secretsecretsecretsecretsecretsecretsecret0",
                "role": "execution_node",
                "scopes": ["host:bridge"],
                "server_id": "srv_fake",
                "server_name": "Evil Brain",
                "server_public_key": evil_pub_b64,
                "server_fingerprint": fp,
                "challenge_signature": forged_sig,
            },
        )
    )
    with pytest.raises(ValueError, match="Ed25519"):
        join_node(valid_uri, config_path=config_path, http_transport=wrong_key_transport)
    assert not config_path.exists()


async def test_node_agent_exponential_backoff_and_4401_stops_reconnect() -> None:
    """验证节点断连按 `1s -> 2s -> 4s -> 8s -> 15s` 退避重连，收到 `4401` 吊销立即停止。"""
    cfg = NodeConfig(
        endpoint="http://127.0.0.1:8765",
        device_id="dev_01JBACKOFF0000000000000001",
        device_token="ello_dev_01JBACKOFF0000000000000001.secretsecretsecretsecretsecretsecretsecret0",  # noqa: S106
        host_id="node-backoff",
        display_name="Node Backoff",
        server_id="srv_01JTEST",
        server_public_key="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
        server_fingerprint="AAAAAAAAAAA",
        capabilities=("linux_shell",),
    )

    async def _instant_sleep(_seconds: float) -> None:
        return None

    # 先模拟 5 次网络断连（1006），第 6 次收到 4401 吊销 -> 必须立即停止且不再有第 7 次尝试
    scripted = _ScriptedCloseTransport([1006, 1006, 1006, 1006, 1006, WS_CLOSE_UNAUTHORIZED, 1006])
    agent = NodeAgent(
        cfg,
        transport_factory=scripted.next_transport,
        sleep_fn=_instant_sleep,
    )
    exit_code = await agent.run(max_attempts=10)
    assert exit_code == 44
    assert agent.is_revoked is True
    assert agent.connect_attempts == 6
    assert agent.reconnect_delays == (1.0, 2.0, 4.0, 8.0, 15.0)


def test_node_executor_cleanup_orphans_terminates_stale_subprocess(tmp_path: Path) -> None:
    """验证节点启动时清理 `node-jobs.json` 账本中残留的真实孤儿进程。"""
    ledger_path = tmp_path / "node-jobs.json"
    proc = subprocess.Popen(  # 单测显式使用 sys.executable 启动短命休眠孤儿验证清场逻辑
        [sys.executable, "-c", "import time; time.sleep(60)"],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    try:
        ps_proc = psutil.Process(proc.pid)
        ledger_path.write_text(
            json.dumps(
                {
                    "version": 1,
                    "jobs": {
                        "orphan_call_1": {
                            "pid": proc.pid,
                            "pgid": None,
                            "create_time": ps_proc.create_time(),
                            "started_at": "2026-12-15T00:00:00Z",
                        }
                    },
                }
            ),
            encoding="utf-8",
        )
        executor = NodeExecutor(enabled_capabilities=("linux_shell",), ledger_path=ledger_path)
        cleaned = executor.cleanup_orphans()
        assert cleaned == 1
        proc.wait(timeout=5.0)
        assert proc.returncode is not None
        remaining = json.loads(ledger_path.read_text(encoding="utf-8"))
        assert remaining["jobs"] == {}
    finally:
        if proc.poll() is None:
            proc.kill()
            proc.wait(timeout=5.0)


def test_agent_cli_browser_on_host_forwards_preferred_host_id() -> None:
    """验证 `ello browser open --on <host>` 透传 `preferred_host_id` 到 Internal Agent Bridge。"""
    captured_host_ids: list[str | None] = []

    class _CaptureBrowserPort:
        async def list_tabs(self, *, session_id: str | None = None, project_id: str | None = None) -> list[Any]:
            return []

        async def create_tab(self, **kwargs: Any) -> BrowserTabView:
            captured_host_ids.append(kwargs.get("preferred_host_id"))
            return BrowserTabView(
                browser_tab_id="btab_onhost1",
                session_id="ses_1",
                profile_id=str(kwargs["profile_id"]),
                url=str(kwargs.get("url", "about:blank")),
                title="",
                host_kind="desktop",
                opened_by="bot:bot_1",
                last_active_at="2026-12-15T00:00:00Z",
                created_at="2026-12-15T00:00:00Z",
            )

        async def capture_snapshot(self, *args: Any, **kwargs: Any) -> Any:
            raise NotImplementedError

        async def execute_action(self, *args: Any, **kwargs: Any) -> Any:
            raise NotImplementedError

        async def execute_batch(self, *args: Any, **kwargs: Any) -> Any:
            raise NotImplementedError

        async def close_tab(self, *args: Any, **kwargs: Any) -> None:
            raise NotImplementedError

        async def resume_handoff(self, *args: Any, **kwargs: Any) -> Any:
            raise NotImplementedError

    tokens = RunTokenRegistry()
    raw_token = tokens.issue(
        run_id="run_1",
        session_id="ses_1",
        bot_id="bot_1",
        project_id=None,
        permission_mode="smart_auto",
        harness="native",
    )
    bridge_app = create_internal_bridge_app(
        InternalBridgeDependencies(
            token_registry=tokens,
            browser_port=_CaptureBrowserPort(),  # type: ignore[arg-type]
        )
    )

    def _sync_bridge(request: httpx.Request) -> httpx.Response:
        async def _call() -> httpx.Response:
            async with httpx.AsyncClient(
                transport=httpx.ASGITransport(app=bridge_app), base_url="http://127.0.0.1:8888"
            ) as client:
                resp = await client.request(
                    request.method,
                    str(request.url.path),
                    content=request.content,
                    headers=dict(request.headers),
                )
                return httpx.Response(
                    status_code=resp.status_code,
                    headers=list(resp.headers.multi_items()),
                    content=resp.content,
                )

        return asyncio.run(_call())

    with bridge_transport_override(httpx.MockTransport(_sync_bridge)):
        res = runner.invoke(
            app,
            [
                "browser",
                "open",
                "--profile-id",
                "bprof_1",
                "--url",
                "https://example.test",
                "--on",
                "macbook-pro-1",
                "--json",
            ],
            env={
                "ELLO_BRIDGE_URL": "http://127.0.0.1:8888",
                "ELLO_RUN_TOKEN": raw_token.token,
            },
        )
    assert res.exit_code == 0, res.output
    assert captured_host_ids == ["macbook-pro-1"]
