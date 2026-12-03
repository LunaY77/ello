# pyright: strict
"""ClaudeHarness（v2）：基于官方 `claude` CLI `stream-json` 双向管道的适配器。

支持四级权限映射、实时 NDJSON 文本/推理/工具流、交互式工具审批回调（`control_request` <-> `control_response`）、
运行中 `steer()`、`cli_resume_command`（`claude --resume <ref>`）与按需开启的 `--prompt-suggestions`（D11 默认关闭）。
"""

from __future__ import annotations

import json
import os
import time
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from pydantic import JsonValue

from ello.core.errors import DomainError
from ello.realtime import SecretRedactor, SessionEventType

from ._claude_models import probe_claude_models
from ._tracing_bridge import StreamLlmUsage
from .base import (
    ApprovalDecision,
    ApprovalRequest,
    AuthMode,
    ContextBreakdown,
    ContextSnapshot,
    HarnessAuthRequiredError,
    HarnessCapabilities,
    HarnessCompactRequest,
    HarnessCompactResult,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessForkRequest,
    HarnessForkResult,
    HarnessId,
    HarnessProbeResult,
    HarnessProcessError,
    HarnessQuotaExceededError,
    HarnessRunRequest,
    ModelCapabilitySchema,
    PermissionMode,
    RunInput,
    SlashCommandSpec,
    redact_harness_event,
    render_run_inputs,
)
from .subprocess_base import (
    CredentialFilter,
    SubprocessHarness,
    SubprocessStreamState,
    probe_cli_version,
    version_is_below,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

MIN_CLAUDE_VERSION = "1.0.0"

_CLAUDE_EFFORTS: frozenset[str] = frozenset({"low", "medium", "high", "xhigh", "max"})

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


def _int_value(mapping: Mapping[str, Any], key: str) -> int:
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) and val >= 0 else 0


def _permission_flags(mode: PermissionMode) -> list[str]:
    if mode == "ask":
        return ["--permission-mode", "manual", "--permission-prompts", "host"]
    if mode == "accept_edits":
        return ["--permission-mode", "acceptEdits", "--permission-prompts", "host"]
    if mode == "smart_auto":
        return ["--permission-mode", "auto", "--permission-prompts", "host"]
    return ["--permission-mode", "bypassPermissions"]


def _estimate_context(
    usage_map: Mapping[str, Any],
    *,
    prev_tokens: int,
    window: int,
) -> ContextSnapshot:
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


def _extract_control_request(frame: Mapping[str, Any]) -> tuple[str, str, dict[str, JsonValue]] | None:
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


def _classify_claude_error_text(text: str, *, fallback_model: str | None = None) -> DomainError | None:
    lowered = text.lower()
    auth_markers = ("401", "unauthorized", "authentication required", "please run `claude login`")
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


