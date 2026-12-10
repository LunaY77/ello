# pyright: strict
"""Claude Code `stream-json` 协议解析、权限参数映射与错误分类辅助模块。"""

from __future__ import annotations

from collections.abc import Callable, Mapping
from typing import Any, cast

from pydantic import JsonValue

from ello.core.errors import DomainError
from ello.services.realtime import SessionEventType

from ._tracing_bridge import StreamLlmUsage
from .base import (
    ContextBreakdown,
    ContextSnapshot,
    HarnessAuthRequiredError,
    HarnessEvent,
    HarnessProcessError,
    HarnessQuotaExceededError,
    HarnessRunRequest,
    ModelCapabilitySchema,
    PermissionMode,
    SlashCommandSpec,
)
from .subprocess_exec import SubprocessStreamState

MIN_CLAUDE_VERSION = "1.0.0"

CLAUDE_EFFORTS: frozenset[str] = frozenset({"low", "medium", "high", "xhigh", "max"})

DEFAULT_CLAUDE_COMMANDS: tuple[SlashCommandSpec, ...] = (
    SlashCommandSpec(name="/compact", description="压缩 Claude Code 会话上下文", source="provider"),
    SlashCommandSpec(name="/clear", description="清空当前上下文并重开对话", source="provider"),
    SlashCommandSpec(name="/cost", description="查看本次会话 Token 与估算费用", source="provider"),
    SlashCommandSpec(name="/review", description="审阅当前工作区代码变更", source="provider"),
    SlashCommandSpec(name="/init", description="初始化项目 CLAUDE.md 指令文件", source="provider"),
    SlashCommandSpec(name="/mcp", description="查看已挂载 MCP 服务器与工具", source="provider"),
    SlashCommandSpec(name="/permissions", description="查看当前 Claude Code 权限模式", source="provider"),
)

DEFAULT_CLAUDE_MODELS: tuple[ModelCapabilitySchema, ...] = (
    ModelCapabilitySchema(
        model_id="claude-opus-4-6",
        display_name="Claude Opus 4.6",
        routing_group="Opus",
        context_window=1_000_000,
        available=True,
        effort_levels=("low", "medium", "high", "xhigh", "max"),
        fast=True,
        ultracode=True,
        supports_vision=True,
        pricing_per_mtok_usd={"input": 15.0, "output": 75.0, "cache_read": 1.5, "cache_write": 18.75},
        provider_commands=DEFAULT_CLAUDE_COMMANDS,
    ),
    ModelCapabilitySchema(
        model_id="claude-sonnet-4-6",
        display_name="Claude Sonnet 4.6",
        routing_group="Sonnet",
        context_window=1_000_000,
        available=True,
        effort_levels=("low", "medium", "high", "xhigh"),
        fast=True,
        ultracode=False,
        supports_vision=True,
        pricing_per_mtok_usd={"input": 3.0, "output": 15.0, "cache_read": 0.3, "cache_write": 3.75},
        provider_commands=DEFAULT_CLAUDE_COMMANDS,
    ),
)

type OutputRedactorFn = Callable[[str, JsonValue | Mapping[str, JsonValue]], JsonValue]
type TextRedactorFn = Callable[[str], str]


def _int_value(mapping: Mapping[str, Any], key: str) -> int:
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) and val >= 0 else 0


