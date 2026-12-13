# pyright: strict
"""Ello Computer Safety Shim 策略层：默认关闭总开关、L3 绝对禁区硬阻断与破坏性快捷键硬拦截。"""

from __future__ import annotations

import json
import os
import tempfile
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import cast

from .errors import ComputerDangerousHotkeyError, ComputerL3BlockedError
from .models import ComputerActionRequest, ComputerConfigState

COMPUTER_USE_ENV_VAR = "ELLO_ALLOW_COMPUTER_USE"
COMPUTER_USE_CONFIG_FILENAME = "computer-use.json"

L3_BLOCKED_BUNDLE_PREFIXES: tuple[str, ...] = (
    "com.1password.",
    "com.agilebits.onepassword",
    "2bua8c4s2c.com.1password",
    "com.bitwarden.",
    "com.apple.keychainaccess",
    "com.apple.passwords",
    "com.apple.systempreferences",
    "com.apple.systemsettings",
    "com.apple.securityagent",
    "com.apple.coreservicesuiagent",
    "com.apple.usernotificationcenter",
    "com.apple.authorizationhost",
    "com.apple.localauthentication",
    "org.keepassxc.",
    "org.keepassx.",
    "com.dashlane.",
    "com.lastpass.",
    "in.sinew.enpass",
    "com.nordpass.",
    "me.proton.pass",
    "ch.protonmail.pass",
    "com.siber.roboform",
)

L3_BLOCKED_APP_NAMES: frozenset[str] = frozenset(
    {
        "1password",
        "1password 7",
        "1password 8",
        "bitwarden",
        "keychain access",
        "keychain",
        "passwords",
        "keepassxc",
        "keepass",
        "dashlane",
        "lastpass",
        "enpass",
        "nordpass",
        "proton pass",
        "roboform",
        "system settings",
        "system preferences",
        "privacy & security",
        "securityagent",
        "coreservicesuiagent",
        "usernotificationcenter",
        "authorizationhost",
        "os_security_prompt",
    }
)

_L3_NAME_KEYWORDS: tuple[str, ...] = (
    "1password",
    "bitwarden",
    "keepass",
    "keychain",
    "dashlane",
    "lastpass",
    "nordpass",
    "proton pass",
    "securityagent",
    "coreservicesuiagent",
    "usernotificationcenter",
    "os_security_prompt",
)

_KEY_ALIASES: Mapping[str, str] = {
    "command": "cmd",
    "cmd": "cmd",
    "meta": "cmd",
    "super": "cmd",
    "win": "cmd",
    "windows": "cmd",
    "control": "ctrl",
    "ctrl": "ctrl",
    "option": "alt",
    "opt": "alt",
    "alt": "alt",
    "shift": "shift",
    "escape": "esc",
    "esc": "esc",
    "backspace": "backspace",
    "delete": "backspace",
    "del": "backspace",
    "forwarddelete": "backspace",
}

_MODIFIER_ORDER: Mapping[str, int] = {
    "cmd": 0,
    "ctrl": 1,
    "alt": 2,
    "shift": 3,
}

BLOCKED_HOTKEY_COMBOS: Mapping[str, str] = {
    # macOS destructive system shortcuts
    "cmd+q": "macOS Quit Application (Cmd+Q)",
    "cmd+ctrl+q": "macOS Lock Screen (Cmd+Ctrl+Q)",
    "cmd+shift+q": "macOS Log Out (Cmd+Shift+Q)",
    "cmd+alt+esc": "macOS Force Quit Applications (Cmd+Alt+Esc)",
    "cmd+shift+backspace": "macOS Empty Trash (Cmd+Shift+Backspace)",
    # Windows destructive system shortcuts
    "alt+f4": "Windows Close Window (Alt+F4)",
    "cmd+l": "Windows Lock Screen (Win+L)",
    "ctrl+shift+esc": "Windows Task Manager (Ctrl+Shift+Esc)",
}


def is_l3_blocked_target(
    *,
    app_name: str | None = None,
    bundle_id: str | None = None,
    window_title: str | None = None,
) -> tuple[str, str] | None:
    """检查目标桌面应用/窗口是否命中 L3 绝对禁区；命中返回 `(reason_code, reason)`。"""
    bundle = (bundle_id or "").strip().lower()
    if bundle and any(bundle == pref or bundle.startswith(pref) for pref in L3_BLOCKED_BUNDLE_PREFIXES):
        return (
            "l3_protected_app_bundle",
            f"Hard-blocked L3 target app bundle '{bundle_id}' (password manager / keychain / OS security prompt).",
        )

    name = (app_name or "").strip().lower()
    if name and (name in L3_BLOCKED_APP_NAMES or any(kw in name for kw in _L3_NAME_KEYWORDS)):
        return (
            "l3_protected_app_name",
            f"Hard-blocked L3 target application '{app_name}' (password manager / keychain / OS security prompt).",
        )

    title = (window_title or "").strip().lower()
    if title and (
        "os_security_prompt" in title
        or "touch id" in title
        or "wants to use your confidential information" in title
        or "privacy & security" in title
    ):
        return (
            "l3_os_security_prompt",
            f"Hard-blocked L3 OS security/credential prompt window '{window_title}'.",
        )
    return None


