# pyright: strict
"""`llm.request` 真实耗时与 TTFT、Token/缓存/成本估算，以及四大 Harness 统一 Span 单元测试。"""

from __future__ import annotations

from typing import cast

import pytest
from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

from ello.services.realtime.session_bus import HarnessId
from ello.tracing import (
    ATTR_ELLO_DURATION_MS,
    ATTR_ELLO_HARNESS,
    ATTR_ELLO_RUN_STATUS,
    ATTR_ELLO_TOOL_OUTCOME,
    ATTR_GEN_AI_CACHED_TOKENS,
    ATTR_GEN_AI_INPUT_TOKENS,
    ATTR_GEN_AI_OUTPUT_TOKENS,
    ATTR_GEN_AI_REASONING_TOKENS,
    ATTR_GEN_AI_REQUEST_MODEL,
    ATTR_LLM_CACHE_HIT_RATIO,
    ATTR_LLM_CACHE_SAVINGS_USD_EST,
    ATTR_LLM_COST_USD_EST,
    ATTR_LLM_DURATION_MS,
    ATTR_LLM_RETRIES,
    ATTR_LLM_STREAM_KIND,
    ATTR_LLM_TTFT_MS,
    EVENT_LLM_TTFT,
    SPAN_HARNESS_RUN,
    SPAN_HARNESS_TOOL,
    SPAN_LLM_REQUEST,
    ModelPricing,
    compute_llm_metrics,
    parse_traceparent_strict,
    resolve_model_pricing,
)
from ello.tracing.pipeline import Tracing
from ello_agent import AgentDefinition
from ello_agent.errors import ModelProviderError
from ello_agent.events import (
    AgentResult,
    CompactionStarted,
    ContextCompacted,
    ModelCompleted,
    ModelRetrying,
    ModelStream,
    RunCompleted,
    RunFailed,
    RunStarted,
)
from ello_agent.messages import AssistantMessageItem, ItemMeta, Message, OutputTextPart, ResponseUsage, UsageTotals
from ello_agent.session import MessageRecord


class FakeClock:
    """确定性单调时钟与纳秒挂钟，避免测试依赖真实 sleep。"""

    def __init__(self, start_sec: float = 100.0, start_wall_ns: int = 1_700_000_000_000_000_000) -> None:
        self._mono = start_sec
        self._wall_ns = start_wall_ns

    def monotonic(self) -> float:
        return self._mono

    def wall_ns(self) -> int:
        return self._wall_ns

    def advance_ms(self, millis: float) -> None:
        self._mono += millis / 1000.0
        self._wall_ns += round(millis * 1_000_000)


def _assistant_record(
    seq: int,
    *,
    run_id: str,
    model: str,
    text: str,
    usage: ResponseUsage,
) -> MessageRecord:
    message = Message(
        item=AssistantMessageItem(content=[OutputTextPart(text=text)]),
        meta=ItemMeta(run_id=run_id, model=model, usage=usage),
    )
    return MessageRecord(seq=seq, data=message)


