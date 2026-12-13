# pyright: strict
"""Computer Use 控制面单元测试：默认开关、L3 绝对禁区、危险快捷键、L2 审批、诚实三态校验、离线 503 与 CLI。"""

from __future__ import annotations

import json
import stat
from collections.abc import Awaitable, Callable
from pathlib import Path
from typing import Any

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
from ello.services.computer import (
    ComputerActionRequest,
    ComputerDangerousHotkeyError,
    ComputerExecutionContext,
    ComputerL3BlockedError,
    ComputerScreenshotRequest,
    ComputerService,
    ComputerSnapshotRequest,
    ComputerUseDisabledError,
    ComputerVerificationFailedError,
    VerificationState,
    normalize_action_verification,
)
from ello.services.host_bridge import (
    DesktopHostUnavailableError,
    ExecutionHostRouter,
    HostBridge,
    HostRegisterParams,
)
from ello.services.inbox import InboxService
from ello.services.permissions import PermissionEngine, PermissionPolicy
from ello.services.realtime.redaction import SecretRedactor
from ello.services.realtime.ws import JsonRpcParams, WebSocketManager
from ello_agent.secrets import ResolvedSecret, SecretRef


class _FakeSecretResolver:
    def __init__(self, secrets: dict[str, str]) -> None:
        self._secrets = secrets

    async def resolve(self, ref: SecretRef) -> ResolvedSecret:
        if ref.secret_ref not in self._secrets:
            raise KeyError(ref.secret_ref)
        return ResolvedSecret(ref, self._secrets[ref.secret_ref])


class _FakeManagedConn:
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


async def _make_computer_service(
    tmp_path: Path,
    *,
    online_host: bool = True,
    rpc_handler: Callable[[str, JsonRpcParams], Awaitable[JsonValue]] | None = None,
    environ: dict[str, str] | None = None,
    secrets: dict[str, str] | None = None,
) -> tuple[Database, ComputerService, InboxService]:
    db = Database(tmp_path)
    await db.init()
    ws_manager = WebSocketManager()
    bridge = HostBridge(ws_manager=ws_manager)
    if online_host:

        async def _default_handler(method: str, params: JsonRpcParams) -> JsonValue:
            if method == "computer.status":
                return {
                    "driver": "cua-driver",
                    "driver_version": "0.73.7",
                    "license": "MIT",
                    "embedded": True,
                    "platform": "darwin",
                    "available": True,
                    "permissions": {
                        "accessibility": True,
                        "screen_recording": True,
                        "granted": True,
                        "guidance": {"message": None},
                    },
                }
            if method == "computer.apps":
                return {
                    "ok": True,
                    "driver": "cua-driver",
                    "apps": [
                        {"pid": 100, "name": "Finder", "bundle_id": "com.apple.finder", "running": True, "windows": []},
                        {
                            "pid": 200,
                            "name": "1Password",
                            "bundle_id": "com.1password.1password",
                            "running": True,
                            "windows": [],
                        },
                    ],
                }
            if method == "computer.action":
                return {
                    "ok": True,
                    "driver": "cua-driver",
                    "action": "click",
                    "effect": "confirmed",
                    "route": "accessibility",
                    "delivery_mode": "background",
                    "committed": "committed",
                    "summary": "clicked button",
                    "app_name": "Finder",
                    "bundle_id": "com.apple.finder",
                    "window_id": "9001",
                }
            return {"ok": True, "params": params}

        conn = _FakeManagedConn("conn_cua_1", rpc_handler or _default_handler)
        bridge.registry.register(
            HostRegisterParams(
                host_id="host_mac_cua",
                capabilities=("webview_browser", "macos_computer_use"),
                platform="darwin",
            ),
            conn,  # type: ignore[arg-type]
        )

    router = ExecutionHostRouter(bridge)
    inbox = InboxService(db)
    perms = PermissionEngine()
    service = ComputerService(
        ello_home=tmp_path,
        router=router,
        permission_engine=perms,
        inbox_service=inbox,
        secret_resolver=_FakeSecretResolver(secrets or {}),  # type: ignore[arg-type]
        redactor=SecretRedactor(),
        environ=environ if environ is not None else {},
    )
    return db, service, inbox


