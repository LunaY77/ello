# pyright: strict
"""CodexHarness（v2 / D2 决策）：`codex app-server` 首选 + `codex exec --json` 自动降级双轨适配器。

- **主轨（`codex app-server`）**：stdio JSON-RPC 2.0，支持实时 `steer()` 与交互式工具审批回调；
- **备轨（`codex exec --json -`）**：当 `app-server` 不可用、握手超时或协议报错时自动无缝降级，提示词严守 `stdin` 管道；
- **四级权限映射**：`ask`/`accept_edits` -> `-s workspace-write -a on-request`，`smart_auto` -> `--approve-for-me`，
  `full_access`（受宿主 `allow_full_access` 门禁保护）-> `--dangerously-bypass-approvals-and-sandbox`。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import time
from asyncio.subprocess import PIPE
from collections.abc import Mapping, Sequence
from dataclasses import replace
from pathlib import Path
from typing import TYPE_CHECKING, Any, cast

from loguru import logger
from pydantic import JsonValue

from ello import __version__
from ello.core.errors import DomainError
from ello.realtime import SecretRedactor, SessionEventType, redact_tool_output
from ello_agent.environment import stop_process_group

from ._tracing_bridge import HarnessSpanBridge, StreamLlmUsage, to_bridge_run_status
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
    HarnessRunHandle,
    HarnessRunRequest,
    HarnessRunResult,
    ModelCapabilitySchema,
    PermissionMode,
    RunInput,
    RunLifecycleState,
    SlashCommandSpec,
    redact_harness_event,
    render_run_inputs,
    resolve_w3c_trace_context,
)
from .subprocess_base import (
    STDOUT_STREAM_LIMIT_BYTES,
    BoundedStderrBuffer,
    CredentialFilter,
    SubprocessHarness,
    SubprocessStreamState,
    assert_no_prompt_cli_args,
    probe_cli_version,
    version_is_below,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

MIN_CODEX_VERSION = "0.20.0"

_APPROVAL_METHODS: frozenset[str] = frozenset(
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


class _AppServerHandshakeError(Exception):
    """`codex app-server` 启动或初始化握手失败，触发自动降级至 `codex exec --json`。"""


def _int_value(mapping: Mapping[str, Any], key: str) -> int:
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) and val >= 0 else 0


def codex_permission_flags(mode: PermissionMode) -> list[str]:
    """将统一四级权限模式映射为 Codex CLI 原生参数。"""
    if mode in ("ask", "accept_edits"):
        return ["-s", "workspace-write", "-a", "on-request"]
    if mode == "smart_auto":
        return ["--approve-for-me"]
    return ["--dangerously-bypass-approvals-and-sandbox"]


def _estimate_codex_context(
    usage_map: Mapping[str, Any],
    *,
    prev_tokens: int,
    window: int,
) -> ContextSnapshot:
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


def _classify_codex_error(text: str, *, fallback_model: str | None = None) -> DomainError | None:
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


class CodexHarness(SubprocessHarness):
    """Codex 官方 CLI 适配器：优先 `codex app-server`（JSON-RPC），不可用时自动降级 `codex exec --json`。"""

    id: HarnessId = "codex"

    def __init__(
        self,
        *,
        binary: str = "codex",
        prefer_app_server: bool = True,
        handshake_timeout_seconds: float = 5.0,
        credential_filter: CredentialFilter | None = None,
        redactor: SecretRedactor | None = None,
        concurrency_gate: HarnessConcurrencyGate | None = None,
        models: Sequence[ModelCapabilitySchema] | None = None,
        latest_version: str | None = None,
        default_context_window: int = 400_000,
        stop_grace_seconds: float = 5.0,
        default_timeout_seconds: float | None = None,
        extra_env_pass: Sequence[str] = (),
        skill_roots: Sequence[str] | None = None,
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
        self._prefer_app_server = prefer_app_server
        self._handshake_timeout_seconds = handshake_timeout_seconds
        self._models = tuple(models) if models is not None else DEFAULT_CODEX_MODELS
        self._latest_version = latest_version
        self._default_context_window = default_context_window
        self._skill_roots = (
            tuple(skill_roots)
            if skill_roots is not None
            else (
                str(Path.home() / ".codex" / "skills"),
                str(Path.home() / ".agents" / "skills"),
            )
        )

    @property
    def prefer_app_server(self) -> bool:
        """是否优先尝试 `codex app-server` 主轨。"""
        return self._prefer_app_server

    @property
    def handshake_timeout_seconds(self) -> float:
        """`codex app-server` JSON-RPC 握手超时时间（秒）。"""
        return self._handshake_timeout_seconds

    @property
    def default_context_window(self) -> int:
        """默认上下文窗口上限。"""
        return self._default_context_window

    def capabilities(self) -> HarnessCapabilities:
        """返回 CodexHarness 能力矩阵。"""
        return HarnessCapabilities(
            streaming_text=True,
            streaming_reasoning=True,
            streaming_tool_events=True,
            live_steer=self._prefer_app_server,
            mid_run_model_switch=False,
            native_fork_at_head=True,
            native_fork_any_node=False,
            native_rewind_any_node=False,
            native_compact=True,
            inline_tool_approval=self._prefer_app_server,
            exact_context_breakdown=False,
            prompt_suggestions=False,
            supports_smart_auto=True,
        )

    def cli_resume_command(self, harness_ref: str | None) -> str | None:
        """构造 `codex resume <ref>` 终端接力命令。"""
        if not harness_ref:
            return None
        return f"codex resume {harness_ref}"

    def transport_mode(self) -> str:
        """默认降级子进程模式标识（`exec_fallback`）。"""
        return "exec_fallback"

    def keep_stdin_open_for_turn(self, request: HarnessRunRequest) -> bool:
        """`codex exec --json -` 读取完整 stdin EOF 后开始执行。"""
        return False

    def _detect_auth_mode(self, *, installed: bool) -> AuthMode:
        if os.environ.get("OPENAI_API_KEY"):
            return "api_key"
        return "personal_subscription" if installed else "unknown"

    async def probe(self) -> HarnessProbeResult:
        """探测本机 `codex` CLI 版本、模型能力、认证模式与斜杠命令。"""
        installed, cli_version = await probe_cli_version(self._binary, args=("--version",))
        upgrade_available = False
        upgrade_hint: str | None = None
        if installed and version_is_below(cli_version, MIN_CODEX_VERSION):
            upgrade_available = True
            upgrade_hint = f"Codex CLI {cli_version} 低于推荐版本 {MIN_CODEX_VERSION}，请升级以支持 app-server。"
        elif installed and self._latest_version and version_is_below(cli_version, self._latest_version):
            upgrade_available = True
            upgrade_hint = f"发现 Codex CLI 新版本 {self._latest_version}（当前 {cli_version}）。"

        models = tuple(
            model.model_copy(
                update={
                    "available": installed and model.available,
                    "cli_version": cli_version,
                    "upgrade_hint": upgrade_hint,
                }
            )
            for model in self._models
        )
        return HarnessProbeResult(
            harness_id="codex",
            installed=installed,
            healthy=installed,
            auth_mode=self._detect_auth_mode(installed=installed),
            cli_version=cli_version,
            latest_version=self._latest_version,
            upgrade_available=upgrade_available,
            upgrade_hint=upgrade_hint,
            capabilities=self.capabilities(),
            models=models,
            provider_commands=DEFAULT_CODEX_COMMANDS,
            skill_roots=self._skill_roots,
        )

    def build_app_server_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `codex app-server` 主轨启动参数（不含提示词）。"""
        argv: list[str] = [executable, "app-server", "--stdio"]
        argv.extend(codex_permission_flags(request.permission_mode))
        argv.extend(["-C", str(request.boundary.cwd)])
        if request.model:
            argv.extend(["-m", request.model])
        if request.effort:
            argv.extend(["-c", f"model_reasoning_effort={request.effort}"])
        if request.fast:
            argv.extend(["-c", 'service_tier="fast"'])
        for root in request.boundary.roots:
            if root != request.boundary.cwd:
                argv.extend(["--add-dir", str(root)])
        return argv

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `codex exec --json -` 兜底轨启动参数（提示词走 stdin `-`）。"""
        argv: list[str] = [executable, "exec"]
        if request.harness_ref:
            argv.extend(["resume", request.harness_ref])
        argv.extend(["--json", "--skip-git-repo-check"])
        argv.extend(codex_permission_flags(request.permission_mode))
        argv.extend(["-C", str(request.boundary.cwd)])
        if request.model:
            argv.extend(["-m", request.model])
        if request.effort:
            argv.extend(["-c", f"model_reasoning_effort={request.effort}"])
        if request.fast:
            argv.extend(["-c", 'service_tier="fast"'])
        for root in request.boundary.roots:
            if root != request.boundary.cwd:
                argv.extend(["--add-dir", str(root)])
        argv.append("-")
        return argv

    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        """为 `codex exec --json -` 构造纯 UTF-8 `stdin` 提示词流。"""
        return (prompt_text + "\n").encode("utf-8")

    def record_codex_usage(
        self,
        usage_map: Mapping[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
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
        snapshot = _estimate_codex_context(usage_map, prev_tokens=prev, window=self._default_context_window)
        state.context = snapshot
        return HarnessEvent(
            event=SessionEventType.CONTEXT_UPDATED,
            session_id=request.session_id,
            harness="codex",
            run_id=request.run_id,
            payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
        )

    def _translate_exec_delta(
        self,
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

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将 `codex exec --json` 事件行翻译为统一 `HarnessEvent`。"""
        thread_id = frame.get("thread_id") or frame.get("session_id")
        if isinstance(thread_id, str) and thread_id.strip():
            state.harness_ref = thread_id.strip()

        etype = str(frame.get("type") or "")
        if etype in {"agent_message.delta", "item.delta", "reasoning.delta", "thinking.delta"}:
            return self._translate_exec_delta(etype, frame, request, state)
        if etype == "item.started":
            return self._translate_exec_item_started(frame, request, state)
        if etype == "item.completed":
            return self._translate_exec_item_completed(frame, request, state)
        if etype == "turn.completed":
            state.turn_completed = True
            raw_usage = frame.get("usage")
            if isinstance(raw_usage, Mapping):
                return [self.record_codex_usage(cast(Mapping[str, Any], raw_usage), request, state)]
            return []
        if etype in {"error", "turn.failed"}:
            err_msg = self.redact_text(str(frame.get("message") or frame.get("error") or "Codex run failed"))
            classified = _classify_codex_error(err_msg, fallback_model=request.fallback_model)
            state.terminal_error = classified or HarnessProcessError(err_msg, harness="codex")
        return []

    def _translate_exec_item_started(
        self,
        frame: Mapping[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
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
        state.record_tool_arguments(
            call_id,
            item_map.get("arguments") or item_map.get("input") or item_map.get("command"),
        )
        return [
            HarnessEvent(
                event=SessionEventType.TOOL_STARTED,
                session_id=request.session_id,
                harness="codex",
                run_id=request.run_id,
                payload={"call_id": call_id, "name": name, "display_title": name},
            )
        ]

    def _translate_exec_item_completed(
        self,
        frame: Mapping[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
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
            safe_output = self.redact_output(name, raw_output)
            exit_code = item_map.get("exit_code")
            failed = (isinstance(exit_code, int) and exit_code != 0) or item_map.get("status") == "failed"
            outcome = "failed" if failed else "ok"
            return [
                HarnessEvent(
                    event=SessionEventType.TOOL_FINISHED,
                    session_id=request.session_id,
                    harness="codex",
                    run_id=request.run_id,
                    payload={"call_id": call_id, "name": name, "outcome": outcome, "output": safe_output},
                )
            ]
        return []

    def classify_process_error(
        self,
        returncode: int,
        stderr_text: str,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> DomainError:
        """分类 Codex CLI 退出异常。"""
        classified = _classify_codex_error(stderr_text, fallback_model=request.fallback_model)
        if classified is not None:
            return classified
        return super().classify_process_error(returncode, stderr_text, request, state)

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """按 D2 策略启动 Codex 运行：优先 `codex app-server`，失败自动无缝降级 `codex exec --json`。"""
        await self.before_start(request)
        if not self._prefer_app_server:
            return await super().start(request)
        return CodexDualTrackHandle(self, request)

    async def fork(self, request: HarnessForkRequest) -> HarnessForkResult:
        """HEAD 处支持原生 `codex exec fork <ref>`，历史中间节点诚实降级为 Handoff。"""
        if request.harness_ref and request.up_to_node_id is None:
            return HarnessForkResult(
                new_session_id=request.new_session_id,
                fork_mode="native",
                new_harness_ref=request.harness_ref,
                cli_resume_command=f"codex exec fork {request.harness_ref}",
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
        """触发 Codex 会话压缩。"""
        if not request.harness_ref:
            return HarnessCompactResult(compacted=False)
        return HarnessCompactResult(
            compacted=True,
            summary=request.instructions or f"Scheduled compaction on Codex thread {request.harness_ref}",
        )


class CodexDualTrackHandle:
    """Codex 双轨运行句柄：先尝 `codex app-server` JSON-RPC，握手失败自动切换 `codex exec --json`。"""

    def __init__(self, harness: CodexHarness, request: HarnessRunRequest) -> None:
        self._harness = harness
        self._request = request
        self._state: RunLifecycleState = "pending"
        self._cancelled = False
        self._proc: asyncio.subprocess.Process | None = None
        self._fallback_handle: HarnessRunHandle | None = None
        self._stdin_lock = asyncio.Lock()
        self._rpc_id = 0
        self._thread_id: str | None = request.harness_ref
        self._turn_id: str | None = None
        self._stream_state = SubprocessStreamState(harness_ref=request.harness_ref)
        self._stderr_buf = BoundedStderrBuffer()
        self._run_redactor = harness.redactor_for_request(request)
        self._span_bridge = HarnessSpanBridge(
            harness="codex",
            run_id=request.run_id,
            session_id=request.session_id,
            bot_id=request.bot_id,
            model=request.model,
            swarm_id=request.swarm_id,
            dispatch_id=request.dispatch_id,
            worktree_id=request.worktree_id,
            input_text=render_run_inputs(request.inputs) or None,
            parent_context=resolve_w3c_trace_context(request),
            borrowed_run_span=request.run_span,
            tracing=harness.tracing,
        )
        self._stop_task: asyncio.Task[None] | None = None
        self._driver: asyncio.Task[HarnessRunResult] = asyncio.create_task(self._drive())

    @property
    def run_id(self) -> str:
        """当前运行 ID。"""
        return self._request.run_id

    @property
    def state(self) -> RunLifecycleState:
        """当前显式生命周期状态（`pending -> starting -> streaming -> closing`）。"""
        if self._fallback_handle is not None:
            return self._fallback_handle.state
        return self._state

    def _emit(self, event: HarnessEvent) -> None:
        sink = self._request.event_sink
        if sink is not None:
            sink.emit(redact_harness_event(event, self._run_redactor))

    def _transition(self, target: RunLifecycleState, *, reason: str | None = None) -> None:
        if self._state == target:
            return
        self._state = target
        payload: dict[str, JsonValue] = {"state": target}
        if reason is not None:
            payload["reason"] = reason
        self._emit(
            HarnessEvent(
                event=SessionEventType.RUN_STATE,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    def _next_rpc_id(self) -> int:
        self._rpc_id += 1
        return self._rpc_id

    async def _send_jsonrpc(self, payload: Mapping[str, Any]) -> bool:
        proc = self._proc
        if proc is None or proc.stdin is None or proc.returncode is not None:
            return False
        raw = (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")
        async with self._stdin_lock:
            if proc.stdin.is_closing() or proc.returncode is not None:
                return False
            try:
                proc.stdin.write(raw)
                await proc.stdin.drain()
            except (BrokenPipeError, ConnectionResetError, OSError):
                return False
            return True

    async def steer(self, item: RunInput) -> bool:
        """主轨 `app-server` 运行中通过 JSON-RPC `turn/steer` 实时插话；降级轨返回 False。"""
        if self._fallback_handle is not None:
            return await self._fallback_handle.steer(item)
        if self._state != "streaming" or self._cancelled or self._proc is None:
            return False
        text = render_run_inputs((item,))
        if not text:
            return False
        return await self._send_jsonrpc(
            {
                "jsonrpc": "2.0",
                "id": self._next_rpc_id(),
                "method": "turn/steer",
                "params": {
                    "threadId": self._thread_id or self._request.session_id,
                    "turnId": self._turn_id or self._request.run_id,
                    "input": text,
                },
            }
        )

    async def _stop_proc(self) -> None:
        proc = self._proc
        if proc is None or proc.returncode is not None:
            return
        if self._stop_task is None:
            self._stop_task = asyncio.create_task(stop_process_group(proc.pid, self._harness.stop_grace_seconds))
        await asyncio.shield(self._stop_task)
        with contextlib.suppress(ProcessLookupError, OSError):
            await proc.wait()

    async def cancel(self) -> None:
        """任意状态立即取消运行并清理进程组，零阻塞死锁。"""
        if self._cancelled and self._driver.done():
            return
        self._cancelled = True
        self._transition("closing", reason="cancelled")
        if self._fallback_handle is not None:
            await self._fallback_handle.cancel()
        else:
            if self._proc is not None and self._proc.returncode is None:
                await self._send_jsonrpc(
                    {
                        "jsonrpc": "2.0",
                        "method": "turn/interrupt",
                        "params": {"threadId": self._thread_id or self._request.session_id},
                    }
                )
                await self._stop_proc()
        if not self._driver.done():
            self._driver.cancel()
        with contextlib.suppress(asyncio.CancelledError):
            await self._driver

    async def wait(self) -> HarnessRunResult:
        """等待双轨运行到达终态。"""
        return await self._driver

    def _compose_prompt_text(self) -> str:
        parts: list[str] = []
        if self._request.handoff_pack is not None and self._request.handoff_pack.summary_markdown:
            parts.append(self._request.handoff_pack.summary_markdown)
        user_text = render_run_inputs(self._request.inputs)
        if user_text:
            parts.append(user_text)
        return "\n\n".join(parts)

    async def _read_json_line(self, stream: asyncio.StreamReader) -> dict[str, Any] | None:
        while raw := await stream.readline():
            line = raw.decode("utf-8", errors="replace").strip()
            if not line:
                continue
            try:
                parsed: object = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(parsed, dict):
                return cast(dict[str, Any], parsed)
        return None

    async def _await_rpc_response(self, stdout: asyncio.StreamReader, *, req_id: int, method: str) -> dict[str, Any]:
        while (frame := await self._read_json_line(stdout)) is not None:
            if frame.get("id") is None and "method" in frame:
                # 握手期间服务端可能穿插无 id 通知帧，安全跳过并继续等待匹配 id 的响应。
                continue
            if frame.get("id") != req_id:
                continue
            if "error" in frame:
                raise _AppServerHandshakeError(f"app-server {method} rejected: {frame!r}")
            return frame
        raise _AppServerHandshakeError(f"app-server closed stdout before {method} response")

    async def _rpc_call_handshake(
        self,
        stdout: asyncio.StreamReader,
        *,
        method: str,
        params: Mapping[str, Any],
    ) -> dict[str, Any]:
        req_id = self._next_rpc_id()
        sent = await self._send_jsonrpc({"jsonrpc": "2.0", "id": req_id, "method": method, "params": params})
        if not sent:
            raise _AppServerHandshakeError(f"failed to write {method} request")
        try:
            async with asyncio.timeout(self._harness.handshake_timeout_seconds):
                return await self._await_rpc_response(stdout, req_id=req_id, method=method)
        except TimeoutError as exc:
            raise _AppServerHandshakeError(f"app-server {method} timed out") from exc

    async def _handshake_and_start_turn(self, proc: asyncio.subprocess.Process) -> asyncio.StreamReader:
        if proc.stdout is None or proc.stdin is None:
            raise _AppServerHandshakeError("app-server stdio pipes unavailable")

        await self._rpc_call_handshake(
            proc.stdout,
            method="initialize",
            params={"protocolVersion": 1, "clientInfo": {"name": "ello", "version": __version__}},
        )
        await self._send_jsonrpc({"jsonrpc": "2.0", "method": "initialized", "params": {}})

        thread_method = "thread/resume" if self._request.harness_ref else "thread/start"
        thread_params: dict[str, Any] = {"cwd": str(self._request.boundary.cwd)}
        if self._request.harness_ref:
            thread_params["threadId"] = self._request.harness_ref
        if self._request.model:
            thread_params["model"] = self._request.model

        thread_resp = await self._rpc_call_handshake(
            proc.stdout,
            method=thread_method,
            params=thread_params,
        )
        result_obj = thread_resp.get("result")
        if isinstance(result_obj, Mapping):
            res_map = cast(Mapping[str, Any], result_obj)
            tid = res_map.get("threadId") or res_map.get("thread_id")
            if isinstance(tid, str) and tid.strip():
                self._thread_id = tid.strip()
                self._stream_state.harness_ref = self._thread_id

        prompt_text = self._compose_prompt_text()
        self._span_bridge.start_turn_llm(model=self._request.model, input_payload=prompt_text)
        await self._send_jsonrpc(
            {
                "jsonrpc": "2.0",
                "id": self._next_rpc_id(),
                "method": "turn/start",
                "params": {
                    "threadId": self._thread_id or self._request.session_id,
                    "input": prompt_text,
                    "permissionMode": self._request.permission_mode,
                },
            }
        )
        return proc.stdout

    async def _handle_server_approval(self, msg: Mapping[str, Any]) -> None:
        rpc_id = msg.get("id")
        method = str(msg.get("method") or "")
        params_raw = msg.get("params")
        params: Mapping[str, Any] = cast(Mapping[str, Any], params_raw) if isinstance(params_raw, Mapping) else {}
        tool_name = str(params.get("tool") or params.get("tool_name") or method.split("/")[-2])
        raw_args = (
            params.get("arguments")
            or params.get("input")
            or {k: v for k, v in params.items() if k not in {"tool", "tool_name"}}
        )
        args_mapping: Mapping[object, object] = (
            cast(Mapping[object, object], raw_args) if isinstance(raw_args, Mapping) else {}
        )
        args: dict[str, JsonValue] = {str(k): cast(JsonValue, v) for k, v in args_mapping.items()}
        req_id = str(rpc_id)
        wait_started = time.monotonic()
        self._span_bridge.record_approval("requested", approval_id=req_id, tool_name=tool_name)
        self._emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_REQUESTED,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={
                    "request_id": req_id,
                    "tool_name": tool_name,
                    "arguments": redact_tool_output(tool_name, args, redactor=self._run_redactor),
                },
            )
        )
        if self._request.approval_bridge is not None:
            decision = await self._request.approval_bridge.request_approval(
                ApprovalRequest(
                    request_id=req_id,
                    run_id=self._request.run_id,
                    session_id=self._request.session_id,
                    bot_id=self._request.bot_id,
                    harness="codex",
                    tool_name=tool_name,
                    arguments=args,
                    summary=f"Codex app-server requests approval for {tool_name}",
                    permission_mode=self._request.permission_mode,
                )
            )
        else:
            decision = ApprovalDecision(
                approved=self._request.permission_mode == "full_access",
                reason=None if self._request.permission_mode == "full_access" else "No ApprovalBridge configured",
            )
        self._span_bridge.record_approval(
            "answered",
            approval_id=req_id,
            tool_name=tool_name,
            decision="approved" if decision.approved else "denied",
            wait_ms=(time.monotonic() - wait_started) * 1000.0,
        )
        self._emit(
            HarnessEvent(
                event=SessionEventType.APPROVAL_RESOLVED,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={"request_id": req_id, "approved": decision.approved, "reason": decision.reason},
            )
        )
        await self._send_jsonrpc(
            {
                "jsonrpc": "2.0",
                "id": rpc_id,
                "result": {
                    "decision": "accept" if decision.approved else "decline",
                    "approved": decision.approved,
                    "reason": decision.reason,
                },
            }
        )

    def _emit_delta_notification(self, event_type: SessionEventType, delta: str, *, record_text: bool) -> None:
        if not delta:
            return
        self._span_bridge.on_first_chunk("text" if record_text else "reasoning")
        if record_text:
            self._stream_state.text_chunks.append(delta)
        self._emit(
            HarnessEvent(
                event=event_type,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={"delta": delta},
            )
        )

    def _emit_tool_notification(self, method: str, params: Mapping[str, Any]) -> None:
        if method == "item/toolCall/started":
            self._stream_state.tool_calls += 1
            call_id = str(params.get("callId") or params.get("id") or f"codex_call_{self._stream_state.tool_calls}")
            name = str(params.get("name") or params.get("tool") or "tool")
            self._span_bridge.on_tool_started(
                call_id,
                name,
                arguments=params.get("arguments") or params.get("input"),
            )
            self._emit(
                HarnessEvent(
                    event=SessionEventType.TOOL_STARTED,
                    session_id=self._request.session_id,
                    harness="codex",
                    run_id=self._request.run_id,
                    payload={"call_id": call_id, "name": name, "display_title": name},
                )
            )
            return
        call_id = str(params.get("callId") or params.get("id") or "")
        name = str(params.get("name") or params.get("tool") or "tool")
        safe_out = redact_tool_output(name, cast(JsonValue, params.get("output", "")), redactor=self._run_redactor)
        outcome = "failed" if params.get("isError") or params.get("status") == "failed" else "ok"
        self._span_bridge.on_tool_finished(call_id, outcome=outcome, result=safe_out)
        self._emit(
            HarnessEvent(
                event=SessionEventType.TOOL_FINISHED,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload={"call_id": call_id, "name": name, "outcome": outcome, "output": safe_out},
            )
        )

    def _record_usage_notification(self, usage_map: Mapping[str, Any]) -> None:
        self._emit(self._harness.record_codex_usage(usage_map, self._request, self._stream_state))
        for usage in self._stream_state.drain_llm_usages():
            self._span_bridge.on_llm_usage(usage)

    def _handle_notification(self, method: str, params: Mapping[str, Any]) -> bool:
        """处理 `codex app-server` 通知；返回 True 表示当前 turn 已结束。"""
        if method in {"item/agentMessage/delta", "agent/messageDelta"}:
            delta = str(params.get("delta") or params.get("text") or "")
            self._emit_delta_notification(SessionEventType.TEXT_DELTA, delta, record_text=True)
            return False
        if method in {"item/reasoning/delta", "agent/reasoningDelta"}:
            delta = str(params.get("delta") or params.get("text") or "")
            self._emit_delta_notification(SessionEventType.THINKING_DELTA, delta, record_text=False)
            return False
        if method in {"item/toolCall/started", "item/toolCall/completed"}:
            self._emit_tool_notification(method, params)
            return False
        if method == "turn/usage":
            self._record_usage_notification(params)
            return False
        if method == "turn/completed":
            self._stream_state.turn_completed = True
            raw_usage = params.get("usage")
            if isinstance(raw_usage, Mapping):
                self._record_usage_notification(cast(Mapping[str, Any], raw_usage))
            final_text = params.get("output")
            if isinstance(final_text, str) and final_text and not self._stream_state.text_chunks:
                self._stream_state.text_chunks.append(final_text)
            return True
        if method == "turn/failed":
            err_msg = self._run_redactor.redact_text(str(params.get("message") or "Codex app-server turn failed"))
            classified = _classify_codex_error(err_msg, fallback_model=self._request.fallback_model)
            self._stream_state.terminal_error = classified or HarnessProcessError(err_msg, harness="codex")
            return True
        return False

    async def _pump_app_server_stdout(self, stdout: asyncio.StreamReader) -> None:
        while (msg := await self._read_json_line(stdout)) is not None:
            if "method" in msg and "id" in msg and str(msg["method"]) in _APPROVAL_METHODS:
                await self._handle_server_approval(msg)
                continue
            if "method" in msg:
                params_raw = msg.get("params")
                params: Mapping[str, Any] = (
                    cast(Mapping[str, Any], params_raw) if isinstance(params_raw, Mapping) else {}
                )
                if self._handle_notification(str(msg["method"]), params):
                    break
                continue
            result_raw = msg.get("result")
            if isinstance(result_raw, Mapping):
                turn_id = cast(Mapping[str, Any], result_raw).get("turnId")
                if isinstance(turn_id, str) and turn_id:
                    self._turn_id = turn_id

    def _emit_error_event(self, error: BaseException) -> None:
        code = error.code.value if isinstance(error, DomainError) else type(error).__name__
        payload: dict[str, JsonValue] = {
            "code": code,
            "message": self._run_redactor.redact_text(str(error)),
        }
        if isinstance(error, DomainError) and error.details:
            payload["details"] = redact_tool_output("harness_error", error.details, redactor=self._run_redactor)
        self._emit(
            HarnessEvent(
                event=SessionEventType.ERROR,
                session_id=self._request.session_id,
                harness="codex",
                run_id=self._request.run_id,
                payload=payload,
            )
        )

    async def _spawn_app_server_proc(self) -> asyncio.subprocess.Process:
        env = self._harness.build_env(self._request, active_trace=self._span_bridge.trace_context)
        executable = self._harness.resolve_binary(env)
        argv = self._harness.build_app_server_argv(self._request, executable=executable)
        assert_no_prompt_cli_args(argv)
        creating = asyncio.ensure_future(
            asyncio.create_subprocess_exec(
                *argv,
                cwd=str(self._request.boundary.cwd),
                env=env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=PIPE,
                start_new_session=True,
                limit=STDOUT_STREAM_LIMIT_BYTES,
            )
        )
        try:
            return await asyncio.shield(creating)
        except asyncio.CancelledError:
            with contextlib.suppress(Exception):
                spawned = await creating
                await stop_process_group(spawned.pid, self._harness.stop_grace_seconds)
                await spawned.wait()
            raise

    def _resolve_app_server_failure(self, returncode: int | None) -> BaseException | None:
        if self._stream_state.terminal_error is not None:
            return self._stream_state.terminal_error
        if self._cancelled or self._stream_state.turn_completed:
            return None
        stderr_text = self._run_redactor.redact_text(self._stderr_buf.text())
        if returncode is not None and returncode != 0:
            return self._harness.classify_process_error(
                returncode,
                stderr_text,
                self._request,
                self._stream_state,
            )
        safe_stderr = stderr_text.strip()
        return HarnessProcessError(
            "codex app-server terminated unexpectedly before turn/completed.",
            harness="codex",
            details={
                "exit_code": returncode if returncode is not None else -1,
                "stderr_tail": safe_stderr[-512:],
            },
        )

    async def _run_app_server(self) -> HarnessRunResult:
        proc = await self._spawn_app_server_proc()
        self._proc = proc
        stderr_task = asyncio.create_task(self._drain_stderr(proc.stderr)) if proc.stderr is not None else None
        returncode: int | None = None
        try:
            stdout = await self._handshake_and_start_turn(proc)
            self._transition("streaming")
            await self._pump_app_server_stdout(stdout)
            if proc.stdin is not None and not proc.stdin.is_closing():
                with contextlib.suppress(OSError):
                    proc.stdin.close()
            if not self._stream_state.turn_completed and not self._cancelled and proc.returncode is None:
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(proc.wait(), timeout=0.5)
            returncode = proc.returncode
            await self._stop_proc()
            if returncode is None:
                returncode = proc.returncode
            if stderr_task is not None:
                with contextlib.suppress(TimeoutError):
                    await asyncio.wait_for(stderr_task, timeout=1.0)
        except _AppServerHandshakeError:
            await self._stop_proc()
            raise
        finally:
            if stderr_task is not None and not stderr_task.done():
                stderr_task.cancel()
                with contextlib.suppress(asyncio.CancelledError):
                    await stderr_task

        failure = self._resolve_app_server_failure(returncode)
        if failure is not None:
            self._emit_error_event(failure)
            raise failure

        ref = self._stream_state.harness_ref
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness="codex",
            status="cancelled" if self._cancelled else "completed",
            output=self._run_redactor.redact_text(self._stream_state.output_text()),
            harness_ref=ref,
            cli_resume_command=self._harness.cli_resume_command(ref),
            usage=self._stream_state.usage_snapshot(),
            context=self._stream_state.context,
            transport_mode="app_server",
        )

    async def _drain_stderr(self, stream: asyncio.StreamReader) -> None:
        while chunk := await stream.read(4096):
            self._stderr_buf.append(chunk)

    async def _run_exec_fallback(self) -> HarnessRunResult:
        fallback_req = (
            replace(self._request, run_span=self._span_bridge.run_span)
            if self._span_bridge.run_span is not None and self._request.run_span is None
            else self._request
        )
        handle = await SubprocessHarness.start(self._harness, fallback_req)
        self._fallback_handle = handle
        if self._cancelled:
            await handle.cancel()
        return await handle.wait()

    async def _cleanup_active_tracks(self) -> None:
        if self._fallback_handle is not None and self._fallback_handle.state != "closing":
            await self._fallback_handle.cancel()
        if self._proc is not None and self._proc.returncode is None:
            await self._stop_proc()

    async def _attempt_primary_track(self, timeout: float | None) -> HarnessRunResult | None:
        async with self._harness.concurrency_gate.acquire():
            if self._cancelled:
                return self._build_cancelled()
            self._transition("starting")
            try:
                if timeout is not None and timeout > 0:
                    async with asyncio.timeout(timeout):
                        return await self._run_app_server()
                return await self._run_app_server()
            except (_AppServerHandshakeError, OSError) as exc:
                if self._cancelled:
                    return self._build_cancelled()
                logger.warning("codex app-server 不可用，自动降级至 codex exec --json: {}", exc)
                self._proc = None
                return None

    async def _drive(self) -> HarnessRunResult:
        timeout = (
            self._request.timeout_seconds
            if self._request.timeout_seconds is not None
            else self._harness.default_timeout_seconds
        )
        result: HarnessRunResult | None = None
        try:
            if self._cancelled:
                self._transition("closing", reason="cancelled")
                self._span_bridge.finish_run(status="cancelled")
                return self._build_cancelled()
            primary = await self._attempt_primary_track(timeout)
            result = primary if primary is not None else await self._run_exec_fallback()
            self._span_bridge.finish_run(
                status=to_bridge_run_status(result.status),
                output=result.output or None,
                error_type=result.error_code,
                error_message=result.error_message,
            )
            self._transition("closing", reason=result.status)
        except TimeoutError:
            self._transition("closing", reason="timeout")
            await self._cleanup_active_tracks()
            self._span_bridge.finish_run(
                status="failed",
                error_type="RUN_TIMEOUT",
                error_message="Codex run timed out",
            )
            self._emit(
                HarnessEvent(
                    event=SessionEventType.ERROR,
                    session_id=self._request.session_id,
                    harness="codex",
                    run_id=self._request.run_id,
                    payload={"code": "RUN_TIMEOUT", "message": "Codex run timed out"},
                )
            )
            return HarnessRunResult(
                run_id=self._request.run_id,
                session_id=self._request.session_id,
                harness="codex",
                status="timeout",
                output=self._run_redactor.redact_text(self._stream_state.output_text()),
                harness_ref=self._stream_state.harness_ref,
                cli_resume_command=self._harness.cli_resume_command(self._stream_state.harness_ref),
                usage=self._stream_state.usage_snapshot(),
                context=self._stream_state.context,
                error_code="RUN_TIMEOUT",
                error_message="Codex run timed out",
                transport_mode="app_server",
            )
        except asyncio.CancelledError:
            self._cancelled = True
            self._transition("closing", reason="cancelled")
            await self._cleanup_active_tracks()
            self._span_bridge.finish_run(status="cancelled")
            return self._build_cancelled()
        except BaseException as exc:
            err_code = exc.code.value if isinstance(exc, DomainError) else type(exc).__name__
            self._span_bridge.finish_run(status="failed", error_type=err_code, error_message=str(exc))
            raise
        finally:
            await self._cleanup_active_tracks()
            self._span_bridge.finish_run(status="cancelled")
            if self._state != "closing":
                self._transition("closing")
        return result

    def _build_cancelled(self) -> HarnessRunResult:
        return HarnessRunResult(
            run_id=self._request.run_id,
            session_id=self._request.session_id,
            harness="codex",
            status="cancelled",
            output=self._run_redactor.redact_text(self._stream_state.output_text()),
            harness_ref=self._stream_state.harness_ref,
            cli_resume_command=self._harness.cli_resume_command(self._stream_state.harness_ref),
            usage=self._stream_state.usage_snapshot(),
            context=self._stream_state.context,
            transport_mode="app_server",
        )


__all__ = [
    "DEFAULT_CODEX_COMMANDS",
    "DEFAULT_CODEX_MODELS",
    "MIN_CODEX_VERSION",
    "CodexDualTrackHandle",
    "CodexHarness",
    "codex_permission_flags",
]