def claude_permission_flags(mode: PermissionMode) -> list[str]:
    """将统一四级权限模式映射为 Claude CLI 参数（非 full_access 均启用 stdio 交互审批通道）。"""
    if mode == "ask":
        return ["--permission-mode", "manual", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"]
    if mode == "accept_edits":
        return [
            "--permission-mode",
            "acceptEdits",
            "--permission-prompts",
            "host",
            "--permission-prompt-tool",
            "stdio",
        ]
    if mode == "smart_auto":
        return ["--permission-mode", "auto", "--permission-prompts", "host", "--permission-prompt-tool", "stdio"]
    return ["--permission-mode", "bypassPermissions"]


def estimate_claude_context(
    usage_map: Mapping[str, Any],
    *,
    prev_tokens: int,
    window: int,
) -> ContextSnapshot:
    """估算 Claude 当前上下文窗口水位。"""
    inp = _int_value(usage_map, "input_tokens")
    cache_read = _int_value(usage_map, "cache_read_input_tokens") or _int_value(usage_map, "cache_read_tokens")
    cache_write = _int_value(usage_map, "cache_creation_input_tokens") or _int_value(usage_map, "cache_write_tokens")
    out = _int_value(usage_map, "output_tokens")
    total_used = inp + cache_read + cache_write + out
    autocompact = min(48_000, window // 10) if window > 0 else 0
    free_space = max(0, window - total_used - autocompact) if window > 0 else 0
    breakdown = ContextBreakdown(
        precision="estimated",
        messages=total_used,
        autocompact_buffer=autocompact,
        free_space=free_space,
    )
    return ContextSnapshot(
        tokens=total_used,
        prev_tokens=prev_tokens,
        window=window,
        breakdown=breakdown,
    )


def _to_json_dict(raw: object) -> dict[str, JsonValue]:
    if not isinstance(raw, Mapping):
        return {}
    mapping = cast(Mapping[str, object], raw)
    return {str(k): cast(JsonValue, v) for k, v in mapping.items()}


def extract_claude_control_request(frame: Mapping[str, Any]) -> tuple[str, str, dict[str, JsonValue]] | None:
    """从 Claude `stream-json` 帧中提取交互审批控制请求。"""
    frame_type = frame.get("type")
    if frame_type == "control_request":
        req_id = str(frame.get("request_id") or "")
        inner = frame.get("request")
        if not req_id or not isinstance(inner, Mapping):
            return None
        inner_map = cast(Mapping[str, Any], inner)
        subtype = str(inner_map.get("subtype") or "")
        if subtype not in {"can_use_tool", "permission_request", "tool_approval"}:
            return None
        tool_name = str(inner_map.get("tool_name") or inner_map.get("name") or "unknown")
        return req_id, tool_name, _to_json_dict(inner_map.get("input"))
    if frame_type == "permission_request":
        req_id = str(frame.get("request_id") or "")
        if not req_id:
            return None
        tool_name = str(frame.get("tool_name") or frame.get("name") or "unknown")
        raw_input = frame.get("input") or frame.get("arguments")
        return req_id, tool_name, _to_json_dict(raw_input)
    return None


def classify_claude_error_text(text: str, *, fallback_model: str | None = None) -> DomainError | None:
    """将 Claude 错误文本分类为认证、限流或返回 None 交由通用进程错误兜底。"""
    lowered = text.lower()
    auth_markers = (
        "401",
        "unauthorized",
        "authentication required",
        "not logged in",
        "please run /login",
        "please run `claude login`",
    )
    if any(token in lowered for token in auth_markers):
        return HarnessAuthRequiredError(
            "Claude Code authentication required; run 'claude auth login' in terminal.",
            harness="claude",
        )
    if any(token in lowered for token in ("429", "rate limit", "overloaded", "quota exceeded")):
        return HarnessQuotaExceededError(
            "Claude Code rate limit or quota exceeded.",
            harness="claude",
            fallback_model=fallback_model,
        )
    return None


def accumulate_claude_usage(
    usage_map: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    model: str | None = None,
) -> HarnessEvent:
    """累计 Claude 用量并构造 `context.updated` 事件。"""
    inp = _int_value(usage_map, "input_tokens")
    out = _int_value(usage_map, "output_tokens")
    cache_read = _int_value(usage_map, "cache_read_input_tokens") or _int_value(usage_map, "cache_read_tokens")
    cache_write = _int_value(usage_map, "cache_creation_input_tokens") or _int_value(usage_map, "cache_write_tokens")
    state.requests += 1
    state.prompt_tokens += inp
    state.completion_tokens += out
    state.cache_read_tokens += cache_read
    state.cache_write_tokens += cache_write
    state.record_llm_usage(
        StreamLlmUsage(
            model=model or request.model,
            input_tokens=inp,
            output_tokens=out,
            cached_tokens=cache_read,
            cache_write_tokens=cache_write,
            input_includes_cached=False,
        )
    )
    prev = state.context.tokens if state.context is not None else 0
    snapshot = estimate_claude_context(usage_map, prev_tokens=prev, window=default_context_window)
    state.context = snapshot
    return HarnessEvent(
        event=SessionEventType.CONTEXT_UPDATED,
        session_id=request.session_id,
        harness="claude",
        run_id=request.run_id,
        payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
    )


def _record_thinking_chunk(state: SubprocessStreamState, thinking: str, *, from_stream: bool) -> None:
    needs_sep = bool(state.extra.pop("needs_thinking_separator", False)) or not from_stream
    if needs_sep and state.thinking_chunks:
        state.thinking_chunks.append("\n\n")
    state.thinking_chunks.append(thinking)
    if from_stream:
        state.extra["streamed_thinking"] = True


def _translate_stream_delta(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
) -> list[HarnessEvent]:
    raw_event = frame.get("event")
    event_map = cast(Mapping[str, Any], raw_event) if isinstance(raw_event, Mapping) else frame
    if event_map.get("type") == "content_block_start":
        raw_block = event_map.get("content_block")
        if (
            isinstance(raw_block, Mapping)
            and cast(Mapping[str, Any], raw_block).get("type") == "thinking"
            and state.thinking_chunks
        ):
            state.extra["needs_thinking_separator"] = True
        return []
    delta = event_map.get("delta")
    if not isinstance(delta, Mapping):
        return []
    delta_map = cast(Mapping[str, Any], delta)
    delta_type = str(delta_map.get("type") or "")
    if delta_type == "text_delta":
        text = str(delta_map.get("text") or "")
        if not text:
            return []
        state.text_chunks.append(text)
        state.extra["streamed_text"] = True
        return [
            HarnessEvent(
                event=SessionEventType.TEXT_DELTA,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"delta": text},
            )
        ]
    if delta_type == "thinking_delta":
        thinking = str(delta_map.get("thinking") or delta_map.get("text") or "")
        if not thinking:
            return []
        _record_thinking_chunk(state, thinking, from_stream=True)
        return [
            HarnessEvent(
                event=SessionEventType.THINKING_DELTA,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"delta": thinking},
            )
        ]
    return []


