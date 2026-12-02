# pyright: strict
"""W3C `traceparent` / `tracestate` 解析校验、ASGI 中间件、异步任务透传与子进程环境注入单元测试。"""

from __future__ import annotations

import asyncio
from typing import cast

import pytest
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

from ello.tracing import (
    SPAN_HARNESS_RUN,
    TRACEPARENT_ENV,
    TRACEPARENT_HEADER,
    TRACESTATE_ENV,
    TRACESTATE_HEADER,
    ASGIMessage,
    ASGIReceive,
    ASGIScope,
    ASGISend,
    TraceContextMiddleware,
    W3CTraceContext,
    child_trace_scope,
    ensure_trace_identity,
    extract_trace_context,
    extract_trace_from_env,
    format_traceparent,
    format_tracestate,
    get_current_trace_context,
    inject_trace_env,
    inject_trace_headers,
    is_valid_span_id,
    is_valid_trace_id,
    new_trace_context,
    normalize_tracestate,
    parse_traceparent,
    parse_traceparent_strict,
    parse_tracestate,
    trace_context_scope,
    trace_identity,
    validate_tracestate,
)
from ello.tracing.pipeline import Tracing
from ello_agent import AgentDefinition
from ello_agent.events import AgentResult, RunCompleted, RunStarted

VALID_TRACE_ID = "4bf92f3577b34da6a3ce929d0e0e4736"
VALID_SPAN_ID = "00f067aa0ba902b7"
VALID_TRACEPARENT = f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-01"


def test_parse_validate_and_format_traceparent_roundtrip() -> None:
    """合法 W3C `traceparent` 正确解析采样标志、支持首尾空白并在格式化后严格回环。"""
    parsed = parse_traceparent_strict(f"  {VALID_TRACEPARENT}  ", tracestate="ello=run1, vendor@tenant=v2")
    assert parsed.version == "00"
    assert parsed.trace_id == VALID_TRACE_ID
    assert parsed.span_id == VALID_SPAN_ID
    assert parsed.trace_flags == 0x01
    assert parsed.sampled is True
    assert parsed.traceparent == VALID_TRACEPARENT
    assert parsed.tracestate == "ello=run1,vendor@tenant=v2"
    assert parsed.to_identity_tuple() == (VALID_TRACE_ID, VALID_SPAN_ID, VALID_TRACEPARENT)

    unsampled = parse_traceparent_strict(f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-00")
    assert unsampled.sampled is False
    assert format_traceparent(VALID_TRACE_ID, VALID_SPAN_ID, trace_flags=0) == f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-00"


@pytest.mark.parametrize(
    "bad_header",
    [
        "",
        "   ",
        "not-a-traceparent",
        f"01-{VALID_TRACE_ID}-{VALID_SPAN_ID}-01",
        f"ff-{VALID_TRACE_ID}-{VALID_SPAN_ID}-01",
        f"00-{'0' * 32}-{VALID_SPAN_ID}-01",
        f"00-{VALID_TRACE_ID}-{'0' * 16}-01",
        f"00-{VALID_TRACE_ID.upper()}-{VALID_SPAN_ID}-01",
        f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID.upper()}-01",
        f"00-{VALID_TRACE_ID[:-1]}-{VALID_SPAN_ID}-01",
        f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}a-01",
        f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-1",
        f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-zz",
        f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}-01-extra",
        f"00-{VALID_TRACE_ID}-{VALID_SPAN_ID}",
    ],
)
def test_rejects_malformed_traceparent_headers(bad_header: str) -> None:
    """所有非法版本、全零 ID、大写十六进制、长度异常与段数不符的 `traceparent` 一律拒绝。"""
    assert parse_traceparent(bad_header) is None
    with pytest.raises(ValueError):
        parse_traceparent_strict(bad_header)


