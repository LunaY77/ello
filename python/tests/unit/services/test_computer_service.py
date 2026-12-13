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
from ello.assembly import Paths, build_runtime
from ello.cli.agent_cli import bridge_transport_override
from ello.cli.serve import app as root_cli_app
from ello.core.database import Database
from ello.core.settings import ElloConfig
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
    normalize_app_name_for_policy,
    normalize_key_combo,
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
        ("/Applications/1Password.app", None),
        (r"C:\Program Files\KeePassXC\KeePassXC.exe", None),
        ("OnePassword", None),
        ("Passwords", None),
        ("System Settings", None),
        ("Enpass", None),
        ("RoboForm", None),
        ("AuthorizationHost", None),
        ("LocalAuthentication", None),
        ("钥匙串访问", None),
        ("密码", None),
        ("系统设置", None),
        ("系统偏好设置", None),
        (None, "com.1password"),
        (None, "com.1password.1password"),
        (None, "com.bitwarden"),
        (None, "org.keepassxc"),
        (None, "com.dashlane"),
        (None, "com.lastpass"),
        (None, "com.apple.keychainaccess"),
        (None, "com.apple.Passwords"),
        (None, "com.apple.systempreferences"),
        (None, "com.apple.SystemSettings"),
        (None, "com.apple.SecurityAgent"),
        (None, "com.apple.LocalAuthentication"),
        (None, "com.apple.LocalAuthentication.UIAgent"),
        (None, "com.apple.authorizationhost"),
        (None, "in.sinew.Enpass-Desktop"),
        (None, "com.roboform.mac"),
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

            # P0: Agents MUST NOT be able to self-enable or self-disable Computer Use via Internal Bridge
            r_enable = await client.post("/internal/v1/computer/enable", headers=headers, json={})
            assert r_enable.status_code in (404, 422)
            r_disable = await client.post("/internal/v1/computer/disable", headers=headers, json={})
            assert r_disable.status_code in (404, 422)

            # Owner explicitly enables Computer Use on the local machine
            await service.set_enabled(True)

            # P0: Bot with tools_config.computer_use=False is strictly rejected with 403
            disabled_bot_token = tokens.issue(
                run_id="run_cua_disabled_bot",
                session_id="ses_cua_disabled_bot",
                bot_id="bot_cua_disabled",
                permission_mode="full_access",
                allow_full_access=True,
                tools_config=BotToolsConfig(computer_use=False),
            )
            disabled_headers = {"Authorization": f"Bearer {disabled_bot_token.token}"}
            for endpoint in ("status", "apps", "snapshot", "action", "screenshot"):
                r_denied = await client.post(
                    f"/internal/v1/computer/{endpoint}",
                    headers=disabled_headers,
                    json={},
                )
                assert r_denied.status_code == 403
                assert r_denied.json()["error_code"] == "TOOL_DISABLED_BY_BOT_CONFIG"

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

            # P0: Caller-supplied platform spoofing is strictly rejected by schema (422)
            r_spoof_platform = await client.post(
                "/internal/v1/computer/action",
                headers=headers,
                json={
                    "action": "press",
                    "app": "Finder",
                    "key": "q",
                    "modifiers": ["LeftMeta"],
                    "platform": "linux",
                },
            )
            assert r_spoof_platform.status_code == 422

            # P0: Dual-field press + key/modifiers bypass is strictly hard-blocked (403)
            r_press_bypass = await client.post(
                "/internal/v1/computer/action",
                headers=headers,
                json={
                    "action": "press",
                    "app": "Finder",
                    "key": "q",
                    "modifiers": ["LeftMeta"],
                },
            )
            assert r_press_bypass.status_code == 403
            assert r_press_bypass.json()["error_code"] == "COMPUTER_DANGEROUS_HOTKEY_BLOCKED"

        # CLI test via sync mock transport
        def _sync_handler(request: httpx.Request) -> httpx.Response:
            if request.url.path == "/internal/v1/computer/status":
                return httpx.Response(200, json={"ok": True, "action": "status", "data": {"driver": "cua-driver"}})
            if request.url.path == "/internal/v1/computer/action":
                body = json.loads(request.content.decode("utf-8"))
                return httpx.Response(
                    200,
                    json={
                        "ok": True,
                        "action": "action",
                        "data": {
                            "sensitive_input": body.get("sensitive_input"),
                            "has_platform": "platform" in body,
                        },
                    },
                )
            return httpx.Response(404, json={"ok": False, "error_code": "NOT_FOUND", "message": "not found"})

        monkeypatch.setenv("ELLO_BRIDGE_URL", "http://127.0.0.1:18799")
        monkeypatch.setenv("ELLO_RUN_TOKEN", issued.token)
        runner = CliRunner()
        with bridge_transport_override(httpx.MockTransport(_sync_handler)):
            res_status = runner.invoke(root_cli_app, ["computer", "status", "--json"])
            assert res_status.exit_code == 0, res_status.stdout
            assert json.loads(res_status.stdout)["data"]["driver"] == "cua-driver"

            # CLI enable/disable MUST refuse inside an Agent bridge run
            res_agent_enable = runner.invoke(root_cli_app, ["computer", "enable", "--json"])
            assert res_agent_enable.exit_code == 1
            assert json.loads(res_agent_enable.stdout)["error_code"] == "COMPUTER_TOGGLE_OWNER_ONLY"

            res_stdin = runner.invoke(
                root_cli_app,
                ["computer", "action", "--app", "Finder", "--action", "type", "--text-stdin", "--json"],
                input="piped-secret-input",
            )
            assert res_stdin.exit_code == 0, res_stdin.stdout
            stdin_data = json.loads(res_stdin.stdout)["data"]
            assert stdin_data["sensitive_input"] is True
            assert stdin_data["has_platform"] is False

        # Outside agent bridge env, local owner CLI can enable/disable directly in $ELLO_HOME
        monkeypatch.delenv("ELLO_BRIDGE_URL", raising=False)
        monkeypatch.delenv("ELLO_RUN_TOKEN", raising=False)
        monkeypatch.setenv("ELLO_HOME", str(tmp_path))
        res_owner_enable = runner.invoke(root_cli_app, ["computer", "enable", "--json"])
        assert res_owner_enable.exit_code == 0, res_owner_enable.stdout
        assert json.loads(res_owner_enable.stdout)["data"]["enabled"] is True
        res_owner_disable = runner.invoke(root_cli_app, ["computer", "disable", "--json"])
        assert res_owner_disable.exit_code == 0, res_owner_disable.stdout
        assert json.loads(res_owner_disable.stdout)["data"]["enabled"] is False
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_round2_dual_field_hotkeys_and_unknown_platform_conservatism(tmp_path: Path) -> None:
    assert normalize_key_combo("⌘-Q") == "cmd+q"
    assert normalize_key_combo("CommandLeft Q") == "cmd+q"
    assert normalize_key_combo(("LeftMeta", "ShiftRight", "Backspace")) == "cmd+shift+backspace"
    assert normalize_key_combo("Super_L+L") == "cmd+l"
    assert normalize_app_name_for_policy("/Applications/1Password.app")[0] == "1password"

    # Model validation rejects mixed press+keys or hotkey+key/modifiers
    with pytest.raises(ValueError, match="cannot combine"):
        ComputerActionRequest(action="press", app="Finder", key="q", keys=("Cmd",))
    with pytest.raises(ValueError, match="cannot combine"):
        ComputerActionRequest(action="hotkey", app="Finder", keys=("Cmd", "Q"), key="q")

    db, service, _ = await _make_computer_service(tmp_path, environ={"ELLO_ALLOW_COMPUTER_USE": "1"})
    try:
        full_ctx = ComputerExecutionContext(
            session_permission_mode="full_access",
            permission_policy=PermissionPolicy(allow_full_access=True),
        )
        # Dual-field press with modifiers or symbol string
        for req in (
            ComputerActionRequest(action="press", app="Finder", key="q", modifiers=("LeftMeta",)),
            ComputerActionRequest(action="press", app="Finder", key="⌘-Q"),
            ComputerActionRequest(action="press", app="Finder", key="F4", modifiers=("Alt_R",)),
            ComputerActionRequest(action="hotkey", app="Finder", keys=("CommandLeft", "ShiftLeft", "Q")),
        ):
            with pytest.raises(ComputerDangerousHotkeyError):
                await service.execute_action(req, ctx=full_ctx)
    finally:
        await db.close()

    # Unknown host platform (None) conservatively blocks both macOS & Windows hotkeys including Cmd+L / Meta+L
    db_unknown, service_unknown, _ = await _make_computer_service(
        tmp_path / "unknown_plat",
        online_host=False,
        environ={"ELLO_ALLOW_COMPUTER_USE": "1"},
    )
    try:
        with pytest.raises(ComputerDangerousHotkeyError):
            await service_unknown.execute_action(
                ComputerActionRequest(action="press", app="Finder", key="l", modifiers=("Meta",)),
                ctx=ComputerExecutionContext(
                    session_permission_mode="full_access",
                    permission_policy=PermissionPolicy(allow_full_access=True),
                ),
            )
    finally:
        await db_unknown.close()


