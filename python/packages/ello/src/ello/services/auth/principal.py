# pyright: strict
"""配对 URI 编解码、Device Token 协议格式、挑战校验与鉴权主体（AuthPrincipal）定义。"""

from __future__ import annotations

import base64
import hashlib
import hmac
import re
from dataclasses import dataclass
from typing import Literal
from urllib.parse import parse_qsl, urlsplit

from ello.models.enums import ID_PREFIX_DEVICE, DeviceRole, PairingTransportHint

type AuthKind = Literal["local_admin", "device"]
type AuthRole = Literal["local_admin", "ui_client", "execution_node"]

DEVICE_TOKEN_PREFIX = "ello_dev_"  # noqa: S105  # 公开协议前缀，非敏感凭据
PAIRING_EXCHANGE_SIGN_PREFIX = "pairing_exchange_v1"
PAIRING_URI_SCHEME = "ello"
PAIRING_URI_HOST = "pair"
PAIRING_URI_VERSION = "1"

DEFAULT_ROLE_SCOPES: dict[AuthRole, tuple[str, ...]] = {
    "local_admin": ("*",),
    "ui_client": ("api:read", "api:write"),
    "execution_node": ("host:bridge", "host:artifact_upload"),
}

_URLSAFE_B64_NOPAD_RE = re.compile(r"^[A-Za-z0-9_-]+$")
_ULID_RE = re.compile(r"^[0-9A-HJKMNP-TV-Z]{26}$")
_DEVICE_SECRET_RE = re.compile(r"^[A-Za-z0-9_-]{43}$")
_PAIRING_CODE_RE = re.compile(r"^[A-Za-z0-9_-]{22}$")
_FINGERPRINT_RE = re.compile(r"^[A-Za-z0-9_-]{11}$")

_ROLE_TO_SHORT: dict[DeviceRole, str] = {
    "ui_client": "u",
    "execution_node": "n",
}
_SHORT_TO_ROLE: dict[str, DeviceRole] = {
    "u": "ui_client",
    "n": "execution_node",
}


@dataclass(frozen=True, slots=True)
class AuthPrincipal:
    """已通过鉴权的请求主体，供路由与 WebSocket 通道执行角色与权限硬隔离。"""

    kind: AuthKind
    device_id: str | None
    role: AuthRole
    scopes: tuple[str, ...]
    host_id: str | None = None

    @property
    def can_manage_control_plane(self) -> bool:
        """是否允许访问控制面管理/UI REST 与全局/会话 SSE 接口。"""
        return self.role in ("local_admin", "ui_client")

    @property
    def can_connect_host_bridge(self) -> bool:
        """是否允许接入 `WS /v1/hosts/bridge` 与节点产物路由。"""
        return self.role in ("local_admin", "execution_node")

    def to_state_dict(self) -> dict[str, object]:
        """转换为可读的 `request.state.auth_principal` 结构化字典视图。"""
        return {
            "kind": self.kind,
            "device_id": self.device_id,
            "role": self.role,
            "scopes": self.scopes,
            "host_id": self.host_id,
        }


LOCAL_ADMIN_PRINCIPAL = AuthPrincipal(
    kind="local_admin",
    device_id=None,
    role="local_admin",
    scopes=DEFAULT_ROLE_SCOPES["local_admin"],
)


def b64url_encode_nopad(data: bytes) -> str:
    """将字节序列编码为无 `=` 填充的 URL-safe Base64 字符串。"""
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def b64url_decode_nopad(value: str) -> bytes | None:
    """严格解码无填充 URL-safe Base64 字符串；包含非法字符或非规范尾部填充位时返回 None。"""
    if not value or _URLSAFE_B64_NOPAD_RE.fullmatch(value) is None:
        return None
    pad_len = (-len(value)) % 4
    if pad_len == 3:
        return None
    try:
        decoded = base64.urlsafe_b64decode((value + ("=" * pad_len)).encode("ascii"))
    except ValueError:
        return None
    # 二次规范化重编码比对，拒绝非规范末尾多余比特位（anti-malleability）
    if b64url_encode_nopad(decoded) != value:
        return None
    return decoded