def test_llm_request_span_records_real_duration_ttft_and_cost_metrics() -> None:
    """回归测试：修复旧版 `llm.request` 瞬间开关耗时恒 0ms 缺陷，验证真实耗时、TTFT 与费用估算。"""
    clock = FakeClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="metadata",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )
    observer = tracing.attach("sess-1", AgentDefinition(name="dev-lead", prompt="p", model="claude-sonnet-4-6"))
    run_id = "1" * 32

    observer.emit(RunStarted(run_id=run_id))
    observer.record(MessageRecord(seq=1, data=Message.user("解释一下 WAL", run_id=run_id)))

    # 模拟模型首字等待 125ms
    clock.advance_ms(125.0)
    observer.emit(ModelStream(run_id=run_id, kind="reasoning", text="思考中...", item_index=0))

    # 后续分片不得覆盖首分片 TTFT
    clock.advance_ms(75.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="SQLite WAL ", item_index=1))
    clock.advance_ms(220.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="支持并发读。", item_index=1))

    # 总请求耗时 = 125 + 75 + 220 + 30 = 450ms
    clock.advance_ms(30.0)
    usage = ResponseUsage(input_tokens=100_000, output_tokens=2_000, cached_tokens=80_000, reasoning_tokens=500)
    observer.record(
        _assistant_record(2, run_id=run_id, model="claude-sonnet-4-6", text="SQLite WAL 支持并发读。", usage=usage)
    )
    observer.emit(ModelCompleted(run_id=run_id))
    observer.emit(RunCompleted(run_id=run_id, result=AgentResult(run_id=run_id, output="ok", turns=1)))

    spans = exporter.get_finished_spans()
    llm_span = next(span for span in spans if span.name == SPAN_LLM_REQUEST)
    attrs = llm_span.attributes or {}

    assert llm_span.start_time is not None and llm_span.end_time is not None
    native_duration_ms = (llm_span.end_time - llm_span.start_time) / 1_000_000.0
    assert native_duration_ms == pytest.approx(450.0)
    assert attrs[ATTR_LLM_DURATION_MS] == pytest.approx(450.0)
    assert attrs[ATTR_LLM_TTFT_MS] == pytest.approx(125.0)
    assert cast(float, attrs[ATTR_LLM_TTFT_MS]) < cast(float, attrs[ATTR_LLM_DURATION_MS])

    assert attrs[ATTR_GEN_AI_REQUEST_MODEL] == "claude-sonnet-4-6"
    assert attrs[ATTR_GEN_AI_INPUT_TOKENS] == 100_000
    assert attrs[ATTR_GEN_AI_OUTPUT_TOKENS] == 2_000
    assert attrs[ATTR_GEN_AI_CACHED_TOKENS] == 80_000
    assert attrs[ATTR_GEN_AI_REASONING_TOKENS] == 500
    assert attrs[ATTR_LLM_CACHE_HIT_RATIO] == pytest.approx(0.8)

    # claude-sonnet-4: input=$3/M, cache_read=$0.3/M, output=$15/M
    # uncached=20k ($0.06) + cached=80k ($0.024) + output=2k ($0.03) = $0.114
    # savings = 80k * ($3.0 - $0.3) / 1M = $0.216
    assert attrs[ATTR_LLM_COST_USD_EST] == pytest.approx(0.114)
    assert attrs[ATTR_LLM_CACHE_SAVINGS_USD_EST] == pytest.approx(0.216)

    ttft_events = [event for event in llm_span.events if event.name == EVENT_LLM_TTFT]
    assert len(ttft_events) == 1
    assert ttft_events[0].attributes is not None
    assert ttft_events[0].attributes["ttft_ms"] == pytest.approx(125.0)
    assert ttft_events[0].attributes[ATTR_LLM_STREAM_KIND] == "reasoning"
    assert llm_span.start_time < ttft_events[0].timestamp < llm_span.end_time


def test_compaction_time_is_excluded_from_llm_request_duration() -> None:
    """自动压缩耗时不应污染后续 `llm.request` Span 的启动时刻与耗时统计。"""
    clock = FakeClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="metadata",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )
    observer = tracing.attach("sess-compact", AgentDefinition(name="ello", prompt="p", model="gpt-5"))
    run_id = "2" * 32

    observer.emit(RunStarted(run_id=run_id))
    observer.record(MessageRecord(seq=1, data=Message.user("hi", run_id=run_id)))

    # 自动压缩耗时 500ms
    clock.advance_ms(10.0)
    observer.emit(CompactionStarted(run_id=run_id, trigger="auto"))
    clock.advance_ms(500.0)
    observer.emit(ContextCompacted(run_id=run_id, trigger="auto", tokens_before=90_000, tokens_after=20_000))

    # 压缩后的真实模型请求：TTFT 60ms，总耗时 180ms
    clock.advance_ms(60.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="done", item_index=0))
    clock.advance_ms(120.0)
    observer.record(
        _assistant_record(
            2,
            run_id=run_id,
            model="gpt-5",
            text="done",
            usage=ResponseUsage(input_tokens=20_000, output_tokens=500, cached_tokens=10_000),
        )
    )
    observer.emit(RunCompleted(run_id=run_id, result=AgentResult(run_id=run_id, output="done", turns=1)))

    llm_span = next(span for span in exporter.get_finished_spans() if span.name == SPAN_LLM_REQUEST)
    attrs = llm_span.attributes or {}
    assert attrs[ATTR_LLM_TTFT_MS] == pytest.approx(60.0)
    assert attrs[ATTR_LLM_DURATION_MS] == pytest.approx(180.0)


