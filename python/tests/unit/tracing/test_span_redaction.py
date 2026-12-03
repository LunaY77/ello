# pyright: strict
"""Span 属性、事件、工具入参/出参、错误文案与 Langfuse 导出器的零敏感信息泄漏单元测试。"""

from __future__ import annotations

import json
from pathlib import Path

from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

from ello.config import TracingConfig
from ello.services.realtime.redaction import REDACTED, InMemorySecretRegistry, SecretRedactor
from ello.tracing import (
    ATTR_GEN_AI_TOOL_ARGUMENTS,
    ATTR_GEN_AI_TOOL_RESULT,
    ATTR_LANGFUSE_INPUT,
    ATTR_LANGFUSE_OUTPUT,
    SPAN_HARNESS_RUN,
    SPAN_HARNESS_TOOL,
    SpanAttributeRedactor,
    build_tracing,
)
from ello.tracing.pipeline import Tracing
from ello_agent import AgentDefinition
from ello_agent.errors import ModelProviderError
from ello_agent.events import RunFailed, RunStarted, ToolCalled, ToolFinished
from ello_agent.messages import FunctionCallItem, Message
from ello_agent.session import MessageRecord
from ello_agent.tools.base import ToolDisplay

FAKE_OPENAI_KEY = "sk-proj-TestSecretKeyValue1234567890abcd"
FAKE_ANTHROPIC_KEY = "sk-ant-api03-FakeAnthropicSecret9876543210"
FAKE_BEARER = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJ1c2VyIn0.signature123456"
FAKE_COOKIE = "session_id=topsecretcookie9988; HttpOnly"
FAKE_URL_VAL = "super_query_token_778899"
FAKE_REGISTERED_VAL = "my-custom-tenant-secret/with+chars"


def test_span_attribute_redactor_scrubs_keys_urls_headers_and_registered_secrets() -> None:
    """`SpanAttributeRedactor` 剥离敏感属性键、API Key、Bearer、Cookie、URL 查询参数与动态注册凭据。"""
    registry = InMemorySecretRegistry([FAKE_REGISTERED_VAL])
    redactor = SpanAttributeRedactor(SecretRedactor(registry))

    attrs = redactor.redact_attributes(
        {
            "http.header.authorization": f"Bearer {FAKE_BEARER}",
            "llm.api_key": "raw-value-123",
            "http.url": f"https://api.example.com/v1/data?token={FAKE_URL_VAL}&page=2",
            "user.note": (
                f"key={FAKE_OPENAI_KEY} ant={FAKE_ANTHROPIC_KEY} Cookie: {FAKE_COOKIE} custom={FAKE_REGISTERED_VAL}"
            ),
            "safe.count": 42,
            "safe.flag": True,
            "tags": ["ok", f"Bearer {FAKE_BEARER}"],
        }
    )

    assert attrs["http.header.authorization"] == REDACTED
    assert attrs["llm.api_key"] == REDACTED
    assert attrs["safe.count"] == 42
    assert attrs["safe.flag"] is True
    dumped = json.dumps(attrs)
    for leaked in (
        FAKE_OPENAI_KEY,
        FAKE_ANTHROPIC_KEY,
        FAKE_BEARER,
        "topsecretcookie9988",
        FAKE_URL_VAL,
        FAKE_REGISTERED_VAL,
        "raw-value-123",
    ):
        assert leaked not in dumped
    assert "page=2" in str(attrs["http.url"])


def test_native_observer_redacts_prompt_tool_args_results_and_error_messages() -> None:
    """`content="full"` 下，用户输入、工具参数、工具输出（含密码框回读）与错误描述全部脱敏后才进入 Span。"""
    registry = InMemorySecretRegistry([FAKE_REGISTERED_VAL])
    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="full", batch=False, redactor=SecretRedactor(registry))
    observer = tracing.attach("sess-redact", AgentDefinition(name="ello", prompt="p"))
    run_id = "5" * 32

    observer.emit(RunStarted(run_id=run_id))
    observer.record(
        MessageRecord(
            seq=1,
            data=Message.user(
                f"请用 Bearer {FAKE_BEARER} 访问 https://u:p@host/cb?api_key={FAKE_URL_VAL}",
                run_id=run_id,
            ),
        )
    )

    call = FunctionCallItem(
        call_id="c-secret",
        name="http_fetch",
        arguments=json.dumps(
            {
                "url": f"https://api.example.com?token={FAKE_URL_VAL}",
                "headers": {"Authorization": f"Bearer {FAKE_BEARER}", "Cookie": FAKE_COOKIE},
                "api_key": FAKE_OPENAI_KEY,
                "custom": FAKE_REGISTERED_VAL,
            }
        ),
    )
    observer.emit(ToolCalled(run_id=run_id, call=call, display=ToolDisplay(title="http_fetch")))
    observer.emit(
        ToolFinished(
            run_id=run_id,
            result=Message.tool(
                "c-secret",
                f"response leaked {FAKE_ANTHROPIC_KEY} and password-field-value",
                outcome="success",
                metadata={"is_password": True},
                run_id=run_id,
            ),
        )
    )
    observer.emit(
        RunFailed(
            run_id=run_id,
            error=ModelProviderError(f"upstream rejected {FAKE_OPENAI_KEY} for {FAKE_REGISTERED_VAL}"),
        )
    )

    spans = exporter.get_finished_spans()
    full_dump = "".join(span.to_json() for span in spans)
    for leaked in (
        FAKE_OPENAI_KEY,
        FAKE_ANTHROPIC_KEY,
        FAKE_BEARER,
        "topsecretcookie9988",
        FAKE_URL_VAL,
        FAKE_REGISTERED_VAL,
        "password-field-value",
    ):
        assert leaked not in full_dump

    run_span = next(span for span in spans if span.name == "invoke_agent ello")
    tool_span = next(span for span in spans if span.name == "execute_tool http_fetch")
    assert REDACTED in str((run_span.attributes or {})[ATTR_LANGFUSE_INPUT])
    assert REDACTED in str((tool_span.attributes or {})[ATTR_GEN_AI_TOOL_ARGUMENTS])
    assert (tool_span.attributes or {})[ATTR_GEN_AI_TOOL_RESULT] == REDACTED
    assert run_span.status.description is not None and REDACTED in run_span.status.description


