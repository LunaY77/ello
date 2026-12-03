# pyright: strict
"""输出脱敏正则规则集、敏感键名集合与动态敏感凭据注册表。"""

from __future__ import annotations

import re
import threading
from collections import OrderedDict
from collections.abc import Iterable, Mapping, Sequence
from functools import lru_cache
from typing import Protocol, cast
from urllib.parse import quote, quote_plus

REDACTED = "[REDACTED]"

MAX_RECURSION_DEPTH = 32
DEFAULT_MAX_SECRETS = 1024
DEFAULT_MIN_SECRET_LENGTH = 4

# PEM 私钥块（覆盖 RSA/EC/OPENSSH/PKCS8/PGP 等常见格式）
PEM_PRIVATE_KEY_RE = re.compile(
    r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----"
)

# URL 查询参数或片段中的敏感键值（兼容 HTML 转义的 &amp;）
URL_QUERY_SECRET_RE = re.compile(
    r"(?i)([?&#]|&amp;)"
    r"(token|code|key|api_key|apikey|access_token|refresh_token|id_token|auth_token|"
    r"session_token|client_secret|secret|password|passwd|pwd|credential|signature|sig)"
    r"=([^&#\s\"'<>)\]}]+)"
)

# URL 中的 user:password@host 嵌入式凭据
URL_USERINFO_RE = re.compile(r"(https?|wss?|ftp)://([^/\s:@\"']+):([^/\s@\"']+)@")

# 文本/日志中整行 HTTP 敏感头（Authorization / Proxy-Authorization / Cookie / Set-Cookie / X-Api-Key 等）
HEADER_LINE_RE = re.compile(
    r"(?im)^([ \t]*['\"]?"
    r"(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)"
    r"['\"]?[ \t]*:[ \t]*)(.+)$"
)

# 行内引号包裹的敏感头（如 curl -H "Authorization: Bearer xxx"）
QUOTED_HEADER_RE = re.compile(
    r"(?i)(['\"])"
    r"((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)"
    r"([^'\"]+?)\1"
)

# 原始 JSON 文本中的敏感头或密钥字段（刻意排除协议字段 code/key）
JSON_HEADER_SECRET_RE = re.compile(
    r"(?i)(\"(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|"
    r"x-auth-token|x-access-token|api_key|apikey|access_token|refresh_token|"
    r"id_token|auth_token|session_token|client_secret|private_key|secret_key|"
    r"password|passwd)\"[ \t]*:[ \t]*\")([^\"\\]*(?:\\.[^\"\\]*)*)(\")"
)

# 日志中非行首的明文敏感头（如 "[INFO] Set-Cookie: sid=abc; HttpOnly"）
INLINE_HEADER_RE = re.compile(
    r"(?i)(?<=\s)((?:authorization|proxy-authorization|cookie|set-cookie|"
    r"x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)([^\r\n'\"]+)"
)

# 环境变量或配置文件风格的敏感赋值（如 OPENAI_API_KEY=...）
ENV_ASSIGNMENT_RE = re.compile(
    r"(?i)\b([A-Z0-9_]*(?:API_KEY|ACCESS_TOKEN|REFRESH_TOKEN|SECRET_KEY|CLIENT_SECRET|"
    r"AUTH_TOKEN|PRIVATE_KEY|PASSWORD|PASSWD))[ \t]*=[ \t]*"
    r"(?:\"([^\"\n]+)\"|'([^'\n]+)'|([^\s'\"&;,)}\]]+))"
)

# Bearer / Basic 认证令牌
BEARER_BASIC_RE = re.compile(r"(?i)\b(Bearer|Basic)[ \t]+([A-Za-z0-9._~+/=-]{8,})")

# 标准三段式 JWT（eyJ...）
JWT_RE = re.compile(r"\beyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\b")

# 常见云服务与模型供应商 API Key / Token 模式
API_KEY_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"\bsk-ant-(?:api\d+-)?[A-Za-z0-9_-]{20,}\b"),
    re.compile(r"\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}\b"),
    re.compile(r"\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b"),
    re.compile(r"\bgithub_pat_[A-Za-z0-9_]{22,}\b"),
    re.compile(r"\bAIza[0-9A-Za-z_-]{35}\b"),
    re.compile(r"\b(?:AKIA|ASIA)[0-9A-Z]{16}\b"),
    re.compile(r"\bxox[baprs]-[0-9A-Za-z-]{10,}\b"),
    re.compile(r"\b(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{16,}\b"),
)

# 字典键名归一化后直接判定为敏感字段的集合（避免误伤协议字段 code / key）
SENSITIVE_MAPPING_KEYS: frozenset[str] = frozenset(
    {
        "authorization",
        "proxy_authorization",
        "cookie",
        "set_cookie",
        "x_api_key",
        "x_auth_token",
        "x_access_token",
        "api_key",
        "apikey",
        "access_token",
        "refresh_token",
        "id_token",
        "auth_token",
        "session_token",
        "client_secret",
        "secret",
        "secret_key",
        "private_key",
        "password",
        "passwd",
        "pwd",
    }
)

READBACK_SENSITIVE_KEYS: frozenset[str] = frozenset({"value", "text", "content", "output"})