def _translate_assistant_block(
    block: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
) -> HarnessEvent | None:
    btype = str(block.get("type") or "")
    if btype == "thinking" and not state.extra.get("streamed_thinking"):
        thinking = str(block.get("thinking") or block.get("text") or "")
        if not thinking:
            return None
        _record_thinking_chunk(state, thinking, from_stream=False)
        return HarnessEvent(
            event=SessionEventType.THINKING_DELTA,
            session_id=request.session_id,
            harness="claude",
            run_id=request.run_id,
            payload={"delta": thinking},
        )
    if btype == "text" and not state.extra.get("streamed_text"):
        text = str(block.get("text") or "")
        if not text:
            return None
        state.text_chunks.append(text)
        return HarnessEvent(
            event=SessionEventType.TEXT_DELTA,
            session_id=request.session_id,
            harness="claude",
            run_id=request.run_id,
            payload={"delta": text},
        )
    if btype == "tool_use":
        state.tool_calls += 1
        tool_name = str(block.get("name") or "tool")
        call_id = str(block.get("id") or f"call_{state.tool_calls}")
        state.record_tool_arguments(call_id, block.get("input"))
        return HarnessEvent(
            event=SessionEventType.TOOL_STARTED,
            session_id=request.session_id,
            harness="claude",
            run_id=request.run_id,
            payload={"call_id": call_id, "name": tool_name, "display_title": tool_name},
        )
    return None


def _translate_assistant_blocks(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
) -> list[HarnessEvent]:
    events: list[HarnessEvent] = []
    message = frame.get("message")
    if not isinstance(message, Mapping):
        return events
    msg_map = cast(Mapping[str, Any], message)
    content = msg_map.get("content")
    if isinstance(content, list):
        for raw_block in cast(list[object], content):
            if not isinstance(raw_block, Mapping):
                continue
            ev = _translate_assistant_block(cast(Mapping[str, Any], raw_block), request, state)
            if ev is not None:
                events.append(ev)
    raw_usage = msg_map.get("usage")
    if isinstance(raw_usage, Mapping):
        msg_model_raw = msg_map.get("model")
        msg_model = msg_model_raw if isinstance(msg_model_raw, str) and msg_model_raw.strip() else None
        events.append(
            accumulate_claude_usage(
                cast(Mapping[str, Any], raw_usage),
                request,
                state,
                default_context_window=default_context_window,
                model=msg_model,
            )
        )
    return events


