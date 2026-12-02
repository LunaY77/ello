# pyright: strict
"""18 类浏览器人工接管检测器（HandoffDetector）：命中即暂停并投递统一 Inbox + Session SSE。"""

from __future__ import annotations

import re
from collections.abc import Mapping
from dataclasses import dataclass
from urllib.parse import urlparse

from pydantic import JsonValue

from ello.services.inbox_v2.models import BrowserHandoffReason

from .models import HandoffCategory, HandoffDetection, RealtimeHandoffReason


@dataclass(frozen=True, slots=True)
class _HandoffSpec:
    category: HandoffCategory
    inbox_reason: BrowserHandoffReason
    realtime_reason: RealtimeHandoffReason
    instruction_template: str
    signal_keys: tuple[str, ...]
    signal_values: tuple[str, ...]
    url_patterns: tuple[re.Pattern[str], ...]
    text_patterns: tuple[re.Pattern[str], ...]


def _ci(pattern: str) -> re.Pattern[str]:
    return re.compile(pattern, re.IGNORECASE)


_HANDOFF_SPECS: tuple[_HandoffSpec, ...] = (
    # 1. Passkey / WebAuthn / FIDO2
    _HandoffSpec(
        category=HandoffCategory.PASSKEY_WEBAUTHN,
        inbox_reason="passkey",
        realtime_reason="passkey",
        instruction_template="Complete Passkey / WebAuthn biometric verification on {origin}, then click Resume.",
        signal_keys=("passkey_request", "passkeyRequest", "webauthn_prompt"),
        signal_values=("passkey", "passkey_webauthn", "webauthn", "fido2"),
        url_patterns=(_ci(r"/(?:webauthn|passkey|fido2)(?:/|$|\?)"),),
        text_patterns=(
            _ci(r"\b(?:passkey|webauthn|fido2|security\s+key|touch\s+id|face\s+id|windows\s+hello)\b"),
            _ci(r"verify\s+your\s+identity\s+with\s+(?:a\s+)?(?:passkey|biometric)"),
        ),
    ),
    # 2. OAuth / SSO / Federated Identity
    _HandoffSpec(
        category=HandoffCategory.OAUTH_SSO,
        inbox_reason="login",
        realtime_reason="login",
        instruction_template="Complete OAuth / SSO sign-in consent on {origin}, then click Resume.",
        signal_keys=("oauth_prompt", "sso_redirect"),
        signal_values=("oauth", "oauth_sso", "sso", "saml"),
        url_patterns=(
            _ci(r"accounts\.google\.com/(?:o/oauth2|signin|v3/signin)"),
            _ci(r"github\.com/login/oauth/authorize"),
            _ci(r"login\.microsoftonline\.com/"),
            _ci(r"\.okta\.com/(?:oauth2|app/|login)"),
            _ci(r"/oauth2?/(?:authorize|consent)|/saml2?/(?:sso|login)"),
        ),
        text_patterns=(
            _ci(r"\b(?:single\s+sign-?on|continue\s+with\s+(?:google|github|microsoft|okta|sso))\b"),
            _ci(r"authorize\s+application|grant\s+oauth\s+access"),
        ),
    ),
    # 3. 2FA / MFA / OTP
    _HandoffSpec(
        category=HandoffCategory.TWO_FACTOR_OTP,
        inbox_reason="2fa",
        realtime_reason="login",
        instruction_template="Enter your 2FA / OTP verification code on {origin}, then click Resume.",
        signal_keys=("otp_required", "two_factor_prompt"),
        signal_values=("2fa", "two_factor_otp", "mfa", "otp", "totp"),
        url_patterns=(_ci(r"/(?:2fa|mfa|two-factor|otp|verify-code)(?:/|$|\?)"),),
        text_patterns=(
            _ci(
                r"\b(?:two-?factor|2fa|multi-?factor|mfa|authenticator\s+app|one-?time\s+(?:code|passcode|password))\b"
            ),
            _ci(r"\b(?:enter\s+(?:the\s+)?6-?digit\s+code|verification\s+code|sms\s+code)\b"),
        ),
    ),
    # 4. CAPTCHA / Cloudflare Turnstile / Anti-Bot
    _HandoffSpec(
        category=HandoffCategory.CAPTCHA_TURNSTILE,
        inbox_reason="captcha",
        realtime_reason="captcha",
        instruction_template="Complete the CAPTCHA / human verification challenge on {origin}, then click Resume.",
        signal_keys=("captcha_detected", "turnstile_challenge"),
        signal_values=("captcha", "captcha_turnstile", "recaptcha", "hcaptcha", "turnstile"),
        url_patterns=(
            _ci(r"/cdn-cgi/challenge-platform"),
            _ci(r"challenges\.cloudflare\.com"),
            _ci(r"(?:recaptcha|hcaptcha|arkoselabs|funcaptcha)"),
        ),
        text_patterns=(
            _ci(r"\b(?:recaptcha|hcaptcha|cloudflare\s+turnstile|captcha|arkose)\b"),
            _ci(
                r"verify\s+you\s+are\s+human|i['’]?m\s+not\s+a\s+robot|checking\s+if\s+the\s+site\s+connection\s+is\s+secure"
            ),
        ),
    ),
    # 5. Payment / Checkout / 3DS
    _HandoffSpec(
        category=HandoffCategory.PAYMENT_CHECKOUT,
        inbox_reason="payment",
        realtime_reason="payment",
        instruction_template="Review and confirm payment / checkout details on {origin}, then click Resume.",
        signal_keys=("payment_checkout", "payment_request"),
        signal_values=("payment", "payment_checkout", "checkout", "3ds", "billing"),
        url_patterns=(
            _ci(r"checkout\.stripe\.com"),
            _ci(r"paypal\.com/(?:checkoutnow|cgi-bin/webscr)"),
            _ci(r"/(?:checkout|payment|billing/pay|3d-?secure)(?:/|$|\?)"),
        ),
        text_patterns=(
            _ci(r"\b(?:credit\s+card\s+number|card\s+number|cvv|cvc|3d\s+secure|complete\s+purchase|pay\s+now)\b"),
            _ci(r"\b(?:apple\s+pay|google\s+pay|stripe\s+checkout|place\s+order)\b"),
        ),
    ),
    # 6. OS File Picker
    _HandoffSpec(
        category=HandoffCategory.FILE_PICKER,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template=(
            "Select the local file in the file picker on {origin} (or supply an upload path), then click Resume."
        ),
        signal_keys=("file_chooser_opened", "fileChooserOpened"),
        signal_values=("file_picker", "file_chooser", "browser_file_chooser_opened"),
        url_patterns=(),
        text_patterns=(_ci(r"browser_file_chooser_opened|native\s+file\s+(?:chooser|picker)\s+opened"),),
    ),
    # 7. OS Permission: Notifications
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_NOTIFICATIONS,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template="Respond to the browser notifications permission prompt on {origin}, then click Resume.",
        signal_keys=("permission_notifications",),
        signal_values=("notifications", "os_permission_notifications"),
        url_patterns=(),
        text_patterns=(_ci(r"wants\s+to\s+show\s+notifications|permission_prompt:\s*notifications"),),
    ),
    # 8. OS Permission: Geolocation
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_GEOLOCATION,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template="Respond to the browser geolocation permission prompt on {origin}, then click Resume.",
        signal_keys=("permission_geolocation",),
        signal_values=("location", "geolocation", "os_permission_geolocation"),
        url_patterns=(),
        text_patterns=(_ci(r"wants\s+to\s+know\s+your\s+location|permission_prompt:\s*(?:geo)?location"),),
    ),
    # 9. OS Permission: Camera
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_CAMERA,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template="Respond to the camera access permission prompt on {origin}, then click Resume.",
        signal_keys=("permission_camera",),
        signal_values=("camera", "os_permission_camera"),
        url_patterns=(),
        text_patterns=(_ci(r"wants\s+to\s+use\s+your\s+camera|permission_prompt:\s*camera"),),
    ),
    # 10. OS Permission: Microphone
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_MICROPHONE,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template="Respond to the microphone access permission prompt on {origin}, then click Resume.",
        signal_keys=("permission_microphone",),
        signal_values=("microphone", "os_permission_microphone"),
        url_patterns=(),
        text_patterns=(_ci(r"wants\s+to\s+use\s+your\s+microphone|permission_prompt:\s*microphone"),),
    ),
    # 11. OS Permission: Clipboard
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_CLIPBOARD,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template="Respond to the clipboard access permission prompt on {origin}, then click Resume.",
        signal_keys=("permission_clipboard",),
        signal_values=("clipboard", "clipboard_read", "os_permission_clipboard"),
        url_patterns=(),
        text_patterns=(
            _ci(r"see\s+text\s+and\s+images\s+copied\s+to\s+the\s+clipboard|permission_prompt:\s*clipboard"),
        ),
    ),
    # 12. OS Permission: USB / Bluetooth / HID / Serial
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_USB_BLUETOOTH,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template=(
            "Approve or dismiss the USB / Bluetooth hardware device chooser on {origin}, then click Resume."
        ),
        signal_keys=("permission_usb", "permission_bluetooth"),
        signal_values=("usb", "bluetooth", "hid", "serial", "os_permission_usb_bluetooth"),
        url_patterns=(),
        text_patterns=(
            _ci(r"wants\s+to\s+connect\s+to\s+a\s+(?:usb|bluetooth|hid|serial)\s+device"),
            _ci(r"permission_prompt:\s*(?:usb|bluetooth|hid|serial)"),
        ),
    ),
    # 13. OS Permission: Local Network / Screen Share / MIDI
    _HandoffSpec(
        category=HandoffCategory.OS_PERMISSION_LOCAL_NETWORK,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template=(
            "Respond to the local network / screen sharing permission prompt on {origin}, then click Resume."
        ),
        signal_keys=("permission_local_network", "permission_screen_share"),
        signal_values=(
            "local_network_access",
            "screen_share",
            "midi",
            "permission_prompt",
            "os_permission_local_network",
        ),
        url_patterns=(),
        text_patterns=(
            _ci(
                r"local\s+network\s+access|choose\s+what\s+to\s+share|permission_prompt:\s*(?:local_network|screen_share|midi)"
            ),
        ),
    ),
    # 14. Password Manager / Credential Save Dialog
    _HandoffSpec(
        category=HandoffCategory.PASSWORD_MANAGER_DIALOG,
        inbox_reason="login",
        realtime_reason="login",
        instruction_template="Handle the password manager / credential autofill dialog on {origin}, then click Resume.",
        signal_keys=("password_manager_dialog", "credential_prompt"),
        signal_values=("password_manager", "password_manager_dialog", "autofill_password"),
        url_patterns=(),
        text_patterns=(
            _ci(r"\b(?:save\s+password\??|unlock\s+(?:1password|bitwarden|keychain|vault)|use\s+saved\s+password)\b"),
            _ci(r"password\s+manager\s+(?:dialog|prompt)"),
        ),
    ),
    # 15. Login / Credential Wall
    _HandoffSpec(
        category=HandoffCategory.LOGIN_WALL,
        inbox_reason="login",
        realtime_reason="login",
        instruction_template="Sign in to {origin} manually in the browser tab, then click Resume.",
        signal_keys=("login_required", "auth_wall"),
        signal_values=("login", "login_wall", "auth_required"),
        url_patterns=(_ci(r"/(?:login|signin|sign-in|auth/login)(?:/|$|\?)"),),
        text_patterns=(
            _ci(r"\b(?:sign\s+in\s+to\s+continue|please\s+log\s+in\s+to\s+continue|session\s+expired.*sign\s+in)\b"),
        ),
    ),
    # 16. Native Print / External Protocol Dialog
    _HandoffSpec(
        category=HandoffCategory.NATIVE_DIALOG_PRINT,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template=(
            "Handle the native print or external application launch dialog on {origin}, then click Resume."
        ),
        signal_keys=("blocked_print", "blockedPrint", "external_protocol"),
        signal_values=("print", "native_dialog_print", "external_protocol", "protocol_handler"),
        url_patterns=(),
        text_patterns=(_ci(r"blocked_print|window\.print\(\)\s+blocked|open\s+external\s+application\s+handler"),),
    ),
    # 17. TLS Client Certificate / Interstitial
    _HandoffSpec(
        category=HandoffCategory.CERTIFICATE_CLIENT_AUTH,
        inbox_reason="permission",
        realtime_reason="permission",
        instruction_template=(
            "Select the TLS client certificate or confirm security warning on {origin}, then click Resume."
        ),
        signal_keys=("client_cert_prompt", "certificate_error"),
        signal_values=("client_cert", "certificate_client_auth", "mtls", "cert_interstitial"),
        url_patterns=(),
        text_patterns=(
            _ci(
                r"select\s+a\s+certificate|err_cert_|your\s+connection\s+is\s+not\s+private|client\s+certificate\s+required"
            ),
        ),
    ),
    # 18. Explicit Manual Takeover / Human-in-Control
    _HandoffSpec(
        category=HandoffCategory.MANUAL_TAKEOVER,
        inbox_reason="other",
        realtime_reason="other",
        instruction_template="Human control is active on {origin}; finish your edits and click Resume when ready.",
        signal_keys=("manual_takeover", "user_in_control"),
        signal_values=("manual_takeover", "user_in_control", "human_takeover"),
        url_patterns=(),
        text_patterns=(_ci(r"manual_takeover|user_in_control|EGO_TASK_SPACE_USER_IN_CONTROL"),),
    ),
)

