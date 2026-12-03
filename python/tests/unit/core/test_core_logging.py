"""core/logging.py 统一结构化日志入口 `log`、Trace 关联与 event_name 契约单元测试。"""

from __future__ import annotations

import io
import json

import pytest

from ello.core.logging import (
    bind_request_context,
    clear_request_context,
    configure_logging,
    log,
    log_context,
    shutdown_logging,
)
from ello.tracing.context import new_trace_context, trace_context_scope


def test_structured_log_emits_event_name_trace_id_and_preserves_callsite() -> None:
    sink = io.StringIO()
    configure_logging(sink, level="DEBUG", log_format="json")
    try:
        trace_ctx = new_trace_context()
        with trace_context_scope(trace_ctx), log_context(request_id="req_42", run_id="run_99"):
            bound = log.bind(component="runtime")
            bound.info("运行时状态切换", event_name="runtime_state_changed", state="ready")
    finally:
        shutdown_logging()

    lines = sink.getvalue().splitlines()
    assert len(lines) == 1
    record = json.loads(lines[0])["record"]
    assert record["message"] == "运行时状态切换"
    assert record["function"] == "test_structured_log_emits_event_name_trace_id_and_preserves_callsite"
    extra = record["extra"]
    assert extra["event_name"] == "runtime_state_changed"
    assert extra["component"] == "runtime"
    assert extra["state"] == "ready"
    assert extra["request_id"] == "req_42"
    assert extra["run_id"] == "run_99"
    assert extra["trace_id"] == trace_ctx.trace_id
    assert extra["span_id"] == trace_ctx.span_id


@pytest.mark.parametrize("bad_event", ["", "UpperCase", "has-dash", "has space", "123_num"])
def test_structured_log_rejects_non_snake_case_event_name(bad_event: str) -> None:
    sink = io.StringIO()
    configure_logging(sink, level="INFO", log_format="json")
    try:
        with pytest.raises(ValueError, match="lowercase snake_case"):
            log.info("invalid event", event_name=bad_event)
    finally:
        shutdown_logging()


def test_bind_and_clear_request_context_roundtrip() -> None:
    sink = io.StringIO()
    configure_logging(sink, level="INFO", log_format="json")
    token = bind_request_context(request_id="req_bind_1", session_id="sess_7")
    try:
        log.warning("上下文绑定生效", event_name="context_bound")
    finally:
        clear_request_context(token)

    try:
        log.info("上下文已清理", event_name="context_cleared")
    finally:
        shutdown_logging()

    records = [json.loads(line)["record"]["extra"] for line in sink.getvalue().splitlines()]
    assert len(records) == 2
    assert records[0]["request_id"] == "req_bind_1"
    assert records[0]["session_id"] == "sess_7"
    assert "request_id" not in records[1]
    assert "session_id" not in records[1]
