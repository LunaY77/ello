# pyright: strict
"""Langfuse v4 OTLP 协议头、原生属性、健康统计、结构化事件、零 SDK 导入与 Compose 安全边界单测。"""

from __future__ import annotations

import asyncio
import base64
import json
import re
import socket
import sys
import threading
from collections.abc import Sequence
from datetime import datetime
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import cast

import pytest
from opentelemetry.sdk.trace import ReadableSpan
from opentelemetry.sdk.trace.export import SpanExporter, SpanExportResult
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

from ello.config import TracingConfig
from ello.services.realtime.redaction import REDACTED, InMemorySecretRegistry, SecretRedactor
from ello.tracing import (
    ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS,
    ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS,
    ATTR_LANGFUSE_COMPLETION_START_TIME,
    ATTR_LANGFUSE_COST_DETAILS,
    ATTR_LANGFUSE_INPUT,
    ATTR_LANGFUSE_METADATA_BOT_ID,
    ATTR_LANGFUSE_METADATA_DISPATCH_ID,
    ATTR_LANGFUSE_METADATA_HARNESS,
    ATTR_LANGFUSE_METADATA_SWARM_ID,
    ATTR_LANGFUSE_METADATA_WORKTREE_ID,
    ATTR_LANGFUSE_OBSERVATION_TYPE,
    ATTR_LANGFUSE_OUTPUT,
    ATTR_LANGFUSE_SESSION_ID,
    ATTR_LANGFUSE_TRACE_NAME,
    ATTR_LANGFUSE_USAGE_DETAILS,
    EVENT_APPROVAL_ANSWERED,
    EVENT_APPROVAL_REQUESTED,
    EVENT_MAILBOX_RESUMED,
    EVENT_MAILBOX_WAITING,
    EVENT_PROMPT_CACHE_BREAK,
    SPAN_HARNESS_RUN,
    SPAN_HARNESS_TOOL,
    SPAN_LLM_REQUEST,
    TracingExportHealth,
    build_tracing,
)
from ello.tracing.exporters import (
    LANGFUSE_INGESTION_HEADER,
    LANGFUSE_INGESTION_VERSION,
    InstrumentedSpanExporter,
    langfuse_exporter,
)
from ello.tracing.pipeline import Tracing
from ello_agent import AgentDefinition
from ello_agent.events import AgentResult, ModelStream, RunCompleted, RunStarted, ToolCalled, ToolFinished
from ello_agent.messages import AssistantMessageItem, FunctionCallItem, ItemMeta, Message, OutputTextPart, ResponseUsage
from ello_agent.session import MessageRecord
from ello_agent.tools.base import ToolDisplay

TEST_LF_PUBLIC_KEY = "pk-lf-unit-test-9911"
TEST_LF_SECRET_KEY = "sk-lf-unit-test-secret-7733"  # noqa: S105
TEST_ELLO_RUN_TOKEN = "ello-run-token-super-secret-8844"  # noqa: S105


class _DeterministicClock:
    def __init__(self, start_sec: float = 200.0, start_wall_ns: int = 1_740_000_000_000_000_000) -> None:
        self._mono = start_sec
        self._wall_ns = start_wall_ns

    def monotonic(self) -> float:
        return self._mono

    def wall_ns(self) -> int:
        return self._wall_ns

    def advance_ms(self, millis: float) -> None:
        self._mono += millis / 1000.0
        self._wall_ns += round(millis * 1_000_000)


