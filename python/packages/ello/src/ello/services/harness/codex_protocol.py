# pyright: strict
"""Codex CLI 协议常量、权限参数映射、用量统计与 `codex exec --json` 事件翻译。"""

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
from .changed_files import record_codex_file_change
from .subprocess_exec import SubprocessStreamState

MIN_CODEX_VERSION = "0.20.0"

APPROVAL_METHODS: frozenset[str] = frozenset(
    {
        "item/commandExecution/requestApproval",
        "item/fileChange/requestApproval",
        "tool/requestApproval",
        "approval/request",
    }
)

DEFAULT_CODEX_COMMANDS: tuple[SlashCommandSpec, ...] = (
    SlashCommandSpec(name="/review", description="执行 Codex 代码审阅", source="provider"),
    SlashCommandSpec(name="/compact", description="压缩 Codex 对话上下文", source="provider"),
    SlashCommandSpec(name="/diff", description="查看当前 Git 工作区差异", source="provider"),
    SlashCommandSpec(name="/model", description="切换 Codex 模型与推理深度", source="provider"),
    SlashCommandSpec(name="/status", description="查看 Codex 会话与配额状态", source="provider"),
)

DEFAULT_CODEX_MODELS: tuple[ModelCapabilitySchema, ...] = (
    ModelCapabilitySchema(
        model_id="gpt-5.3-codex",
        display_name="GPT-5.3 Codex",
        routing_group="Codex",
        context_window=400_000,
        available=True,
        effort_levels=("low", "medium", "high", "xhigh"),
        fast=True,
        ultracode=False,
        supports_vision=True,
        pricing_per_mtok_usd={"input": 2.0, "output": 8.0, "cache_read": 0.5},
        provider_commands=DEFAULT_CODEX_COMMANDS,
    ),
    ModelCapabilitySchema(
        model_id="gpt-5.2-codex",
        display_name="GPT-5.2 Codex",
        routing_group="Codex",
        context_window=256_000,
        available=True,
        effort_levels=("low", "medium", "high"),
        fast=True,
        ultracode=False,
        supports_vision=True,
        pricing_per_mtok_usd={"input": 1.5, "output": 6.0, "cache_read": 0.375},
        provider_commands=DEFAULT_CODEX_COMMANDS,
    ),
)

type OutputRedactorFn = Callable[[str, JsonValue | Mapping[str, JsonValue]], JsonValue]
type TextRedactorFn = Callable[[str], str]


class AppServerHandshakeError(HarnessProcessError):
    """`codex app-server` 启动或初始化握手失败，触发自动降级至 `codex exec --json`。"""

    default_message = "codex app-server handshake failed."


def _int_value(mapping: Mapping[str, Any], key: str) -> int:
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) and val >= 0 else 0


def codex_permission_flags(mode: PermissionMode) -> list[str]:
    """将统一四级权限模式映射为 `codex exec` CLI 原生参数。"""
    if mode == "ask":
        return ["-s", "read-only", "-c", 'approval_policy="on-request"']
    if mode == "accept_edits":
        return ["-s", "workspace-write", "-c", 'approval_policy="on-request"']
    if mode == "smart_auto":
        return ["--approve-for-me"]
    return ["--dangerously-bypass-approvals-and-sandbox"]


def codex_thread_permission_params(mode: PermissionMode) -> dict[str, str]:
    """将统一四级权限模式映射为 `codex app-server` `thread/start|resume` JSON-RPC 参数。"""
    if mode == "full_access":
        return {"approvalPolicy": "never", "sandbox": "danger-full-access"}
    if mode == "ask":
        return {"approvalPolicy": "on-request", "sandbox": "read-only"}
    return {"approvalPolicy": "on-request", "sandbox": "workspace-write"}