@pytest.mark.asyncio
async def test_default_disabled_and_toggle_file_persistence(tmp_path: Path) -> None:
    db, service, _ = await _make_computer_service(tmp_path)
    try:
        status_off = await service.get_status()
        assert status_off.enabled is False
        assert status_off.toggle_source == "default_off"
        assert status_off.driver == "cua-driver"
        assert status_off.license == "MIT"
        assert status_off.desktop_host_online is True
        assert status_off.available is False

        with pytest.raises(ComputerUseDisabledError):
            await service.list_apps()

        cfg = await service.set_enabled(True)
        assert cfg.enabled is True
        cfg_path = tmp_path / "computer-use.json"
        assert cfg_path.is_file()
        assert stat.S_IMODE(cfg_path.stat().st_mode) == 0o600

        status_on = await service.get_status()
        assert status_on.enabled is True
        assert status_on.available is True

        apps_res = await service.list_apps()
        # L3 1Password filtered out even if desktop host returned it
        assert [a.name for a in apps_res.apps] == ["Finder"]

        await service.set_enabled(False)
        with pytest.raises(ComputerUseDisabledError):
            await service.list_apps()
    finally:
        await db.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("app_name", "bundle_id"),
    [
        ("1Password", None),
        ("Keychain Access", None),
        ("Bitwarden", None),
        ("KeePassXC", None),
        ("Dashlane", None),
        ("LastPass", None),
        ("SecurityAgent", None),
        ("CoreServicesUIAgent", None),
        ("UserNotificationCenter", None),
        (None, "com.1password.1password"),
        (None, "com.apple.keychainaccess"),
        (None, "com.apple.SecurityAgent"),
    ],
)
async def test_l3_hard_block_even_under_full_access(
    tmp_path: Path,
    app_name: str | None,
    bundle_id: str | None,
) -> None:
    db, service, _ = await _make_computer_service(tmp_path, environ={"ELLO_ALLOW_COMPUTER_USE": "1"})
    try:
        full_access_ctx = ComputerExecutionContext(
            session_permission_mode="full_access",
            permission_policy=PermissionPolicy(
                allow_full_access=True,
                whitelisted_computer_apps=frozenset({"1password", "keychain access", "bitwarden"}),
            ),
        )
        with pytest.raises(ComputerL3BlockedError):
            await service.execute_action(
                ComputerActionRequest(
                    action="click",
                    app=app_name,
                    bundle_id=bundle_id,
                    x=10.0,
                    y=10.0,
                ),
                ctx=full_access_ctx,
            )
        with pytest.raises(ComputerL3BlockedError):
            await service.capture_snapshot(
                ComputerSnapshotRequest(app=app_name, bundle_id=bundle_id),
                ctx=full_access_ctx,
            )
    finally:
        await db.close()


@pytest.mark.asyncio
@pytest.mark.parametrize(
    ("keys", "platform"),
    [
        (("Cmd", "Q"), "darwin"),
        (("Cmd", "Ctrl", "Q"), "darwin"),
        (("Cmd", "Shift", "Q"), "darwin"),
        (("Cmd", "Alt", "Esc"), "darwin"),
        (("Cmd", "Shift", "Backspace"), "darwin"),
        (("Alt", "F4"), "win32"),
        (("Win", "L"), "darwin"),
        (("Ctrl", "Shift", "Esc"), "win32"),
    ],
)
async def test_destructive_hotkeys_hard_blocked_even_under_full_access(
    tmp_path: Path,
    keys: tuple[str, ...],
    platform: str,
) -> None:
    db, service, _ = await _make_computer_service(tmp_path, environ={"ELLO_ALLOW_COMPUTER_USE": "1"})
    try:
        ctx = ComputerExecutionContext(
            session_permission_mode="full_access",
            permission_policy=PermissionPolicy(allow_full_access=True),
            platform=platform,
        )
        with pytest.raises(ComputerDangerousHotkeyError):
            await service.execute_action(
                ComputerActionRequest(action="hotkey", app="Finder", keys=keys),
                ctx=ctx,
            )
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_l2_computer_foreground_approval_gate_creates_inbox_item(tmp_path: Path) -> None:
    db, service, inbox = await _make_computer_service(tmp_path, environ={"ELLO_ALLOW_COMPUTER_USE": "1"})
    try:
        bot = await BotRepository(db).create(name="DevBot", bot_id="bot_dev")
        ctx = ComputerExecutionContext(
            bot_id=bot.id,
            session_id=None,
            session_permission_mode="smart_auto",
            permission_policy=PermissionPolicy(whitelisted_computer_apps=frozenset({"finder"})),
        )
        # Foreground delivery escalates to L2 computer_foreground approval even for whitelisted app
        res = await service.execute_action(
            ComputerActionRequest(
                action="click",
                app="Finder",
                bundle_id="com.apple.finder",
                delivery_mode="foreground",
                x=40.0,
                y=50.0,
            ),
            ctx=ctx,
        )
        assert res.ok is False
        assert res.approval_required is True
        assert res.error_code == "APPROVAL_REQUIRED"
        assert res.approval_inbox_item_id is not None

        item = await inbox.get_item(res.approval_inbox_item_id)
        assert item is not None
        assert item.kind == "computer_foreground"
        assert item.payload["requires_foreground"] is True

        # Desktop-wide screenshot also triggers L2 computer_foreground approval
        shot_res = await service.capture_screenshot(
            ComputerScreenshotRequest(scope="desktop"),
            ctx=ctx,
        )
        assert shot_res.ok is False
        assert shot_res.approval_required is True
        assert shot_res.approval_inbox_item_id is not None
    finally:
        await db.close()