def test_model_retry_resets_ttft_and_aborted_usage_closes_failed_llm_span() -> None:
    """重试后记录重试次数并刷新首分片 TTFT；运行失败携带 aborted_usage 时正确关闭 `llm.request`。"""
    clock = FakeClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="metadata",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )
    observer = tracing.attach("sess-retry", AgentDefinition(name="ello", prompt="p", model="gpt-5"))
    run_id = "3" * 32

    observer.emit(RunStarted(run_id=run_id))
    observer.record(MessageRecord(seq=1, data=Message.user("retry me", run_id=run_id)))

    # 第一次尝试在 50ms 后流出一字但随后失败重试
    clock.advance_ms(50.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="x", item_index=0))
    clock.advance_ms(50.0)
    observer.emit(ModelRetrying(run_id=run_id, attempt=1, delay=0.5, error=ModelProviderError("rate limit")))

    # 第二次尝试在总计 200ms 时吐出首字，350ms 时彻底失败并带 aborted_usage
    clock.advance_ms(100.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="partial", item_index=0))
    clock.advance_ms(150.0)
    observer.emit(
        RunFailed(
            run_id=run_id,
            error=ModelProviderError("upstream down"),
            aborted_usage=ResponseUsage(input_tokens=4_000, output_tokens=50),
        )
    )

    llm_span = next(span for span in exporter.get_finished_spans() if span.name == SPAN_LLM_REQUEST)
    attrs = llm_span.attributes or {}
    assert attrs[ATTR_LLM_RETRIES] == 1
    assert attrs[ATTR_LLM_TTFT_MS] == pytest.approx(200.0)
    assert attrs[ATTR_LLM_DURATION_MS] == pytest.approx(350.0)
    assert attrs[ATTR_GEN_AI_INPUT_TOKENS] == 4_000
    assert attrs[ATTR_GEN_AI_OUTPUT_TOKENS] == 50
    assert llm_span.status.status_code.name == "ERROR"


