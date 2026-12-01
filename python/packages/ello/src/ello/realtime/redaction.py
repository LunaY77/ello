# pyright: strict
"""输出脱敏管线：剥离 URL 敏感查询参数、认证 Header、常见密钥模式与动态注册凭据。"""

from __future__ import annotations

import re
import threading
from collections import OrderedDict
from collections.abc import Iterable, Mapping, Sequence
from functools import lru_cache
from typing import Protocol, cast, overload
from urllib.parse import quote, quote_plus

from loguru import logger
from pydantic import JsonValue

REDACTED = "[REDACTED]"

_MAX_RECURSION_DEPTH = 32
_DEFAULT_MAX_SECRETS = 1024
_DEFAULT_MIN_SECRET_LENGTH = 4

# PEM 私钥块（覆盖 RSA/EC/OPENSSH/PKCS8/PGP 等常见格式）
_PEM_PRIVATE_KEY_RE = re.compile(
    r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----"
)

# URL 查询参数或片段中的敏感键值（兼容 HTML 转义的 &amp;）
_URL_QUERY_SECRET_RE = re.compile(
    r"(?i)([?&#]|&amp;)"
    r"(token|code|key|api_key|apikey|access_token|refresh_token|id_token|auth_token|"
    r"session_token|client_secret|secret|password|passwd|pwd|credential|signature|sig)"
    r"=([^&#\s\"'<>)\]}]+)"
)

# URL 中的 user:password@host 嵌入式凭据
_URL_USERINFO_RE = re.compile(r"(https?|wss?|ftp)://([^/\s:@\"']+):([^/\s@\"']+)@")

# 文本/日志中整行 HTTP 敏感头（Authorization / Proxy-Authorization / Cookie / Set-Cookie / X-Api-Key 等）
_HEADER_LINE_RE = re.compile(
    r"(?im)^([ \t]*['\"]?"
    r"(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)"
    r"['\"]?[ \t]*:[ \t]*)(.+)$"
)

# 行内引号包裹的敏感头（如 curl -H "Authorization: Bearer xxx"）
_QUOTED_HEADER_RE = re.compile(
    r"(?i)(['\"])"
    r"((?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)"
    r"([^'\"]+?)\1"
)

# 原始 JSON 文本中的敏感头或密钥字段（如 '{"X-Api-Key": "secret"}'，刻意排除协议字段 code/key）
_JSON_HEADER_SECRET_RE = re.compile(
    r"(?i)(\"(?:authorization|proxy-authorization|cookie|set-cookie|x-api-key|"
    r"x-auth-token|x-access-token|api_key|apikey|access_token|refresh_token|"
    r"id_token|auth_token|session_token|client_secret|private_key|secret_key|"
    r"password|passwd)\"[ \t]*:[ \t]*\")([^\"\\]*(?:\\.[^\"\\]*)*)(\")"
)

# 日志中非行首的明文敏感头（如 "[INFO] Set-Cookie: sid=abc; HttpOnly"）
_INLINE_HEADER_RE = re.compile(
    r"(?i)(?<=\s)((?:authorization|proxy-authorization|cookie|set-cookie|"
    r"x-api-key|x-auth-token|x-access-token)[ \t]*:[ \t]*)([^\r\n'\"]+)"
)

# 环境变量或配置文件风格的敏感赋值（如 OPENAI_API_KEY=...）
_ENV_ASSIGNMENT_RE = re.compile(
    r"(?i)\b([A-Z0-9_]*(?:API_KEY|ACCESS_TOKEN|REFRESH_TOKEN|SECRET_KEY|CLIENT_SECRET|"
    r"AUTH_TOKEN|PRIVATE_KEY|PASSWORD|PASSWD))[ \t]*=[ \t]*"
    r"(?:\"([^\"\n]+)\"|'([^'\n]+)'|([^\s'\"&;,)}\]]+))"
)

# Bearer / Basic 认证令牌
_BEARER_BASIC_RE = re.compile(r"(?i)\b(Bearer|Basic)[ \t]+([A-Za-z0-9._~+/=-]{8,})")