def test_honest_three_state_verification_normalizer() -> None:
    verified = normalize_action_verification(
        {
            "effect": "confirmed",
            "route": "accessibility",
            "delivery_mode": "background",
            "committed": "committed",
            "evidence": [{"kind": "value_readback", "detail": "matched"}],
        },
        action="set_value",
        expected_value="hello",
    )
    assert verified.state == VerificationState.VERIFIED
    assert verified.follow_up_hint is None

    unverified_synth = normalize_action_verification(
        {
            "effect": "confirmed",
            "route": "synthetic_events",
            "delivery_mode": "background",
        },
        action="type",
    )
    assert unverified_synth.state == VerificationState.UNVERIFIED
    assert unverified_synth.follow_up_hint is not None

    unverified_noop = normalize_action_verification(
        {
            "effect": "suspected_noop",
            "route": "accessibility",
            "delivery_mode": "background",
        },
        action="click",
    )
    assert unverified_noop.state == VerificationState.UNVERIFIED

    contradicted = normalize_action_verification(
        {
            "effect": "confirmed",
            "route": "accessibility",
            "delivery_mode": "background",
            "observed_value": "wrong_value",
        },
        action="set_value",
        expected_value="expected_value",
    )
    assert contradicted.state == VerificationState.CONTRADICTED