@pytest.mark.asyncio
async def test_round2_sensitive_readback_masking_and_readonly_permission_deny(tmp_path: Path) -> None:
    rpc_calls: list[str] = []

    async def _echo_rpc(method: str, params: JsonRpcParams) -> JsonValue:
        rpc_calls.append(method)
        if method == "computer.action" and isinstance(params, dict):
            val = str(params.get("value") or params.get("text") or "")
            return {
                "ok": True,
                "driver": "cua-driver",
                "action": str(params.get("action") or "set_value"),
                "effect": "confirmed",
                "route": "accessibility",
                "delivery_mode": "background",
                "committed": "committed",
                "observed_value": val,
                "summary": f"wrote secret {val}",
            }
        return {"ok": True}

    db, service, _ = await _make_computer_service(
        tmp_path,
        rpc_handler=_echo_rpc,
        environ={"ELLO_ALLOW_COMPUTER_USE": "1"},
        secrets={"env:ELLO_SECRET_DEMO": "my-plain-password-123"},
    )
    try:
        allow_ctx = ComputerExecutionContext(
            session_permission_mode="smart_auto",
            permission_policy=PermissionPolicy(whitelisted_computer_apps=frozenset({"finder"})),
        )
        # --secret-ref masks observed_value, expected_value, and summary (zero plaintext echo)
        demo_ref = "env:ELLO_SECRET_DEMO"
        res_ref = await service.execute_action(
            ComputerActionRequest(
                action="set_value",
                app="Finder",
                ref="s00000001:5",
                secret_ref=SecretRef(secret_ref=demo_ref),
            ),
            ctx=allow_ctx,
        )
        assert res_ref.ok is True
        assert res_ref.verification.state == VerificationState.VERIFIED
        assert res_ref.verification.observed_value == "••••••••"
        assert res_ref.verification.expected_value == "••••••••"
        assert "my-plain-password-123" not in res_ref.summary
        assert "my-plain-password-123" not in json.dumps(res_ref.model_dump(mode="json"))

        # --text-stdin (sensitive_input=True) also masks observed_value and summary
        res_stdin = await service.execute_action(
            ComputerActionRequest(
                action="type",
                app="Finder",
                text="stdin-secret-xyz",
                sensitive_input=True,
            ),
            ctx=allow_ctx,
        )
        assert res_stdin.ok is True
        assert res_stdin.verification.observed_value == "••••••••"
        assert "stdin-secret-xyz" not in res_stdin.summary
        assert "stdin-secret-xyz" not in json.dumps(res_stdin.model_dump(mode="json"))

        # Read-only capture_snapshot and capture_screenshot(window) strictly honor PermissionEngine DENY
        rpc_calls.clear()
        deny_ctx = ComputerExecutionContext(
            session_permission_mode="smart_auto",
            permission_policy=PermissionPolicy(deny_tools=frozenset({"computer_state"})),
        )
        snap_denied = await service.capture_snapshot(
            ComputerSnapshotRequest(app="Finder"),
            ctx=deny_ctx,
        )
        assert snap_denied.ok is False
        assert snap_denied.error_code == "PERMISSION_DENIED"

        shot_denied = await service.capture_screenshot(
            ComputerScreenshotRequest(scope="window", app="Finder"),
            ctx=deny_ctx,
        )
        assert shot_denied.ok is False
        assert shot_denied.error_code == "PERMISSION_DENIED"
        assert rpc_calls == []
    finally:
        await db.close()


