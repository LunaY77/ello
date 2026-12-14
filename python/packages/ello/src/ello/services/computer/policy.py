# pyright: strict
"""Ello Computer Safety Shim 策略层：默认关闭总开关、L3 绝对禁区硬阻断与破坏性快捷键硬拦截。"""

from __future__ import annotations

import json
import os
import re
import tempfile
from collections.abc import Mapping, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import cast

from .errors import ComputerDangerousHotkeyError, ComputerL3BlockedError
from .models import ComputerActionRequest, ComputerConfigState

COMPUTER_USE_ENV_VAR = "ELLO_ALLOW_COMPUTER_USE"
COMPUTER_USE_CONFIG_FILENAME = "computer-use.json"

# 去掉尾点漏洞：支持精确匹配（如 `com.1password`）与点/短横边界前缀匹配（`com.1password.*`）
L3_BLOCKED_BUNDLE_IDS: tuple[str, ...] = (
    "com.1password",
    "com.agilebits.onepassword",
    "2bua8c4s2c.com.1password",
    "com.bitwarden",
    "org.keepassxc",
    "org.keepassx",
    "com.dashlane",
    "com.lastpass",
    "com.nordpass",
    "in.sinew.enpass",
    "com.siber.roboform",
    "com.roboform",
    "me.proton.pass",
    "ch.protonmail.pass",
    "com.apple.keychainaccess",
    "com.apple.passwords",
    "com.apple.systempreferences",
    "com.apple.systemsettings",
    "com.apple.securityagent",
    "com.apple.coreservicesuiagent",
    "com.apple.usernotificationcenter",
    "com.apple.authorizationhost",
    "com.apple.localauthentication",
)

# 保留旧别名以兼容既有导入
L3_BLOCKED_BUNDLE_PREFIXES: tuple[str, ...] = L3_BLOCKED_BUNDLE_IDS

# 特殊家族前缀（覆盖 `com.apple.LocalAuthenticationUI`、`in.sinew.Enpass-Desktop` 等）
_L3_BUNDLE_FAMILY_PREFIXES: tuple[str, ...] = (
    "com.agilebits.onepassword",
    "2bua8c4s2c.com.1password",
    "in.sinew.enpass",
    "com.apple.localauthentication",
    "com.apple.securityagent",
    "com.apple.authorizationhost",
)

L3_BLOCKED_APP_NAMES: frozenset[str] = frozenset(
    {
        "1password",
        "1password 7",
        "1password 8",
        "onepassword",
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
        "localauthentication",
        "localauthenticationui",
        "os_security_prompt",
        # 中文本地化系统/密码应用名称
        "钥匙串访问",
        "钥匙串",
        "密码",
        "系统设置",
        "系统偏好设置",
        "隐私与安全性",
    }
)

_L3_NAME_KEYWORDS: tuple[str, ...] = (
    "1password",
    "onepassword",
    "bitwarden",
    "keepass",
    "keychain",
    "dashlane",
    "lastpass",
    "enpass",
    "nordpass",
    "proton pass",
    "protonpass",
    "roboform",
    "system settings",
    "systemsettings",
    "system preferences",
    "systempreferences",
    "securityagent",
    "coreservicesuiagent",
    "usernotificationcenter",
    "authorizationhost",
    "localauthentication",
    "os_security_prompt",
    "钥匙串访问",
    "钥匙串",
    "系统设置",
    "系统偏好设置",
    "隐私与安全性",
)

_L3_COMPACT_APP_NAMES: frozenset[str] = frozenset(re.sub(r"[\s_-]+", "", name) for name in L3_BLOCKED_APP_NAMES)

_L3_WINDOW_TITLE_KEYWORDS: tuple[str, ...] = (
    "os_security_prompt",
    "touch id",
    "wants to use your confidential information",
    "privacy & security",
    "钥匙串",
    "隐私与安全性",
    "触控 id",
    "系统设置",
    "系统偏好设置",
)

_TRAILING_BUNDLE_SUFFIX_RE = re.compile(r"(?:\.(?:app|exe|bin))+$", re.IGNORECASE)
_WHITESPACE_RE = re.compile(r"\s+")
_COMPACT_SEP_RE = re.compile(r"[\s_-]+")
_HOTKEY_SPLIT_RE = re.compile(r"[+\-\s,]+")