class SecretRegistry(Protocol):
    """动态敏感凭据注册表协议；由调用方注入密钥源以便脱敏管线实时屏蔽。"""

    def get_secrets(self) -> Sequence[str]:
        """返回当前需要屏蔽的明文凭据列表。"""
        ...


class InMemorySecretRegistry:
    """线程安全、有界容量的内存敏感凭据注册表（LRU 淘汰）。"""

    def __init__(
        self,
        initial: Iterable[str] = (),
        *,
        max_secrets: int = DEFAULT_MAX_SECRETS,
        min_length: int = DEFAULT_MIN_SECRET_LENGTH,
    ) -> None:
        if max_secrets < 1:
            raise ValueError("max_secrets must be >= 1")
        if min_length < 1:
            raise ValueError("min_length must be >= 1")
        self._max_secrets = max_secrets
        self._min_length = min_length
        self._lock = threading.Lock()
        self._secrets: OrderedDict[str, None] = OrderedDict()
        for item in initial:
            self.register(item)

    def register(self, secret: str) -> bool:
        """注册单条敏感凭据；空值或短于最小长度时忽略并返回 False。"""
        if len(secret) < self._min_length:
            return False
        with self._lock:
            if secret in self._secrets:
                self._secrets.move_to_end(secret)
                return True
            self._secrets[secret] = None
            while len(self._secrets) > self._max_secrets:
                self._secrets.popitem(last=False)
            return True

    def unregister(self, secret: str) -> bool:
        """移除已注册的敏感凭据。"""
        with self._lock:
            if secret not in self._secrets:
                return False
            del self._secrets[secret]
            return True

    def clear(self) -> None:
        """清空全部已注册凭据。"""
        with self._lock:
            self._secrets.clear()

    def get_secrets(self) -> tuple[str, ...]:
        """返回当前活跃凭据的只读快照。"""
        with self._lock:
            return tuple(self._secrets.keys())

    def __len__(self) -> int:
        with self._lock:
            return len(self._secrets)


def normalize_key(key: str) -> str:
    """将字段键名归一化为小写下划线形式。"""
    return key.strip().lower().replace("-", "_")


def _percent_encoded_pattern(encoded: str) -> re.Pattern[str]:
    """构造对百分号十六进制大小写不敏感的匹配正则（兼容 %2f 与 %2F）。"""
    parts: list[str] = []
    idx = 0
    length = len(encoded)
    while idx < length:
        char = encoded[idx]
        if char == "%" and idx + 2 < length:
            hex_part = encoded[idx + 1 : idx + 3]
            parts.append(f"%(?i:{re.escape(hex_part)})")
            idx += 3
        else:
            parts.append(re.escape(char))
            idx += 1
    return re.compile("".join(parts))


@lru_cache(maxsize=64)
def expand_secret_variants(
    secrets: tuple[str, ...],
    min_length: int,
) -> tuple[tuple[str, re.Pattern[str] | None], ...]:
    """将动态凭据展开为原文及 URL 编码形态，并按长度降序排列与有界缓存编译结果。"""
    raw_candidates: set[str] = set()
    encoded_candidates: set[str] = set()
    for secret in secrets:
        if len(secret) < min_length:
            continue
        raw_candidates.add(secret)
        quoted = quote(secret, safe="")
        quoted_plus = quote_plus(secret)
        if quoted != secret:
            encoded_candidates.add(quoted)
        if quoted_plus != secret and quoted_plus != quoted:
            encoded_candidates.add(quoted_plus)

    ordered_raw = sorted(raw_candidates, key=len, reverse=True)
    ordered_encoded = sorted(encoded_candidates, key=len, reverse=True)
    items: list[tuple[str, re.Pattern[str] | None]] = [(item, None) for item in ordered_raw]
    items.extend((item, _percent_encoded_pattern(item)) for item in ordered_encoded)
    items.sort(key=lambda pair: len(pair[0]), reverse=True)
    return tuple(items)


def extract_meta_secrets(meta: Mapping[str, object] | None) -> tuple[str, ...]:
    """从工具调用元数据提取临时附加的明文凭据列表。"""
    if not meta:
        return ()
    raw = meta.get("extra_secrets")
    if isinstance(raw, str):
        return (raw,)
    if isinstance(raw, Sequence) and not isinstance(raw, (bytes, bytearray)):
        seq = cast(Sequence[object], raw)
        return tuple(item for item in seq if isinstance(item, str))
    return ()


def is_sensitive_readback(meta: Mapping[str, object] | None) -> bool:
    """判断工具元数据是否标记为密码输入或敏感回读场景。"""
    if not meta:
        return False
    input_type = meta.get("input_type")
    if isinstance(input_type, str) and input_type.strip().lower() == "password":
        return True
    return meta.get("is_password") is True or meta.get("sensitive") is True


def extract_sensitive_fields(meta: Mapping[str, object] | None) -> frozenset[str]:
    """提取工具元数据声明的额外敏感字段键名集合。"""
    if not meta:
        return frozenset()
    raw = meta.get("redacted_fields")
    if isinstance(raw, Sequence) and not isinstance(raw, (str, bytes, bytearray)):
        seq = cast(Sequence[object], raw)
        return frozenset(normalize_key(item) for item in seq if isinstance(item, str))
    return frozenset()
