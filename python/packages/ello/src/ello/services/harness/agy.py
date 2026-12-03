# pyright: strict
"""AgyHarness：Google Antigravity 官方 `agy` CLI 合规执行适配器。

四条不可逾越的“严禁（NEVER）”红线：
1. 严禁内置第三方 OAuth 反向代理或直连私有 `cloudcode-pa` 端点；
2. 严禁读取、解密、复制或切换 OS Keychain / `antigravity-oauth-token` / `state.vscdb`；
3. 严禁伪造 ACP `clientInfo`（绝不冒充 `"zed"` 等其他编辑器，始终如实申报 `"ello"`）；
4. 严禁将 `agy -p` 改造为剥离工具能力的纯文本模型推理代理（raw model proxy）。
"""

from __future__ import annotations

import asyncio
import json
import os
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any

from ello import __version__
from ello.core.errors import DomainError, TosViolationError
from ello.services.realtime import SecretRedactor

from .agy_guard import (
    AGY_CLIENT_NAME,
    AGY_DISABLE_AUTO_UPDATE_ENV,
    AGY_PERMISSIONS_REVOKE_URL,
    AGY_TOS_APPEAL_URL,
    DEFAULT_AGY_COMMANDS,
    DEFAULT_AGY_MODELS,
    MIN_AGY_VERSION,
    TOS_REMEDIATION_STEPS,
    AgyCircuitBreaker,
    agy_permission_flags,
    assert_not_toolless_proxy_argv,
    build_agy_client_info,
    classify_agy_error,
    detect_tos_violation,
    prepare_isolated_gemini_dir,
    read_only_agy_auth_mode,
    resolve_agy_binary,
)
from .agy_parser import translate_agy_ndjson_event
from .base import (
    AlertEvent,
    AlertSink,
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


class AgyHarness(SubprocessHarness):
    """Google Antigravity（官方 `agy` CLI）合规执行适配器。"""

    id: HarnessId = "agy"

    def __init__(
        self,
        *,
        binary: str = "agy",
        circuit_breaker: AgyCircuitBreaker | None = None,
        alert_sink: AlertSink | None = None,
        isolated_gemini_dir: Path | None = None,
        isolated_api_key: str | None = None,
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
        self._client_info = build_agy_client_info(AGY_CLIENT_NAME, __version__)
        self._circuit_breaker = circuit_breaker or AgyCircuitBreaker()
        self._default_alert_sink = alert_sink
        self._isolated_gemini_dir = isolated_gemini_dir
        self._isolated_api_key = isolated_api_key
        self._models = tuple(models) if models is not None else DEFAULT_AGY_MODELS
        self._latest_version = latest_version
        self._default_context_window = default_context_window
        self._settings_probe_path = settings_probe_path
        self._skill_roots = (
            tuple(skill_roots)
            if skill_roots is not None
            else (
                str(Path.home() / ".gemini" / "config" / "skills"),
                str(Path.home() / ".agents" / "skills"),
            )
        )

    @property
    def client_info(self) -> dict[str, str]:
        """如实申报的 ACP/宿主客户端身份（恒为 `{"name": "ello", ...}`，严禁伪装）。"""
        return dict(self._client_info)

    @property
    def circuit_breaker(self) -> AgyCircuitBreaker:
        """当前 AGY Harness 的独立 ToS 熔断器。"""
        return self._circuit_breaker

    def capabilities(self) -> HarnessCapabilities:
        """返回 AgyHarness 能力矩阵。"""
        return HarnessCapabilities(
            streaming_text=True,
            streaming_reasoning=True,
            streaming_tool_events=True,
            live_steer=True,
            mid_run_model_switch=False,
            native_fork_at_head=False,
            native_fork_any_node=False,
            native_rewind_any_node=False,
            native_compact=True,
            inline_tool_approval=False,
            exact_context_breakdown=False,
            prompt_suggestions=False,
            supports_smart_auto=True,
        )

    def resolve_binary(self, env: Mapping[str, str] | None = None) -> str:
        """解析官方 `agy` 可执行文件路径（兼容 `~/.local/bin/agy`）。"""
        return resolve_agy_binary(self._binary, env=env) or self._binary

    def cli_resume_command(self, harness_ref: str | None) -> str | None:
        """构造 `agy --conversation <ref>` 终端接力命令。"""
        if not harness_ref:
            return None
        return f"agy --conversation {harness_ref}"

    def extra_env(self, request: HarnessRunRequest) -> Mapping[str, str]:
        """强制注入 `AGY_CLI_DISABLE_AUTO_UPDATE=true`；隔离 API Key 模式按需注入专用 Key。"""
        env_overrides: dict[str, str] = {AGY_DISABLE_AUTO_UPDATE_ENV: "true"}
        if self._isolated_gemini_dir is not None and self._isolated_api_key:
            env_overrides["GEMINI_API_KEY"] = self._isolated_api_key
        return env_overrides

    async def probe(self) -> HarnessProbeResult:
        """探测本机 `agy` 版本、只读认证模式、熔断器健康度、模型与斜杠命令（零触碰 Keychain）。"""
        resolved = resolve_agy_binary(self._binary)
        installed, cli_version = (
            await probe_cli_version(
                resolved,
                args=("--version",),
                env={**os.environ, AGY_DISABLE_AUTO_UPDATE_ENV: "true"},
            )
            if resolved is not None
            else (False, None)
        )
        upgrade_available = False
        upgrade_hint: str | None = None
        if installed and version_is_below(cli_version, MIN_AGY_VERSION):
            upgrade_available = True
            upgrade_hint = f"Antigravity CLI {cli_version} 低于最低要求版本 {MIN_AGY_VERSION}，请升级官方 agy。"
        elif installed and self._latest_version and version_is_below(cli_version, self._latest_version):
            upgrade_available = True
            upgrade_hint = f"发现 Antigravity CLI 新版本 {self._latest_version}（当前 {cli_version}）。"

        breaker_snap = self._circuit_breaker.snapshot()
        healthy = installed and breaker_snap.state == "closed"
        settings_path = self._resolve_settings_probe_path()
        auth_mode = await asyncio.to_thread(read_only_agy_auth_mode, settings_path, installed=installed)

        models = tuple(
            model.model_copy(
                update={
                    "available": healthy and model.available,
                    "cli_version": cli_version,
                    "upgrade_hint": upgrade_hint,
                }
            )
            for model in self._models
        )
        return HarnessProbeResult(
            harness_id="agy",
            installed=installed,
            healthy=healthy,
            auth_mode=auth_mode,
            cli_version=cli_version,
            latest_version=self._latest_version,
            upgrade_available=upgrade_available,
            upgrade_hint=upgrade_hint,
            capabilities=self.capabilities(),
            models=models,
            provider_commands=DEFAULT_AGY_COMMANDS,
            skill_roots=self._skill_roots,
            circuit_breaker=breaker_snap,
        )

    def _resolve_settings_probe_path(self) -> Path:
        if self._settings_probe_path is not None:
            return self._settings_probe_path
        if self._isolated_gemini_dir is not None:
            return self._isolated_gemini_dir / "settings.json"
        return Path.home() / ".gemini" / "settings.json"

    async def before_start(self, request: HarnessRunRequest) -> None:
        """启动前强校验权限基线与 ToS 熔断器状态；熔断时立即拒绝且绝不重试启动子进程。"""
        await super().before_start(request)
        if self._circuit_breaker.is_open:
            snap = self._circuit_breaker.record_blocked_attempt()
            raise TosViolationError(
                "Antigravity harness circuit breaker is OPEN due to 403 TOS_VIOLATION; retries are halted.",
                details={
                    "harness": "agy",
                    "harness_error_code": "HARNESS_TOS_SUSPENDED",
                    "circuit_breaker_state": snap.state,
                    "blocked_attempts": snap.blocked_attempts,
                    "appeal_url": snap.appeal_url or AGY_TOS_APPEAL_URL,
                },
            )
        if self._isolated_gemini_dir is not None:
            await asyncio.to_thread(prepare_isolated_gemini_dir, self._isolated_gemini_dir)

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `agy --print --input-format stream-json --output-format stream-json` 参数数组。"""
        argv: list[str] = [
            executable,
            "--print",
            "--input-format",
            "stream-json",
            "--output-format",
            "stream-json",
        ]
        argv.extend(agy_permission_flags(request.permission_mode))
        if self._isolated_gemini_dir is not None:
            argv.extend(["--gemini-dir", str(self._isolated_gemini_dir)])
        if request.model:
            argv.extend(["--model", request.model])
        if request.effort:
            argv.extend(["--effort", request.effort])
        if request.harness_ref:
            argv.extend(["--conversation", request.harness_ref])
        for root in request.boundary.roots:
            if root != request.boundary.cwd:
                argv.extend(["--add-dir", str(root)])
        assert_not_toolless_proxy_argv(argv)
        return argv

    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        """将提示词编码为官方 `agy` `stream-json` `stdin` 输入帧（严禁 `-p=`）。"""
        payload = {"event": "user", "message": {"content": prompt_text}}
        return (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")

    def format_steer_message(self, item: RunInput, request: HarnessRunRequest) -> bytes | None:
        """将运行中 Steer 指令编码为 `agy` `stream-json` 用户帧。"""
        text = render_run_inputs((item,))
        if not text:
            return None
        return self.format_stdin_message(request, text)

    async def _emit_tos_alert(self, error: TosViolationError, request: HarnessRunRequest) -> None:
        sink = request.alert_sink or self._default_alert_sink
        if sink is None:
            return
        alert = AlertEvent(
            kind="tos_violation",
            priority="critical",
            harness="agy",
            title="Antigravity 服务条款触发熔断（403 TOS_VIOLATION）",
            message=error.message,
            session_id=request.session_id,
            run_id=request.run_id,
            bot_id=request.bot_id,
            remediation_steps=TOS_REMEDIATION_STEPS,
            appeal_url=AGY_TOS_APPEAL_URL,
            details={
                "harness_error_code": "HARNESS_TOS_SUSPENDED",
                "circuit_breaker_state": self._circuit_breaker.snapshot().state,
                "permissions_revoke_url": AGY_PERMISSIONS_REVOKE_URL,
            },
        )
        await sink.emit_alert(alert)

    async def on_run_error(
        self,
        error: BaseException,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> BaseException:
        """若运行触发 `TosViolationError`，立即熔断 `AgyCircuitBreaker` 并推送高优 Inbox 告警。"""
        if isinstance(error, TosViolationError):
            self._circuit_breaker.trip(reason=error.message, error_code="HARNESS_TOS_SUSPENDED")
            await self._emit_tos_alert(error, request)
        return error

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将 `agy --output-format stream-json` 事件行翻译为统一 `HarnessEvent` 并检测 ToS 违约信号。"""
        return translate_agy_ndjson_event(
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
        """精准归类 `403 TOS_VIOLATION` / `401` / `429` 或通用进程失败。"""
        classified = classify_agy_error(self.redact_text(stderr_text), fallback_model=request.fallback_model)
        if classified is not None:
            return classified
        return super().classify_process_error(returncode, stderr_text, request, state)

    async def fork(self, request: HarnessForkRequest) -> HarnessForkResult:
        """AGY 暂无原生 `--fork-session`，诚实降级为结构化 Handoff Pack。"""
        return HarnessForkResult(
            new_session_id=request.new_session_id,
            fork_mode="handoff",
            new_harness_ref=None,
            cli_resume_command=None,
            handoff_required=True,
        )

    async def compact(self, request: HarnessCompactRequest) -> HarnessCompactResult:
        """支持 `agy conversations compact <ref>` 语义压缩。"""
        if not request.harness_ref:
            return HarnessCompactResult(compacted=False)
        return HarnessCompactResult(
            compacted=True,
            summary=request.instructions or f"Scheduled agy conversations compact {request.harness_ref}",
        )


__all__ = [
    "AGY_CLIENT_NAME",
    "AGY_DISABLE_AUTO_UPDATE_ENV",
    "AGY_PERMISSIONS_REVOKE_URL",
    "AGY_TOS_APPEAL_URL",
    "DEFAULT_AGY_COMMANDS",
    "DEFAULT_AGY_MODELS",
    "MIN_AGY_VERSION",
    "AgyCircuitBreaker",
    "AgyHarness",
    "agy_permission_flags",
    "assert_not_toolless_proxy_argv",
    "build_agy_client_info",
    "detect_tos_violation",
    "resolve_agy_binary",
]