def _unused_loopback_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def test_langfuse_v4_native_attributes_on_harness_and_llm_spans() -> None:
    """验证 `llm.request`/`harness.run`/`harness.tool` 全面补齐 Langfuse v4 原生属性与成本拆解。"""
    clock = _DeterministicClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="metadata",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )

    with tracing.start_harness_run(
        harness="claude",
        run_id="a" * 32,
        session_id="sess-lf4",
        bot_id="bot-architect",
        model="claude-sonnet-4-6",
        trace_name="swarm.worker.claude",
        swarm_id="swarm-01",
        dispatch_id="disp-07",
        worktree_id="wt-59",
        input_text="SECRET_USER_PROMPT_SHOULD_NOT_EXPORT_IN_METADATA",
    ) as run_span:
        llm = run_span.start_llm_request(
            model="claude-sonnet-4-6",
            input_payload={"prompt": "SECRET_LLM_PROMPT"},
        )
        clock.advance_ms(95.0)
        llm.record_first_token(kind="reasoning")
        assert llm.completion_start_time is not None
        parsed_dt = datetime.fromisoformat(llm.completion_start_time.replace("Z", "+00:00"))
        assert parsed_dt.tzinfo is not None

        clock.advance_ms(205.0)
        llm.finish(
            input_tokens=100_000,
            output_tokens=2_000,
            cached_tokens=80_000,
            cache_write_tokens=4_000,
            reasoning_tokens=600,
            output_payload="SECRET_LLM_OUTPUT",
        )

        run_span.start_tool("tc-1", "read", arguments={"path": "SECRET_PATH"})
        clock.advance_ms(25.0)
        run_span.finish_tool("tc-1", outcome="success", result="SECRET_RESULT")

        # 结构化事件助手
        run_span.record_approval_event("requested", approval_id="apr-1", tool_name="bash")
        run_span.record_approval_event("answered", approval_id="apr-1", tool_name="bash", decision="allow", wait_ms=420)
        run_span.record_mailbox_event("waiting", mailbox_id="mb-1", sender="coordinator")
        run_span.record_mailbox_event("resumed", mailbox_id="mb-1", message_count=2, wait_ms=150)
        run_span.record_prompt_cache_break(
            reason="system_prompt_changed",
            expected_prefix_hash="sha256:aaa",
            actual_prefix_hash="sha256:bbb",
            cached_tokens_before=80_000,
            cached_tokens_after=0,
        )

    spans = {span.name: span for span in exporter.get_finished_spans()}
    run_attrs = spans[SPAN_HARNESS_RUN].attributes or {}
    llm_attrs = spans[SPAN_LLM_REQUEST].attributes or {}
    tool_attrs = spans[SPAN_HARNESS_TOOL].attributes or {}

    # harness.run 原生属性
    assert run_attrs[ATTR_LANGFUSE_OBSERVATION_TYPE] == "agent"
    assert run_attrs[ATTR_LANGFUSE_TRACE_NAME] == "swarm.worker.claude"
    assert run_attrs[ATTR_LANGFUSE_SESSION_ID] == "sess-lf4"
    assert run_attrs[ATTR_LANGFUSE_METADATA_BOT_ID] == "bot-architect"
    assert run_attrs[ATTR_LANGFUSE_METADATA_HARNESS] == "claude"
    assert run_attrs[ATTR_LANGFUSE_METADATA_SWARM_ID] == "swarm-01"
    assert run_attrs[ATTR_LANGFUSE_METADATA_DISPATCH_ID] == "disp-07"
    assert run_attrs[ATTR_LANGFUSE_METADATA_WORKTREE_ID] == "wt-59"

    # llm.request 原生属性
    assert llm_attrs[ATTR_LANGFUSE_OBSERVATION_TYPE] == "generation"
    assert llm_attrs[ATTR_LANGFUSE_SESSION_ID] == "sess-lf4"
    assert isinstance(llm_attrs[ATTR_LANGFUSE_COMPLETION_START_TIME], str)
    assert str(llm_attrs[ATTR_LANGFUSE_COMPLETION_START_TIME]).endswith("Z")
    assert llm_attrs[ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS] == 80_000
    assert llm_attrs[ATTR_GEN_AI_CACHE_CREATION_INPUT_TOKENS] == 4_000

    usage_details = json.loads(str(llm_attrs[ATTR_LANGFUSE_USAGE_DETAILS]))
    assert usage_details == {
        "input": 20_000,
        "output": 2_000,
        "cached": 80_000,
        "cache_creation": 4_000,
        "reasoning": 600,
        "total": 102_000,
    }
    cost_details = json.loads(str(llm_attrs[ATTR_LANGFUSE_COST_DETAILS]))
    assert cost_details["input"] == pytest.approx(0.06)
    assert cost_details["cached"] == pytest.approx(0.024)
    assert cost_details["cache_creation"] == pytest.approx(0.015)
    assert cost_details["output"] == pytest.approx(0.03)
    assert cost_details["total"] == pytest.approx(0.129)

    # harness.tool 原生属性
    assert tool_attrs[ATTR_LANGFUSE_OBSERVATION_TYPE] == "tool"
    assert tool_attrs[ATTR_LANGFUSE_SESSION_ID] == "sess-lf4"

    # content="metadata" 安全策略：绝不上报原文输入/输出/工具参数/工具结果
    dumped = "".join(span.to_json() for span in spans.values())
    for marker in ("SECRET_USER_PROMPT", "SECRET_LLM_PROMPT", "SECRET_LLM_OUTPUT", "SECRET_PATH", "SECRET_RESULT"):
        assert marker not in dumped

    # 结构化事件全部记录在 harness.run 上
    event_names = [ev.name for ev in spans[SPAN_HARNESS_RUN].events]
    assert EVENT_APPROVAL_REQUESTED in event_names
    assert EVENT_APPROVAL_ANSWERED in event_names
    assert EVENT_MAILBOX_WAITING in event_names
    assert EVENT_MAILBOX_RESUMED in event_names
    assert EVENT_PROMPT_CACHE_BREAK in event_names