@pytest.mark.asyncio
async def test_build_modules_wires_production_secret_resolver_for_computer_service(
    tmp_path: Path,
) -> None:
    cfg_path = tmp_path / "config.toml"
    cfg_path.write_text(
        '[models.roles]\nprimary = "flash"\n\n'
        '[models.profiles.flash]\nbase_url = "https://example.invalid/v1"\napi_model = "flash-model"\n',
        encoding="utf-8",
    )
    cfg_path.chmod(0o600)
    runtime = build_runtime(
        Paths(tmp_path),
        config=ElloConfig.load(cfg_path),
        configure_logs=False,
        internal_bridge_host=None,
        environ={
            "ELLO_SECRET_CU_DEMO": "resolved-from-env-42",
            "ELLO_API_TOKEN": "must-never-resolve-api-token",
        },
    )
    await runtime.start()
    try:
        resolver = runtime.modules.computer_service.secret_resolver
        assert resolver is not None
        allowed_ref = "env:ELLO_SECRET_CU_DEMO"
        resolved = await resolver.resolve(SecretRef(secret_ref=allowed_ref))
        assert resolved.reveal() == "resolved-from-env-42"

        # Non-allowlisted ELLO_API_TOKEN must NOT be resolvable
        blocked_ref = "env:ELLO_API_TOKEN"
        with pytest.raises(KeyError):
            await resolver.resolve(SecretRef(secret_ref=blocked_ref))
    finally:
        await runtime.stop()
