# pyright: strict
"""Computer Use 统一控制面服务（`ComputerService`）：总开关、四层安全护栏、审批门禁与 MIT `cua-driver` 调度。"""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from pathlib import Path
from typing import NoReturn

from pydantic import JsonValue

from ello.core.logging import log
from ello.services.host_bridge import DesktopHostUnavailableError, ExecutionHostRouter, normalize_rpc_result_dict
from ello.services.inbox import ComputerForegroundInboxPayload, InboxService
from ello.services.permissions import PermissionAction, PermissionEngine, RiskMetadata
from ello.services.realtime.redaction import SecretRedactor, redact_tool_output
from ello.services.realtime.ws import JsonRpcCallError
from ello_agent.secrets import ResolvedSecret, SecretRef, SecretResolver

from .errors import (
    ComputerDangerousHotkeyError,
    ComputerDriverRpcError,
    ComputerL3BlockedError,
    ComputerSecretResolutionError,
    ComputerUseDisabledError,
    ComputerVerificationFailedError,
)
from .models import (
    ActionVerification,
    ComputerActionRequest,
    ComputerActionResult,
    ComputerAppInfo,
    ComputerAppsResult,
    ComputerConfigState,
    ComputerExecutionContext,
    ComputerPermissionsGuidance,
    ComputerPermissionsStatus,
    ComputerScreenshotRequest,
    ComputerScreenshotResult,
    ComputerSnapshotElement,
    ComputerSnapshotRequest,
    ComputerSnapshotResult,
    ComputerStatusResult,
    ComputerWindowBounds,
    ComputerWindowInfo,
    VerificationState,
)
from .policy import (
    ComputerToggleStore,
    assert_not_blocked_hotkey,
    assert_not_l3_blocked_target,
    is_l3_blocked_target,
    requires_l2_foreground_approval,
)
from .verification import normalize_action_verification


def _as_float(val: JsonValue | None, default: float = 0.0) -> float:
    if isinstance(val, bool):
        return default
    if isinstance(val, (int, float)):
        return float(val)
    return default


def _as_opt_int(val: JsonValue | None) -> int | None:
    if isinstance(val, bool):
        return None
    if isinstance(val, int):
        return val
    return None


def _as_int(val: JsonValue | None, default: int = 0) -> int:
    resolved = _as_opt_int(val)
    return resolved if resolved is not None else default


def _as_opt_str(val: JsonValue | None) -> str | None:
    return val if isinstance(val, str) else None


def _as_opt_bool(val: JsonValue | None) -> bool | None:
    return val if isinstance(val, bool) else None


def _parse_permissions(raw: JsonValue | None) -> ComputerPermissionsStatus:
    if not isinstance(raw, Mapping):
        return ComputerPermissionsStatus()
    raw_guidance = raw.get("guidance")
    guidance = ComputerPermissionsGuidance()
    if isinstance(raw_guidance, Mapping):
        acc_url = raw_guidance.get("accessibility_settings_url")
        scr_url = raw_guidance.get("screen_recording_settings_url")
        msg = raw_guidance.get("message")
        guidance = ComputerPermissionsGuidance(
            accessibility_settings_url=str(acc_url)
            if isinstance(acc_url, str) and acc_url
            else guidance.accessibility_settings_url,
            screen_recording_settings_url=str(scr_url)
            if isinstance(scr_url, str) and scr_url
            else guidance.screen_recording_settings_url,
            message=str(msg) if isinstance(msg, str) and msg else None,
        )
    acc = bool(raw.get("accessibility", False))
    scr = bool(raw.get("screen_recording", False))
    return ComputerPermissionsStatus(
        accessibility=acc,
        screen_recording=scr,
        granted=bool(raw.get("granted", acc and scr)),
        guidance=guidance,
    )