def is_valid_challenge(challenge: str) -> bool:
    """校验配对交换 `challenge` 为严格 128-bit（16 字节）无填充 `base64url` 字符串（22 字符）。"""
    if len(challenge) != 22:
        return False
    raw = b64url_decode_nopad(challenge)
    return raw is not None and len(raw) == 16


def is_valid_pairing_code(code: str) -> bool:
    """校验配对码为 128-bit（22 字符）无填充 `base64url` 随机串。"""
    if _PAIRING_CODE_RE.fullmatch(code) is None:
        return False
    raw = b64url_decode_nopad(code)
    return raw is not None and len(raw) == 16


def compute_code_hash(code: str) -> str:
    """计算配对码的 SHA-256 十六进制摘要（数据库仅存储摘要，不存明文配对码）。"""
    return hashlib.sha256(code.encode("utf-8")).hexdigest()


def compute_token_hash(server_pepper: bytes, raw_secret: str) -> str:
    """使用主脑持久化 `server_pepper` 计算 Device Token 秘密段的 HMAC-SHA256 十六进制摘要。"""
    return hmac.new(server_pepper, raw_secret.encode("utf-8"), hashlib.sha256).hexdigest()


def build_device_token(device_id: str, raw_secret: str) -> str:
    """构造标准 Device Token：`ello_dev_<device_id_ulid>.<43char_urlsafe_secret>`。"""
    if not device_id.startswith(ID_PREFIX_DEVICE):
        raise ValueError(f"device_id must start with {ID_PREFIX_DEVICE!r}")
    ulid_part = device_id[len(ID_PREFIX_DEVICE) :]
    if _ULID_RE.fullmatch(ulid_part) is None:
        raise ValueError("device_id must contain a valid 26-char ULID suffix")
    if _DEVICE_SECRET_RE.fullmatch(raw_secret) is None:
        raise ValueError("raw_secret must be a 43-char urlsafe secret")
    return f"{DEVICE_TOKEN_PREFIX}{ulid_part}.{raw_secret}"


def parse_device_token(raw_token: str) -> tuple[str, str] | None:
    """解析 `ello_dev_<ulid>.<43char_secret>`，成功返回 `(device_id, raw_secret)`，非法返回 None。"""
    if not raw_token.startswith(DEVICE_TOKEN_PREFIX):
        return None
    body = raw_token[len(DEVICE_TOKEN_PREFIX) :]
    ulid_part, sep, secret_part = body.partition(".")
    if not sep or "." in secret_part:
        return None
    if _ULID_RE.fullmatch(ulid_part) is None:
        return None
    if _DEVICE_SECRET_RE.fullmatch(secret_part) is None:
        return None
    return f"{ID_PREFIX_DEVICE}{ulid_part}", secret_part


def extract_token_prefix(device_id: str) -> str:
    """提取 8 字符非敏感排障前缀（取自设备 ULID 前 8 字符，不含任何秘密段熵）。"""
    ulid_part = device_id.removeprefix(ID_PREFIX_DEVICE)
    return ulid_part[:8]


def format_code_preview(code: str) -> str:
    """生成用于界面展示的配对码短预览（不回显完整配对码原文）。"""
    if len(code) <= 8:
        return f"{code[:2]}..."
    return f"{code[:4]}...{code[-4:]}"


def build_pairing_exchange_message(
    *,
    challenge: str,
    server_id: str,
    device_id: str,
    code_sha256_hex: str,
) -> bytes:
    """构造 `POST /v1/pairing/exchange` Ed25519 签名原文。"""
    payload = f"{PAIRING_EXCHANGE_SIGN_PREFIX}|{challenge}|{server_id}|{device_id}|{code_sha256_hex}"
    return payload.encode("utf-8")


def format_pairing_uri(
    *,
    endpoint: str,
    code: str,
    fingerprint: str,
    role: DeviceRole,
    expires_unix: int,
    transport_hint: PairingTransportHint = "direct",
) -> str:
    """构造标准配对短链接 `ello://pair?v=1&e=...&c=...&fp=...&r=<u|n>&x=<unix_sec>[&m=r]`。"""
    if not endpoint.strip():
        raise ValueError("endpoint must not be empty")
    if not is_valid_pairing_code(code):
        raise ValueError("code must be a valid 128-bit urlsafe pairing code")
    if _FINGERPRINT_RE.fullmatch(fingerprint) is None:
        raise ValueError("fingerprint must be an 11-char urlsafe base64 string")
    encoded_endpoint = b64url_encode_nopad(endpoint.strip().encode("utf-8"))
    role_short = _ROLE_TO_SHORT[role]
    uri = (
        f"{PAIRING_URI_SCHEME}://{PAIRING_URI_HOST}"
        f"?v={PAIRING_URI_VERSION}"
        f"&e={encoded_endpoint}"
        f"&c={code}"
        f"&fp={fingerprint}"
        f"&r={role_short}"
        f"&x={int(expires_unix)}"
    )
    if transport_hint == "relay":
        uri += "&m=r"
    return uri


