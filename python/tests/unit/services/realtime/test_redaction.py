"""输出脱敏管线与动态凭据注册表的对抗性单元测试。"""

from __future__ import annotations

import json
from collections.abc import Sequence
from urllib.parse import quote, quote_plus

from pydantic import JsonValue

from ello.services.realtime import (
    REDACTED,
    InMemorySecretRegistry,
    SecretRedactor,
    format_sse_event,
    redact_tool_output,
)


def _join(*parts: str) -> str:
    return "".join(parts)


class _StaticRegistry:
    """实现 SecretRegistry 协议的自定义只读凭据源。"""

    def __init__(self, items: Sequence[str]) -> None:
        self._items = tuple(items)

    def get_secrets(self) -> Sequence[str]:
        return self._items


def test_redact_url_query_params_and_fragments() -> None:
    """剥离全部敏感 URL 查询参数、片段参数、HTML 转义参数与 userinfo，保留普通参数。"""
    sample = (
        "GET https://alice:superpass99@api.example.com/cb"
        "?token=tok_alpha_123&code=oauth_code_456&key=k_789&api_key=ak_000"
        "&access_token=at_111&secret=sec_222&password=pwd_333&state=keep_me"
        "&amp;refresh_token=rt_444#access_token=frag_555&view=tab1"
    )
    cleaned = SecretRedactor().redact_text(sample)

    for leaked in (
        "superpass99",
        "tok_alpha_123",
        "oauth_code_456",
        "k_789",
        "ak_000",
        "at_111",
        "sec_222",
        "pwd_333",
        "rt_444",
        "frag_555",
    ):
        assert leaked not in cleaned

    assert "https://alice:[REDACTED]@api.example.com/cb" in cleaned
    assert "state=keep_me" in cleaned
    assert "view=tab1" in cleaned
    assert f"token={REDACTED}" in cleaned
    assert f"code={REDACTED}" in cleaned
    assert f"key={REDACTED}" in cleaned
    assert f"api_key={REDACTED}" in cleaned
    assert f"access_token={REDACTED}" in cleaned
    assert f"secret={REDACTED}" in cleaned
    assert f"password={REDACTED}" in cleaned


def test_redact_sensitive_http_headers_all_formats() -> None:
    """剥离行级、引号 curl、日志行内及原始 JSON 文本中的五类敏感 HTTP Header。"""
    raw_http = "\n".join(
        [
            "GET /v1/items HTTP/1.1",
            "Host: api.example.com",
            "Authorization: Bearer topsecret_header_value",
            "Proxy-Authorization: Basic dXNlcjpwYXNzMTIz",
            "Cookie: sid=session_secret_abc; theme=dark",
            "Set-Cookie: sid=new_secret_xyz; HttpOnly; Secure",
            "X-Api-Key: custom_api_key_999",
            "curl -H \"Authorization: Bearer curl_secret_111\" -H 'X-Api-Key: curl_key_222' https://x.test",
            "[INFO] resp Set-Cookie: inline_cookie_333; Path=/",
            '{"Authorization": "Bearer json_auth_444", "Cookie": "json_cookie_555", "X-Api-Key": "json_key_666"}',
        ]
    )
    cleaned = SecretRedactor().redact_text(raw_http)

    for leaked in (
        "topsecret_header_value",
        "dXNlcjpwYXNzMTIz",
        "session_secret_abc",
        "new_secret_xyz",
        "custom_api_key_999",
        "curl_secret_111",
        "curl_key_222",
        "inline_cookie_333",
        "json_auth_444",
        "json_cookie_555",
        "json_key_666",
    ):
        assert leaked not in cleaned

    assert "Host: api.example.com" in cleaned
    assert f"Authorization: {REDACTED}" in cleaned
    assert f"Proxy-Authorization: {REDACTED}" in cleaned
    assert f"Cookie: {REDACTED}" in cleaned
    assert f"Set-Cookie: {REDACTED}" in cleaned
    assert f"X-Api-Key: {REDACTED}" in cleaned