@pytest.mark.parametrize("harness", ["native", "claude", "codex", "agy"])
def test_unified_harness_run_llm_and_tool_spans_for_all_four_harnesses(harness: HarnessId) -> None:
    """四大 Harness（native/claude/codex/agy）均产出统一 `harness.run`、`llm.request` 与 `harness.tool` Span。"""
    clock = FakeClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="full",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )
    run_id = "a" * 32

    with tracing.start_harness_run(
        harness=harness,
        run_id=run_id,
        session_id=f"sess-{harness}",
        bot_id="bot_01JTEST",
        model="claude-opus-4-6",
    ) as run_span:
        tid, sid, traceparent = run_span.trace_identity()
        assert tid == run_id
        assert parse_traceparent_strict(traceparent).span_id == sid

        child_env = run_span.subprocess_env({"PATH": "/usr/bin"})
        assert child_env["TRACEPARENT"] == traceparent
        assert child_env["PATH"] == "/usr/bin"

        # 流式事件驱动 llm.request 与 TTFT
        llm = run_span.start_llm_request(model="claude-opus-4-6")
        clock.advance_ms(85.0)
        run_span.on_event("thinking.delta", {"delta": "分析任务"})
        clock.advance_ms(40.0)
        run_span.on_event("text.delta", {"delta": "执行工具"})
        clock.advance_ms(75.0)
        summary = llm.finish(
            input_tokens=50_000,
            output_tokens=1_000,
            cached_tokens=40_000,
            cache_write_tokens=5_000,
            reasoning_tokens=300,
        )
        assert summary.duration_ms == pytest.approx(200.0)
        assert summary.ttft_ms == pytest.approx(85.0)
        assert summary.cache_hit_ratio == pytest.approx(0.8)
        assert summary.cost_usd_est > 0.0
        assert summary.cache_savings_usd_est > 0.0

        # 工具调用真实耗时
        run_span.on_event("tool.started", {"call_id": "tc-1", "name": "bash", "arguments": {"cmd": "ls"}})
        clock.advance_ms(140.0)
        run_span.on_event("tool.finished", {"call_id": "tc-1", "outcome": "success", "result": "ok"})
        clock.advance_ms(10.0)

    spans = exporter.get_finished_spans()
    by_name = {span.name: span for span in spans}
    assert {SPAN_HARNESS_RUN, SPAN_LLM_REQUEST, SPAN_HARNESS_TOOL} == set(by_name.keys())

    run_s = by_name[SPAN_HARNESS_RUN]
    llm_s = by_name[SPAN_LLM_REQUEST]
    tool_s = by_name[SPAN_HARNESS_TOOL]

    assert run_s.context is not None and llm_s.parent is not None and tool_s.parent is not None
    assert llm_s.parent.span_id == run_s.context.span_id
    assert tool_s.parent.span_id == run_s.context.span_id
    assert all(span.context is not None and span.context.trace_id == run_s.context.trace_id for span in spans)

    assert (run_s.attributes or {})[ATTR_ELLO_HARNESS] == harness
    assert (run_s.attributes or {})[ATTR_ELLO_RUN_STATUS] == "completed"
    assert (run_s.attributes or {})[ATTR_ELLO_DURATION_MS] == pytest.approx(350.0)
    assert (llm_s.attributes or {})[ATTR_ELLO_HARNESS] == harness
    assert (llm_s.attributes or {})[ATTR_LLM_TTFT_MS] == pytest.approx(85.0)
    assert (llm_s.attributes or {})[ATTR_LLM_DURATION_MS] == pytest.approx(200.0)
    assert (tool_s.attributes or {})[ATTR_ELLO_HARNESS] == harness
    assert (tool_s.attributes or {})[ATTR_ELLO_TOOL_OUTCOME] == "success"
    assert (tool_s.attributes or {})[ATTR_ELLO_DURATION_MS] == pytest.approx(140.0)
    assert all((span.attributes or {}).get("session.id") == f"sess-{harness}" for span in spans)


def test_harness_run_rejects_unknown_harness_and_closes_dangling_children() -> None:
    """非法 Harness 名称立即拒绝；异常退出时自动以 failed 收口并清理未关子 Span。"""
    clock = FakeClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="metadata",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )

    with pytest.raises(ValueError, match="Unsupported harness"):
        tracing.start_harness_run(
            harness=cast(HarnessId, "unknown-cli"),
            run_id="b" * 32,
            session_id="s-bad",
        )

    with (
        pytest.raises(RuntimeError, match="boom"),
        tracing.start_harness_run(
            harness="codex",
            run_id="c" * 32,
            session_id="s-err",
        ) as run_span,
    ):
        run_span.start_llm_request(model="gpt-5-codex")
        run_span.start_tool("tc-dangling", "read")
        clock.advance_ms(50.0)
        raise RuntimeError("boom")

    spans = {span.name: span for span in exporter.get_finished_spans()}
    assert (spans[SPAN_HARNESS_RUN].attributes or {})[ATTR_ELLO_RUN_STATUS] == "failed"
    assert spans[SPAN_HARNESS_RUN].status.status_code.name == "ERROR"
    assert (spans[SPAN_HARNESS_TOOL].attributes or {})[ATTR_ELLO_TOOL_OUTCOME] == "cancelled"
    assert (spans[SPAN_LLM_REQUEST].attributes or {})[ATTR_LLM_DURATION_MS] == pytest.approx(50.0)


