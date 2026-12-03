# pyright: strict
"""Span 属性与事件敏感信息脱敏封装：复用 `ello.services.realtime.redaction.SecretRedactor`。

确保 API Key、Bearer/Basic Token、Cookie、URL 查询凭据与动态注册凭据绝不进入 Span 属性或事件。
本模块不导入 opentelemetry.sdk。
"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from typing import cast

from pydantic import JsonValue

from ello.services.realtime.redaction import REDACTED, SecretRedactor, redact_tool_output

type SpanAttributeValue = (
    str | bool | int | float | tuple[str, ...] | tuple[bool, ...] | tuple[int, ...] | tuple[float, ...]
)

_SENSITIVE_ATTR_SEGMENTS: frozenset[str] = frozenset(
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
        "bearer",
    }
)


def _is_sensitive_attr_key(key: str) -> bool:
    normalized = key.strip().lower().replace("-", "_")
    if normalized in _SENSITIVE_ATTR_SEGMENTS:
        return True
    last_segment = normalized.rsplit(".", 1)[-1]
    return last_segment in _SENSITIVE_ATTR_SEGMENTS


def _to_json_value(value: object) -> JsonValue:
    if value is None or isinstance(value, (str, bool, int, float)):
        return value
    if isinstance(value, Mapping):
        mapping = cast(Mapping[object, object], value)
        return {str(k): _to_json_value(v) for k, v in mapping.items()}
    if isinstance(value, Sequence) and not isinstance(value, (bytes, bytearray)):
        seq = cast(Sequence[object], value)
        return [_to_json_value(item) for item in seq]
    return str(value)


class SpanAttributeRedactor:
    """面向 OpenTelemetry Span 属性、事件、工具入参/出参与错误文案的统一脱敏器。"""

    def __init__(self, redactor: SecretRedactor | None = None) -> None:
        self._redactor = redactor if redactor is not None else SecretRedactor()

    @property
    def inner(self) -> SecretRedactor:
        """底层 `SecretRedactor` 实例。"""
        return self._redactor

    def redact_text(self, text: str) -> str:
        """对纯文本执行全量敏感凭据脱敏。"""
        return self._redactor.redact_text(text)

    def redact_tool_arguments(self, arguments: object) -> str:
        """对工具入参（JSON 字符串或结构化对象）执行键名 + 文本双重脱敏并返回字符串。"""
        if isinstance(arguments, str):
            stripped = arguments.strip()
            if stripped.startswith(("{", "[")):
                try:
                    parsed = cast(JsonValue, json.loads(arguments))
                except ValueError:
                    return self._redactor.redact_text(arguments)
                cleaned = self._redactor.redact_value(parsed)
                return json.dumps(cleaned, ensure_ascii=False)
            return self._redactor.redact_text(arguments)
        cleaned_obj = self._redactor.redact_value(_to_json_value(arguments))
        return json.dumps(cleaned_obj, ensure_ascii=False)

    def redact_tool_result(
        self,
        tool_name: str,
        result: object,
        meta: Mapping[str, object] | None = None,
    ) -> str:
        """委托 `redact_tool_output` 对工具结果执行脱敏，支持敏感回读强制屏蔽。"""
        if isinstance(result, str):
            return redact_tool_output(tool_name, result, meta, redactor=self._redactor)
        cleaned = redact_tool_output(tool_name, _to_json_value(result), meta, redactor=self._redactor)
        if isinstance(cleaned, str):
            return cleaned
        return json.dumps(cleaned, ensure_ascii=False)

    def redact_attribute(self, key: str, value: object) -> SpanAttributeValue | None:
        """将单个待写入 Span 的属性值脱敏并规整为 OpenTelemetry 合法原语类型。"""
        if value is None:
            return None
        if _is_sensitive_attr_key(key):
            return self._redact_sensitive_attr_value(value)
        if isinstance(value, bool):
            return value
        if isinstance(value, (int, float)):
            return value
        if isinstance(value, str):
            return self._redactor.redact_text(value)
        if isinstance(value, Mapping):
            cleaned_map = self._redactor.redact_value(_to_json_value(cast(Mapping[object, object], value)))
            return json.dumps(cleaned_map, ensure_ascii=False)
        if isinstance(value, Sequence) and not isinstance(value, (bytes, bytearray)):
            return self._redact_sequence(cast(Sequence[object], value))
        return self._redactor.redact_text(str(value))

    def redact_attributes(self, attributes: Mapping[str, object]) -> dict[str, SpanAttributeValue]:
        """批量脱敏属性字典，跳过值为 None 的键。"""
        sanitized: dict[str, SpanAttributeValue] = {}
        for key, value in attributes.items():
            cleaned = self.redact_attribute(key, value)
            if cleaned is not None:
                sanitized[key] = cleaned
        return sanitized

    def _redact_sensitive_attr_value(self, value: object) -> SpanAttributeValue:
        if isinstance(value, str):
            return REDACTED if value else ""
        if isinstance(value, Sequence) and not isinstance(value, (bytes, bytearray)):
            seq = cast(Sequence[object], value)
            return tuple(REDACTED for _ in seq)
        return REDACTED

    def _redact_sequence(self, items: Sequence[object]) -> SpanAttributeValue:
        if not items:
            return ()
        if all(isinstance(item, str) for item in items):
            return tuple(self._redactor.redact_text(cast(str, item)) for item in items)
        if all(isinstance(item, bool) for item in items):
            return tuple(cast(bool, item) for item in items)
        if all(isinstance(item, int) and not isinstance(item, bool) for item in items):
            return tuple(cast(int, item) for item in items)
        if all(isinstance(item, (int, float)) and not isinstance(item, bool) for item in items):
            return tuple(float(cast(int | float, item)) for item in items)
        cleaned = self._redactor.redact_value(_to_json_value(items))
        return json.dumps(cleaned, ensure_ascii=False)


__all__ = ["SpanAttributeRedactor", "SpanAttributeValue"]