def test_redact_api_keys_bearer_jwt_and_pem_private_keys() -> None:
    """剥离主流 API Key、Bearer/Basic、JWT 与多行 PEM 私钥块。"""
    openai_key = _join("sk-proj-", "A1b2C3d4E5f6G7h8I9j0K1l2M3")
    anthropic_key = _join("sk-ant-api03-", "Z9y8X7w6V5u4T3s2R1q0P9o8N7")
    github_key = _join("ghp_", "1234567890abcdefghij1234567890")
    google_key = _join("AIza", "SyD1234567890abcdefghijklmnopqrstuv")
    aws_key = _join("AKIA", "IOSFODNN7EXAMPLE")
    slack_key = _join("xoxb-", "123456789012-123456789012-secretval")
    jwt_val = _join(
        "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.",
        "eyJzdWIiOiJ1c2VyXzQyIn0.",
        "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c",
    )
    pem_block = "\n".join(
        [
            "-----BEGIN RSA PRIVATE KEY-----",
            "MIIEowIBAAKCAQEAnFakeKeyBodyLineOne1234567890",
            "MIIEowIBAAKCAQEAnFakeKeyBodyLineTwo0987654321",
            "-----END RSA PRIVATE KEY-----",
        ]
    )
    text = (
        f"openai={openai_key}\nanthropic={anthropic_key}\ngithub={github_key}\n"
        f"google={google_key}\naws={aws_key}\nslack={slack_key}\n"
        f"jwt={jwt_val}\nheader=Bearer standalone_bearer_987654\n{pem_block}"
    )

    cleaned = SecretRedactor().redact_text(text)

    for leaked in (
        openai_key,
        anthropic_key,
        github_key,
        google_key,
        aws_key,
        slack_key,
        jwt_val,
        "standalone_bearer_987654",
        "MIIEowIBAAKCAQEAnFakeKeyBodyLineOne1234567890",
    ):
        assert leaked not in cleaned

    assert "BEGIN RSA PRIVATE KEY" not in cleaned
    assert REDACTED in cleaned


def test_dynamic_registered_secrets_exact_and_url_encoded() -> None:
    """动态注册表同时剥离明文、quote、quote_plus 与小写百分号编码形态，并支持 LRU 有界淘汰。"""
    registry = InMemorySecretRegistry(max_secrets=3, min_length=4)
    val_a = _join("my+secret/val", " with=space!")
    val_b = _join("short_sec")
    val_c = _join("short_sec", "_extended_longer")

    assert registry.register("ab") is False
    assert registry.register(val_a) is True
    assert registry.register(val_b) is True
    assert registry.register(val_c) is True
    assert len(registry) == 3

    redactor = SecretRedactor(registry=registry)
    quoted_upper = quote(val_a, safe="")
    quoted_lower = quoted_upper.lower()
    quoted_plus = quote_plus(val_a)

    sample = (
        f"raw={val_a} | upper={quoted_upper} | lower={quoted_lower} | plus={quoted_plus} | nested={val_c} | {val_b}"
    )
    cleaned = redactor.redact_text(sample)

    for leaked in (val_a, quoted_upper, quoted_lower, quoted_plus, val_c, val_b, "_extended_longer"):
        assert leaked not in cleaned

    # 验证有界容量淘汰最早的 val_a
    val_d = _join("fourth_registered_val")
    registry.register(val_d)
    assert len(registry) == 3
    assert val_a not in registry.get_secrets()
    assert val_d in registry.get_secrets()

    assert registry.unregister(val_d) is True
    assert registry.unregister(val_d) is False
    registry.clear()
    assert len(registry) == 0


def test_custom_registry_protocol_and_nested_structures_immutable() -> None:
    """支持自定义 SecretRegistry 注入，递归清洗嵌套字典与列表且不修改原始输入对象。"""
    injected = _join("vault-dyn-secret-7788")
    redactor = SecretRedactor(registry=_StaticRegistry([injected]))

    original: dict[str, JsonValue] = {
        "status": "ok",
        "code": "CONFLICT_REVISION",
        "key": "follow_up_behavior",
        "count": 42,
        "headers": {
            "Authorization": "Bearer secret_in_dict",
            "X-Api-Key": "dict_api_key_value",
            "Content-Type": "application/json",
        },
        "nested": [
            {"url": f"https://example.com/hook?token=abc&ref={quote(injected, safe='')}"},
            {"items": [f"prefix-{injected}-suffix", 123, True, None]},
        ],
    }

    cleaned = redactor.redact_value(original)

    # 原对象未被原地篡改
    assert isinstance(original["headers"], dict)
    assert original["headers"]["X-Api-Key"] == "dict_api_key_value"

    # 协议字段 code / key 与数值保持完好，敏感字段全部剥离
    assert cleaned["code"] == "CONFLICT_REVISION"
    assert cleaned["key"] == "follow_up_behavior"
    assert cleaned["count"] == 42
    cleaned_headers = cleaned["headers"]
    assert isinstance(cleaned_headers, dict)
    assert cleaned_headers["Authorization"] == REDACTED
    assert cleaned_headers["X-Api-Key"] == REDACTED
    assert cleaned_headers["Content-Type"] == "application/json"

    serialized = json.dumps(cleaned)
    assert "secret_in_dict" not in serialized
    assert "dict_api_key_value" not in serialized
    assert injected not in serialized
    assert quote(injected, safe="") not in serialized