def test_tracestate_validation_parsing_and_normalization() -> None:
    """校验 W3C `tracestate` 合法键名、多租户键、成员上限、去重与非法项过滤。"""
    assert validate_tracestate("rojo=00f067aa0ba902b7,congo=t61rcWkgMzE") is True
    assert validate_tracestate("1tenant@sys=abc123") is True
    assert validate_tracestate("") is False
    assert validate_tracestate("BADKEY=1") is False
    assert validate_tracestate("key=bad=value") is False
    assert validate_tracestate("key=bad\x1fvalue") is False
    assert validate_tracestate("key=") is False
    assert validate_tracestate("dup=1,dup=2") is False
    assert validate_tracestate(",".join(f"k{i}=v{i}" for i in range(33))) is False

    # 解析时自动跳过非法项并保留首个重复键
    entries = parse_tracestate("ello=1, INVALID=2, ello=99, langfuse=ok")
    assert entries == (("ello", "1"), ("langfuse", "ok"))
    assert format_tracestate(entries) == "ello=1,langfuse=ok"
    assert normalize_tracestate("  INVALID=1 ,  ") is None


def test_http_header_extract_and_inject_with_multi_tracestate() -> None:
    """HTTP 头提取兼容大小写、ASGI 原始字节元组及多行 `tracestate` 逗号拼接。"""
    raw_headers: list[tuple[bytes, bytes]] = [
        (b"TraceParent", VALID_TRACEPARENT.encode("ascii")),
        (b"TraceState", b"ello=root"),
        (b"tracestate", b"langfuse=v4"),
    ]
    extracted = extract_trace_context(raw_headers)
    assert extracted is not None
    assert extracted.trace_id == VALID_TRACE_ID
    assert extracted.span_id == VALID_SPAN_ID
    assert extracted.tracestate == "ello=root,langfuse=v4"

    # 缺失 traceparent 时忽略孤立 tracestate
    assert extract_trace_context({"tracestate": "ello=orphan"}) is None

    outbound: dict[str, str] = {}
    inject_trace_headers(outbound, extracted)
    assert outbound == {
        TRACEPARENT_HEADER: VALID_TRACEPARENT,
        TRACESTATE_HEADER: "ello=root,langfuse=v4",
    }


async def test_asgi_middleware_extracts_propagates_and_injects_response_headers() -> None:
    """ASGI `TraceContextMiddleware` 提取入站 `traceparent`、派生子 Span、回写响应头并在结束后还原上下文。"""
    captured_in_handler: list[W3CTraceContext | None] = []
    sent_messages: list[ASGIMessage] = []

    async def app(scope: ASGIScope, receive: ASGIReceive, send: ASGISend) -> None:
        captured_in_handler.append(get_current_trace_context())
        await send({"type": "http.response.start", "status": 200, "headers": [(b"content-type", b"application/json")]})
        await send({"type": "http.response.body", "body": b"{}"})

    async def dummy_receive() -> ASGIMessage:
        return {"type": "http.request", "body": b""}

    async def capture_send(message: ASGIMessage) -> None:
        sent_messages.append(message)

    middleware = TraceContextMiddleware(app)
    scope: ASGIScope = {
        "type": "http",
        "method": "POST",
        "path": "/v1/sessions/s1/messages",
        "headers": [
            (b"traceparent", VALID_TRACEPARENT.encode("ascii")),
            (b"tracestate", b"ello=edge"),
        ],
    }

    assert get_current_trace_context() is None
    await middleware(scope, dummy_receive, capture_send)
    assert get_current_trace_context() is None

    assert len(captured_in_handler) == 1
    ctx = captured_in_handler[0]
    assert ctx is not None
    assert ctx.trace_id == VALID_TRACE_ID
    assert ctx.parent_span_id == VALID_SPAN_ID
    assert ctx.span_id != VALID_SPAN_ID
    assert ctx.tracestate == "ello=edge"

    response_headers = dict(cast(list[tuple[bytes, bytes]], sent_messages[0]["headers"]))
    assert response_headers[b"traceparent"] == ctx.traceparent.encode("ascii")
    assert response_headers[b"tracestate"] == b"ello=edge"


async def test_asgi_middleware_creates_root_when_missing_or_malformed_and_cleans_on_error() -> None:
    """入站缺失或携带非法 `traceparent` 时生成新根上下文；下游异常后仍无条件清理 ContextVar。"""
    seen: list[W3CTraceContext | None] = []

    async def failing_app(scope: ASGIScope, receive: ASGIReceive, send: ASGISend) -> None:
        seen.append(get_current_trace_context())
        raise RuntimeError("handler error")

    async def dummy_receive() -> ASGIMessage:
        return {"type": "http.request", "body": b""}

    async def dummy_send(message: ASGIMessage) -> None:
        return None

    middleware = TraceContextMiddleware(failing_app)
    scope: ASGIScope = {
        "type": "http",
        "headers": [(b"traceparent", b"00-invalid-header-01")],
    }
    with pytest.raises(RuntimeError, match="handler error"):
        await middleware(scope, dummy_receive, dummy_send)

    assert len(seen) == 1 and seen[0] is not None
    assert is_valid_trace_id(seen[0].trace_id) and is_valid_span_id(seen[0].span_id)
    assert get_current_trace_context() is None