def _translate_rpc_error(exc: JsonRpcCallError, *, action: str) -> NoReturn:
    msg = exc.rpc_message or str(exc)
    upper = msg.upper()
    if "HARD_BLOCKED_L3" in upper or "OS_SECURITY_PROMPT" in upper:
        raise ComputerL3BlockedError(msg, details={"action": action}) from exc
    if "COMPUTER_DANGEROUS_HOTKEY_BLOCKED" in upper:
        raise ComputerDangerousHotkeyError(msg, details={"action": action}) from exc
    raise ComputerDriverRpcError(msg, details={"action": action, "rpc_code": exc.rpc_code}) from exc


def _parse_safe_windows(
    raw_windows: JsonValue | None,
    *,
    fallback_app_name: str,
    bundle_id: str | None,
) -> tuple[ComputerWindowInfo, ...]:
    """解析并二次过滤窗口列表，剔除所有命中 L3 禁区的安全窗口。"""
    if not isinstance(raw_windows, list):
        return ()
    windows: list[ComputerWindowInfo] = []
    for entry in raw_windows:
        if not isinstance(entry, Mapping):
            continue
        w_title = str(entry.get("title") or "")
        w_app = str(entry.get("app_name") or fallback_app_name)
        if is_l3_blocked_target(app_name=w_app, bundle_id=bundle_id, window_title=w_title) is not None:
            continue
        raw_wid = entry.get("window_id")
        raw_pid = entry.get("pid")
        if raw_wid is None or not isinstance(raw_pid, int):
            continue
        raw_bounds = entry.get("bounds")
        bounds = (
            ComputerWindowBounds(
                x=_as_float(raw_bounds.get("x")),
                y=_as_float(raw_bounds.get("y")),
                width=_as_float(raw_bounds.get("width")),
                height=_as_float(raw_bounds.get("height")),
            )
            if isinstance(raw_bounds, Mapping)
            else ComputerWindowBounds()
        )
        windows.append(
            ComputerWindowInfo(
                window_id=str(raw_wid),
                pid=raw_pid,
                app_name=w_app,
                title=w_title,
                is_on_screen=bool(entry.get("is_on_screen", True)),
                minimized=bool(entry.get("minimized", False)),
                bounds=bounds,
            )
        )
    return tuple(windows)