def estimate_codex_context(
    usage_map: Mapping[str, Any],
    *,
    prev_tokens: int,
    window: int,
) -> ContextSnapshot:
    """估算 Codex 当前上下文窗口水位。"""
    inp = _int_value(usage_map, "input_tokens") or _int_value(usage_map, "prompt_tokens")
    cached = _int_value(usage_map, "cached_input_tokens") or _int_value(usage_map, "cache_read_tokens")
    out = _int_value(usage_map, "output_tokens") or _int_value(usage_map, "completion_tokens")
    total = inp + out
    autocompact = min(32_000, window // 10) if window > 0 else 0
    free_space = max(0, window - total - autocompact) if window > 0 else 0
    return ContextSnapshot(
        tokens=total,
        prev_tokens=prev_tokens,
        window=window,
        breakdown=ContextBreakdown(
            precision="estimated",
            messages=max(0, total - cached),
            memory_files=cached,
            autocompact_buffer=autocompact,
            free_space=free_space,
        ),
    )


def classify_codex_error(text: str, *, fallback_model: str | None = None) -> DomainError | None:
    """将 Codex 错误文本分类为认证或限流异常。"""
    lowered = text.lower()
    if any(tok in lowered for tok in ("401", "unauthorized", "codex login", "authentication required")):
        return HarnessAuthRequiredError(
            "Codex authentication required; run 'codex login' in terminal.",
            harness="codex",
        )
    if any(tok in lowered for tok in ("429", "rate limit", "quota exceeded", "too many requests")):
        return HarnessQuotaExceededError(
            "Codex rate limit or quota exceeded.",
            harness="codex",
            fallback_model=fallback_model,
        )
    return None


def record_codex_usage(
    usage_map: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
) -> HarnessEvent:
    """累计 Codex 用量并返回估算分项的 `context.updated` 事件。"""
    inp = _int_value(usage_map, "input_tokens") or _int_value(usage_map, "prompt_tokens")
    out = _int_value(usage_map, "output_tokens") or _int_value(usage_map, "completion_tokens")
    cached = _int_value(usage_map, "cached_input_tokens") or _int_value(usage_map, "cache_read_tokens")
    reasoning = _int_value(usage_map, "reasoning_tokens")
    state.requests += 1
    state.prompt_tokens += inp
    state.completion_tokens += out
    state.cache_read_tokens += cached
    state.reasoning_tokens += reasoning
    state.record_llm_usage(
        StreamLlmUsage(
            model=request.model,
            input_tokens=inp,
            output_tokens=out,
            cached_tokens=cached,
            reasoning_tokens=reasoning,
            input_includes_cached=True,
        )
    )
    prev = state.context.tokens if state.context is not None else 0
    snapshot = estimate_codex_context(usage_map, prev_tokens=prev, window=default_context_window)
    state.context = snapshot
    return HarnessEvent(
        event=SessionEventType.CONTEXT_UPDATED,
        session_id=request.session_id,
        harness="codex",
        run_id=request.run_id,
        payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
    )


def _translate_exec_delta(
    etype: str,
    frame: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
) -> list[HarnessEvent]:
    delta = str(frame.get("delta") or frame.get("text") or "")
    if not delta:
        return []
    if etype in {"agent_message.delta", "item.delta"}:
        state.text_chunks.append(delta)
        event_type = SessionEventType.TEXT_DELTA
    else:
        state.append_thinking(delta)
        event_type = SessionEventType.THINKING_DELTA
    return [
        HarnessEvent(
            event=event_type,
            session_id=request.session_id,
            harness="codex",
            run_id=request.run_id,
            payload={"delta": delta},
        )
    ]


def _extract_codex_tool_args(item_map: Mapping[str, Any]) -> object:
    if item_map.get("arguments") is not None:
        return item_map.get("arguments")
    if item_map.get("input") is not None:
        return item_map.get("input")
    if item_map.get("command") is not None:
        return {"command": item_map.get("command")}
    return None


def _translate_exec_item_started(
    frame: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    redact_output: OutputRedactorFn,
) -> list[HarnessEvent]:
    item = frame.get("item")
    if not isinstance(item, Mapping):
        return []
    item_map = cast(Mapping[str, Any], item)
    itype = str(item_map.get("type") or "")
    if itype not in {"command_execution", "tool_call", "mcp_tool_call", "file_change"}:
        return []
    state.tool_calls += 1
    call_id = str(item_map.get("id") or f"codex_call_{state.tool_calls}")
    name = str(item_map.get("tool") or item_map.get("name") or itype)
    raw_args = _extract_codex_tool_args(item_map)
    state.record_tool_call(call_id, name, raw_args)
    payload: dict[str, JsonValue] = {"call_id": call_id, "name": name, "display_title": name}
    if raw_args is not None:
        payload["arguments"] = redact_output(name, cast(JsonValue, raw_args))
    return [
        HarnessEvent(
            event=SessionEventType.TOOL_STARTED,
            session_id=request.session_id,
            harness="codex",
            run_id=request.run_id,
            payload=payload,
        )
    ]


def _translate_exec_item_completed(
    frame: Mapping[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    redact_output: OutputRedactorFn,
) -> list[HarnessEvent]:
    item = frame.get("item")
    if not isinstance(item, Mapping):
        return []
    item_map = cast(Mapping[str, Any], item)
    itype = str(item_map.get("type") or "")
    if itype == "agent_message":
        text = str(item_map.get("text") or "")
        if text and not state.text_chunks:
            state.text_chunks.append(text)
            return [
                HarnessEvent(
                    event=SessionEventType.TEXT_DELTA,
                    session_id=request.session_id,
                    harness="codex",
                    run_id=request.run_id,
                    payload={"delta": text},
                )
            ]
        return []
    if itype in {"command_execution", "tool_call", "mcp_tool_call", "file_change"}:
        call_id = str(item_map.get("id") or "")
        name = str(item_map.get("tool") or item_map.get("name") or itype)
        raw_output = cast(JsonValue, item_map.get("aggregated_output") or item_map.get("output") or "")
        safe_output = redact_output(name, raw_output)
        exit_code = item_map.get("exit_code")
        status_str = str(item_map.get("status") or "").strip().lower()
        failed = (isinstance(exit_code, int) and exit_code != 0) or status_str in {"failed", "declined", "cancelled"}
        outcome = "failed" if failed else "ok"
        if not failed and itype == "file_change":
            record_codex_file_change(state.changed_files, item_map, cwd=request.boundary.cwd)
        finished_payload: dict[str, JsonValue] = {
            "call_id": call_id,
            "name": name,
            "outcome": outcome,
            "output": safe_output,
        }
        raw_args = _extract_codex_tool_args(item_map)
        if raw_args is not None:
            finished_payload["arguments"] = redact_output(name, cast(JsonValue, raw_args))
        return [
            HarnessEvent(
                event=SessionEventType.TOOL_FINISHED,
                session_id=request.session_id,
                harness="codex",
                run_id=request.run_id,
                payload=finished_payload,
            )
        ]
    return []


def translate_codex_exec_event(
    frame: dict[str, Any],
    request: HarnessRunRequest,
    state: SubprocessStreamState,
    *,
    default_context_window: int,
    redact_output: OutputRedactorFn,
    redact_text: TextRedactorFn,
) -> list[HarnessEvent]:
    """将 `codex exec --json` 事件行翻译为统一 `HarnessEvent`。"""
    thread_id = frame.get("thread_id") or frame.get("session_id")
    if isinstance(thread_id, str) and thread_id.strip():
        state.harness_ref = thread_id.strip()

    etype = str(frame.get("type") or "")
    if etype in {"agent_message.delta", "item.delta", "reasoning.delta", "thinking.delta"}:
        return _translate_exec_delta(etype, frame, request, state)
    if etype == "item.started":
        return _translate_exec_item_started(frame, request, state, redact_output=redact_output)
    if etype == "item.completed":
        return _translate_exec_item_completed(frame, request, state, redact_output=redact_output)
    if etype == "turn.completed":
        state.turn_completed = True
        raw_usage = frame.get("usage")
        if isinstance(raw_usage, Mapping):
            return [
                record_codex_usage(
                    cast(Mapping[str, Any], raw_usage),
                    request,
                    state,
                    default_context_window=default_context_window,
                )
            ]
        return []
    if etype in {"error", "turn.failed"}:
        err_msg = redact_text(str(frame.get("message") or frame.get("error") or "Codex run failed"))
        classified = classify_codex_error(err_msg, fallback_model=request.fallback_model)
        state.terminal_error = classified or HarnessProcessError(err_msg, harness="codex")
    return []


__all__ = [
    "APPROVAL_METHODS",
    "DEFAULT_CODEX_COMMANDS",
    "DEFAULT_CODEX_MODELS",
    "MIN_CODEX_VERSION",
    "AppServerHandshakeError",
    "classify_codex_error",
    "codex_permission_flags",
    "codex_thread_permission_params",
    "estimate_codex_context",
    "record_codex_usage",
    "translate_codex_exec_event",
]