def assert_not_l3_blocked_target(
    *,
    app_name: str | None = None,
    bundle_id: str | None = None,
    window_title: str | None = None,
) -> None:
    """强制拦截 L3 绝对禁区目标（即便 `full_access` 也绝不放行）。"""
    hit = is_l3_blocked_target(app_name=app_name, bundle_id=bundle_id, window_title=window_title)
    if hit is not None:
        reason_code, reason = hit
        raise ComputerL3BlockedError(
            reason,
            details={
                "reason_code": reason_code,
                "app_name": app_name,
                "bundle_id": bundle_id,
            },
        )


def normalize_key_combo(keys: Sequence[str]) -> str:
    """将组合键序列规范化为有序小写签名（如 `('Command', 'Q') -> 'cmd+q'`）。"""
    seen: list[str] = []
    for raw in keys:
        for part in raw.split("+"):
            token = part.strip().lower()
            if not token:
                continue
            mapped = _KEY_ALIASES.get(token, token)
            if mapped not in seen:
                seen.append(mapped)
    seen.sort(key=lambda item: (_MODIFIER_ORDER.get(item, 100), item))
    return "+".join(seen)


def assert_not_blocked_hotkey(
    *,
    keys: Sequence[str] = (),
    key: str | None = None,
    modifiers: Sequence[str] = (),
    platform: str = "darwin",
) -> None:
    """强制拦截跨平台破坏性系统快捷键（macOS `Cmd+Q` 等与 Windows `Alt+F4`/`Win+L` 等）。"""
    raw_tokens: list[str] = list(keys) if keys else [*modifiers, *([key] if key else [])]
    if not raw_tokens:
        return
    normalized = normalize_key_combo(raw_tokens)
    if not normalized:
        return

    if normalized == "cmd+l":
        explicitly_win = any(
            part.strip().lower() in {"win", "windows", "super"} for raw in raw_tokens for part in raw.split("+")
        )
        if not platform.lower().startswith("win") and not explicitly_win:
            return

    label = BLOCKED_HOTKEY_COMBOS.get(normalized)
    if label is not None:
        raise ComputerDangerousHotkeyError(
            f"Hard-blocked destructive system shortcut: {label}.",
            details={"normalized_combo": normalized, "shortcut": label},
        )


def requires_l2_foreground_approval(req: ComputerActionRequest) -> bool:
    """判断桌面动作是否必须升格至 L2（`computer_foreground` 审批门禁）。"""
    if req.delivery_mode == "foreground" or req.scope == "desktop":
        return True
    return req.action in {"hotkey", "drag"}


class ComputerToggleStore:
    """基于 `$ELLO_HOME/computer-use.json` 与 `ELLO_ALLOW_COMPUTER_USE` 的默认关闭总开关存储。"""

    def __init__(
        self,
        ello_home: Path,
        *,
        environ: Mapping[str, str] | None = None,
    ) -> None:
        self._config_path = ello_home / COMPUTER_USE_CONFIG_FILENAME
        self._environ = environ

    @property
    def config_path(self) -> Path:
        """配置文件绝对路径。"""
        return self._config_path

    def read_state(self) -> ComputerConfigState:
        """读取当前 Computer Use 总开关状态；未配置且未设置环境变量时默认关闭。"""
        if self._config_path.is_file() and not self._config_path.is_symlink():
            try:
                raw: object = json.loads(self._config_path.read_text(encoding="utf-8"))
                if isinstance(raw, Mapping):
                    parsed = cast(Mapping[str, object], raw)
                    enabled_val = parsed.get("enabled")
                    if isinstance(enabled_val, bool):
                        updated_at = parsed.get("updated_at")
                        return ComputerConfigState(
                            enabled=enabled_val,
                            source="config_file",
                            config_path=str(self._config_path),
                            updated_at=updated_at if isinstance(updated_at, str) else None,
                        )
            except (OSError, ValueError):
                pass

        env = os.environ if self._environ is None else self._environ
        env_raw = env.get(COMPUTER_USE_ENV_VAR, "").strip().lower()
        if env_raw in {"1", "true", "yes", "on"}:
            return ComputerConfigState(
                enabled=True,
                source="env",
                config_path=str(self._config_path),
                updated_at=None,
            )

        return ComputerConfigState(
            enabled=False,
            source="default_off",
            config_path=str(self._config_path),
            updated_at=None,
        )

    def write_enabled(self, enabled: bool) -> ComputerConfigState:
        """原子写入 `$ELLO_HOME/computer-use.json`（权限 `0600`），显式开启或关闭 Computer Use。"""
        self._config_path.parent.mkdir(parents=True, exist_ok=True)
        updated_at = datetime.now(UTC).isoformat()
        payload = {"enabled": bool(enabled), "updated_at": updated_at}
        encoded = (json.dumps(payload, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
        with tempfile.NamedTemporaryFile(dir=self._config_path.parent, delete=False) as tmp:
            tmp.write(encoded)
            tmp.flush()
            os.fsync(tmp.fileno())
            tmp_path = tmp.name
        os.chmod(tmp_path, 0o600)
        os.replace(tmp_path, self._config_path)
        return ComputerConfigState(
            enabled=bool(enabled),
            source="config_file",
            config_path=str(self._config_path),
            updated_at=updated_at,
        )


__all__ = [
    "BLOCKED_HOTKEY_COMBOS",
    "COMPUTER_USE_CONFIG_FILENAME",
    "COMPUTER_USE_ENV_VAR",
    "L3_BLOCKED_APP_NAMES",
    "L3_BLOCKED_BUNDLE_PREFIXES",
    "ComputerToggleStore",
    "assert_not_blocked_hotkey",
    "assert_not_l3_blocked_target",
    "is_l3_blocked_target",
    "normalize_key_combo",
    "requires_l2_foreground_approval",
]