class ComputerService:
    """Ello Computer Use 统一控制面：封装总开关、L3/热键硬阻断、L2 审批与 MIT `cua-driver` 路由。"""

    def __init__(
        self,
        *,
        ello_home: Path,
        router: ExecutionHostRouter,
        permission_engine: PermissionEngine,
        inbox_service: InboxService,
        secret_resolver: SecretResolver | None = None,
        redactor: SecretRedactor | None = None,
        environ: Mapping[str, str] | None = None,
    ) -> None:
        self._toggle = ComputerToggleStore(ello_home, environ=environ)
        self._router = router
        self._permissions = permission_engine
        self._inbox = inbox_service
        self._secret_resolver = secret_resolver
        self._redactor = redactor

    @property
    def toggle_store(self) -> ComputerToggleStore:
        """底层 `$ELLO_HOME/computer-use.json` 开关存储。"""
        return self._toggle

    @property
    def secret_resolver(self) -> SecretResolver | None:
        """当前已装配的敏感凭据解析器（仅用于边界解析，严禁落日志）。"""
        return self._secret_resolver

    async def get_toggle_state(self) -> ComputerConfigState:
        """异步读取当前 Computer Use 总开关状态。"""
        return await asyncio.to_thread(self._toggle.read_state)

    async def set_enabled(self, enabled: bool) -> ComputerConfigState:
        """显式启用或停用 Computer Use 总开关并持久化到 `$ELLO_HOME/computer-use.json`。"""
        state = await asyncio.to_thread(self._toggle.write_enabled, enabled)
        log.info(
            "Computer Use 总开关状态已更新",
            event_name="computer_use_toggle_updated",
            enabled=state.enabled,
            config_path=state.config_path,
        )
        return state

    async def _require_enabled(self) -> ComputerConfigState:
        state = await self.get_toggle_state()
        if not state.enabled:
            raise ComputerUseDisabledError(
                details={"config_path": state.config_path, "toggle_source": state.source},
            )
        return state

    async def get_status(self, *, preferred_host_id: str | None = None) -> ComputerStatusResult:
        """查询 Computer Use 总开关、在线 `macos_computer_use` 宿主、MIT `cua-driver` 版本与 macOS TCC 权限。"""
        toggle = await self.get_toggle_state()
        try:
            host_info, raw_res = await self._router.dispatch_computer(
                "computer.status",
                {},
                preferred_host_id=preferred_host_id,
                timeout=10.0,
            )
        except DesktopHostUnavailableError as exc:
            return ComputerStatusResult(
                enabled=toggle.enabled,
                toggle_source=toggle.source,
                config_path=toggle.config_path,
                desktop_host_online=False,
                available=False,
                error=exc.message,
            )
        except JsonRpcCallError as exc:
            return ComputerStatusResult(
                enabled=toggle.enabled,
                toggle_source=toggle.source,
                config_path=toggle.config_path,
                desktop_host_online=True,
                available=False,
                error=exc.rpc_message,
            )

        data = normalize_rpc_result_dict(raw_res)
        permissions = _parse_permissions(data.get("permissions"))
        driver_version = str(data["driver_version"]) if isinstance(data.get("driver_version"), str) else None
        platform = str(data["platform"]) if isinstance(data.get("platform"), str) else host_info.lease.platform
        error = str(data["error"]) if isinstance(data.get("error"), str) and data.get("error") else None
        available = bool(data.get("available", False)) and toggle.enabled
        return ComputerStatusResult(
            enabled=toggle.enabled,
            toggle_source=toggle.source,
            config_path=toggle.config_path,
            desktop_host_online=True,
            host_id=host_info.host_id,
            driver="cua-driver",
            driver_version=driver_version,
            license="MIT",
            embedded=bool(data.get("embedded", True)),
            platform=platform,
            available=available,
            permissions=permissions,
            error=error,
        )

    async def list_apps(
        self,
        *,
        running_only: bool = True,
        include_windows: bool = True,
        ctx: ComputerExecutionContext | None = None,
    ) -> ComputerAppsResult:
        """列举宿主机运行中的可操作应用与窗口（双端自动剔除所有 L3 禁区应用）。"""
        await self._require_enabled()
        context = ctx or ComputerExecutionContext()
        try:
            host_info, raw_res = await self._router.dispatch_computer(
                "computer.apps",
                {"running_only": running_only, "include_windows": include_windows},
                preferred_host_id=context.preferred_host_id,
                timeout=15.0,
            )
        except JsonRpcCallError as exc:
            _translate_rpc_error(exc, action="apps")

        data = normalize_rpc_result_dict(raw_res)
        permissions = _parse_permissions(data.get("permissions"))
        safe_apps: list[ComputerAppInfo] = []
        raw_apps = data.get("apps")
        if isinstance(raw_apps, list):
            for entry in raw_apps:
                if not isinstance(entry, Mapping):
                    continue
                name = str(entry.get("name") or "").strip()
                bundle_id = str(entry["bundle_id"]) if isinstance(entry.get("bundle_id"), str) else None
                if not name or is_l3_blocked_target(app_name=name, bundle_id=bundle_id) is not None:
                    continue
                raw_app_pid = entry.get("pid")
                safe_apps.append(
                    ComputerAppInfo(
                        pid=raw_app_pid if isinstance(raw_app_pid, int) else None,
                        name=name,
                        bundle_id=bundle_id,
                        running=bool(entry.get("running", True)),
                        active=bool(entry.get("active", False)),
                        windows=_parse_safe_windows(
                            entry.get("windows"),
                            fallback_app_name=name,
                            bundle_id=bundle_id,
                        ),
                    )
                )

        return ComputerAppsResult(
            ok=bool(data.get("ok", True)),
            host_id=host_info.host_id,
            permissions=permissions,
            apps=tuple(safe_apps),
            error_code=str(data["error_code"]) if isinstance(data.get("error_code"), str) else None,
            error_message=str(data["error_message"]) if isinstance(data.get("error_message"), str) else None,
        )

    async def capture_snapshot(
        self,
        req: ComputerSnapshotRequest,
        *,
        ctx: ComputerExecutionContext | None = None,
    ) -> ComputerSnapshotResult:
        """后台采集目标桌面窗口的无障碍树快照（过 L3 禁区拦截与密码框脱敏）。"""
        await self._require_enabled()
        context = ctx or ComputerExecutionContext()

        # L3 绝对禁区预检（即便 full_access 也不放行）
        assert_not_l3_blocked_target(app_name=req.app, bundle_id=req.bundle_id)

        # 过 PermissionEngine L3 / DENY 校验（只读快照对 L3 应用同样硬阻断，绝不丢弃 DENY 裁决）
        snap_decision = await self._permissions.decide(
            context.permission_policy,
            context.session_permission_mode,
            "computer_state",
            {"app": req.app, "bundle_id": req.bundle_id, "window_id": req.window_id},
            RiskMetadata(
                app_name=req.app,
                app_bundle_id=req.bundle_id,
                requires_foreground=False,
                is_write_action=False,
            ),
            bot_perm=context.bot_permission_mode,
            raise_on_l3=True,
        )
        if snap_decision.action == PermissionAction.DENY:
            return ComputerSnapshotResult(
                ok=False,
                app_name=req.app,
                bundle_id=req.bundle_id,
                window_id=req.window_id,
                error_code="PERMISSION_DENIED",
                error_message=snap_decision.reason or "Computer snapshot denied by permission policy.",
            )
        if snap_decision.action == PermissionAction.ASK:
            allowed, _approval_id, deny_reason = await self._check_l2_gate(
                tool="computer_state",
                app_name=req.app or req.bundle_id or "Window",
                bundle_id=req.bundle_id or req.app or "window",
                requires_foreground=False,
                is_write=False,
                action_summary=f"Read accessibility snapshot for {req.app or req.bundle_id or req.window_id}",
                safe_args={"app": req.app, "bundle_id": req.bundle_id, "window_id": req.window_id},
                ctx=context,
            )
            if not allowed:
                return ComputerSnapshotResult(
                    ok=False,
                    app_name=req.app,
                    bundle_id=req.bundle_id,
                    window_id=req.window_id,
                    error_code="PERMISSION_DENIED",
                    error_message=deny_reason or "Computer snapshot requires approval or was denied.",
                )

        rpc_params: dict[str, JsonValue] = {
            "app": req.app,
            "bundle_id": req.bundle_id,
            "pid": req.pid,
            "window_id": req.window_id,
            "query": req.query,
            "max_elements": req.max_elements,
            "max_depth": req.max_depth,
        }
        try:
            host_info, raw_res = await self._router.dispatch_computer(
                "computer.snapshot",
                rpc_params,
                preferred_host_id=context.preferred_host_id,
                timeout=20.0,
            )
        except JsonRpcCallError as exc:
            _translate_rpc_error(exc, action="snapshot")

        data = normalize_rpc_result_dict(raw_res)
        app_name = str(data["app_name"]) if isinstance(data.get("app_name"), str) else req.app
        bundle_id = str(data["bundle_id"]) if isinstance(data.get("bundle_id"), str) else req.bundle_id
        window_title = str(data.get("window_title") or "")

        # 响应侧二次 L3 拦截（防止按 PID 绕过名称检查）
        assert_not_l3_blocked_target(app_name=app_name, bundle_id=bundle_id, window_title=window_title)

        safe_data: Mapping[str, JsonValue] = redact_tool_output("computer_snapshot", data, redactor=self._redactor)

        elements: list[ComputerSnapshotElement] = []
        raw_elements = safe_data.get("elements")
        if isinstance(raw_elements, list):
            for el in raw_elements:
                if not isinstance(el, Mapping):
                    continue
                is_pw = bool(el.get("is_password", False))
                raw_actions = el.get("actions")
                actions = tuple(str(a) for a in raw_actions) if isinstance(raw_actions, list) else ()
                elements.append(
                    ComputerSnapshotElement(
                        element_index=_as_int(el.get("element_index")),
                        element_token=_as_opt_str(el.get("element_token")),
                        role=str(el.get("role") or ""),
                        depth=_as_int(el.get("depth")),
                        label=_as_opt_str(el.get("label")),
                        value="••••••••" if is_pw else _as_opt_str(el.get("value")),
                        enabled=_as_opt_bool(el.get("enabled")),
                        selected=_as_opt_bool(el.get("selected")),
                        is_password=is_pw,
                        actions=actions,
                    )
                )

        return ComputerSnapshotResult(
            ok=bool(safe_data.get("ok", True)),
            host_id=host_info.host_id,
            snapshot_id=_as_opt_str(safe_data.get("snapshot_id")),
            pid=_as_opt_int(safe_data.get("pid")),
            window_id=str(safe_data["window_id"]) if safe_data.get("window_id") is not None else None,
            app_name=app_name,
            bundle_id=bundle_id,
            window_title=window_title,
            tree_markdown=str(safe_data.get("tree_markdown") or ""),
            elements=tuple(elements),
            element_count=_as_int(safe_data.get("element_count"), default=len(elements)),
            total_element_count=_as_int(safe_data.get("total_element_count"), default=len(elements)),
            degraded=bool(safe_data.get("degraded", False)),
            degraded_reason=_as_opt_str(safe_data.get("degraded_reason")),
            truncated=bool(safe_data.get("truncated", False)),
            truncation_hint=_as_opt_str(safe_data.get("truncation_hint")),
            error_code=_as_opt_str(safe_data.get("error_code")),
            error_message=_as_opt_str(safe_data.get("error_message")),
        )

    async def capture_screenshot(
        self,
        req: ComputerScreenshotRequest,
        *,
        ctx: ComputerExecutionContext | None = None,
    ) -> ComputerScreenshotResult:
        """采集原生单窗或整屏截图；整屏 `scope='desktop'` 须走 L2 `computer_foreground` 审批门禁。"""
        await self._require_enabled()
        context = ctx or ComputerExecutionContext()
        assert_not_l3_blocked_target(app_name=req.app, bundle_id=req.bundle_id)

        if req.scope == "desktop":
            allowed, approval_id, deny_reason = await self._check_l2_gate(
                tool="computer_foreground",
                app_name=req.app or "Desktop",
                bundle_id=req.bundle_id or "desktop.primary",
                requires_foreground=True,
                is_write=False,
                action_summary="Capture full primary desktop screenshot (scope=desktop)",
                safe_args={"scope": "desktop", "max_image_dimension": req.max_image_dimension},
                ctx=context,
            )
            if not allowed:
                return ComputerScreenshotResult(
                    ok=False,
                    scope=req.scope,
                    approval_required=approval_id is not None and not context.wait_for_approval,
                    approval_inbox_item_id=approval_id,
                    error_code="APPROVAL_REQUIRED" if approval_id is not None else "PERMISSION_DENIED",
                    error_message=deny_reason or "Desktop screenshot requires L2 approval.",
                )
        else:
            # 单窗截图同步接入 PermissionEngine（遵循 L3 与显式 DENY/ASK 规则）
            shot_allowed, shot_approval_id, shot_deny_reason = await self._check_l2_gate(
                tool="computer_state",
                app_name=req.app or req.bundle_id or "Window",
                bundle_id=req.bundle_id or req.app or "window",
                requires_foreground=False,
                is_write=False,
                action_summary=f"Capture window screenshot for {req.app or req.bundle_id or req.window_id}",
                safe_args={
                    "scope": req.scope,
                    "app": req.app,
                    "bundle_id": req.bundle_id,
                    "window_id": req.window_id,
                },
                ctx=context,
            )
            if not shot_allowed:
                return ComputerScreenshotResult(
                    ok=False,
                    scope=req.scope,
                    approval_required=shot_approval_id is not None and not context.wait_for_approval,
                    approval_inbox_item_id=shot_approval_id,
                    error_code="APPROVAL_REQUIRED" if shot_approval_id is not None else "PERMISSION_DENIED",
                    error_message=shot_deny_reason or "Window screenshot denied by permission policy.",
                )

        try:
            host_info, raw_res = await self._router.dispatch_computer(
                "computer.screenshot",
                {
                    "app": req.app,
                    "bundle_id": req.bundle_id,
                    "pid": req.pid,
                    "window_id": req.window_id,
                    "scope": req.scope,
                    "max_image_dimension": req.max_image_dimension,
                },
                preferred_host_id=context.preferred_host_id,
                timeout=20.0,
            )
        except JsonRpcCallError as exc:
            _translate_rpc_error(exc, action="screenshot")

        data = normalize_rpc_result_dict(raw_res)
        app_name = str(data["app_name"]) if isinstance(data.get("app_name"), str) else req.app
        bundle_id = str(data["bundle_id"]) if isinstance(data.get("bundle_id"), str) else req.bundle_id
        window_title = str(data.get("window_title") or "")
        assert_not_l3_blocked_target(app_name=app_name, bundle_id=bundle_id, window_title=window_title)

        return ComputerScreenshotResult(
            ok=bool(data.get("ok", True)),
            host_id=host_info.host_id,
            scope=req.scope,
            pid=_as_opt_int(data.get("pid")),
            window_id=str(data["window_id"]) if data.get("window_id") is not None else None,
            app_name=app_name,
            bundle_id=bundle_id,
            window_title=window_title,
            mime_type=str(data.get("mime_type") or "image/png"),
            data_base64=str(data.get("data_base64") or ""),
            width=_as_opt_int(data.get("width")),
            height=_as_opt_int(data.get("height")),
            frame_valid=bool(data.get("frame_valid", True)),
            error_code=_as_opt_str(data.get("error_code")),
            error_message=_as_opt_str(data.get("error_message")),
        )

    def _resolve_host_platform(self, preferred_host_id: str | None) -> str | None:
        """从在线桌面宿主租约读取真实平台；宿主未知或离线时返回 None（保守双平台拦截）。"""
        try:
            resolved_host = self._router.resolve_computer_route(preferred_host_id=preferred_host_id)
        except DesktopHostUnavailableError:
            return None
        return resolved_host.lease.platform or None

    async def execute_action(
        self,
        req: ComputerActionRequest,
        *,
        ctx: ComputerExecutionContext | None = None,
    ) -> ComputerActionResult:
        """执行受控桌面动作：四层安全护栏（开关 + L3 硬拒 + 危险热键硬拒 + L2 审批）与诚实三态校验。"""
        await self._require_enabled()
        context = ctx or ComputerExecutionContext()

        # 第 1 层硬红线：L3 绝对禁区（即便 full_access 也绝不放行！）
        assert_not_l3_blocked_target(app_name=req.app, bundle_id=req.bundle_id)

        # 第 2 层硬红线：破坏性快捷键硬阻断（即便 full_access 也绝不放行！）
        # 绝不信任调用方自报平台：优先使用在线桌面宿主真实平台，未知时传 None 保守同时拦截 macOS + Windows 危险热键。
        if req.action in {"hotkey", "press"} or req.keys or req.key is not None or req.modifiers:
            assert_not_blocked_hotkey(
                keys=req.keys,
                key=req.key,
                modifiers=req.modifiers,
                platform=self._resolve_host_platform(context.preferred_host_id),
            )

        # 第 3 层：PermissionEngine + InboxService (kind="computer_foreground") L2 审批门禁
        requires_fg = requires_l2_foreground_approval(req)
        target_label = req.app or req.bundle_id or (f"pid:{req.pid}" if req.pid is not None else "Desktop")
        action_summary = f"computer {req.action} on {target_label} (scope={req.scope}, delivery={req.delivery_mode})"
        allowed, approval_id, deny_reason = await self._check_l2_gate(
            tool="computer_foreground" if requires_fg else "computer_act",
            app_name=req.app or target_label,
            bundle_id=req.bundle_id or target_label,
            requires_foreground=requires_fg,
            is_write=True,
            action_summary=action_summary,
            safe_args=req.safe_audit_dict(),
            ctx=context,
        )
        if not allowed:
            return ComputerActionResult(
                ok=False,
                action=req.action,
                app_name=req.app,
                bundle_id=req.bundle_id,
                window_id=req.window_id,
                verification=ActionVerification(
                    state=VerificationState.UNVERIFIED,
                    reason=deny_reason or "Computer action requires explicit user approval.",
                    effect="refused",
                    route="policy_gate",
                    delivery_mode=req.delivery_mode,
                    follow_up_hint="Wait for user approval in Inbox before retrying.",
                ),
                approval_required=approval_id is not None and not context.wait_for_approval,
                approval_inbox_item_id=approval_id,
                error_code="APPROVAL_REQUIRED" if approval_id is not None else "PERMISSION_DENIED",
                error_message=deny_reason or "Computer action requires approval or was denied.",
            )

        resolved_secret: ResolvedSecret | None = (
            await self._resolve_secret(req.secret_ref) if req.secret_ref is not None else None
        )
        secret_plaintext = resolved_secret.reveal() if resolved_secret is not None else None
        effective_text = secret_plaintext if (req.action == "type" and secret_plaintext is not None) else req.text
        effective_value = (
            secret_plaintext if (req.action == "set_value" and secret_plaintext is not None) else req.value
        )

        rpc_params: dict[str, JsonValue] = {
            "action": req.action,
            "app": req.app,
            "bundle_id": req.bundle_id,
            "pid": req.pid,
            "window_id": req.window_id,
            "scope": req.scope,
            "delivery_mode": req.delivery_mode,
            "ref": req.ref,
            "x": req.x,
            "y": req.y,
            "to_x": req.to_x,
            "to_y": req.to_y,
            "text": effective_text,
            "value": effective_value,
            "key": req.key,
            "modifiers": list(req.modifiers),
            "keys": list(req.keys),
            "direction": req.direction,
            "amount": req.amount,
        }

        try:
            host_info, raw_res = await self._router.dispatch_computer(
                "computer.action",
                rpc_params,
                preferred_host_id=context.preferred_host_id,
                timeout=30.0,
            )
        except JsonRpcCallError as exc:
            _translate_rpc_error(exc, action=req.action)

        raw_data = normalize_rpc_result_dict(raw_res)
        raw_err_code = str(raw_data.get("error_code") or "").lower()
        if raw_err_code == "os_security_prompt":
            raise ComputerL3BlockedError(
                str(raw_data.get("error_message") or "Blocked by OS security prompt guardrail (os_security_prompt)."),
                details={"reason_code": "l3_os_security_prompt", "action": req.action},
            )

        is_sensitive = req.secret_ref is not None or req.sensitive_input
        extra_secrets_list: list[str] = []
        if secret_plaintext:
            extra_secrets_list.append(secret_plaintext)
        if is_sensitive:
            if effective_text:
                extra_secrets_list.append(effective_text)
            if effective_value:
                extra_secrets_list.append(effective_value)
        meta: dict[str, object] | None = {"extra_secrets": extra_secrets_list} if extra_secrets_list else None
        safe_data: Mapping[str, JsonValue] = redact_tool_output("computer_act", raw_data, meta, redactor=self._redactor)

        expected_val = (
            req.expected_value
            if req.expected_value is not None
            else (effective_value if req.action == "set_value" else None)
        )
        # 敏感输入在执行矛盾检测前仍校验原始读回值，返回结果中强制打码，绝不回显明文
        verification = normalize_action_verification(
            raw_data if is_sensitive else safe_data,
            action=req.action,
            expected_value=expected_val,
            mask_sensitive=is_sensitive,
        )
        if verification.state == VerificationState.CONTRADICTED:
            raise ComputerVerificationFailedError(
                verification.reason,
                details={
                    "action": req.action,
                    "verification_state": verification.state.value,
                    "effect": verification.effect,
                    "route": verification.route,
                    "follow_up_hint": verification.follow_up_hint,
                },
            )

        driver_ok = bool(safe_data.get("ok", True))
        raw_summary = str(safe_data.get("summary") or "")
        safe_summary = "Sensitive input dispatched (redacted)." if is_sensitive else raw_summary
        return ComputerActionResult(
            ok=driver_ok,
            host_id=host_info.host_id,
            action=req.action,
            app_name=str(safe_data["app_name"]) if isinstance(safe_data.get("app_name"), str) else req.app,
            bundle_id=str(safe_data["bundle_id"]) if isinstance(safe_data.get("bundle_id"), str) else req.bundle_id,
            window_id=str(safe_data["window_id"]) if safe_data.get("window_id") is not None else req.window_id,
            summary=safe_summary,
            verification=verification,
            error_code=str(safe_data["error_code"]) if isinstance(safe_data.get("error_code"), str) else None,
            error_message=str(safe_data["error_message"]) if isinstance(safe_data.get("error_message"), str) else None,
        )

    async def _resolve_secret(self, ref: SecretRef) -> ResolvedSecret:
        if self._secret_resolver is None:
            raise ComputerSecretResolutionError(
                f"No SecretResolver configured to resolve '{ref.secret_ref}'.",
                details={"secret_ref": ref.secret_ref},
            )
        try:
            return await self._secret_resolver.resolve(ref)
        except KeyError as exc:
            raise ComputerSecretResolutionError(
                f"Secret reference '{ref.secret_ref}' could not be resolved.",
                details={"secret_ref": ref.secret_ref},
            ) from exc

    async def _check_l2_gate(
        self,
        *,
        tool: str,
        app_name: str,
        bundle_id: str,
        requires_foreground: bool,
        is_write: bool,
        action_summary: str,
        safe_args: dict[str, JsonValue],
        ctx: ComputerExecutionContext,
    ) -> tuple[bool, str | None, str | None]:
        """执行 `PermissionEngine` 评估；命中 `ASK` 时投递 `computer_foreground` Inbox 审批卡。"""
        decision = await self._permissions.decide(
            ctx.permission_policy,
            ctx.session_permission_mode,
            tool,
            safe_args,
            RiskMetadata(
                app_name=app_name,
                app_bundle_id=bundle_id,
                requires_foreground=requires_foreground,
                is_write_action=is_write,
            ),
            bot_perm=ctx.bot_permission_mode,
            raise_on_l3=True,
        )
        if decision.action == PermissionAction.ALLOW:
            return True, None, None
        if decision.action == PermissionAction.DENY:
            return False, None, decision.reason

        inbox_payload = ComputerForegroundInboxPayload(
            app_name=app_name,
            bundle_id=bundle_id,
            action_summary=action_summary,
            requires_foreground=requires_foreground,
            action_args=safe_args,
        )
        if ctx.wait_for_approval:
            resolution = await self._inbox.suspend_and_wait(
                kind="computer_foreground",
                bot_id=ctx.bot_id,
                session_id=ctx.session_id,
                run_id=ctx.run_id,
                title=f"Approve computer action on {app_name}",
                summary=action_summary,
                payload=inbox_payload,
                harness=ctx.harness,
            )
            if resolution.outcome == "approved":
                return True, resolution.item.id, None
            return False, resolution.item.id, "Computer Use foreground/write approval was denied."

        item = await self._inbox.create_item(
            kind="computer_foreground",
            bot_id=ctx.bot_id,
            session_id=ctx.session_id,
            run_id=ctx.run_id,
            title=f"Approve computer action on {app_name}",
            summary=action_summary,
            payload=inbox_payload,
            harness=ctx.harness,
        )
        return False, item.id, decision.reason


__all__ = ["ComputerService"]