@dataclass(frozen=True, slots=True)
class ParsedPairingUri:
    """解析后的 `ello://pair?...` 配对短链接结构体。"""

    version: str
    endpoint: str
    code: str
    fingerprint: str
    role: DeviceRole
    expires_unix: int
    transport_hint: PairingTransportHint


def _decode_pairing_endpoint(raw_value: str) -> str:
    raw_endpoint = b64url_decode_nopad(raw_value)
    if raw_endpoint is None:
        raise ValueError("Invalid base64url endpoint in pairing URI")
    try:
        endpoint = raw_endpoint.decode("utf-8").strip()
    except UnicodeDecodeError as exc:
        raise ValueError("Invalid UTF-8 endpoint in pairing URI") from exc
    if not endpoint:
        raise ValueError("Empty endpoint in pairing URI")
    return endpoint


def _decode_transport_mode(mode: str | None) -> PairingTransportHint:
    if mode is None or mode == "d":
        return "direct"
    if mode == "r":
        return "relay"
    raise ValueError(f"Invalid transport mode in pairing URI: {mode!r}")


def parse_pairing_uri(uri: str) -> ParsedPairingUri:
    """解析并严格校验 `ello://pair?...` 短链接；不合法时抛出 `ValueError`。"""
    parts = urlsplit(uri.strip())
    if parts.scheme != PAIRING_URI_SCHEME or parts.netloc != PAIRING_URI_HOST or parts.path not in ("", "/"):
        raise ValueError("Invalid pairing URI scheme or host")
    params = dict(parse_qsl(parts.query, keep_blank_values=True))
    version = params.get("v", "")
    if version != PAIRING_URI_VERSION:
        raise ValueError(f"Unsupported pairing URI version: {version!r}")

    endpoint = _decode_pairing_endpoint(params.get("e", ""))
    code = params.get("c", "")
    if not is_valid_pairing_code(code):
        raise ValueError("Invalid pairing code in pairing URI")

    fingerprint = params.get("fp", "")
    if _FINGERPRINT_RE.fullmatch(fingerprint) is None:
        raise ValueError("Invalid server fingerprint in pairing URI")

    role = _SHORT_TO_ROLE.get(params.get("r", ""))
    if role is None:
        raise ValueError(f"Invalid role code in pairing URI: {params.get('r', '')!r}")

    raw_exp = params.get("x", "")
    if not raw_exp.isdigit():
        raise ValueError("Invalid expiration timestamp in pairing URI")

    return ParsedPairingUri(
        version=version,
        endpoint=endpoint,
        code=code,
        fingerprint=fingerprint,
        role=role,
        expires_unix=int(raw_exp),
        transport_hint=_decode_transport_mode(params.get("m")),
    )


__all__ = [
    "DEFAULT_ROLE_SCOPES",
    "DEVICE_TOKEN_PREFIX",
    "LOCAL_ADMIN_PRINCIPAL",
    "PAIRING_EXCHANGE_SIGN_PREFIX",
    "PAIRING_URI_HOST",
    "PAIRING_URI_SCHEME",
    "PAIRING_URI_VERSION",
    "AuthKind",
    "AuthPrincipal",
    "AuthRole",
    "ParsedPairingUri",
    "b64url_decode_nopad",
    "b64url_encode_nopad",
    "build_device_token",
    "build_pairing_exchange_message",
    "compute_code_hash",
    "compute_token_hash",
    "extract_token_prefix",
    "format_code_preview",
    "format_pairing_uri",
    "is_valid_challenge",
    "is_valid_pairing_code",
    "parse_device_token",
    "parse_pairing_uri",
]