_KEY_ALIASES: Mapping[str, str] = {
    # Command / Meta / Super / Win（含左右修饰键变体）
    "command": "cmd",
    "cmd": "cmd",
    "meta": "cmd",
    "super": "cmd",
    "win": "cmd",
    "windows": "cmd",
    "leftmeta": "cmd",
    "rightmeta": "cmd",
    "metaleft": "cmd",
    "metaright": "cmd",
    "meta_l": "cmd",
    "meta_r": "cmd",
    "lmeta": "cmd",
    "rmeta": "cmd",
    "commandleft": "cmd",
    "commandright": "cmd",
    "leftcommand": "cmd",
    "rightcommand": "cmd",
    "cmdleft": "cmd",
    "cmdright": "cmd",
    "leftcmd": "cmd",
    "rightcmd": "cmd",
    "super_l": "cmd",
    "super_r": "cmd",
    "leftsuper": "cmd",
    "rightsuper": "cmd",
    "superleft": "cmd",
    "superright": "cmd",
    "win_l": "cmd",
    "win_r": "cmd",
    "lwin": "cmd",
    "rwin": "cmd",
    "winleft": "cmd",
    "winright": "cmd",
    "leftwin": "cmd",
    "rightwin": "cmd",
    "windowsleft": "cmd",
    "windowsright": "cmd",
    "leftwindows": "cmd",
    "rightwindows": "cmd",
    # Control（含左右修饰键变体）
    "control": "ctrl",
    "ctrl": "ctrl",
    "leftctrl": "ctrl",
    "rightctrl": "ctrl",
    "ctrlleft": "ctrl",
    "ctrlright": "ctrl",
    "ctrl_l": "ctrl",
    "ctrl_r": "ctrl",
    "lctrl": "ctrl",
    "rctrl": "ctrl",
    "controlleft": "ctrl",
    "controlright": "ctrl",
    "leftcontrol": "ctrl",
    "rightcontrol": "ctrl",
    "control_l": "ctrl",
    "control_r": "ctrl",
    # Alt / Option（含左右修饰键变体）
    "option": "alt",
    "opt": "alt",
    "alt": "alt",
    "leftalt": "alt",
    "rightalt": "alt",
    "altleft": "alt",
    "altright": "alt",
    "alt_l": "alt",
    "alt_r": "alt",
    "lalt": "alt",
    "ralt": "alt",
    "optionleft": "alt",
    "optionright": "alt",
    "leftoption": "alt",
    "rightoption": "alt",
    "optleft": "alt",
    "optright": "alt",
    "leftopt": "alt",
    "rightopt": "alt",
    # Shift（含左右修饰键变体）
    "shift": "shift",
    "leftshift": "shift",
    "rightshift": "shift",
    "shiftleft": "shift",
    "shiftright": "shift",
    "shift_l": "shift",
    "shift_r": "shift",
    "lshift": "shift",
    "rshift": "shift",
    # Escape / Backspace / Delete
    "escape": "esc",
    "esc": "esc",
    "backspace": "backspace",
    "delete": "backspace",
    "del": "backspace",
    "forwarddelete": "backspace",
}

_EXPLICIT_WINDOWS_MODIFIERS: frozenset[str] = frozenset(
    {
        "win",
        "windows",
        "super",
        "super_l",
        "super_r",
        "leftsuper",
        "rightsuper",
        "superleft",
        "superright",
        "win_l",
        "win_r",
        "lwin",
        "rwin",
        "winleft",
        "winright",
        "leftwin",
        "rightwin",
        "windowsleft",
        "windowsright",
        "leftwindows",
        "rightwindows",
    }
)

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


def normalize_app_name_for_policy(raw: str | None) -> tuple[str, str]:
    """归一化应用名称：剥离 POSIX/Windows 路径与 `.app`/`.exe`/`.bin` 后缀，返回 `(normalized, compact)`。"""
    text = (raw or "").strip()
    if not text:
        return "", ""
    text = text.rstrip("/\\")
    parts = re.split(r"[\\/]", text)
    text = parts[-1] if parts else text
    text = _TRAILING_BUNDLE_SUFFIX_RE.sub("", text)
    normalized = _WHITESPACE_RE.sub(" ", text.strip().lower())
    compact = _COMPACT_SEP_RE.sub("", normalized)
    return normalized, compact


def _is_blocked_bundle_id(bundle_id: str | None) -> bool:
    bundle = (bundle_id or "").strip().lower()
    if not bundle:
        return False
    if any(
        bundle == entry or bundle.startswith(f"{entry}.") or bundle.startswith(f"{entry}-")
        for entry in L3_BLOCKED_BUNDLE_IDS
    ):
        return True
    return any(bundle.startswith(prefix) for prefix in _L3_BUNDLE_FAMILY_PREFIXES)


