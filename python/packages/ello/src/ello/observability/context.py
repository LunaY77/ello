# pyright: strict
"""基于 `contextvars` 的日志与 Trace 关联上下文绑定（零 `opentelemetry.sdk` 依赖）。"""

from __future__ import annotations

from collections.abc import Generator
from contextlib import contextmanager
from contextvars import ContextVar, Token
from dataclasses import dataclass

LOG_CORRELATION_FIELDS: tuple[str, ...] = (
    "trace_id",
    "span_id",
    "run_id",
    "session_id",
    "bot_id",
    "request_id",
)


@dataclass(frozen=True, slots=True)
class LogCorrelationContext:
    """单协程作用域内的结构化日志关联字段快照。"""

    trace_id: str | None = None
    span_id: str | None = None
    run_id: str | None = None
    session_id: str | None = None
    bot_id: str | None = None
    request_id: str | None = None

    def to_extra(self) -> dict[str, str]:
        """导出所有非空字段字典，供写入 Loguru `record["extra"]`。"""
        fields: dict[str, str | None] = {
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "run_id": self.run_id,
            "session_id": self.session_id,
            "bot_id": self.bot_id,
            "request_id": self.request_id,
        }
        return {key: val for key, val in fields.items() if val}


_EMPTY_CONTEXT = LogCorrelationContext()
_current_log_context: ContextVar[LogCorrelationContext] = ContextVar(
    "ello_log_correlation_context",
    default=_EMPTY_CONTEXT,
)


def _normalize_field(value: str | None) -> str | None:
    if value is None:
        return None
    stripped = value.strip()
    return stripped or None


def get_log_context(*, include_active_trace: bool = True) -> LogCorrelationContext:
    """获取当前协程的有效日志关联上下文；缺省 `trace_id`/`span_id` 时自动补齐活跃 tracing 标识。"""
    current = _current_log_context.get()
    if not include_active_trace or (current.trace_id and current.span_id):
        return current
    from ello.tracing.context import trace_identity

    active = trace_identity()
    if active is None:
        return current
    active_trace_id, active_span_id, _ = active
    return LogCorrelationContext(
        trace_id=current.trace_id or active_trace_id,
        span_id=current.span_id or active_span_id,
        run_id=current.run_id,
        session_id=current.session_id,
        bot_id=current.bot_id,
        request_id=current.request_id,
    )


def bind_log_context(
    *,
    trace_id: str | None = None,
    span_id: str | None = None,
    run_id: str | None = None,
    session_id: str | None = None,
    bot_id: str | None = None,
    request_id: str | None = None,
    replace: bool = False,
) -> Token[LogCorrelationContext]:
    """将指定关联字段绑定到当前协程 `contextvars`，返回用于 `reset_log_context` 的 Token。"""
    base = _EMPTY_CONTEXT if replace else _current_log_context.get()
    next_ctx = LogCorrelationContext(
        trace_id=_normalize_field(trace_id) if trace_id is not None else base.trace_id,
        span_id=_normalize_field(span_id) if span_id is not None else base.span_id,
        run_id=_normalize_field(run_id) if run_id is not None else base.run_id,
        session_id=_normalize_field(session_id) if session_id is not None else base.session_id,
        bot_id=_normalize_field(bot_id) if bot_id is not None else base.bot_id,
        request_id=_normalize_field(request_id) if request_id is not None else base.request_id,
    )
    return _current_log_context.set(next_ctx)


def reset_log_context(token: Token[LogCorrelationContext]) -> None:
    """使用先前 `bind_log_context` 返回的 Token 还原当前协程日志关联上下文。"""
    _current_log_context.reset(token)


@contextmanager
def log_context_scope(
    *,
    trace_id: str | None = None,
    span_id: str | None = None,
    run_id: str | None = None,
    session_id: str | None = None,
    bot_id: str | None = None,
    request_id: str | None = None,
    replace: bool = False,
) -> Generator[LogCorrelationContext]:
    """上下文管理器：在作用域内绑定日志关联字段，退出时无条件还原。"""
    token = bind_log_context(
        trace_id=trace_id,
        span_id=span_id,
        run_id=run_id,
        session_id=session_id,
        bot_id=bot_id,
        request_id=request_id,
        replace=replace,
    )
    try:
        yield get_log_context()
    finally:
        reset_log_context(token)


__all__ = [
    "LOG_CORRELATION_FIELDS",
    "LogCorrelationContext",
    "bind_log_context",
    "get_log_context",
    "log_context_scope",
    "reset_log_context",
]
