"""_TraceObserver：一个会话的 run、工具与 compaction span。

回调在产生事件的 task 内同步执行：run span 在 producer task 内 attach 为当前 span，之后该 task 中的模型请求
成为它的子节点；工具 span 在各自的调用子 task 内 attach 与 detach。
"""

from contextvars import Token
from typing import Literal

from opentelemetry import context, trace
from opentelemetry.context import Context
from opentelemetry.trace import Span, Status, StatusCode, Tracer

from ello.core.settings import ContentPolicy
from ello_agent import AgentDefinition, AgentEvent
from ello_agent.events import (
    CompactionFailed,
    CompactionStarted,
    ContextCompacted,
    ContextPruned,
    ModelRetrying,
    RunCancelled,
    RunCompleted,
    RunFailed,
    RunStarted,
    ToolCalled,
    ToolFinished,
)
from ello_agent.messages import FunctionCallItem
from ello_agent.session import MessageRecord, SessionRecord

from .ids import pending_trace_id

type _Attached = tuple[Span, Token[Context]]

__all__ = ["_TraceObserver"]


class _TraceObserver:
    """一个会话的 span；`close` 结束全部未结束的 span（会话注销时）。"""

    def __init__(self, tracer: Tracer, session_id: str, definition: AgentDefinition, *, content: ContentPolicy) -> None:
        self._tracer = tracer
        self._session_id = session_id
        self._definition = definition
        self._full = content == "full"
        self._run: _Attached | None = None
        self._tools: dict[str, _Attached] = {}
        self._compaction: _Attached | None = None
        self._awaiting_input = False

    def record(self, record: SessionRecord) -> None:
        if isinstance(record, MessageRecord) and record.data.usage is not None and self._run:
            with self._tracer.start_as_current_span("responses_request") as span:
                span.set_attributes(
                    {
                        "gen_ai.request.model": record.data.model or "",
                        "gen_ai.usage.input_tokens": record.data.usage.input_tokens,
                        "gen_ai.usage.output_tokens": record.data.usage.output_tokens,
                    }
                )
        if not (self._full and self._awaiting_input and self._run is not None and isinstance(record, MessageRecord)):
            return
        if record.data.role in ("user", "tool"):
            self._awaiting_input = False
            self._run[0].set_attribute("langfuse.observation.input", record.data.text)

    def emit(self, event: AgentEvent) -> None:
        match event:
            case RunStarted(run_id=run_id):
                self._start_run(run_id)
            case ToolCalled(call=call):
                self._start_tool(call)
            case ToolFinished(result=result):
                attached = self._tools.pop(result.tool_call_id or "", None)
                if attached is not None:
                    span, token = attached
                    outcome = result.outcome or "success"
                    span.set_attribute("ello.tool.outcome", outcome)
                    if outcome == "failed":
                        code = result.metadata.get("code") if isinstance(result.metadata, dict) else None
                        span.set_status(Status(StatusCode.ERROR))
                        span.set_attribute("error.type", str(code or "failed"))
                    if self._full:
                        span.set_attribute("gen_ai.tool.call.result", result.text)
                    context.detach(token)
                    span.end()
            case CompactionStarted(trigger=trigger):
                self._end_compaction(cancelled=True, detach=True)
                parent = None if trigger == "manual" else context.get_current()
                span = self._tracer.start_span(f"compaction {trigger}", context=parent)
                span.set_attribute("ello.compaction.trigger", trigger)
                if trigger == "manual":
                    self._root_attributes(span, extra=("compaction",))
                self._compaction = (span, context.attach(trace.set_span_in_context(span)))
            case ContextCompacted(tokens_before=before, tokens_after=after):
                if self._compaction is not None:
                    self._compaction[0].set_attributes({"ello.tokens_before": before, "ello.tokens_after": after})
                self._end_compaction(cancelled=False, detach=True)
            case CompactionFailed(error=error, disabled=disabled):
                if self._compaction is not None:
                    span = self._compaction[0]
                    span.set_status(Status(StatusCode.ERROR))
                    span.set_attributes({"error.type": error.code.value, "ello.compaction.disabled": disabled})
                self._end_compaction(cancelled=False, detach=True)
            case ModelRetrying(attempt=attempt, delay=delay, error=error):
                if self._run is not None:
                    attributes = {"ello.attempt": attempt, "ello.delay": delay, "error.type": error.code.value}
                    self._run[0].add_event("model.retry", attributes)
            case ContextPruned(tokens_before=before, tokens_after=after, pruned=pruned):
                if self._run is not None:
                    attributes = {"ello.tokens_before": before, "ello.tokens_after": after, "ello.pruned": pruned}
                    self._run[0].add_event("context.pruned", attributes)
            case RunCompleted(result=result):
                self._end_run("completed", output=result.output)
            case RunFailed(error=error):
                self._end_run("failed", error=error.code.value, message=error.message)
            case RunCancelled():
                self._end_run("cancelled")
            case _:
                pass

    def close(self) -> None:
        """会话注销：以 cancelled 结束仍未结束的 span，不 detach（它们的 task 已结束）。"""
        for span, _ in self._tools.values():
            _cancel(span)
        self._tools.clear()
        if self._compaction is not None:
            _cancel(self._compaction[0])
            self._compaction = None
        if self._run is not None:
            self._run[0].set_attribute("ello.run.status", "cancelled")
            _cancel(self._run[0])
            self._run = None

    def _start_run(self, run_id: str) -> None:
        if self._run is not None:
            self._end_run("cancelled")
        else:
            self._end_compaction(cancelled=True, detach=True)
        root = not trace.get_current_span().get_span_context().is_valid
        token = pending_trace_id.set(int(run_id, 16) if root and _is_trace_id(run_id) else None)
        try:
            span = self._tracer.start_span(f"invoke_agent {self._definition.name}")
        finally:
            pending_trace_id.reset(token)
        span.set_attributes(
            {
                "gen_ai.operation.name": "invoke_agent",
                "gen_ai.agent.name": self._definition.name,
                "gen_ai.conversation.id": self._session_id,
                "ello.run_id": run_id,
                "ello.session_id": self._session_id,
            }
        )
        if root:
            self._root_attributes(span)
        self._run = (span, context.attach(trace.set_span_in_context(span)))
        self._awaiting_input = True

    def _start_tool(self, call: FunctionCallItem) -> None:
        name = call.name
        call_id = call.call_id
        if (previous := self._tools.pop(call_id, None)) is not None:
            prev_span, prev_token = previous
            context.detach(prev_token)
            _cancel(prev_span)
        span = self._tracer.start_span(f"execute_tool {name}")
        span.set_attributes({"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": name})
        span.set_attribute("gen_ai.tool.call.id", call_id)
        if self._full:
            span.set_attribute("gen_ai.tool.call.arguments", call.arguments)
        self._tools[call_id] = (span, context.attach(trace.set_span_in_context(span)))

    def _end_run(
        self,
        status: Literal["completed", "failed", "cancelled"],
        *,
        output: str | None = None,
        error: str | None = None,
        message: str | None = None,
    ) -> None:
        for span, _ in self._tools.values():
            _cancel(span)
        self._tools.clear()
        self._end_compaction(cancelled=True, detach=True)
        if self._run is None:
            return
        span, token = self._run
        self._run = None
        span.set_attribute("ello.run.status", status)
        if status == "failed":
            span.set_status(Status(StatusCode.ERROR, message if self._full else None))
            span.set_attribute("error.type", error or "failed")
        elif status == "cancelled":
            span.set_attribute("langfuse.observation.level", "WARNING")
        if self._full and output is not None:
            span.set_attribute("langfuse.observation.output", output)
        context.detach(token)
        span.end()

    def _end_compaction(self, *, cancelled: bool, detach: bool) -> None:
        if self._compaction is None:
            return
        span, token = self._compaction
        self._compaction = None
        if detach:
            context.detach(token)
        if cancelled:
            _cancel(span)
        else:
            span.end()

    def _root_attributes(self, span: Span, extra: tuple[str, ...] = ()) -> None:
        span.set_attribute("session.id", self._session_id)
        span.set_attribute("langfuse.trace.tags", [self._definition.name, *extra])


def _cancel(span: Span) -> None:
    span.set_attribute("ello.cancelled", True)
    span.end()


def _is_trace_id(value: str) -> bool:
    return len(value) == 32 and all(c in "0123456789abcdef" for c in value) and int(value, 16) != 0