def is_l3_blocked_target(
    *,
    app_name: str | None = None,
    bundle_id: str | None = None,
    window_title: str | None = None,
) -> tuple[str, str] | None:
    """检查目标桌面应用/窗口是否命中 L3 绝对禁区；命中返回 `(reason_code, reason)`。"""
    if _is_blocked_bundle_id(bundle_id):
        return (
            "l3_protected_app_bundle",
            f"Hard-blocked L3 target app bundle '{bundle_id}' (password manager / keychain / OS security prompt).",
        )

    normalized, compact = normalize_app_name_for_policy(app_name)
    if normalized and (
        normalized in L3_BLOCKED_APP_NAMES
        or compact in _L3_COMPACT_APP_NAMES
        or any(kw in normalized or kw in compact for kw in _L3_NAME_KEYWORDS)
    ):
        return (
            "l3_protected_app_name",
            f"Hard-blocked L3 target application '{app_name}' (password manager / keychain / OS security prompt).",
        )

    title = (window_title or "").strip().lower()
    if title and any(kw in title for kw in _L3_WINDOW_TITLE_KEYWORDS):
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


def _tokenize_key_input(raw: str) -> list[str]:
    expanded = (
        raw.replace("⌘", " cmd ")
        .replace("⌥", " alt ")
        .replace("⌃", " ctrl ")
        .replace("⇧", " shift ")
        .replace("⎋", " esc ")
        .replace("⌫", " backspace ")
        .replace("⌦", " backspace ")
    )
    return [part.strip().lower() for part in _HOTKEY_SPLIT_RE.split(expanded) if part.strip()]


def normalize_key_combo(keys: Sequence[str] | str) -> str:
    """将组合键序列（或单条按键字符串）规范化为有序小写签名（支持 `+`/`-`/空白/`⌘`/`⌥`/`⌃`/`⇧` 与左右修饰键变体）。"""
    items: Sequence[str] = (keys,) if isinstance(keys, str) else keys
    seen: list[str] = []
    for raw in items:
        for token in _tokenize_key_input(raw):
            mapped = _KEY_ALIASES.get(token, token)
            if mapped not in seen:
                seen.append(mapped)
    seen.sort(key=lambda item: (_MODIFIER_ORDER.get(item, 100), item))
    return "+".join(seen)


def _check_single_hotkey_candidate(raw_tokens: Sequence[str], *, platform: str | None) -> None:
    if not raw_tokens:
        return
    normalized = normalize_key_combo(raw_tokens)
    if not normalized:
        return

    norm_platform = (platform or "").strip().lower()
    is_known_darwin = norm_platform == "darwin"

    # 仅在明确已知宿主为 darwin 且未显式声明 Win/Super 修饰键时，放行良性 Cmd+L（聚焦地址栏）。
    # 在 Windows 或平台未知时采取保守策略：同时拦截 macOS 与 Windows 全部危险热键（含 cmd+l）。
    if normalized == "cmd+l" and is_known_darwin:
        explicitly_win = any(
            token in _EXPLICIT_WINDOWS_MODIFIERS for raw in raw_tokens for token in _tokenize_key_input(raw)
        )
        if not explicitly_win:
            return

    label = BLOCKED_HOTKEY_COMBOS.get(normalized)
    if label is not None:
        raise ComputerDangerousHotkeyError(
            f"Hard-blocked destructive system shortcut: {label}.",
            details={"normalized_combo": normalized, "shortcut": label},
        )


def assert_not_blocked_hotkey(
    *,
    keys: Sequence[str] = (),
    key: str | None = None,
    modifiers: Sequence[str] = (),
    platform: str | None = None,
) -> None:
    """强制拦截跨平台破坏性系统快捷键。

    对 `keys`、`key+modifiers` 及三者联合表示全部独立校验，彻底杜绝同时传 `keys` 与 `key+modifiers` 的双字段绕过；
    当 `platform` 未知（`None`）时保守同时拦截 macOS 与 Windows 全部破坏性快捷键。
    """
    candidates: list[list[str]] = []
    key_list = [k for k in keys if k.strip()]
    mod_list = [m for m in modifiers if m.strip()]
    single_key = key.strip() if key and key.strip() else None

    if key_list:
        candidates.append(key_list)
    if single_key or mod_list:
        candidates.append([*mod_list, *([single_key] if single_key else [])])
    if key_list and (single_key or mod_list):
        candidates.append([*key_list, *mod_list, *([single_key] if single_key else [])])

    for candidate in candidates:
        _check_single_hotkey_candidate(candidate, platform=platform)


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
    "L3_BLOCKED_BUNDLE_IDS",
    "L3_BLOCKED_BUNDLE_PREFIXES",
    "ComputerToggleStore",
    "assert_not_blocked_hotkey",
    "assert_not_l3_blocked_target",
    "is_l3_blocked_target",
    "normalize_app_name_for_policy",
    "normalize_key_combo",
    "requires_l2_foreground_approval",
]
