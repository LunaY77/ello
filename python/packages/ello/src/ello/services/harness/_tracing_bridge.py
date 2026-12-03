# pyright: strict
"""四大 Harness 共用的 Tracing Span 桥接器（零运行时 `opentelemetry.sdk` 导入）。

负责将 `SubprocessRunHandle`、`CodexDualTrackHandle` 与 `NativeRunHandle` 产出的流式首 Token、
工具调用配对、Token/缓存/费用用量与审批等待事件统一喂给 `HarnessRunSpan` / `LlmRequestSpan` /
`HarnessToolSpan`，并自动检测运行内 Prompt Cache 中断。
"""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import dataclass
from typing import TYPE_CHECKING, Literal

from ello.services.realtime.session_bus import HarnessId
from ello.tracing.context import W3CTraceContext

if TYPE_CHECKING:
    from ello.tracing.harness import HarnessRunSpan, LlmRequestSpan
    from ello.tracing.pipeline import Tracing

type BridgeRunStatus = Literal["completed", "failed", "cancelled"]

_CACHE_BREAK_DROP_RATIO = 0.5


@dataclass(frozen=True, slots=True)
class StreamLlmUsage:
    """外部 CLI 流式解析器产出的单轮 LLM 用量快照，用于收口 `llm.request` Span。"""

    model: str | None = None
    input_tokens: int = 0
    output_tokens: int = 0
    cached_tokens: int = 0
    cache_write_tokens: int = 0
    reasoning_tokens: int = 0
    input_includes_cached: bool = True


def _normalize_tool_outcome(raw: str | None) -> str:
    if not raw or raw == "ok":
        return "success"
    return raw


def to_bridge_run_status(status: str) -> BridgeRunStatus:
    """将 Harness 终态映射为 Span 终态（`completed`/`cancelled`/`failed`）。"""
    if status == "completed":
        return "completed"
    if status == "cancelled":
        return "cancelled"
    return "failed"