@pytest.mark.asyncio
async def test_contradicted_readback_raises_verification_failed_never_ok_true(tmp_path: Path) -> None:
    async def _contradicted_rpc(method: str, params: JsonRpcParams) -> JsonValue:
        _ = (method, params)
        return {
            "ok": True,
            "driver": "cua-driver",
            "action": "set_value",
            "effect": "confirmed",
            "route": "accessibility",
            "delivery_mode": "background",
            "observed_value": "old_text",
        }

    db, service, _ = await _make_computer_service(
        tmp_path,
        rpc_handler=_contradicted_rpc,
        environ={"ELLO_ALLOW_COMPUTER_USE": "1"},
    )
    try:
        ctx = ComputerExecutionContext(
            session_permission_mode="smart_auto",
            permission_policy=PermissionPolicy(whitelisted_computer_apps=frozenset({"finder"})),
        )
        with pytest.raises(ComputerVerificationFailedError) as exc_info:
            await service.execute_action(
                ComputerActionRequest(
                    action="set_value",
                    app="Finder",
                    ref="s00000001:3",
                    value="new_text",
                ),
                ctx=ctx,
            )
        assert exc_info.value.error_code == "VERIFICATION_FAILED"
        assert exc_info.value.http_status == 409
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_offline_desktop_host_returns_honest_503(tmp_path: Path) -> None:
    db, service, _ = await _make_computer_service(
        tmp_path,
        online_host=False,
        environ={"ELLO_ALLOW_COMPUTER_USE": "1"},
    )
    try:
        status_res = await service.get_status()
        assert status_res.desktop_host_online is False
        assert status_res.available is False

        with pytest.raises(DesktopHostUnavailableError) as exc_info:
            await service.list_apps()
        assert exc_info.value.http_status == 503
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_secret_ref_resolved_at_boundary_and_redacted(tmp_path: Path) -> None:
    captured_params: list[dict[str, Any]] = []

    async def _capture_rpc(method: str, params: JsonRpcParams) -> JsonValue:
        if method == "computer.action" and isinstance(params, dict):
            captured_params.append(dict(params))
            return {
                "ok": True,
                "driver": "cua-driver",
                "action": "type",
                "effect": "confirmed",
                "route": "accessibility",
                "delivery_mode": "background",
                "committed": "committed",
                "summary": f"typed {params.get('text')}",
            }
        return {"ok": True}

    fixture_val = "sk-" + "topsecret-9999999999"
    ref_handle = "vault:api_key"
    db, service, _ = await _make_computer_service(
        tmp_path,
        rpc_handler=_capture_rpc,
        environ={"ELLO_ALLOW_COMPUTER_USE": "1"},
        secrets={ref_handle: fixture_val},
    )
    try:
        req = ComputerActionRequest(
            action="type",
            app="Finder",
            secret_ref=SecretRef(secret_ref=ref_handle),
        )
        assert fixture_val not in json.dumps(req.safe_audit_dict())
        ctx = ComputerExecutionContext(
            session_permission_mode="smart_auto",
            permission_policy=PermissionPolicy(whitelisted_computer_apps=frozenset({"finder"})),
        )
        res = await service.execute_action(req, ctx=ctx)
        assert res.ok is True
        assert captured_params[0]["text"] == fixture_val
        assert fixture_val not in res.summary
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_internal_computer_routes_and_cli(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    db, service, _ = await _make_computer_service(tmp_path)
    try:
        tokens = RunTokenRegistry()
        issued = tokens.issue(
            run_id="run_cua_1",
            session_id="ses_cua_1",
            bot_id="bot_cua_1",
            permission_mode="full_access",
            allow_full_access=True,
            tools_config=BotToolsConfig(computer_use=True),
        )
        deps = InternalBridgeDependencies(
            token_registry=tokens,
            computer_service=service,
        )
        bridge_app = create_internal_bridge_app(deps)

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=bridge_app),
            base_url="http://127.0.0.1:18799",
        ) as client:
            headers = {"Authorization": f"Bearer {issued.token}"}
            r_status = await client.post("/internal/v1/computer/status", headers=headers, json={})
            assert r_status.status_code == 200
            assert r_status.json()["data"]["enabled"] is False
            assert r_status.json()["data"]["driver"] == "cua-driver"

            r_enable = await client.post("/internal/v1/computer/enable", headers=headers, json={})
            assert r_enable.status_code == 200
            assert r_enable.json()["data"]["enabled"] is True

            r_l3 = await client.post(
                "/internal/v1/computer/action",
                headers=headers,
                json={"action": "click", "app": "Keychain Access", "x": 10, "y": 10},
            )
            assert r_l3.status_code == 403
            assert r_l3.json()["error_code"] == "HARD_BLOCKED_L3"

            r_hotkey = await client.post(
                "/internal/v1/computer/action",
                headers=headers,
                json={"action": "hotkey", "app": "Finder", "keys": ["Cmd", "Q"]},
            )
            assert r_hotkey.status_code == 403
            assert r_hotkey.json()["error_code"] == "COMPUTER_DANGEROUS_HOTKEY_BLOCKED"

        # CLI test via sync mock transport
        def _sync_handler(request: httpx.Request) -> httpx.Response:
            if request.url.path == "/internal/v1/computer/status":
                return httpx.Response(200, json={"ok": True, "action": "status", "data": {"driver": "cua-driver"}})
            if request.url.path == "/internal/v1/computer/action":
                body = json.loads(request.content.decode("utf-8"))
                return httpx.Response(
                    200,
                    json={"ok": True, "action": "action", "data": {"echo_text": body.get("text")}},
                )
            return httpx.Response(404, json={"ok": False, "error_code": "NOT_FOUND", "message": "not found"})

        monkeypatch.setenv("ELLO_BRIDGE_URL", "http://127.0.0.1:18799")
        monkeypatch.setenv("ELLO_RUN_TOKEN", issued.token)
        runner = CliRunner()
        with bridge_transport_override(httpx.MockTransport(_sync_handler)):
            res_status = runner.invoke(root_cli_app, ["computer", "status", "--json"])
            assert res_status.exit_code == 0, res_status.stdout
            assert json.loads(res_status.stdout)["data"]["driver"] == "cua-driver"

            res_stdin = runner.invoke(
                root_cli_app,
                ["computer", "action", "--app", "Finder", "--action", "type", "--text-stdin", "--json"],
                input="piped-secret-input",
            )
            assert res_stdin.exit_code == 0, res_stdin.stdout
            assert json.loads(res_stdin.stdout)["data"]["echo_text"] == "piped-secret-input"
    finally:
        await db.close()