def test_harness_run_and_processor_redact_initial_attributes_and_events() -> None:
    """`HarnessRunSpan` 属性/事件/输出及 `_SanitizeSpanAttributes` 兜底处理器均杜绝凭据泄漏。"""
    registry = InMemorySecretRegistry([FAKE_REGISTERED_VAL])
    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="full", batch=False, redactor=SecretRedactor(registry))

    with tracing.start_harness_run(
        harness="agy",
        run_id="6" * 32,
        session_id="sess-agy",
        attributes={"http.url": f"https://x.test/hook?code={FAKE_URL_VAL}", "authorization": f"Bearer {FAKE_BEARER}"},
    ) as run_span:
        run_span.on_event(
            "tool.started",
            {
                "call_id": "t1",
                "name": "curl",
                "arguments": f'curl -H "Authorization: Bearer {FAKE_BEARER}" https://x.test?token={FAKE_URL_VAL}',
            },
        )
        run_span.on_event(
            "tool.finished",
            {
                "call_id": "t1",
                "outcome": "failed",
                "result": f"Set-Cookie: {FAKE_COOKIE}",
                "error_type": "http_401",
                "error_message": f"invalid key {FAKE_OPENAI_KEY}",
            },
        )
        run_span.on_event("error", {"detail": f"failed with {FAKE_REGISTERED_VAL}"})
        run_span.finish(status="completed", output=f"done with {FAKE_ANTHROPIC_KEY}")

    # 直接通过底层 tracer.start_span 写入敏感初始属性也应被 _SanitizeSpanAttributes 兜底清洗
    direct = tracing.provider.get_tracer("direct").start_span(
        "direct.check",
        attributes={"custom.msg": f"leaked {FAKE_OPENAI_KEY}", "x-api-key": "raw-direct-secret"},
    )
    direct.end()

    spans = exporter.get_finished_spans()
    dumped = "".join(span.to_json() for span in spans)
    for leaked in (
        FAKE_OPENAI_KEY,
        FAKE_ANTHROPIC_KEY,
        FAKE_BEARER,
        "topsecretcookie9988",
        FAKE_URL_VAL,
        FAKE_REGISTERED_VAL,
        "raw-direct-secret",
    ):
        assert leaked not in dumped

    by_name = {span.name: span for span in spans}
    assert REDACTED in str((by_name[SPAN_HARNESS_RUN].attributes or {})[ATTR_LANGFUSE_OUTPUT])
    assert REDACTED in str((by_name[SPAN_HARNESS_TOOL].attributes or {})[ATTR_GEN_AI_TOOL_RESULT])


def test_build_tracing_langfuse_auto_registers_langfuse_credentials(tmp_path: Path) -> None:
    """`build_tracing` 构造 Langfuse 管线时自动注册 Langfuse 凭据，防止其意外泄入 Span 属性。"""
    config = TracingConfig.model_validate(
        {
            "exporter": "langfuse",
            "langfuse": {"base_url": "http://127.0.0.1:3000", "public_key": "pk-lf-unique-998877"},
        }
    )
    tracing = build_tracing(
        config,
        traces_dir=tmp_path,
        environ={"LANGFUSE_SECRET_KEY": "sk-lf-super-secret-value-554433"},
    )
    assert tracing is not None
    cleaned = tracing.redactor.redact_text("debug pk=pk-lf-unique-998877 sk=sk-lf-super-secret-value-554433")
    assert "pk-lf-unique-998877" not in cleaned
    assert "sk-lf-super-secret-value-554433" not in cleaned
    assert REDACTED in cleaned
