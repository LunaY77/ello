# pyright: strict
"""AGY `stream-json` 事件流解析与用量统计辅助模块。"""

from __future__ import annotations

from collections.abc import Callable, Mapping
from typing import Any, cast

from pydantic import JsonValue

from ello.services.realtime import SessionEventType

from ._tracing_bridge import StreamLlmUsage
from .agy_guard import classify_agy_error, estimate_agy_context, int_value
from .base import HarnessEvent, HarnessProcessError, HarnessRunRequest
from .subprocess_exec import SubprocessStreamState

type OutputRedactorFn = Callable[[str, JsonValue | Mapping[str, JsonValue]], JsonValue]
type TextRedactorFn = Callable[[str], str]


def accumulate_agy_usage(
    usage_map: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
) -> HarnessEvent:
    """累计 AGY 用量并构造 `context.updated` 事件。"""
    inp = int_value(usage_map, "input_tokens") or int_value(usage_map, "prompt_tokens")
    out = int_value(usage_map, "output_tokens") or int_value(usage_map, "completion_tokens")
    cache_read = int_value(usage_map, "cache_read_tokens") or int_value(usage_map, "cache_read_input_tokens")
    cache_write = int_value(usage_map, "cache_creation_input_tokens") or int_value(usage_map, "cache_write_tokens")
    state.requests += 1
    state.prompt_tokens += inp
    state.completion_tokens += out
    state.cache_read_tokens += cache_read
    state.cache_write_tokens += cache_write
    state.record_llm_usage(
        StreamLlmUsage(
            model=request.model,
            input_tokens=inp,
            output_tokens=out,
            cached_tokens=cache_read,
            cache_write_tokens=cache_write,
            input_includes_cached=False,
        )
    )
    prev = state.context.tokens if state.context is not None else 0
    snapshot = estimate_agy_context(usage_map, prev_tokens=prev, window=default_context_window)
    state.context = snapshot
    return HarnessEvent(
        event=SessionEventType.CONTEXT_UPDATED,
        session_id=request.session_id,
        harness="agy",
        run_id=request.run_id,
        payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
    )


def _translate_step_body(
    step_type: str,
    step: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    redact_output: OutputRedactorFn,
) -> HarnessEvent | None:
    if step_type in {"text", "assistant_text", "text_delta"}:
        delta = str(step.get("delta") or step.get("text") or step.get("content") or "")
        if not delta:
            return None
        state.text_chunks.append(delta)
        return HarnessEvent(
            event=SessionEventType.TEXT_DELTA,
            session_id=request.session_id,
            harness="agy",
            run_id=request.run_id,
            payload={"delta": delta},
        )
    if step_type in {"thinking", "reasoning", "thinking_delta"}:
        delta = str(step.get("delta") or step.get("text") or step.get("content") or "")
        if not delta:
            return None
        state.thinking_chunks.append(delta)
        return HarnessEvent(
            event=SessionEventType.THINKING_DELTA,
            session_id=request.session_id,
            harness="agy",
            run_id=request.run_id,
            payload={"delta": delta},
        )
    if step_type in {"tool_call", "tool_started"}:
        state.tool_calls += 1
        call_id = str(step.get("call_id") or step.get("id") or f"agy_call_{state.tool_calls}")
        tool_name = str(step.get("name") or step.get("tool") or "tool")
        state.record_tool_arguments(call_id, step.get("arguments") or step.get("input"))
        return HarnessEvent(
            event=SessionEventType.TOOL_STARTED,
            session_id=request.session_id,
            harness="agy",
            run_id=request.run_id,
            payload={"call_id": call_id, "name": tool_name, "display_title": tool_name},
        )
    if step_type in {"tool_result", "tool_finished"}:
        call_id = str(step.get("call_id") or step.get("id") or "")
        tool_name = str(step.get("name") or step.get("tool") or "tool")
        safe_out = redact_output(tool_name, cast(JsonValue, step.get("output") or step.get("content") or ""))
        outcome = "failed" if step.get("is_error") or step.get("status") == "failed" else "ok"
        return HarnessEvent(
            event=SessionEventType.TOOL_FINISHED,
            session_id=request.session_id,
            harness="agy",
            run_id=request.run_id,
            payload={"call_id": call_id, "name": tool_name, "outcome": outcome, "output": safe_out},
        )
    return None