async def test_asyncio_create_task_and_subprocess_env_propagation() -> None:
    """验证 `contextvars` 跨 `asyncio.create_task` 与子进程 `TRACEPARENT`/`TRACESTATE` 完整透传且兄弟隔离。"""
    root = new_trace_context(trace_id=VALID_TRACE_ID, tracestate="ello=scheduler")

    async def worker_branch(label: str) -> tuple[str, str, str | None, dict[str, str]]:
        # 模拟 RunScheduler / Workflow / Fork 在独立子任务中派生子 Span 并拉起 SubprocessHarness
        with child_trace_scope() as branch_ctx:
            await asyncio.sleep(0)
            env = inject_trace_env({"EXISTING": label, TRACESTATE_ENV: "stale=1"})
            return (branch_ctx.trace_id, branch_ctx.span_id, branch_ctx.parent_span_id, env)

    with trace_context_scope(root):
        task_a = asyncio.create_task(worker_branch("workflow"))
        task_b = asyncio.create_task(worker_branch("fork"))
        res_a, res_b = await asyncio.gather(task_a, task_b)

    assert get_current_trace_context() is None

    tid_a, sid_a, parent_a, env_a = res_a
    tid_b, sid_b, parent_b, env_b = res_b
    assert tid_a == VALID_TRACE_ID and tid_b == VALID_TRACE_ID
    assert parent_a == root.span_id and parent_b == root.span_id
    assert sid_a != sid_b and sid_a != root.span_id

    parsed_a = extract_trace_from_env(env_a)
    parsed_b = extract_trace_from_env(env_b)
    assert parsed_a is not None and parsed_a.trace_id == VALID_TRACE_ID and parsed_a.span_id == sid_a
    assert parsed_a.tracestate == "ello=scheduler"
    assert env_a[TRACEPARENT_ENV] == parsed_a.traceparent
    assert parsed_b is not None and parsed_b.span_id == sid_b

    # 无 tracestate 时应清除旧环境变量中的脏 TRACESTATE
    no_state_ctx = W3CTraceContext(trace_id=VALID_TRACE_ID, span_id=VALID_SPAN_ID)
    clean_env = inject_trace_env({TRACESTATE_ENV: "stale=value"}, no_state_ctx)
    assert clean_env[TRACEPARENT_ENV] == VALID_TRACEPARENT
    assert TRACESTATE_ENV not in clean_env


def test_trace_identity_helpers_and_otel_span_parent_linking() -> None:
    """`trace_identity` 与 `_TraceObserver`/`HarnessRunSpan` 完整保持父子 `trace_id`/`parent_span_id`。"""
    assert trace_identity() is None
    tid, sid, tp = ensure_trace_identity(run_id=VALID_TRACE_ID)
    assert tid == VALID_TRACE_ID
    assert is_valid_span_id(sid)
    assert tp == format_traceparent(tid, sid)

    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="metadata", batch=False)
    incoming = parse_traceparent_strict(VALID_TRACEPARENT, tracestate="ello=api")

    # 1. Native observer 继承入站 W3C traceparent
    with trace_context_scope(incoming):
        observer = tracing.attach("sess-linked", AgentDefinition(name="dev-lead", prompt="p"))
        observer.emit(RunStarted(run_id="9" * 32))
        live_identity = trace_identity()
        assert live_identity is not None
        assert live_identity[0] == VALID_TRACE_ID
        assert live_identity[1] != VALID_SPAN_ID

        # 2. 嵌套启动外部 Harness（如委派给 claude）自动挂到当前运行 Span 下
        with tracing.start_harness_run(harness="claude", run_id="8" * 32, session_id="sess-sub") as sub:
            sub_tid, sub_sid, sub_tp = sub.trace_identity()
            assert sub_tid == VALID_TRACE_ID
            assert sub.trace_context is not None
            assert sub.trace_context.parent_span_id == live_identity[1]
            assert sub_tp == format_traceparent(sub_tid, sub_sid)

        observer.emit(RunCompleted(run_id="9" * 32, result=AgentResult(run_id="9" * 32, output="ok", turns=1)))

    spans = exporter.get_finished_spans()
    native_span = next(span for span in spans if span.name == "invoke_agent dev-lead")
    claude_span = next(span for span in spans if span.name == SPAN_HARNESS_RUN)

    assert native_span.context is not None and native_span.parent is not None
    assert format(native_span.context.trace_id, "032x") == VALID_TRACE_ID
    assert format(native_span.parent.span_id, "016x") == VALID_SPAN_ID

    assert claude_span.context is not None and claude_span.parent is not None
    assert format(claude_span.context.trace_id, "032x") == VALID_TRACE_ID
    assert claude_span.parent.span_id == native_span.context.span_id