class HarnessSpanBridge:
    """单次 Harness 执行的统一 Tracing 观察者（支持借用调度器 `run_span` 或自主托管）。"""

    def __init__(
        self,
        *,
        harness: HarnessId,
        run_id: str,
        session_id: str,
        bot_id: str,
        model: str | None = None,
        swarm_id: str | None = None,
        dispatch_id: str | None = None,
        worktree_id: str | None = None,
        input_text: str | None = None,
        parent_context: W3CTraceContext | None = None,
        borrowed_run_span: HarnessRunSpan | None = None,
        tracing: Tracing | None = None,
    ) -> None:
        self._harness: HarnessId = harness
        self._model = model
        self._owns_span = False
        self._run_span: HarnessRunSpan | None = borrowed_run_span
        self._active_llm: LlmRequestSpan | None = None
        self._open_tool_ids: set[str] = set()
        self._prev_cached_tokens: int | None = None
        self._finished = False

        if self._run_span is None and tracing is not None:
            self._run_span = tracing.start_harness_run(
                harness=harness,
                run_id=run_id,
                session_id=session_id,
                bot_id=bot_id,
                model=model,
                swarm_id=swarm_id,
                dispatch_id=dispatch_id,
                worktree_id=worktree_id,
                input_text=input_text,
                parent_context=parent_context,
            )
            self._owns_span = True

    @property
    def run_span(self) -> HarnessRunSpan | None:
        """当前绑定的 `HarnessRunSpan`（未启用 tracing 时为 None）。"""
        return self._run_span

    @property
    def trace_context(self) -> W3CTraceContext | None:
        """当前活跃 `HarnessRunSpan` 对应的 W3C Trace Context。"""
        if self._run_span is None:
            return None
        return self._run_span.trace_context

    def start_turn_llm(self, *, model: str | None = None, input_payload: object = None) -> None:
        """在发送新一轮模型提示词时开启 `llm.request` 子 Span 以精确测算 TTFT 与总耗时。"""
        if self._run_span is None or self._finished:
            return
        if self._active_llm is not None and not self._active_llm.closed:
            return
        self._active_llm = self._run_span.start_llm_request(
            model=model or self._model,
            input_payload=input_payload,
        )

    def on_first_chunk(self, kind: str = "text") -> None:
        """收到首个文本/推理/工具分片时记录 `ttft_ms` 与 `langfuse.observation.completion_start_time`。"""
        if self._run_span is None or self._finished:
            return
        if self._active_llm is None or self._active_llm.closed:
            self._active_llm = self._run_span.start_llm_request(model=self._model)
        self._active_llm.record_first_token(kind=kind)

    def on_llm_retry(self, *, attempt: int, delay: float, error_type: str) -> None:
        """记录当前模型请求的重试事件并重置首字计时标记。"""
        if self._run_span is None or self._finished:
            return
        if self._active_llm is None or self._active_llm.closed:
            self._active_llm = self._run_span.start_llm_request(model=self._model)
        self._active_llm.record_retry(attempt=attempt, delay=delay, error_type=error_type)

    def on_llm_usage(
        self,
        usage: StreamLlmUsage,
        *,
        output_payload: object = None,
    ) -> None:
        """收口当前轮次 `llm.request` Span，写入真实耗时、Token/缓存拆解与估算费用，并检测缓存中断。"""
        if self._run_span is None or self._finished:
            return
        self._detect_cache_break(usage)
        if self._active_llm is None or self._active_llm.closed:
            self._active_llm = self._run_span.start_llm_request(model=usage.model or self._model)
        self._active_llm.finish(
            model=usage.model or self._model,
            input_tokens=usage.input_tokens,
            output_tokens=usage.output_tokens,
            cached_tokens=usage.cached_tokens,
            cache_write_tokens=usage.cache_write_tokens,
            reasoning_tokens=usage.reasoning_tokens,
            input_includes_cached=usage.input_includes_cached,
            output_payload=output_payload,
            status="completed",
        )
        self._active_llm = None

    def on_tool_started(
        self,
        call_id: str,
        tool_name: str,
        *,
        arguments: object = None,
    ) -> None:
        """按 `call_id` 开启 `harness.tool` 子 Span。"""
        if self._run_span is None or self._finished or not call_id:
            return
        if self._active_llm is not None and not self._active_llm.closed and self._active_llm.ttft_ms is None:
            self._active_llm.record_first_token(kind="tool_call")
        self._run_span.start_tool(call_id, tool_name, arguments=arguments)
        self._open_tool_ids.add(call_id)

    def on_tool_finished(
        self,
        call_id: str,
        *,
        outcome: str = "success",
        result: object = None,
        error_type: str | None = None,
        error_message: str | None = None,
        meta: Mapping[str, object] | None = None,
    ) -> None:
        """按 `call_id` 配对结束对应的 `harness.tool` 子 Span。"""
        if self._run_span is None or self._finished or not call_id:
            return
        self._open_tool_ids.discard(call_id)
        self._run_span.finish_tool(
            call_id,
            outcome=_normalize_tool_outcome(outcome),
            result=result,
            error_type=error_type,
            error_message=error_message,
            meta=meta,
        )

    def record_approval(
        self,
        status: Literal["requested", "answered"],
        *,
        approval_id: str,
        tool_name: str | None = None,
        decision: str | None = None,
        wait_ms: float | None = None,
    ) -> None:
        """记录交互式工具审批等待/放行事件。"""
        if self._run_span is None or self._finished:
            return
        self._run_span.record_approval_event(
            status,
            approval_id=approval_id,
            tool_name=tool_name,
            decision=decision,
            wait_ms=wait_ms,
        )

    def finish_run(
        self,
        *,
        status: BridgeRunStatus,
        output: str | None = None,
        error_type: str | None = None,
        error_message: str | None = None,
    ) -> None:
        """收口未关闭的子 Span；仅在当前桥接器自主拥有 `run_span` 时结束它（幂等）。"""
        if self._finished:
            return
        self._finished = True
        if self._run_span is None:
            return

        for open_call_id in list(self._open_tool_ids):
            self._run_span.finish_tool(open_call_id, outcome="cancelled")
        self._open_tool_ids.clear()

        if self._active_llm is not None and not self._active_llm.closed:
            self._active_llm.finish(
                model=self._model,
                output_payload=output,
                status=status,
                error_type=error_type,
                error_message=error_message,
            )
        self._active_llm = None

        if self._owns_span and not self._run_span.closed:
            self._run_span.finish(
                status=status,
                output=output,
                error_type=error_type,
                error_message=error_message,
            )

    def _detect_cache_break(self, usage: StreamLlmUsage) -> None:
        if self._run_span is None:
            return
        prev = self._prev_cached_tokens
        curr = usage.cached_tokens
        if (
            prev is not None
            and prev > 0
            and usage.input_tokens > 0
            and (curr == 0 or curr < int(prev * _CACHE_BREAK_DROP_RATIO))
        ):
            self._run_span.record_prompt_cache_break(
                reason="cached_tokens_dropped",
                cached_tokens_before=prev,
                cached_tokens_after=curr,
            )
        self._prev_cached_tokens = curr


__all__ = [
    "BridgeRunStatus",
    "HarnessSpanBridge",
    "StreamLlmUsage",
    "to_bridge_run_status",
]