def test_pricing_resolution_and_metrics_edge_cases() -> None:
    """覆盖带 provider 前缀的模型匹配、自定义单价覆盖、Anthropic 非包含式计费与未知模型兜底。"""
    resolved = resolve_model_pricing("anthropic/claude-sonnet-4-6")
    assert resolved is not None
    assert resolved.input_per_mtok == 3.0

    # Anthropic 形态：input_tokens 不含 cached_tokens
    anthropic_metrics = compute_llm_metrics(
        input_tokens=10_000,
        output_tokens=2_000,
        cached_tokens=90_000,
        cache_write_tokens=0,
        model="claude-sonnet-4-6",
        input_includes_cached=False,
    )
    assert anthropic_metrics.cache_hit_ratio == pytest.approx(0.9)
    # 10k * $3/M ($0.03) + 90k * $0.3/M ($0.027) + 2k * $15/M ($0.03) = $0.087
    assert anthropic_metrics.cost_usd_est == pytest.approx(0.087)
    # 90k * ($3 - $0.3)/M = $0.243
    assert anthropic_metrics.cache_savings_usd_est == pytest.approx(0.243)

    # 显式 pricing_per_mtok_usd 覆盖
    custom = compute_llm_metrics(
        input_tokens=1_000_000,
        output_tokens=1_000_000,
        cached_tokens=500_000,
        model="custom-model",
        pricing={"input": 4.0, "output": 10.0, "cache_read": 1.0},
    )
    assert custom.cost_usd_est == pytest.approx(12.5)
    assert custom.cache_savings_usd_est == pytest.approx(1.5)

    # 未知模型与 0 token 边界
    unknown = compute_llm_metrics(input_tokens=0, output_tokens=0, model="unknown-local-llm")
    assert unknown.cache_hit_ratio == 0.0
    assert unknown.cost_usd_est == 0.0
    assert unknown.cache_savings_usd_est == 0.0

    with pytest.raises(ValueError, match="input_per_mtok"):
        ModelPricing(input_per_mtok=-1.0, output_per_mtok=1.0)


def test_observer_model_completed_closes_llm_span_without_usage_record() -> None:
    """当上游响应未上报 usage 时，`ModelCompleted` 仍能兜底收口 `llm.request` Span。"""
    clock = FakeClock()
    exporter = InMemorySpanExporter()
    tracing = Tracing(
        exporter,
        content="metadata",
        batch=False,
        clock=clock.monotonic,
        wall_clock_ns=clock.wall_ns,
    )
    observer = tracing.attach("sess-no-usage", AgentDefinition(name="ello", prompt="p", model="gpt-5"))
    run_id = "4" * 32

    observer.emit(RunStarted(run_id=run_id))
    observer.record(MessageRecord(seq=1, data=Message.user("hello", run_id=run_id)))
    clock.advance_ms(35.0)
    observer.emit(ModelStream(run_id=run_id, kind="text", text="world", item_index=0))
    clock.advance_ms(45.0)
    observer.emit(ModelCompleted(run_id=run_id))
    observer.emit(
        RunCompleted(run_id=run_id, result=AgentResult(run_id=run_id, output="world", turns=1, usage=UsageTotals()))
    )

    llm_span = next(span for span in exporter.get_finished_spans() if span.name == SPAN_LLM_REQUEST)
    assert (llm_span.attributes or {})[ATTR_LLM_TTFT_MS] == pytest.approx(35.0)
    assert (llm_span.attributes or {})[ATTR_LLM_DURATION_MS] == pytest.approx(80.0)
