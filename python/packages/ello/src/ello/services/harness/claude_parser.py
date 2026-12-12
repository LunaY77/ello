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
from .changed_files import is_claude_mutating_tool, record_claude_tool_change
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


def _extract_claude_usage_counts(usage_map: Mapping[str, Any]) -> tuple[int, int, int, int]:
    """从 Claude `usage` 映射提取 `(input, output, cache_read, cache_write)` 四个非负整数。"""
    inp = _int_value(usage_map, "input_tokens") or _int_value(usage_map, "inputTokens")
    out = _int_value(usage_map, "output_tokens") or _int_value(usage_map, "outputTokens")
    cache_read = (
        _int_value(usage_map, "cache_read_input_tokens")
        or _int_value(usage_map, "cache_read_tokens")
        or _int_value(usage_map, "cacheReadInputTokens")
    )
    cache_write = (
        _int_value(usage_map, "cache_creation_input_tokens")
        or _int_value(usage_map, "cache_write_tokens")
        or _int_value(usage_map, "cacheCreationInputTokens")
    )
    return inp, out, cache_read, cache_write


def _has_nonzero_usage(usage_map: Mapping[str, Any]) -> bool:
    """判断一条 `usage` 映射是否包含任意非零 token 计数（过滤代理网关发出的全 0 占位帧）。"""
    return any(val > 0 for val in _extract_claude_usage_counts(usage_map))


def _extract_model_usage_summary(
    frame: Mapping[str, Any],
) -> tuple[tuple[int, int, int, int], int | None, str | None]:
    """从 `result.modelUsage` 汇总各模型真实 token、窗口上限与首个模型名。"""
    raw_mu = frame.get("modelUsage")
    if not isinstance(raw_mu, Mapping):
        return (0, 0, 0, 0), None, None
    total_inp = total_out = total_cr = total_cw = 0
    window: int | None = None
    first_model: str | None = None
    for model_key, raw_entry in cast(Mapping[str, Any], raw_mu).items():
        if not isinstance(raw_entry, Mapping):
            continue
        entry = cast(Mapping[str, Any], raw_entry)
        if first_model is None and model_key.strip():
            first_model = model_key.strip()
        inp, out, cr, cw = _extract_claude_usage_counts(entry)
        total_inp += inp
        total_out += out
        total_cr += cr
        total_cw += cw
        cw_val = _int_value(entry, "contextWindow") or _int_value(entry, "context_window")
        if cw_val > 0:
            window = max(window or 0, cw_val)
    return (total_inp, total_out, total_cr, total_cw), window, first_model


def accumulate_claude_usage(
    usage_map: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    model: str | None = None,
) -> HarnessEvent:
    """累计 Claude 用量并构造 `context.updated` 事件。"""
    inp, out, cache_read, cache_write = _extract_claude_usage_counts(usage_map)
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