def test_redact_tool_output_password_readback_and_non_sensitive_preservation() -> None:
    """`redact_tool_output` 强制屏蔽密码框回读、extra_secrets 与自定义敏感键，且不误伤普通文本。"""
    masked_str = redact_tool_output("browser_act", "hunter2_visible", {"input_type": "password"})
    assert masked_str == REDACTED

    masked_dict = redact_tool_output(
        "browser_act",
        {"selector": "#pwd", "value": "my_secret_pwd", "tag": "input"},
        {"is_password": True},
    )
    assert masked_dict["selector"] == "#pwd"
    assert masked_dict["value"] == REDACTED
    assert masked_dict["tag"] == "input"

    custom_meta_clean = redact_tool_output(
        "bash",
        {"output": "ran with custom_ephemeral_99", "custom_secret_col": "hidden_col_val", "exit_code": 0},
        {"extra_secrets": ["custom_ephemeral_99"], "redacted_fields": ["custom-secret-col"]},
    )
    assert custom_meta_clean["output"] == f"ran with {REDACTED}"
    assert custom_meta_clean["custom_secret_col"] == REDACTED
    assert custom_meta_clean["exit_code"] == 0

    benign = "https://docs.example.com/guide?page=2&lang=zh exit_code=0 tokens=1024"
    assert redact_tool_output("bash", benign, {}) == benign


def test_deep_nesting_recursion_guard_and_sse_redaction() -> None:
    """超深嵌套结构安全截断不抛 RecursionError；SSE 线格式序列化可无缝走脱敏。"""
    deep: dict[str, JsonValue] = {"leaf": "ok"}
    for _ in range(45):
        deep = {"child": deep}

    redactor = SecretRedactor(registry=_StaticRegistry(["sse_dynamic_secret_1234"]))
    result = redactor.redact_value(deep)
    assert REDACTED in json.dumps(result)

    sse_frame = format_sse_event(
        "tool.finished",
        {
            "url": "https://service.test/cb?code=oauth_999&keep=1",
            "headers": {"Cookie": "sid=cookie_888"},
            "note": "leaked sse_dynamic_secret_1234",
        },
        event_id=7,
        redactor=redactor,
    )
    assert sse_frame.startswith("id: 7\nevent: tool.finished\ndata: ")
    assert sse_frame.endswith("\n\n")
    assert "oauth_999" not in sse_frame
    assert "cookie_888" not in sse_frame
    assert "sse_dynamic_secret_1234" not in sse_frame
    assert "keep=1" in sse_frame


def test_redact_password_readback_preserves_sensitive_keys_and_key_redaction() -> None:
    """密码回读路径与统一映射脱敏一致，同时屏蔽 value/password/api_key/redacted_fields 与动态键名。"""
    dyn_sec = _join("dyn_key_", "secret_55")
    redactor = SecretRedactor(registry=_StaticRegistry([dyn_sec]))
    payload: dict[str, JsonValue] = {
        "selector": "#login-pwd",
        "value": "p1_val",
        "password": "p2_val",
        "api_key": "raw_k_val",
        "custom_tok": "raw_t_val",
        f"meta_{dyn_sec}": "non_sensitive_note",
    }
    cleaned = redact_tool_output(
        "browser_act",
        payload,
        {"is_password": True, "redacted_fields": ["custom_tok"]},
        redactor=redactor,
    )

    assert cleaned["selector"] == "#login-pwd"
    assert cleaned["value"] == REDACTED
    assert cleaned["password"] == REDACTED
    assert cleaned["api_key"] == REDACTED
    assert cleaned["custom_tok"] == REDACTED
    assert f"meta_{REDACTED}" in cleaned
    serialized = json.dumps(cleaned)
    for leaked in ("p1_val", "p2_val", "raw_k_val", "raw_t_val", dyn_sec):
        assert leaked not in serialized


def test_redact_multivalue_sensitive_header_lists() -> None:
    """多值敏感 HTTP Header（如 list[str] 形式的 Set-Cookie / X-Api-Key）全部元素强制脱敏。"""
    payload: dict[str, JsonValue] = {
        "headers": {
            "Set-Cookie": ["sid=secret_abc; HttpOnly", "csrf=tok_999"],
            "X-Api-Key": ["custom_short_key"],
            "Cookie": [["nested_cookie_item"]],
            "Accept": ["application/json", "text/plain"],
        }
    }
    cleaned = SecretRedactor().redact_value(payload)
    headers = cleaned["headers"]
    assert isinstance(headers, dict)
    assert headers["Set-Cookie"] == [REDACTED, REDACTED]
    assert headers["X-Api-Key"] == [REDACTED]
    assert headers["Cookie"] == [[REDACTED]]
    assert headers["Accept"] == ["application/json", "text/plain"]
    serialized = json.dumps(cleaned)
    for leaked in ("secret_abc", "tok_999", "custom_short_key", "nested_cookie_item"):
        assert leaked not in serialized
