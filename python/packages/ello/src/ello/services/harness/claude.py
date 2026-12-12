# pyright: strict
"""ClaudeHarness：基于官方 `claude` CLI `stream-json` 双向管道的适配器。

支持四级权限映射、实时 NDJSON 文本/推理/工具流、交互式工具审批回调（`control_request` <-> `control_response`）、
运行中 `steer()`、`cli_resume_command`（`claude --resume <ref>`）、本机 `~/.claude/settings.json`
真实模型探测与按需开启的 `--prompt-suggestions`。
"""

from __future__ import annotations

import json
import os
import time
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any

from ello.core.errors import DomainError
from ello.core.logging import log
from ello.services.realtime import SecretRedactor, SessionEventType

from ._claude_models import probe_claude_models
from .base import (
    ApprovalDecision,
    ApprovalRequest,
    AuthMode,
    HarnessCapabilities,
    HarnessCompactRequest,
    HarnessCompactResult,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessForkRequest,
    HarnessForkResult,
    HarnessId,
    HarnessProbeResult,
    HarnessRunRequest,
    ModelCapabilitySchema,
    RunInput,
    redact_harness_event,
    render_run_inputs,
)
from .claude_parser import (
    CLAUDE_EFFORTS,
    DEFAULT_CLAUDE_COMMANDS,
    DEFAULT_CLAUDE_MODELS,
    MIN_CLAUDE_VERSION,
    classify_claude_error_text,
    claude_permission_flags,
    extract_claude_control_request,
    translate_claude_ndjson_event,
)
from .multimodal import build_claude_message_content
from .subprocess_base import (
    CredentialFilter,
    SubprocessHarness,
    SubprocessStreamState,
    probe_cli_version,
    version_is_below,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing


def _claude_tools_policy_flags(request: HarnessRunRequest) -> list[str]:
    flags: list[str] = []
    disallowed: list[str] = []
    if not request.tools_policy.web:
        disallowed.extend(["WebSearch", "WebFetch"])
    if not request.tools_policy.browser:
        flags.append("--no-chrome")
        disallowed.append("mcp__claude-in-chrome__*")
    if not request.tools_policy.terminal:
        disallowed.extend(["Bash", "PowerShell"])
    if disallowed:
        flags.extend(["--disallowedTools", *disallowed])
    return flags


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

    def injects_system_prompt_via_argv(self) -> bool:
        """Claude CLI 通过 `--append-system-prompt` 注入系统上下文，不在 stdin 首轮重复拼接。"""
        return True

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `claude -p --input-format stream-json --output-format stream-json` 参数数组（严禁 `-p=`）。

        安全边界说明：
        工作区访问范围与工具执行权限由 `cwd`、`--add-dir`、`--permission-mode`/`--permission-prompts host`/
        `--permission-prompt-tool stdio`（交互审批桥接）、`enforce_permission_baseline` 与 `CredentialFilter` 共同守卫；
        严禁在 `workspace` 模式下追加 `--restricted`，因为 Claude CLI 的 `--restricted` 会忽略
        user/project/local settings（屏蔽 `~/.claude/settings.json` 中的企业代理与认证配置导致 `Not logged in`）、
        移除 Bash/命令执行与 WebFetch 工具，并拒绝 `bypassPermissions`。
        """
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
        argv.extend(claude_permission_flags(request.permission_mode))
        if request.model:
            argv.extend(["--model", request.model])
        if request.effort and request.effort in CLAUDE_EFFORTS:
            argv.extend(["--effort", request.effort])
        if request.harness_ref:
            argv.extend(["--resume", request.harness_ref])
        if request.prompt_suggestions:
            argv.extend(["--prompt-suggestions", "true"])
        system_prompt = request.agent_spec.prompt.strip()
        if system_prompt:
            argv.extend(["--append-system-prompt", system_prompt])
        for root in request.boundary.roots:
            if root != request.boundary.cwd:
                argv.extend(["--add-dir", str(root)])
        argv.extend(_claude_tools_policy_flags(request))
        return argv

    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        """将首轮提示词（含可选内联图片块）编码为 Claude `stream-json` 用户消息帧经 `stdin` 发送。"""
        prefix_sections: list[str] = []
        if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
            prefix_sections.append(request.handoff_pack.summary_markdown)
        content = build_claude_message_content(
            request.inputs,
            prefix_sections=prefix_sections,
            fallback_prompt_text=prompt_text,
            session_id=request.session_id,
            ello_home=request.ello_home,
        )
        payload = {
            "type": "user",
            "message": {
                "role": "user",
                "content": content,
            },
        }
        return (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")

    def format_steer_message(self, item: RunInput, request: HarnessRunRequest) -> bytes | None:
        """将运行中 Steer 指令（含可选内联图片块）编码为新的 `stream-json` 用户帧。"""
        fallback_text = render_run_inputs((item,))
        content = build_claude_message_content(
            (item,),
            fallback_prompt_text=fallback_text,
            session_id=request.session_id,
            ello_home=request.ello_home,
        )
        if not content:
            return None
        payload = {
            "type": "user",
            "message": {
                "role": "user",
                "content": content,
            },
        }
        return (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")

    async def handle_control_request(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> bytes | None:
        """将 Claude Code 发出的交互式工具审批帧桥接至 `ApprovalBridge` 并回写 `control_response`。"""
        extracted = extract_claude_control_request(frame)
        if extracted is None:
            return None
        req_id, tool_name, args = extracted
        run_redactor = self.redactor_for_request(request)
        safe_args = self.redact_output(tool_name, args)
        wait_started = time.monotonic()
        log.info(
            "收到 Claude CLI 交互式工具审批请求",
            event_name="harness_claude_approval_requested",
            run_id=request.run_id,
            session_id=request.session_id,
            request_id=req_id,
            tool_name=tool_name,
        )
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
                        payload={"request_id": req_id, "tool_name": tool_name, "arguments": safe_args},
                    ),
                    run_redactor,
                )
            )
        decision = await self._resolve_approval(request, req_id=req_id, tool_name=tool_name, args=args)
        log.info(
            "完成 Claude CLI 工具审批决议",
            event_name="harness_claude_approval_resolved",
            run_id=request.run_id,
            session_id=request.session_id,
            request_id=req_id,
            tool_name=tool_name,
            approved=decision.approved,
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
                        payload={"request_id": req_id, "approved": decision.approved, "reason": decision.reason},
                    ),
                    run_redactor,
                )
            )
        body: dict[str, Any] = {"behavior": "allow" if decision.approved else "deny"}
        if decision.approved:
            body["updatedInput"] = decision.modified_arguments if decision.modified_arguments is not None else args
        else:
            body["message"] = decision.reason or "Denied by Ello approval policy"
        response_frame = {
            "type": "control_response",
            "response": {"subtype": "success", "request_id": req_id, "response": body},
        }
        return (json.dumps(response_frame, ensure_ascii=False) + "\n").encode("utf-8")

    async def _resolve_approval(
        self,
        request: HarnessRunRequest,
        *,
        req_id: str,
        tool_name: str,
        args: dict[str, Any],
    ) -> ApprovalDecision:
        if request.approval_bridge is not None:
            return await request.approval_bridge.request_approval(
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
                    risk_meta={"cwd": str(request.boundary.cwd)},
                )
            )
        return ApprovalDecision(
            approved=request.permission_mode == "full_access",
            reason=None if request.permission_mode == "full_access" else "No ApprovalBridge configured",
        )

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将 Claude Code `stream-json` 帧翻译为统一 `HarnessEvent`。"""
        return translate_claude_ndjson_event(
            frame,
            request,
            state,
            default_context_window=self._default_context_window,
            redact_output=self.redact_output,
            redact_text=self.redact_text,
        )

    def classify_process_error(
        self,
        returncode: int,
        stderr_text: str,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> DomainError:
        """分类 Claude CLI 退出异常（401 认证、429 限流或一般进程错误）。"""
        classified = classify_claude_error_text(stderr_text, fallback_model=request.fallback_model)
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