# 标准三段式 JWT（eyJ...）
_JWT_RE = re.compile(r"\beyJ[A-Za-z0-9_-]{6,}\.eyJ[A-Za-z0-9_-]{6,}\.[A-Za-z0-9_-]{6,}\b")

# 常见云服务与模型供应商 API Key / Token 模式
_API_KEY_PATTERNS: tuple[re.Pattern[str], ...] = (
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
_SENSITIVE_MAPPING_KEYS: frozenset[str] = frozenset(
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


_READBACK_SENSITIVE_KEYS: frozenset[str] = frozenset({"value", "text", "content", "output"})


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
        max_secrets: int = _DEFAULT_MAX_SECRETS,
        min_length: int = _DEFAULT_MIN_SECRET_LENGTH,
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


def _normalize_key(key: str) -> str:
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
def _expand_secret_variants(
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


def _extract_meta_secrets(meta: Mapping[str, object] | None) -> tuple[str, ...]:
    if not meta:
        return ()
    raw = meta.get("extra_secrets")
    if isinstance(raw, str):
        return (raw,)
    if isinstance(raw, Sequence) and not isinstance(raw, (bytes, bytearray)):
        seq = cast(Sequence[object], raw)
        return tuple(item for item in seq if isinstance(item, str))
    return ()


def _is_sensitive_readback(meta: Mapping[str, object] | None) -> bool:
    if not meta:
        return False
    input_type = meta.get("input_type")
    if isinstance(input_type, str) and input_type.strip().lower() == "password":
        return True
    return meta.get("is_password") is True or meta.get("sensitive") is True


def _extract_sensitive_fields(meta: Mapping[str, object] | None) -> frozenset[str]:
    if not meta:
        return frozenset()
    raw = meta.get("redacted_fields")
    if isinstance(raw, Sequence) and not isinstance(raw, (str, bytes, bytearray)):
        seq = cast(Sequence[object], raw)
        return frozenset(_normalize_key(item) for item in seq if isinstance(item, str))
    return frozenset()


class SecretRedactor:
    """统一敏感信息脱敏器，支持静态模式识别、动态凭据注册表与递归结构化清洗。"""

    def __init__(
        self,
        registry: SecretRegistry | None = None,
        *,
        replacement: str = REDACTED,
        min_secret_length: int = _DEFAULT_MIN_SECRET_LENGTH,
    ) -> None:
        if not replacement:
            raise ValueError("replacement must not be empty")
        if min_secret_length < 1:
            raise ValueError("min_secret_length must be >= 1")
        self._registry = registry
        self._replacement = replacement
        self._min_secret_length = min_secret_length

    @property
    def registry(self) -> SecretRegistry | None:
        """当前绑定的动态敏感凭据注册表。"""
        return self._registry

    @property
    def replacement(self) -> str:
        """替换敏感内容使用的脱敏占位符。"""
        return self._replacement

    def _collect_secrets(self, extra_secrets: Sequence[str]) -> tuple[str, ...]:
        registered = tuple(self._registry.get_secrets()) if self._registry is not None else ()
        if not extra_secrets:
            return registered
        return (*registered, *extra_secrets)

    def _apply_registered_secrets(self, text: str, secrets: tuple[str, ...]) -> str:
        if not secrets or not text:
            return text
        result = text
        for literal, encoded_pattern in _expand_secret_variants(secrets, self._min_secret_length):
            if encoded_pattern is None:
                result = result.replace(literal, self._replacement)
            else:
                result = encoded_pattern.sub(self._replacement, result)
        return result

    def redact_text(self, text: str, *, extra_secrets: Sequence[str] = ()) -> str:
        """对纯文本执行全量敏感信息脱敏，按固定顺序剥离私钥、动态凭据、URL、Header 与常见 Token。"""
        if not text:
            return text
        rep = self._replacement
        result = _PEM_PRIVATE_KEY_RE.sub(rep, text)
        result = self._apply_registered_secrets(result, self._collect_secrets(extra_secrets))
        result = _URL_USERINFO_RE.sub(rf"\1://\2:{rep}@", result)
        result = _URL_QUERY_SECRET_RE.sub(rf"\1\2={rep}", result)
        result = _QUOTED_HEADER_RE.sub(rf"\1\2{rep}\1", result)
        result = _JSON_HEADER_SECRET_RE.sub(rf"\1{rep}\3", result)
        result = _HEADER_LINE_RE.sub(rf"\1{rep}", result)
        result = _INLINE_HEADER_RE.sub(rf"\1{rep}", result)
        result = _ENV_ASSIGNMENT_RE.sub(rf"\1={rep}", result)
        result = _BEARER_BASIC_RE.sub(rf"\1 {rep}", result)
        result = _JWT_RE.sub(rep, result)
        for pattern in _API_KEY_PATTERNS:
            result = pattern.sub(rep, result)
        return result

    def _redact_sensitive_list(
        self,
        items: list[JsonValue],
        *,
        extra_secrets: Sequence[str],
        extra_sensitive_keys: frozenset[str],
        depth: int,
    ) -> list[JsonValue]:
        if depth > _MAX_RECURSION_DEPTH:
            return [self._replacement]
        cleaned: list[JsonValue] = []
        for item in items:
            if isinstance(item, str) and item:
                cleaned.append(self._replacement)
            elif isinstance(item, list):
                cleaned.append(
                    self._redact_sensitive_list(
                        item,
                        extra_secrets=extra_secrets,
                        extra_sensitive_keys=extra_sensitive_keys,
                        depth=depth + 1,
                    )
                )
            else:
                cleaned.append(
                    self._redact_recursive(
                        item,
                        extra_secrets=extra_secrets,
                        extra_sensitive_keys=extra_sensitive_keys,
                        depth=depth + 1,
                    )
                )
        return cleaned

    def _redact_mapping(
        self,
        mapping: Mapping[str, JsonValue],
        *,
        extra_secrets: Sequence[str],
        extra_sensitive_keys: frozenset[str],
        depth: int,
    ) -> dict[str, JsonValue]:
        cleaned: dict[str, JsonValue] = {}
        sensitive_keys = (
            _SENSITIVE_MAPPING_KEYS | extra_sensitive_keys if extra_sensitive_keys else _SENSITIVE_MAPPING_KEYS
        )
        secrets_snapshot = self._collect_secrets(extra_secrets)
        for key, value in mapping.items():
            safe_key = self._apply_registered_secrets(key, secrets_snapshot)
            normalized = _normalize_key(key)
            if normalized in sensitive_keys and isinstance(value, str) and value:
                cleaned[safe_key] = self._replacement
            elif normalized in sensitive_keys and isinstance(value, list):
                cleaned[safe_key] = self._redact_sensitive_list(
                    value,
                    extra_secrets=extra_secrets,
                    extra_sensitive_keys=extra_sensitive_keys,
                    depth=depth,
                )
            else:
                cleaned[safe_key] = self._redact_recursive(
                    value,
                    extra_secrets=extra_secrets,
                    extra_sensitive_keys=extra_sensitive_keys,
                    depth=depth + 1,
                )
        return cleaned

    def _redact_recursive(
        self,
        value: JsonValue,
        *,
        extra_secrets: Sequence[str],
        extra_sensitive_keys: frozenset[str],
        depth: int,
    ) -> JsonValue:
        if depth > _MAX_RECURSION_DEPTH:
            logger.warning("脱敏递归深度超过上限 {}，触发安全截断", _MAX_RECURSION_DEPTH)
            return self._replacement
        if isinstance(value, str):
            return self.redact_text(value, extra_secrets=extra_secrets)
        if isinstance(value, Mapping):
            return self._redact_mapping(
                value,
                extra_secrets=extra_secrets,
                extra_sensitive_keys=extra_sensitive_keys,
                depth=depth,
            )
        if isinstance(value, list):
            return [
                self._redact_recursive(
                    item,
                    extra_secrets=extra_secrets,
                    extra_sensitive_keys=extra_sensitive_keys,
                    depth=depth + 1,
                )
                for item in value
            ]
        return value

    @overload
    def redact_value(
        self,
        value: str,
        *,
        extra_secrets: Sequence[str] = (),
        extra_sensitive_keys: frozenset[str] = frozenset(),
    ) -> str: ...

    @overload
    def redact_value(
        self,
        value: Mapping[str, JsonValue],
        *,
        extra_secrets: Sequence[str] = (),
        extra_sensitive_keys: frozenset[str] = frozenset(),
    ) -> dict[str, JsonValue]: ...

    @overload
    def redact_value(
        self,
        value: list[JsonValue],
        *,
        extra_secrets: Sequence[str] = (),
        extra_sensitive_keys: frozenset[str] = frozenset(),
    ) -> list[JsonValue]: ...

    @overload
    def redact_value(
        self,
        value: JsonValue,
        *,
        extra_secrets: Sequence[str] = (),
        extra_sensitive_keys: frozenset[str] = frozenset(),
    ) -> JsonValue: ...

    def redact_value(
        self,
        value: JsonValue | Mapping[str, JsonValue],
        *,
        extra_secrets: Sequence[str] = (),
        extra_sensitive_keys: frozenset[str] = frozenset(),
    ) -> JsonValue:
        """递归清洗任意 JSON 兼容结构（不原地修改输入对象）。"""
        if isinstance(value, Mapping):
            return self._redact_mapping(
                value,
                extra_secrets=extra_secrets,
                extra_sensitive_keys=extra_sensitive_keys,
                depth=0,
            )
        return self._redact_recursive(
            value,
            extra_secrets=extra_secrets,
            extra_sensitive_keys=extra_sensitive_keys,
            depth=0,
        )

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: str,
        meta: Mapping[str, object] | None = None,
    ) -> str: ...

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: Mapping[str, JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> dict[str, JsonValue]: ...

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: list[JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> list[JsonValue]: ...

    @overload
    def redact_tool_output(
        self,
        tool: str,
        content: JsonValue,
        meta: Mapping[str, object] | None = None,
    ) -> JsonValue: ...

    def redact_tool_output(
        self,
        tool: str,
        content: JsonValue | Mapping[str, JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> JsonValue:
        """对工具输出执行脱敏；当元数据标记密码框或敏感回读时强制整段屏蔽。"""
        extra_secrets = _extract_meta_secrets(meta)
        extra_sensitive_keys = _extract_sensitive_fields(meta)
        if _is_sensitive_readback(meta):
            logger.debug("工具 {} 命中敏感回读标记，强制屏蔽输出内容", tool)
            if isinstance(content, Mapping):
                return self._redact_mapping(
                    content,
                    extra_secrets=extra_secrets,
                    extra_sensitive_keys=extra_sensitive_keys | _READBACK_SENSITIVE_KEYS,
                    depth=0,
                )
            return self._replacement

        if isinstance(content, str):
            return self.redact_text(content, extra_secrets=extra_secrets)
        return self.redact_value(
            content,
            extra_secrets=extra_secrets,
            extra_sensitive_keys=extra_sensitive_keys,
        )


_DEFAULT_REDACTOR = SecretRedactor()


@overload
def redact_tool_output(
    tool: str,
    content: str,
    meta: Mapping[str, object] | None = None,
    *,
    redactor: SecretRedactor | None = None,
) -> str: ...


@overload
def redact_tool_output(
    tool: str,
    content: Mapping[str, JsonValue],
    meta: Mapping[str, object] | None = None,
    *,
    redactor: SecretRedactor | None = None,
) -> dict[str, JsonValue]: ...


@overload
def redact_tool_output(
    tool: str,
    content: list[JsonValue],
    meta: Mapping[str, object] | None = None,
    *,
    redactor: SecretRedactor | None = None,
) -> list[JsonValue]: ...


@overload
def redact_tool_output(
    tool: str,
    content: JsonValue,
    meta: Mapping[str, object] | None = None,
    *,
    redactor: SecretRedactor | None = None,
) -> JsonValue: ...


def redact_tool_output(
    tool: str,
    content: JsonValue | Mapping[str, JsonValue],
    meta: Mapping[str, object] | None = None,
    *,
    redactor: SecretRedactor | None = None,
) -> JsonValue:
    """统一工具输出脱敏入口：剥离敏感 URL 参数、Header、密钥模式、密码回读与动态凭据。"""
    active = redactor if redactor is not None else _DEFAULT_REDACTOR
    return active.redact_tool_output(tool, content, meta)
