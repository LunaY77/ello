"""root run 的 trace ID 等于 run_id：观察者在启动 root run span 的那一行之前设置，之后立即 reset。"""

from contextvars import ContextVar

from opentelemetry.sdk.trace.id_generator import RandomIdGenerator

pending_trace_id: ContextVar[int | None] = ContextVar("ello_pending_trace_id", default=None)


class RunTraceIds(RandomIdGenerator):
    """有待用的 trace ID 时用它，否则随机。"""

    def generate_trace_id(self) -> int:
        return pending_trace_id.get() or super().generate_trace_id()