def test_native_observer_langfuse_attributes_events_and_zero_secret_leakage() -> None:
    """验证 `_TraceObserver` 同样具备 Langfuse v4 原生属性、事件助手与零密钥泄漏保障。"""
    clock = _DeterministicClock()
    exporter = InMemorySpanExporter()
    registry = InMemorySecretRegistry([TEST_LF_SECRET_KEY, TEST_LF_PUBLIC_KEY, TEST_ELLO_RUN_TOKEN])
    tracing = Tracing(
        exporter,
        content="full",
        batch=False,
        redactor=SecretRedactor(registry),
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )
    observer = tracing.attach(
        "sess-native-lf4",
        AgentDefinition(name="dev-be", prompt="p", model="gpt-5"),
        bot_id="bot-be",
        swarm_id="swarm-42",
        dispatch_id="disp-99",
        worktree_id="wt-be",
    )
    run_id = "b" * 32
    observer.emit(RunStarted(run_id=run_id))
    observer.record(
        MessageRecord(
            seq=1,
            data=Message.user(f"hi using {TEST_LF_SECRET_KEY} and {TEST_ELLO_RUN_TOKEN}", run_id=run_id),
        )
    )
    clock.advance_ms(40.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="ok", item_index=0))
    clock.advance_ms(60.0)
    observer.record(
        MessageRecord(
            seq=2,
            data=Message(
                item=AssistantMessageItem(content=[OutputTextPart(text="done")]),
                meta=ItemMeta(
                    run_id=run_id,
                    model="gpt-5",
                    usage=ResponseUsage(input_tokens=1_000, output_tokens=200, cached_tokens=500, reasoning_tokens=50),
                ),
            ),
        )
    )
    observer.record_approval_event(
        "requested",
        approval_id="apr-2",
        tool_name="bash",
        attributes={"detail": f"token={TEST_ELLO_RUN_TOKEN}"},
    )
    observer.record_mailbox_event("waiting", mailbox_id="mb-2", attributes={"note": TEST_LF_PUBLIC_KEY})
    observer.record_prompt_cache_break(reason=f"leaked {TEST_LF_SECRET_KEY}")

    call = FunctionCallItem(call_id="c1", name="echo", arguments=json.dumps({"value": f"key={TEST_LF_SECRET_KEY}"}))
    observer.emit(ToolCalled(run_id=run_id, call=call, display=ToolDisplay(title="echo")))
    observer.emit(
        ToolFinished(
            run_id=run_id,
            result=Message.tool("c1", f"out {TEST_ELLO_RUN_TOKEN}", outcome="success", run_id=run_id),
        )
    )
    observer.emit(RunCompleted(run_id=run_id, result=AgentResult(run_id=run_id, output="final", turns=1)))

    spans = exporter.get_finished_spans()
    full_dump = "".join(span.to_json() for span in spans)
    for secret in (TEST_LF_SECRET_KEY, TEST_LF_PUBLIC_KEY, TEST_ELLO_RUN_TOKEN):
        assert secret not in full_dump

    run_span = next(s for s in spans if s.name == "invoke_agent dev-be")
    tool_span = next(s for s in spans if s.name == "execute_tool echo")
    llm_span = next(s for s in spans if s.name == SPAN_LLM_REQUEST)

    run_attrs = run_span.attributes or {}
    assert run_attrs[ATTR_LANGFUSE_OBSERVATION_TYPE] == "agent"
    assert run_attrs[ATTR_LANGFUSE_TRACE_NAME] == "invoke_agent dev-be"
    assert run_attrs[ATTR_LANGFUSE_SESSION_ID] == "sess-native-lf4"
    assert run_attrs[ATTR_LANGFUSE_METADATA_BOT_ID] == "bot-be"
    assert run_attrs[ATTR_LANGFUSE_METADATA_SWARM_ID] == "swarm-42"
    assert run_attrs[ATTR_LANGFUSE_METADATA_DISPATCH_ID] == "disp-99"
    assert run_attrs[ATTR_LANGFUSE_METADATA_WORKTREE_ID] == "wt-be"
    assert REDACTED in str(run_attrs[ATTR_LANGFUSE_INPUT])

    tool_attrs = tool_span.attributes or {}
    assert tool_attrs[ATTR_LANGFUSE_OBSERVATION_TYPE] == "tool"
    assert REDACTED in str(tool_attrs[ATTR_LANGFUSE_INPUT])
    assert REDACTED in str(tool_attrs[ATTR_LANGFUSE_OUTPUT])

    llm_attrs = llm_span.attributes or {}
    assert llm_attrs[ATTR_LANGFUSE_OBSERVATION_TYPE] == "generation"
    assert ATTR_LANGFUSE_COMPLETION_START_TIME in llm_attrs
    assert llm_attrs[ATTR_GEN_AI_CACHE_READ_INPUT_TOKENS] == 500