def _translate_tool_result(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    *,
    redact_output: OutputRedactorFn,
) -> list[HarnessEvent]:
    if frame.get("type") == "tool_result":
        tool_name = str(frame.get("name") or "tool")
        call_id = str(frame.get("tool_use_id") or frame.get("call_id") or "")
        safe_out = redact_output(tool_name, cast(JsonValue, frame.get("content", "")))
        outcome = "failed" if frame.get("is_error") else "ok"
        return [
            HarnessEvent(
                event=SessionEventType.TOOL_FINISHED,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"call_id": call_id, "name": tool_name, "outcome": outcome, "output": safe_out},
            )
        ]

    message = frame.get("message")
    if not isinstance(message, Mapping):
        return []
    content = cast(Mapping[str, Any], message).get("content")
    if not isinstance(content, list):
        return []
    events: list[HarnessEvent] = []
    for raw_block in cast(list[object], content):
        if not isinstance(raw_block, Mapping):
            continue
        block = cast(Mapping[str, Any], raw_block)
        if block.get("type") != "tool_result":
            continue
        call_id = str(block.get("tool_use_id") or "")
        safe_out = redact_output("tool_result", cast(JsonValue, block.get("content", "")))
        outcome = "failed" if block.get("is_error") else "ok"
        events.append(
            HarnessEvent(
                event=SessionEventType.TOOL_FINISHED,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"call_id": call_id, "outcome": outcome, "output": safe_out},
            )
        )
    return events


def _translate_result_frame(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_text: TextRedactorFn,
) -> list[HarnessEvent]:
    events: list[HarnessEvent] = []
    state.turn_completed = True
    raw_usage = frame.get("usage")
    if isinstance(raw_usage, Mapping) and state.requests == 0:
        events.append(
            accumulate_claude_usage(
                cast(Mapping[str, Any], raw_usage),
                request,
                state,
                default_context_window=default_context_window,
            )
        )
    if frame.get("is_error"):
        err_msg = redact_text(str(frame.get("result") or frame.get("error") or "Claude run failed"))
        classified = classify_claude_error_text(err_msg, fallback_model=request.fallback_model)
        state.terminal_error = classified or HarnessProcessError(err_msg, harness="claude")
        return events
    final_text = frame.get("result")
    if isinstance(final_text, str) and final_text and not state.text_chunks:
        state.text_chunks.append(final_text)
        events.append(
            HarnessEvent(
                event=SessionEventType.TEXT_DELTA,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"delta": final_text},
            )
        )
    suggestion = frame.get("prompt_suggestion")
    if isinstance(suggestion, str) and suggestion.strip():
        state.suggestion = suggestion.strip()
        events.append(
            HarnessEvent(
                event=SessionEventType.SUGGESTION_GENERATED,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"suggestion": state.suggestion},
            )
        )
    return events


def translate_claude_ndjson_event(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_output: OutputRedactorFn,
    redact_text: TextRedactorFn,
) -> list[HarnessEvent]:
    """将 Claude Code `stream-json` 帧翻译为统一 `HarnessEvent`。"""
    session_id = frame.get("session_id")
    if isinstance(session_id, str) and session_id.strip():
        state.harness_ref = session_id.strip()

    frame_type = str(frame.get("type") or "")
    if frame_type in {"stream_event", "content_block_delta"}:
        return _translate_stream_delta(frame, request, state)
    if frame_type == "assistant":
        return _translate_assistant_blocks(frame, request, state, default_context_window=default_context_window)
    if frame_type in {"tool_result", "user"}:
        return _translate_tool_result(frame, request, redact_output=redact_output)
    if frame_type in {"prompt_suggestion", "suggestion"}:
        suggestion_text = str(frame.get("suggestion") or frame.get("text") or "").strip()
        if not suggestion_text:
            return []
        state.suggestion = suggestion_text
        return [
            HarnessEvent(
                event=SessionEventType.SUGGESTION_GENERATED,
                session_id=request.session_id,
                harness="claude",
                run_id=request.run_id,
                payload={"suggestion": suggestion_text},
            )
        ]
    if frame_type == "result":
        return _translate_result_frame(
            frame,
            request,
            state,
            default_context_window=default_context_window,
            redact_text=redact_text,
        )
    return []


__all__ = [
    "CLAUDE_EFFORTS",
    "DEFAULT_CLAUDE_COMMANDS",
    "DEFAULT_CLAUDE_MODELS",
    "MIN_CLAUDE_VERSION",
    "accumulate_claude_usage",
    "classify_claude_error_text",
    "claude_permission_flags",
    "estimate_claude_context",
    "extract_claude_control_request",
    "translate_claude_ndjson_event",
]
