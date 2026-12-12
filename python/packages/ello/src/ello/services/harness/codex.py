# pyright: strict
"""CodexHarness：`codex app-server` 首选 + `codex exec --json` 自动降级双轨适配器。

- **主轨（`codex app-server`）**：stdio JSON-RPC 2.0，支持实时 `steer()` 与交互式工具审批回调；
- **备轨（`codex exec --json -`）**：当 `app-server` 不可用、握手超时或协议报错时自动无缝降级，提示词严守 `stdin` 管道；
- **四级权限映射**：`ask`/`accept_edits` -> `-s workspace-write -a on-request`，`smart_auto` -> `--approve-for-me`，
  `full_access`（受宿主 `allow_full_access` 门禁保护）-> `--dangerously-bypass-approvals-and-sandbox`。
"""

from __future__ import annotations

import json
import os
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any

from ello.core.errors import DomainError
from ello.services.realtime import SecretRedactor

from .base import (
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
    HarnessRunHandle,
    HarnessRunRequest,
    ModelCapabilitySchema,
    prepend_ello_bin_to_path,
)
from .codex_handle import CodexDualTrackHandle
from .codex_protocol import (
    DEFAULT_CODEX_COMMANDS,
    DEFAULT_CODEX_MODELS,
    MIN_CODEX_VERSION,
    classify_codex_error,
    codex_permission_flags,
    record_codex_usage,
    translate_codex_exec_event,
)
from .multimodal import extract_staged_image_paths
from .run_auth import ELLO_RUN_AUTH_FILE_ENV
from .subprocess_base import (
    CredentialFilter,
    SubprocessHarness,
    SubprocessStreamState,
    probe_cli_version,
    version_is_below,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing


def _codex_exec_env_pairs(request: HarnessRunRequest) -> list[tuple[str, str]]:
    raw_path = request.boundary.env.get("PATH") if request.boundary.env else os.environ.get("PATH")
    pairs: list[tuple[str, str]] = [
        ("PATH", prepend_ello_bin_to_path(raw_path)),
        ("ELLO_RUN_ID", request.run_id),
        ("ELLO_SESSION_ID", request.session_id),
        ("ELLO_BOT_ID", request.bot_id),
    ]
    optional_pairs: tuple[tuple[str, str | None], ...] = (
        ("ELLO_DISPATCH_ID", request.dispatch_id),
        ("ELLO_BRIDGE_URL", request.bridge_url),
        ("ELLO_CHAT_SCRATCH_DIR", str(request.chat_scratch_dir) if request.chat_scratch_dir is not None else None),
        (
            ELLO_RUN_AUTH_FILE_ENV,
            request.boundary.env.get(ELLO_RUN_AUTH_FILE_ENV, "") if request.boundary.env else "",
        ),
    )
    for key, val in optional_pairs:
        if val:
            pairs.append((key, val))
    return pairs


def _codex_exec_shell_env_flags(request: HarnessRunRequest) -> list[str]:
    flags: list[str] = []
    for env_key, env_val in _codex_exec_env_pairs(request):
        flags.extend(["-c", f"shell_environment_policy.set.{env_key}={json.dumps(env_val)}"])
    if not request.tools_policy.web:
        flags.extend(["-c", 'web_search="disabled"'])
    if not request.tools_policy.browser:
        for feat_key in ("browser_use", "browser_use_external", "browser_use_full_cdp_access", "in_app_browser"):
            flags.extend(["-c", f"features.{feat_key}=false"])
    if not request.tools_policy.terminal:
        for feat_key in ("shell_tool", "unified_exec", "unified_exec_tty"):
            flags.extend(["-c", f"features.{feat_key}=false"])
    return flags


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
        """构造 `codex app-server --stdio` 主轨启动参数（工作目录、模型与沙箱均走 `thread/start` JSON-RPC）。"""
        return [executable, "app-server", "--stdio"]

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `codex exec --json -` 兜底轨启动参数（提示词走 stdin `-`，凭据走 `0600` 文件路径）。"""
        argv: list[str] = [executable, "exec"]
        if request.harness_ref:
            argv.extend(["resume", request.harness_ref])
        argv.extend(["--json", "--skip-git-repo-check"])
        argv.extend(codex_permission_flags(request.permission_mode))
        argv.extend(["-C", str(request.boundary.cwd)])
        if request.model:
            argv.extend(["-m", request.model])
        if request.effort:
            argv.extend(["-c", f"model_reasoning_effort={json.dumps(request.effort)}"])
        if request.fast:
            argv.extend(["-c", 'service_tier="fast"'])
        argv.extend(_codex_exec_shell_env_flags(request))
        for root in request.boundary.roots:
            if root != request.boundary.cwd:
                argv.extend(["--add-dir", str(root)])
        for img_path in extract_staged_image_paths(
            request.inputs,
            session_id=request.session_id,
            ello_home=request.ello_home,
        ):
            argv.extend(["-i", img_path])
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
        return record_codex_usage(
            usage_map,
            request,
            state,
            default_context_window=self._default_context_window,
        )

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将 `codex exec --json` 事件行翻译为统一 `HarnessEvent`。"""
        return translate_codex_exec_event(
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
        """分类 Codex CLI 退出异常。"""
        classified = classify_codex_error(stderr_text, fallback_model=request.fallback_model)
        if classified is not None:
            return classified
        return super().classify_process_error(returncode, stderr_text, request, state)

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """启动 Codex 运行：优先 `codex app-server`，失败自动无缝降级 `codex exec --json`。"""
        await self.before_start(request)
        return CodexDualTrackHandle(self, request, prefer_app_server=self._prefer_app_server)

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


__all__ = [
    "DEFAULT_CODEX_COMMANDS",
    "DEFAULT_CODEX_MODELS",
    "MIN_CODEX_VERSION",
    "CodexDualTrackHandle",
    "CodexHarness",
    "codex_permission_flags",
]
