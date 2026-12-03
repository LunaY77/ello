# pyright: strict
"""输出脱敏管线：剥离 URL 敏感查询参数、认证 Header、常见密钥模式与动态注册凭据。"""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import overload

from pydantic import JsonValue

from ello.core.logging import log

from .redaction_patterns import (
    API_KEY_PATTERNS,
    BEARER_BASIC_RE,
    DEFAULT_MIN_SECRET_LENGTH,
    ENV_ASSIGNMENT_RE,
    HEADER_LINE_RE,
    INLINE_HEADER_RE,
    JSON_HEADER_SECRET_RE,
    JWT_RE,
    MAX_RECURSION_DEPTH,
    PEM_PRIVATE_KEY_RE,
    QUOTED_HEADER_RE,
    READBACK_SENSITIVE_KEYS,
    REDACTED,
    SENSITIVE_MAPPING_KEYS,
    URL_QUERY_SECRET_RE,
    URL_USERINFO_RE,
    InMemorySecretRegistry,
    SecretRegistry,
    expand_secret_variants,
    extract_meta_secrets,
    extract_sensitive_fields,
    is_sensitive_readback,
    normalize_key,
)


class SecretRedactor:
    """统一敏感信息脱敏器，支持静态模式识别、动态凭据注册表与递归结构化清洗。"""

    def __init__(
        self,
        registry: SecretRegistry | None = None,
        *,
        replacement: str = REDACTED,
        min_secret_length: int = DEFAULT_MIN_SECRET_LENGTH,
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
        for literal, encoded_pattern in expand_secret_variants(secrets, self._min_secret_length):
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
        result = PEM_PRIVATE_KEY_RE.sub(rep, text)
        result = self._apply_registered_secrets(result, self._collect_secrets(extra_secrets))
        result = URL_USERINFO_RE.sub(rf"\1://\2:{rep}@", result)
        result = URL_QUERY_SECRET_RE.sub(rf"\1\2={rep}", result)
        result = QUOTED_HEADER_RE.sub(rf"\1\2{rep}\1", result)
        result = JSON_HEADER_SECRET_RE.sub(rf"\1{rep}\3", result)
        result = HEADER_LINE_RE.sub(rf"\1{rep}", result)
        result = INLINE_HEADER_RE.sub(rf"\1{rep}", result)
        result = ENV_ASSIGNMENT_RE.sub(rf"\1={rep}", result)
        result = BEARER_BASIC_RE.sub(rf"\1 {rep}", result)
        result = JWT_RE.sub(rep, result)
        for pattern in API_KEY_PATTERNS:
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
        if depth > MAX_RECURSION_DEPTH:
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
            SENSITIVE_MAPPING_KEYS | extra_sensitive_keys if extra_sensitive_keys else SENSITIVE_MAPPING_KEYS
        )
        secrets_snapshot = self._collect_secrets(extra_secrets)
        for key, value in mapping.items():
            safe_key = self._apply_registered_secrets(key, secrets_snapshot)
            normalized = normalize_key(key)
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
        if depth > MAX_RECURSION_DEPTH:
            log.warning(
                "脱敏递归深度超过上限，触发安全截断",
                event_name="redaction_depth_truncated",
                max_depth=MAX_RECURSION_DEPTH,
            )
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
        extra_secrets = extract_meta_secrets(meta)
        extra_sensitive_keys = extract_sensitive_fields(meta)
        if is_sensitive_readback(meta):
            log.debug("工具命中敏感回读标记，强制屏蔽输出内容", event_name="redaction_sensitive_readback", tool=tool)
            if isinstance(content, Mapping):
                return self._redact_mapping(
                    content,
                    extra_secrets=extra_secrets,
                    extra_sensitive_keys=extra_sensitive_keys | READBACK_SENSITIVE_KEYS,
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


__all__ = [
    "REDACTED",
    "InMemorySecretRegistry",
    "SecretRedactor",
    "SecretRegistry",
    "redact_tool_output",
]