class ClaudeHarness(SubprocessHarness):
    """Claude Code 官方 CLI 适配器（`stream-json` 双向 stdin 管道）。"""

    id: HarnessId = "claude"

    def __init__(
        self,
        *,
        binary: str = "claude",
        credential_filter: CredentialFilter | None = None,
        redactor: SecretRedactor | None = None,
        concurrency_gate: HarnessConcurrencyGate | None = None,
        models: Sequence[ModelCapabilitySchema] | None = None,
        latest_version: str | None = None,
        default_context_window: int = 1_000_000,
        stop_grace_seconds: float = 5.0,
        default_timeout_seconds: float | None = None,
        extra_env_pass: Sequence[str] = (),
        skill_roots: Sequence[str] | None = None,
        settings_probe_path: Path | None = None,
        environ: Mapping[str, str] | None = None,
        tracing: Tracing | None = None,
    ) -> None:
        super().__init__(
            binary=binary,
            credential_filter=credential_filter,
            redactor=redactor,
            concurrency_gate=concurrency_gate,
            stop_grace_seconds=stop_grace_seconds,
            default_timeout_seconds=default_timeout_seconds,
            extra_env_pass=extra_env_pass,
            tracing=tracing,
        )
        self._explicit_models: tuple[ModelCapabilitySchema, ...] | None = tuple(models) if models is not None else None
        self._models = self._explicit_models if self._explicit_models is not None else DEFAULT_CLAUDE_MODELS
        self._latest_version = latest_version
        self._default_context_window = default_context_window
        self._settings_probe_path = settings_probe_path
        self._environ: Mapping[str, str] | None = dict(environ) if environ is not None else None
        self._skill_roots = (
            tuple(skill_roots)
            if skill_roots is not None
            else (
                str(Path.home() / ".claude" / "skills"),
                str(Path.home() / ".agents" / "skills"),
            )
        )

    def capabilities(self) -> HarnessCapabilities:
        """返回 ClaudeHarness 能力矩阵。"""
        return HarnessCapabilities(
            streaming_text=True,
            streaming_reasoning=True,
            streaming_tool_events=True,
            live_steer=True,
            mid_run_model_switch=False,
            native_fork_at_head=True,
            native_fork_any_node=False,
            native_rewind_any_node=False,
            native_compact=True,
            inline_tool_approval=True,
            exact_context_breakdown=False,
            prompt_suggestions=True,
            supports_smart_auto=True,
        )

    def cli_resume_command(self, harness_ref: str | None) -> str | None:
        """构造 `claude --resume <ref>` 终端接力命令。"""
        if not harness_ref:
            return None
        return f"claude --resume {harness_ref}"

    def _detect_auth_mode(self, *, installed: bool) -> AuthMode:
        if os.environ.get("ANTHROPIC_API_KEY"):
            return "api_key"
        return "personal_subscription" if installed else "unknown"

    async def probe(self) -> HarnessProbeResult:
        """实时探测本机 `claude` 安装状态、版本号、模型 Schema 与斜杠命令。"""
        installed, cli_version = await probe_cli_version(self._binary, args=("--version",))
        upgrade_available = False
        upgrade_hint: str | None = None
        if installed and version_is_below(cli_version, MIN_CLAUDE_VERSION):
            upgrade_available = True
            upgrade_hint = f"Claude CLI {cli_version} 低于推荐版本 {MIN_CLAUDE_VERSION}，请升级官方 CLI。"
        elif installed and self._latest_version and version_is_below(cli_version, self._latest_version):
            upgrade_available = True
            upgrade_hint = f"发现 Claude CLI 新版本 {self._latest_version}（当前 {cli_version}）。"

        base_models = (
            self._explicit_models
            if self._explicit_models is not None
            else await probe_claude_models(
                settings_path=self._settings_probe_path or (Path.home() / ".claude" / "settings.json"),
                environ=self._environ,
                fallback_models=DEFAULT_CLAUDE_MODELS,
                default_context_window=self._default_context_window,
                provider_commands=DEFAULT_CLAUDE_COMMANDS,
            )
        )
        models = tuple(
            model.model_copy(
                update={
                    "available": installed and model.available,
                    "cli_version": cli_version,
                    "upgrade_hint": upgrade_hint,
                }
            )
            for model in base_models
        )
        return HarnessProbeResult(
            harness_id="claude",
            installed=installed,
            healthy=installed,
            auth_mode=self._detect_auth_mode(installed=installed),
            cli_version=cli_version,
            latest_version=self._latest_version,
            upgrade_available=upgrade_available,
            upgrade_hint=upgrade_hint,
            capabilities=self.capabilities(),
            models=models,
            provider_commands=DEFAULT_CLAUDE_COMMANDS,
            skill_roots=self._skill_roots,
        )

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `claude -p --input-format stream-json --output-format stream-json` 参数数组（严禁 `-p=`）。"""
        argv: list[str] = [
            executable,
            "-p",
            "--verbose",
            "--input-format",
            "stream-json",
            "--output-format",
            "stream-json",
            "--include-partial-messages",
            "--replay-user-messages",
            "--forward-subagent-text",
        ]
        argv.extend(_permission_flags(request.permission_mode))
        if request.model:
            argv.extend(["--model", request.model])
        if request.effort and request.effort in _CLAUDE_EFFORTS:
            argv.extend(["--effort", request.effort])
        if request.harness_ref:
            argv.extend(["--resume", request.harness_ref])
        if request.prompt_suggestions:
            argv.extend(["--prompt-suggestions", "true"])
        if request.boundary.os_sandbox and request.boundary.mode == "workspace":
            argv.append("--restricted")
        for root in request.boundary.roots:
            if root != request.boundary.cwd:
                argv.extend(["--add-dir", str(root)])
        return argv

    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        """将首轮提示词编码为 Claude `stream-json` 用户消息帧经 `stdin` 发送。"""
        payload = {
            "type": "user",
            "message": {
                "role": "user",
                "content": prompt_text,
            },
        }
        return (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")

    def format_steer_message(self, item: RunInput, request: HarnessRunRequest) -> bytes | None:
        """将运行中 Steer 指令编码为新的 `stream-json` 用户帧。"""
        text = render_run_inputs((item,))
        if not text:
            return None
        return self.format_stdin_message(request, text)

    async def handle_control_request(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> bytes | None:
        """将 Claude Code 发出的交互式工具审批帧桥接至 `ApprovalBridge` 并回写 `control_response`。"""
        extracted = _extract_control_request(frame)
        if extracted is None:
            return None
        req_id, tool_name, args = extracted
        run_redactor = self.redactor_for_request(request)
        safe_args = self.redact_output(tool_name, args)
        wait_started = time.monotonic()
        if request.run_span is not None:
            request.run_span.record_approval_event("requested", approval_id=req_id, tool_name=tool_name)
        if request.event_sink is not None:
            request.event_sink.emit(
                redact_harness_event(
                    HarnessEvent(
                        event=SessionEventType.APPROVAL_REQUESTED,
                        session_id=request.session_id,
                        harness="claude",
                        run_id=request.run_id,
                        payload={
                            "request_id": req_id,
                            "tool_name": tool_name,
                            "arguments": safe_args,
                        },
                    ),
                    run_redactor,
                )
            )
        if request.approval_bridge is not None:
            decision = await request.approval_bridge.request_approval(
                ApprovalRequest(
                    request_id=req_id,
                    run_id=request.run_id,
                    session_id=request.session_id,
                    bot_id=request.bot_id,
                    harness="claude",
                    tool_name=tool_name,
                    arguments=args,
                    summary=f"Claude requests permission for {tool_name}",
                    permission_mode=request.permission_mode,
                )
            )
        else:
            decision = ApprovalDecision(
                approved=request.permission_mode == "full_access",
                reason=None if request.permission_mode == "full_access" else "No ApprovalBridge configured",
            )
        if request.run_span is not None:
            request.run_span.record_approval_event(
                "answered",
                approval_id=req_id,
                tool_name=tool_name,
                decision="approved" if decision.approved else "denied",
                wait_ms=(time.monotonic() - wait_started) * 1000.0,
            )
        if request.event_sink is not None:
            request.event_sink.emit(
                redact_harness_event(
                    HarnessEvent(
                        event=SessionEventType.APPROVAL_RESOLVED,
                        session_id=request.session_id,
                        harness="claude",
                        run_id=request.run_id,
                        payload={
                            "request_id": req_id,
                            "approved": decision.approved,
                            "reason": decision.reason,
                        },
                    ),
                    run_redactor,
                )
            )
        body: dict[str, Any] = {"behavior": "allow" if decision.approved else "deny"}
        if decision.approved and decision.modified_arguments is not None:
            body["updatedInput"] = decision.modified_arguments
        elif not decision.approved:
            body["message"] = decision.reason or "Denied by Ello approval policy"
        response_frame = {
            "type": "control_response",
            "response": {
                "subtype": "success",
                "request_id": req_id,
                "response": body,
            },
        }
        return (json.dumps(response_frame, ensure_ascii=False) + "\n").encode("utf-8")

    def _accumulate_usage(
        self,
        usage_map: Mapping[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
        *,
        model: str | None = None,
    ) -> HarnessEvent:
        inp = _int_value(usage_map, "input_tokens")
        out = _int_value(usage_map, "output_tokens")
        cache_read = _int_value(usage_map, "cache_read_input_tokens") or _int_value(usage_map, "cache_read_tokens")
        cache_write = _int_value(usage_map, "cache_creation_input_tokens") or _int_value(
            usage_map, "cache_write_tokens"
        )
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
        snapshot = _estimate_context(usage_map, prev_tokens=prev, window=self._default_context_window)
        state.context = snapshot
        return HarnessEvent(
            event=SessionEventType.CONTEXT_UPDATED,
            session_id=request.session_id,
            harness="claude",
            run_id=request.run_id,
            payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
        )

    def _translate_stream_delta(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        raw_event = frame.get("event")
        event_map = cast(Mapping[str, Any], raw_event) if isinstance(raw_event, Mapping) else frame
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

    def _translate_assistant_blocks(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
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
                block = cast(Mapping[str, Any], raw_block)
                btype = str(block.get("type") or "")
                if btype == "text" and not state.extra.get("streamed_text"):
                    text = str(block.get("text") or "")
                    if text:
                        state.text_chunks.append(text)
                        events.append(
                            HarnessEvent(
                                event=SessionEventType.TEXT_DELTA,
                                session_id=request.session_id,
                                harness="claude",
                                run_id=request.run_id,
                                payload={"delta": text},
                            )
                        )
                elif btype == "tool_use":
                    state.tool_calls += 1
                    tool_name = str(block.get("name") or "tool")
                    call_id = str(block.get("id") or f"call_{state.tool_calls}")
                    state.record_tool_arguments(call_id, block.get("input"))
                    events.append(
                        HarnessEvent(
                            event=SessionEventType.TOOL_STARTED,
                            session_id=request.session_id,
                            harness="claude",
                            run_id=request.run_id,
                            payload={"call_id": call_id, "name": tool_name, "display_title": tool_name},
                        )
                    )
        raw_usage = msg_map.get("usage")
        if isinstance(raw_usage, Mapping):
            msg_model_raw = msg_map.get("model")
            msg_model = msg_model_raw if isinstance(msg_model_raw, str) and msg_model_raw.strip() else None
            events.append(self._accumulate_usage(cast(Mapping[str, Any], raw_usage), request, state, model=msg_model))
        return events

    def _translate_tool_result(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
    ) -> list[HarnessEvent]:
        events: list[HarnessEvent] = []
        if frame.get("type") == "tool_result":
            tool_name = str(frame.get("name") or "tool")
            call_id = str(frame.get("tool_use_id") or frame.get("call_id") or "")
            raw_out = cast(JsonValue, frame.get("content", ""))
            safe_out = self.redact_output(tool_name, raw_out)
            outcome = "failed" if frame.get("is_error") else "ok"
            events.append(
                HarnessEvent(
                    event=SessionEventType.TOOL_FINISHED,
                    session_id=request.session_id,
                    harness="claude",
                    run_id=request.run_id,
                    payload={"call_id": call_id, "name": tool_name, "outcome": outcome, "output": safe_out},
                )
            )
            return events

        message = frame.get("message")
        if not isinstance(message, Mapping):
            return events
        content = cast(Mapping[str, Any], message).get("content")
        if not isinstance(content, list):
            return events
        for raw_block in cast(list[object], content):
            if not isinstance(raw_block, Mapping):
                continue
            block = cast(Mapping[str, Any], raw_block)
            if block.get("type") != "tool_result":
                continue
            call_id = str(block.get("tool_use_id") or "")
            safe_out = self.redact_output("tool_result", cast(JsonValue, block.get("content", "")))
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

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将 Claude Code `stream-json` 帧翻译为统一 `HarnessEvent`。"""
        session_id = frame.get("session_id")
        if isinstance(session_id, str) and session_id.strip():
            state.harness_ref = session_id.strip()

        frame_type = str(frame.get("type") or "")
        if frame_type in {"stream_event", "content_block_delta"}:
            return self._translate_stream_delta(frame, request, state)
        if frame_type == "assistant":
            return self._translate_assistant_blocks(frame, request, state)
        if frame_type in {"tool_result", "user"}:
            return self._translate_tool_result(frame, request)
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
            return self._translate_result_frame(frame, request, state)
        return []

    def _translate_result_frame(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        events: list[HarnessEvent] = []
        state.turn_completed = True
        raw_usage = frame.get("usage")
        if isinstance(raw_usage, Mapping) and state.requests == 0:
            events.append(self._accumulate_usage(cast(Mapping[str, Any], raw_usage), request, state))
        if frame.get("is_error"):
            err_msg = self.redact_text(str(frame.get("result") or frame.get("error") or "Claude run failed"))
            classified = _classify_claude_error_text(err_msg, fallback_model=request.fallback_model)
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

    def classify_process_error(
        self,
        returncode: int,
        stderr_text: str,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> DomainError:
        """分类 Claude CLI 退出异常（401 认证、429 限流或一般进程错误）。"""
        classified = _classify_claude_error_text(stderr_text, fallback_model=request.fallback_model)
        if classified is not None:
            return classified
        return super().classify_process_error(returncode, stderr_text, request, state)

    async def fork(self, request: HarnessForkRequest) -> HarnessForkResult:
        """HEAD 处且有有效 `harness_ref` 时使用原生 `--fork-session`，否则诚实降级为 Handoff。"""
        if request.harness_ref and request.up_to_node_id is None:
            return HarnessForkResult(
                new_session_id=request.new_session_id,
                fork_mode="native",
                new_harness_ref=request.harness_ref,
                cli_resume_command=f"claude --resume {request.harness_ref} --fork-session",
                handoff_required=False,
            )
        return HarnessForkResult(
            new_session_id=request.new_session_id,
            fork_mode="handoff",
            new_harness_ref=None,
            cli_resume_command=None,
            handoff_required=True,
        )

    async def compact(self, request: HarnessCompactRequest) -> HarnessCompactResult:
        """通过 Claude CLI 会话恢复语义标记压缩。"""
        if not request.harness_ref:
            return HarnessCompactResult(compacted=False)
        return HarnessCompactResult(
            compacted=True,
            summary=request.instructions or f"Scheduled /compact on Claude session {request.harness_ref}",
        )


__all__ = [
    "DEFAULT_CLAUDE_COMMANDS",
    "DEFAULT_CLAUDE_MODELS",
    "MIN_CLAUDE_VERSION",
    "ClaudeHarness",
]