def reconcile_claude_result_usage(
    frame: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
) -> HarnessEvent | None:
    """用最终 `result` 帧的 `usage` / `modelUsage` 回填校准总用量与上下文窗口水位。

    部分模型代理（如 `zai/glm-5.4[1m]`）在中间 `assistant` 帧下发全 0 占位 usage，仅在末尾
    `result` 帧返回真实 token。本函数按真实值补齐 `state` 总用量并封顶计算当前上下文占用，
    彻底消除 `Used 0%` 与用量全 0 问题。
    """
    raw_usage = frame.get("usage")
    usage_map: Mapping[str, Any] = cast(Mapping[str, Any], raw_usage) if isinstance(raw_usage, Mapping) else {}
    inp, out, cache_read, cache_write = _extract_claude_usage_counts(usage_map)
    mu_counts, mu_window, mu_model = _extract_model_usage_summary(frame)
    if (inp + out + cache_read + cache_write) == 0 and sum(mu_counts) > 0:
        inp, out, cache_read, cache_write = mu_counts
    if (inp + out + cache_read + cache_write) == 0:
        return None

    effective_window = mu_window if (mu_window is not None and mu_window > 0) else default_context_window
    delta_inp = max(0, inp - state.prompt_tokens)
    delta_out = max(0, out - state.completion_tokens)
    delta_cr = max(0, cache_read - state.cache_read_tokens)
    delta_cw = max(0, cache_write - state.cache_write_tokens)
    if delta_inp or delta_out or delta_cr or delta_cw or state.requests == 0:
        state.requests = max(state.requests, 1)
        state.prompt_tokens += delta_inp
        state.completion_tokens += delta_out
        state.cache_read_tokens += delta_cr
        state.cache_write_tokens += delta_cw
        state.record_llm_usage(
            StreamLlmUsage(
                model=mu_model or request.model,
                input_tokens=delta_inp,
                output_tokens=delta_out,
                cached_tokens=delta_cr,
                cache_write_tokens=delta_cw,
                input_includes_cached=False,
            )
        )

    # 若中间 assistant 帧从未报告有效非零上下文，则用 result 帧真实 token（按窗口封顶）校准 context_tokens
    if state.context is not None and state.context.tokens > 0:
        return None
    normalized_usage: dict[str, int] = {
        "input_tokens": inp,
        "output_tokens": out,
        "cache_read_input_tokens": cache_read,
        "cache_creation_input_tokens": cache_write,
    }
    total_tokens = inp + out + cache_read + cache_write
    if total_tokens > effective_window > 0:
        # 多轮 agentic loop 下 result.usage 为累计值，超窗时按单轮均摊且封顶不超过 effective_window
        num_turns = max(1, _int_value(frame, "num_turns"))
        scaled_inp = min(effective_window, max(1, inp // num_turns))
        scaled_out = min(max(0, effective_window - scaled_inp), out // num_turns)
        normalized_usage = {
            "input_tokens": scaled_inp,
            "output_tokens": scaled_out,
            "cache_read_input_tokens": 0,
            "cache_creation_input_tokens": 0,
        }
    prev = state.context.tokens if state.context is not None else 0
    snapshot = estimate_claude_context(normalized_usage, prev_tokens=prev, window=effective_window)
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
    state.append_thinking(thinking, separator="\n\n" if needs_sep else "")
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
            and state.has_thinking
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
    *,
    redact_output: OutputRedactorFn,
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
        raw_input = block.get("input")
        state.record_tool_call(call_id, tool_name, raw_input)
        payload: dict[str, JsonValue] = {"call_id": call_id, "name": tool_name, "display_title": tool_name}
        if raw_input is not None:
            payload["arguments"] = redact_output(tool_name, cast(JsonValue, raw_input))
        return HarnessEvent(
            event=SessionEventType.TOOL_STARTED,
            session_id=request.session_id,
            harness="claude",
            run_id=request.run_id,
            payload=payload,
        )
    return None


def _translate_assistant_blocks(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_output: OutputRedactorFn,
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
            ev = _translate_assistant_block(
                cast(Mapping[str, Any], raw_block),
                request,
                state,
                redact_output=redact_output,
            )
            if ev is not None:
                events.append(ev)
    raw_usage = msg_map.get("usage")
    if isinstance(raw_usage, Mapping) and _has_nonzero_usage(cast(Mapping[str, Any], raw_usage)):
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


def _stringify_claude_result_content(raw_content: object) -> str:
    if isinstance(raw_content, str):
        return raw_content
    if isinstance(raw_content, list):
        parts: list[str] = []
        for item in cast(list[object], raw_content):
            if isinstance(item, Mapping):
                text = cast(Mapping[str, Any], item).get("text")
                if isinstance(text, str):
                    parts.append(text)
            elif isinstance(item, str):
                parts.append(item)
        return "\n".join(parts)
    return ""


def _translate_tool_result(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    redact_output: OutputRedactorFn,
) -> list[HarnessEvent]:
    if frame.get("type") == "tool_result":
        call_id = str(frame.get("tool_use_id") or frame.get("call_id") or "")
        tool_name = str(frame.get("name") or state.peek_tool_name(call_id) or "tool")
        raw_content = frame.get("content", "")
        safe_out = redact_output(tool_name, cast(JsonValue, raw_content))
        is_error = bool(frame.get("is_error"))
        outcome = "failed" if is_error else "ok"
        if not is_error and is_claude_mutating_tool(tool_name):
            record_claude_tool_change(
                state.changed_files,
                tool_name=tool_name,
                arguments=state.peek_tool_arguments(call_id),
                frame=frame,
                result_text=_stringify_claude_result_content(raw_content),
                cwd=request.boundary.cwd,
            )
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
        tool_name = state.peek_tool_name(call_id) or "tool_result"
        raw_content = block.get("content", "")
        safe_out = redact_output(tool_name, cast(JsonValue, raw_content))
        is_error = bool(block.get("is_error"))
        outcome = "failed" if is_error else "ok"
        if not is_error and is_claude_mutating_tool(tool_name):
            record_claude_tool_change(
                state.changed_files,
                tool_name=tool_name,
                arguments=state.peek_tool_arguments(call_id),
                frame=frame,
                result_text=_stringify_claude_result_content(raw_content),
                cwd=request.boundary.cwd,
            )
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
    reconciled_ev = reconcile_claude_result_usage(
        frame,
        request,
        state,
        default_context_window=default_context_window,
    )
    if reconciled_ev is not None:
        events.append(reconciled_ev)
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
        return _translate_assistant_blocks(
            frame,
            request,
            state,
            default_context_window=default_context_window,
            redact_output=redact_output,
        )
    if frame_type in {"tool_result", "user"}:
        return _translate_tool_result(frame, request, state, redact_output=redact_output)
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