async def test_langfuse_v4_otlp_header_and_export_health_success_and_failure(tmp_path: Path) -> None:
    """起本地 mock OTLP HTTP 服务验证 `x-langfuse-ingestion-version: 4` 与导出健康计数器。"""
    received_headers: list[dict[str, str]] = []
    status_box = {"code": 200}

    class _MockOtlpHandler(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length", "0"))
            _ = self.rfile.read(length)
            received_headers.append({k.lower(): v for k, v in self.headers.items()})
            self.send_response(status_box["code"])
            self.end_headers()

        def log_message(self, format: str, *args: object) -> None:
            pass

    server = HTTPServer(("127.0.0.1", 0), _MockOtlpHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    health = TracingExportHealth()
    try:
        config = TracingConfig.model_validate(
            {
                "exporter": "langfuse",
                "langfuse": {
                    "base_url": f"http://127.0.0.1:{server.server_port}",
                    "public_key": TEST_LF_PUBLIC_KEY,
                },
            }
        )
        tracing = build_tracing(
            config,
            traces_dir=tmp_path,
            environ={"LANGFUSE_SECRET_KEY": TEST_LF_SECRET_KEY},
            export_health=health,
        )
        assert tracing is not None
        with tracing.start_harness_run(harness="native", run_id="c" * 32, session_id="s-ok"):
            pass
        assert await asyncio.to_thread(tracing.provider.force_flush, 5000)

        # 模拟下游 500 失败
        status_box["code"] = 500
        with tracing.start_harness_run(harness="native", run_id="d" * 32, session_id="s-fail"):
            pass
        await tracing.aclose()
    finally:
        server.shutdown()
        server.server_close()

    assert len(received_headers) >= 2
    first = received_headers[0]
    expected_auth = "Basic " + base64.b64encode(f"{TEST_LF_PUBLIC_KEY}:{TEST_LF_SECRET_KEY}".encode()).decode()
    assert first["authorization"] == expected_auth
    assert first[LANGFUSE_INGESTION_HEADER] == LANGFUSE_INGESTION_VERSION

    snap = health.snapshot()
    assert snap.exported_spans >= 1
    assert snap.failed_exports >= 1
    assert snap.dropped_spans >= 1
    assert snap.last_error is not None
    assert TEST_LF_SECRET_KEY not in snap.last_error
    assert TEST_LF_PUBLIC_KEY not in snap.last_error


def test_langfuse_unreachable_fails_safe_without_blocking_or_leaking_secrets() -> None:
    """Langfuse 不可达或底层导出抛异常时，`InstrumentedSpanExporter` 静默降级、不抛异常且零秘密泄漏。"""
    dead_port = _unused_loopback_port()
    health = TracingExportHealth()
    redactor = SecretRedactor(InMemorySecretRegistry([TEST_LF_SECRET_KEY, TEST_LF_PUBLIC_KEY]))
    config = TracingConfig.model_validate(
        {
            "exporter": "langfuse",
            "langfuse": {"base_url": f"http://127.0.0.1:{dead_port}", "public_key": TEST_LF_PUBLIC_KEY},
        }
    )
    assert config.langfuse is not None
    exporter = langfuse_exporter(
        config.langfuse,
        TEST_LF_SECRET_KEY,
        health=health,
        redactor=redactor,
        timeout=1,
    )
    tracing = Tracing(exporter, content="metadata", batch=False, redactor=redactor, export_health=health)
    with tracing.start_harness_run(harness="codex", run_id="e" * 32, session_id="s-down"):
        pass

    snap = health.snapshot()
    assert snap.failed_exports == 1
    assert snap.dropped_spans == 1
    assert snap.last_error is not None
    assert TEST_LF_SECRET_KEY not in snap.last_error

    # 验证底层 exporter 抛出包含密钥的异常时也会被脱敏记录且不向外抛出
    class _ExplodingExporter(SpanExporter):
        def export(self, spans: Sequence[ReadableSpan]) -> SpanExportResult:
            raise OSError(f"refused with {TEST_LF_SECRET_KEY} and {TEST_ELLO_RUN_TOKEN}")

        def shutdown(self) -> None:
            pass

    err_health = TracingExportHealth()
    err_redactor = SecretRedactor(InMemorySecretRegistry([TEST_LF_SECRET_KEY, TEST_ELLO_RUN_TOKEN]))
    wrapped = InstrumentedSpanExporter(_ExplodingExporter(), health=err_health, redactor=err_redactor)
    res = wrapped.export([cast(ReadableSpan, object())])
    assert res == SpanExportResult.FAILURE
    err_snap = err_health.snapshot()
    assert err_snap.failed_exports == 1
    assert err_snap.dropped_spans == 1
    assert err_snap.last_error is not None
    assert TEST_LF_SECRET_KEY not in err_snap.last_error
    assert TEST_ELLO_RUN_TOKEN not in err_snap.last_error
    assert REDACTED in err_snap.last_error


async def test_exporter_none_imports_zero_opentelemetry_sdk_across_all_observability_modules(tmp_path: Path) -> None:
    """`[tracing] exporter = "none"` 时，导入 tracing/observability/API/Scores 均零 `opentelemetry.sdk` 导入。"""
    script = (
        "import sys\n"
        "from pathlib import Path\n"
        "from ello.config import TracingConfig\n"
        "from ello.tracing import build_tracing, LangfuseScoresClient, get_process_export_health\n"
        "from ello.observability import bind_log_context, log_context_scope, install_loguru_trace_patcher\n"
        "from ello.middleware.trace_context import TraceContextMiddleware\n"
        "from ello.api.v1.observability import router as observability_router\n"
        f"assert build_tracing(TracingConfig(), traces_dir=Path({str(tmp_path)!r})) is None\n"
        "assert not any(name.startswith('opentelemetry.sdk') for name in sys.modules), "
        "[name for name in sys.modules if name.startswith('opentelemetry.sdk')]\n"
    )
    proc = await asyncio.create_subprocess_exec(
        sys.executable,
        "-c",
        script,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    _, stderr = await proc.communicate()
    assert proc.returncode == 0, stderr.decode()[-800:]


def test_langfuse_compose_manifest_and_makefile_security_and_resource_guards() -> None:
    """校验 `deploy/docker/compose.langfuse.yaml` 安全回环暴露、ClickHouse 限额、自动初始化与 Makefile 目标。"""
    repo_root = Path(__file__).resolve().parents[4]
    compose_path = repo_root / "deploy" / "docker" / "compose.langfuse.yaml"
    readme_path = repo_root / "deploy" / "docker" / "README.md"
    makefile_path = repo_root / "Makefile"

    assert compose_path.is_file()
    compose_text = compose_path.read_text(encoding="utf-8")

    # 6 大核心服务齐全
    for service in ("langfuse-web:", "langfuse-worker:", "postgres:", "clickhouse:", "redis:", "minio:"):
        assert service in compose_text
    assert "langfuse/langfuse:4" in compose_text
    assert "langfuse/langfuse-worker:4" in compose_text
    assert "postgres:17" in compose_text
    assert "redis:7" in compose_text
    assert "minio/minio" in compose_text

    # 仅暴露 127.0.0.1:3000，无任何其他 ports 映射
    ports_blocks = re.findall(r"^\s+ports:\s*$", compose_text, flags=re.MULTILINE)
    assert len(ports_blocks) == 1
    assert '"127.0.0.1:3000:3000"' in compose_text

    # ClickHouse 内存限额与日志轮转
    assert "mem_limit: 2g" in compose_text
    assert 'max-size: "10m"' in compose_text
    assert 'max-file: "3"' in compose_text

    # 自动初始化组织/项目/本地 Key 及安全注释
    assert "LANGFUSE_INIT_ORG_ID" in compose_text and "ello-local" in compose_text
    assert "LANGFUSE_INIT_PROJECT_ID" in compose_text and "ello-dev" in compose_text
    assert "LANGFUSE_INIT_PROJECT_PUBLIC_KEY" in compose_text
    assert "LANGFUSE_INIT_PROJECT_SECRET_KEY" in compose_text
    assert "仅限 127.0.0.1 本地开发测试" in compose_text

    # README 与 Makefile
    readme_text = readme_path.read_text(encoding="utf-8")
    assert "compose.langfuse.yaml" in readme_text
    assert "make langfuse-up" in readme_text
    makefile_text = makefile_path.read_text(encoding="utf-8")
    assert "langfuse-up:" in makefile_text
    assert "langfuse-down:" in makefile_text