def _translate_step_update(
    frame: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_output: OutputRedactorFn,
) -> list[HarnessEvent]:
    events: list[HarnessEvent] = []
    raw_step = frame.get("step")
    step: Mapping[str, Any] = cast(Mapping[str, Any], raw_step) if isinstance(raw_step, Mapping) else frame
    step_type = str(step.get("type") or frame.get("step_type") or "").lower()
    body_event = _translate_step_body(step_type, step, request, state, redact_output=redact_output)
    if body_event is not None:
        events.append(body_event)
    raw_usage = step.get("usage") or frame.get("usage")
    if isinstance(raw_usage, Mapping):
        events.append(
            accumulate_agy_usage(
                cast(Mapping[str, Any], raw_usage),
                request,
                state,
                default_context_window=default_context_window,
            )
        )
    return events


def _translate_result_frame(
    frame: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_text: TextRedactorFn,
) -> list[HarnessEvent]:
    state.turn_completed = True
    events: list[HarnessEvent] = []
    raw_usage = frame.get("usage")
    if isinstance(raw_usage, Mapping) and state.requests == 0:
        events.append(
            accumulate_agy_usage(
                cast(Mapping[str, Any], raw_usage),
                request,
                state,
                default_context_window=default_context_window,
            )
        )
    if frame.get("is_error") or frame.get("status") == "error":
        status_raw = frame.get("http_status")
        status_code = status_raw if isinstance(status_raw, int) else None
        msg = f"{frame.get('error_code', '')} {frame.get('error', '')} {frame.get('message', '')}".strip()
        safe = redact_text(msg)
        classified = classify_agy_error(safe, status_code=status_code, fallback_model=request.fallback_model)
        state.terminal_error = classified or HarnessProcessError(safe or "AGY run failed", harness="agy")
        return events
    final_text = frame.get("content") or frame.get("result")
    if isinstance(final_text, str) and final_text and not state.text_chunks:
        state.text_chunks.append(final_text)
        events.append(
            HarnessEvent(
                event=SessionEventType.TEXT_DELTA,
                session_id=request.session_id,
                harness="agy",
                run_id=request.run_id,
                payload={"delta": final_text},
            )
        )
    return events


def translate_agy_ndjson_event(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_output: OutputRedactorFn,
    redact_text: TextRedactorFn,
) -> list[HarnessEvent]:
    """将 `agy --output-format stream-json` 事件行翻译为统一 `HarnessEvent` 并检测 ToS 违约信号。"""
    conv_id = frame.get("conversation_id") or frame.get("session_id")
    if isinstance(conv_id, str) and conv_id.strip():
        state.harness_ref = conv_id.strip()

    event_name = str(frame.get("event") or frame.get("type") or "").lower()
    if event_name == "step_update":
        return _translate_step_update(
            frame,
            request,
            state,
            default_context_window=default_context_window,
            redact_output=redact_output,
        )
    if event_name == "error":
        status_raw = frame.get("status") or frame.get("http_status")
        status_code = status_raw if isinstance(status_raw, int) else None
        msg = f"{frame.get('code', '')} {frame.get('message', '')} {frame.get('error', '')}".strip()
        safe = redact_text(msg)
        classified = classify_agy_error(safe, status_code=status_code, fallback_model=request.fallback_model)
        state.terminal_error = classified or HarnessProcessError(safe or "AGY error", harness="agy")
        return []
    if event_name == "result":
        return _translate_result_frame(
            frame,
            request,
            state,
            default_context_window=default_context_window,
            redact_text=redact_text,
        )
    return []


__all__ = [
    "accumulate_agy_usage",
    "translate_agy_ndjson_event",
]