def test_explicit_parent_context_and_nested_child_trace_scope_override_active_otel_span() -> None:
    """回归测试：在活跃外层 OTel Span 内，显式 `parent_context` 与内层 `child_trace_scope()` 不得被外层静默覆盖。"""
    exporter = InMemorySpanExporter()
    tracing = Tracing(exporter, content="metadata", batch=False)

    explicit_trace_id = "a" * 32
    explicit_span_id = "b" * 16
    explicit_parent = parse_traceparent_strict(
        f"00-{explicit_trace_id}-{explicit_span_id}-01",
        tracestate="ello=explicit",
    )

    with tracing.start_harness_run(
        harness="native",
        run_id="1" * 32,
        session_id="sess-outer",
    ) as outer:
        assert outer.trace_context is not None
        outer_span_id = outer.trace_context.span_id

        # 1. 显式传入 parent_context 必须覆盖外层活跃 OTel Span
        with tracing.start_harness_run(
            harness="claude",
            run_id="2" * 32,
            session_id="sess-explicit",
            parent_context=explicit_parent,
        ) as inner_explicit:
            assert inner_explicit.trace_context is not None
            assert inner_explicit.trace_context.trace_id == explicit_trace_id
            assert inner_explicit.trace_context.parent_span_id == explicit_span_id
            assert inner_explicit.trace_context.tracestate == "ello=explicit"

        # 2. 在活跃外层 Span 内嵌套 child_trace_scope() 时，HarnessRunSpan 与 _TraceObserver 均尊重内层子作用域
        with child_trace_scope(tracestate="ello=nested") as scoped_child:
            assert scoped_child.trace_id == "1" * 32
            assert scoped_child.parent_span_id == outer_span_id
            assert scoped_child.span_id != outer_span_id

            with tracing.start_harness_run(
                harness="codex",
                run_id="3" * 32,
                session_id="sess-scoped-harness",
            ) as inner_scoped:
                assert inner_scoped.trace_context is not None
                assert inner_scoped.trace_context.trace_id == "1" * 32
                assert inner_scoped.trace_context.parent_span_id == scoped_child.span_id
                assert inner_scoped.trace_context.tracestate == "ello=nested"

            observer = tracing.attach("sess-scoped-native", AgentDefinition(name="worker", prompt="p"))
            observer.emit(RunStarted(run_id="4" * 32))
            observer.emit(RunCompleted(run_id="4" * 32, result=AgentResult(run_id="4" * 32, output="ok", turns=1)))

    spans = exporter.get_finished_spans()
    by_session = {(span.attributes or {}).get("session.id"): span for span in spans}

    explicit_span = by_session["sess-explicit"]
    assert explicit_span.context is not None and explicit_span.parent is not None
    assert format(explicit_span.context.trace_id, "032x") == explicit_trace_id
    assert format(explicit_span.parent.span_id, "016x") == explicit_span_id

    scoped_harness_span = by_session["sess-scoped-harness"]
    assert scoped_harness_span.context is not None and scoped_harness_span.parent is not None
    assert format(scoped_harness_span.context.trace_id, "032x") == "1" * 32
    assert format(scoped_harness_span.parent.span_id, "016x") == scoped_child.span_id

    scoped_native_span = by_session["sess-scoped-native"]
    assert scoped_native_span.context is not None and scoped_native_span.parent is not None
    assert format(scoped_native_span.context.trace_id, "032x") == "1" * 32
    assert format(scoped_native_span.parent.span_id, "016x") == scoped_child.span_id
    assert get_current_trace_context() is None