HANDOFF_CATEGORIES: tuple[HandoffCategory, ...] = tuple(spec.category for spec in _HANDOFF_SPECS)


def extract_origin(url: str | None) -> str:
    """提取 URL 的 `scheme://host[:port]` Origin（脱敏剥离路径与查询串）。"""
    if not url or not url.strip():
        return "about:blank"
    parsed = urlparse(url.strip())
    if parsed.scheme and parsed.netloc:
        return f"{parsed.scheme}://{parsed.netloc}"
    if parsed.scheme:
        return f"{parsed.scheme}:{parsed.path or 'blank'}"
    return "about:blank"


class HandoffDetector:
    """18 类人工接管边界检测器：同时支持结构化驱动信号与页面 URL/标题/快照/报错文本检测。"""

    def __init__(self) -> None:
        self._specs = _HANDOFF_SPECS

    @property
    def supported_categories(self) -> tuple[HandoffCategory, ...]:
        """返回完整 18 类受支持的人工接管分类枚举。"""
        return HANDOFF_CATEGORIES

    def _build_detection(self, spec: _HandoffSpec, *, origin: str, signal: str) -> HandoffDetection:
        return HandoffDetection(
            category=spec.category,
            inbox_reason=spec.inbox_reason,
            realtime_reason=spec.realtime_reason,
            origin=origin,
            matched_signal=signal,
            instruction=spec.instruction_template.format(origin=origin),
        )

    def _match_signals(self, signals: Mapping[str, JsonValue], origin: str) -> HandoffDetection | None:
        if not signals:
            return None

        # 优先匹配显式分类键 handoff_category / permission_prompt / permissionPrompt
        explicit_values: list[str] = []
        for meta_key in ("handoff_category", "permission_prompt", "permissionPrompt"):
            val = signals.get(meta_key)
            if isinstance(val, str) and val.strip():
                explicit_values.append(val.strip().lower())

        for spec in self._specs:
            for val in explicit_values:
                if val == spec.category.value or val in spec.signal_values:
                    return self._build_detection(spec, origin=origin, signal=f"signal:{val}")

        # 其次匹配特定布尔/字符串信号键
        for spec in self._specs:
            for key in spec.signal_keys:
                raw_val = signals.get(key)
                if raw_val:
                    return self._build_detection(spec, origin=origin, signal=f"signal:{key}")

        return None

    def _match_url(self, url: str, origin: str) -> HandoffDetection | None:
        parsed_url = urlparse(url.strip()) if url else None
        if parsed_url is None or not parsed_url.netloc:
            return None
        clean_url = f"{parsed_url.scheme}://{parsed_url.netloc}{parsed_url.path}"
        for spec in self._specs:
            if any(pat.search(clean_url) for pat in spec.url_patterns):
                return self._build_detection(spec, origin=origin, signal=f"url:{spec.category.value}")
        return None

    def _match_text(self, combined_text: str, origin: str) -> HandoffDetection | None:
        if not combined_text:
            return None
        for spec in self._specs:
            if any(pat.search(combined_text) for pat in spec.text_patterns):
                return self._build_detection(spec, origin=origin, signal=f"content:{spec.category.value}")
        return None

    def detect(
        self,
        *,
        url: str = "",
        title: str = "",
        snapshot_text: str = "",
        output_text: str = "",
        error_text: str = "",
        signals: Mapping[str, JsonValue] | None = None,
    ) -> HandoffDetection | None:
        """执行 18 类接管边界检测；命中即返回结构化 `HandoffDetection`，否则返回 None。"""
        origin = extract_origin(url)
        if signals:
            signal_hit = self._match_signals(signals, origin)
            if signal_hit is not None:
                return signal_hit

        url_hit = self._match_url(url, origin)
        if url_hit is not None:
            return url_hit

        combined_text = "\n".join(part for part in (title, snapshot_text, output_text, error_text) if part)
        return self._match_text(combined_text, origin)


__all__ = [
    "HANDOFF_CATEGORIES",
    "HandoffDetector",
    "extract_origin",
]
