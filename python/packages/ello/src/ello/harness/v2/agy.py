# pyright: strict
"""AgyHarness（v2 / `11` 合规与防封号硬护栏零妥协实现）。

四条不可逾越的“严禁（NEVER）”红线：
1. 严禁内置第三方 OAuth 反向代理或直连私有 `cloudcode-pa` 端点；
2. 严禁读取、解密、复制或切换 OS Keychain / `antigravity-oauth-token` / `state.vscdb`；
3. 严禁伪造 ACP `clientInfo`（绝不冒充 `"zed"` 等其他编辑器，始终如实申报 `"ello"`）；
4. 严禁将 `agy -p` 改造为剥离工具能力的纯文本模型推理代理（raw model proxy）。

强制工程护栏：
- 提示词强制走 `stdin` NDJSON 管道（严禁 `-p=` 命令行参数）；
- 强制注入 `AGY_CLI_DISABLE_AUTO_UPDATE=true`；
- 默认权限参数 `--mode accept-edits --sandbox`（严格执行四级权限映射与 `allow_full_access` 门禁）；
- 探测到 `403 TOS_VIOLATION` / 账号封禁特征时，立即触发 `AgyCircuitBreaker` 熔断、阻断后续重试、
  抛出结构化 `TosViolationError`，并通过注入的 `AlertSink` 推送高优先级 Inbox 告警。
"""

from __future__ import annotations

import asyncio
import json
import os
import re
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import TYPE_CHECKING, Any, Final, Literal, cast

from loguru import logger
from pydantic import JsonValue

from ello import __version__
from ello.core.errors import DomainError, TosViolationError
from ello.realtime import SecretRedactor, SessionEventType

from ._tracing_bridge import StreamLlmUsage
from .base import (
    AlertEvent,
    AlertSink,
    AuthMode,
    CircuitBreakerSnapshot,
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
    render_run_inputs,
    utc_now_iso,
)
from .subprocess_base import (
    CredentialFilter,
    SubprocessHarness,
    SubprocessStreamState,
    probe_cli_version,
    resolve_executable,
    version_is_below,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

MIN_AGY_VERSION: Final[str] = "1.5.5"
AGY_CLIENT_NAME: Final[str] = "ello"
AGY_DISABLE_AUTO_UPDATE_ENV: Final[str] = "AGY_CLI_DISABLE_AUTO_UPDATE"
AGY_TOS_APPEAL_URL: Final[str] = "https://forms.gle/hGzM9MEUv2azZsrb9"
AGY_PERMISSIONS_REVOKE_URL: Final[str] = "https://myaccount.google.com/permissions"

_FORBIDDEN_SPOOFED_CLIENTS: frozenset[str] = frozenset(
    {"zed", "jetbrains", "intellij", "android-studio", "xcode", "vscode", "cursor"}
)

_FORBIDDEN_TOOLLESS_PROXY_FLAGS: frozenset[str] = frozenset(
    {"--no-tools", "--disable-tools", "--tools=none", "--tools=", "--raw-model-proxy"}
)

_TOS_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"\bTOS_VIOLATION\b", re.IGNORECASE),
    re.compile(r"violation\s+of\s+terms\s+of\s+service", re.IGNORECASE),
    re.compile(r"service\s+has\s+been\s+disabled\s+in\s+this\s+account", re.IGNORECASE),
    re.compile(r"antigravity\s+access\s+(?:has\s+been\s+)?suspended", re.IGNORECASE),
    re.compile(r"\b403\b.*(?:terms\s+of\s+service|tos_violation|service\s+disabled)", re.IGNORECASE),
    re.compile(r"PERMISSION_DENIED.*(?:terms\s+of\s+service|tos_violation|service\s+disabled)", re.IGNORECASE),
)

_TOS_REMEDIATION_STEPS: tuple[str, ...] = (
    "停止并卸载任何第三方 Antigravity OAuth 代理或凭据抽取插件。",
    f"前往 {AGY_PERMISSIONS_REVOKE_URL} 撤销异常第三方授权。",
    f"通过 Google 官方一次性申诉表单提交解封申请：{AGY_TOS_APPEAL_URL}（通常 48–72 小时处理）。",
    "将高频定时 Workflow 或多用户 IM Bot 切换至 native Harness 官方 API Key 或隔离目录 GEMINI_API_KEY 模式。",
)

DEFAULT_AGY_COMMANDS: tuple[SlashCommandSpec, ...] = (
    SlashCommandSpec(name="/compact", description="压缩 Antigravity 会话上下文", source="provider"),
    SlashCommandSpec(name="/plan", description="进入只读规划与方案审阅模式", source="provider"),
    SlashCommandSpec(name="/skills", description="查看 Antigravity 已加载技能", source="provider"),
    SlashCommandSpec(name="/mcp", description="查看 Antigravity MCP 扩展连接", source="provider"),
    SlashCommandSpec(name="/status", description="查看当前 AGY 会话与沙箱状态", source="provider"),
)

DEFAULT_AGY_MODELS: tuple[ModelCapabilitySchema, ...] = (
    ModelCapabilitySchema(
        model_id="gemini-3-pro",
        display_name="Gemini 3 Pro (AGY)",
        routing_group="Gemini Pro",
        context_window=1_000_000,
        available=True,
        effort_levels=("low", "medium", "high", "xhigh"),
        fast=False,
        ultracode=True,
        supports_vision=True,
        provider_commands=DEFAULT_AGY_COMMANDS,
    ),
    ModelCapabilitySchema(
        model_id="gemini-3-flash",
        display_name="Gemini 3 Flash (AGY)",
        routing_group="Gemini Flash",
        context_window=1_000_000,
        available=True,
        effort_levels=("low", "medium", "high"),
        fast=True,
        ultracode=False,
        supports_vision=True,
        provider_commands=DEFAULT_AGY_COMMANDS,
    ),
)


def build_agy_client_info(name: str = AGY_CLIENT_NAME, version: str = __version__) -> dict[str, str]:
    """构造如实声明自身身份的 ACP `clientInfo`；严禁伪造 `"zed"` 等其他客户端名称。"""
    normalized = name.strip().lower()
    if normalized != AGY_CLIENT_NAME or normalized in _FORBIDDEN_SPOOFED_CLIENTS:
        raise ValueError(
            f"AGY compliance redline violation: clientInfo.name must honestly be {AGY_CLIENT_NAME!r}, got {name!r}"
        )
    return {"name": AGY_CLIENT_NAME, "version": version}


def assert_not_toolless_proxy_argv(argv: Sequence[str]) -> None:
    """校验启动参数绝不剥离 `agy` 官方工具运行时（严禁改造成 raw model proxy）。"""
    for idx, arg in enumerate(argv):
        lowered = arg.strip().lower()
        if lowered in _FORBIDDEN_TOOLLESS_PROXY_FLAGS:
            raise ValueError(f"AGY compliance redline violation: toolless proxy flag {arg!r} is forbidden.")
        if lowered == "--tools" and idx + 1 < len(argv) and argv[idx + 1].strip().lower() in {"", "none", "[]"}:
            raise ValueError("AGY compliance redline violation: disabling tools (--tools none) is forbidden.")


def detect_tos_violation(text: str, *, status_code: int | None = None) -> bool:
    """检测输出或错误文本是否命中 `403 TOS_VIOLATION` / Antigravity 服务条款暂停特征。"""
    if not text and status_code != 403:
        return False
    for pattern in _TOS_PATTERNS:
        if pattern.search(text):
            return True
    if status_code == 403:
        lowered = text.lower()
        if any(token in lowered for token in ("tos", "terms of service", "suspended", "disabled in this account")):
            return True
    return False


def agy_permission_flags(mode: PermissionMode) -> list[str]:
    """将统一四级权限档位映射为 `agy` 官方参数；默认使用 `--mode accept-edits --sandbox`。"""
    if mode == "ask":
        return ["--mode", "plan", "--sandbox"]
    if mode == "accept_edits":
        return ["--mode", "accept-edits", "--sandbox"]
    if mode == "smart_auto":
        return ["--mode", "auto", "--sandbox"]
    return ["--dangerously-skip-permissions"]


def resolve_agy_binary(binary: str = "agy", *, env: Mapping[str, str] | None = None) -> str | None:
    """解析本机官方 `agy` 可执行文件路径（PATH -> `~/.local/bin/agy` 只读回退）。"""
    found = resolve_executable(binary, env=env)
    if found is not None:
        return found
    if binary == "agy":
        local_candidate = Path.home() / ".local" / "bin" / "agy"
        if local_candidate.is_file() and os.access(local_candidate, os.X_OK):
            return str(local_candidate)
    return None


def _read_only_agy_auth_mode(settings_path: Path | None, *, installed: bool) -> AuthMode:
    """只读检查 `settings.json` 与环境变量存在性判定认证模式，绝不读取 Keychain 或 Token 内容。"""
    if settings_path is not None and settings_path.is_file():
        try:
            raw: object = json.loads(settings_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError):
            raw = None
        if isinstance(raw, Mapping):
            cfg = cast(Mapping[str, Any], raw)
            provider = str(cfg.get("modelProvider") or "").lower()
            auth_raw = cfg.get("auth")
            auth_type = (
                str(cast(Mapping[str, Any], auth_raw).get("type") or "").lower()
                if isinstance(auth_raw, Mapping)
                else ""
            )
            if provider == "gemini" or auth_type == "gemini-api-key":
                return "api_key"
            if auth_type in {"agent-platform", "oauth-business"}:
                return "enterprise_adc"
            if auth_type == "oauth-personal":
                return "personal_subscription"
    if os.environ.get("AGY_ADC_AUTH", "").lower() == "true":
        return "enterprise_adc"
    if os.environ.get("GEMINI_API_KEY"):
        return "api_key"
    return "personal_subscription" if installed else "unknown"


def _int_value(mapping: Mapping[str, Any], key: str) -> int:
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) and val >= 0 else 0


def _estimate_agy_context(
    usage_map: Mapping[str, Any],
    *,
    prev_tokens: int,
    window: int,
) -> ContextSnapshot:
    inp = _int_value(usage_map, "input_tokens") or _int_value(usage_map, "prompt_tokens")
    cache_read = _int_value(usage_map, "cache_read_tokens") or _int_value(usage_map, "cache_read_input_tokens")
    cache_write = _int_value(usage_map, "cache_creation_input_tokens") or _int_value(usage_map, "cache_write_tokens")
    out = _int_value(usage_map, "output_tokens") or _int_value(usage_map, "completion_tokens")
    total = inp + cache_read + cache_write + out
    autocompact = min(48_000, window // 10) if window > 0 else 0
    free_space = max(0, window - total - autocompact) if window > 0 else 0
    return ContextSnapshot(
        tokens=total,
        prev_tokens=prev_tokens,
        window=window,
        breakdown=ContextBreakdown(
            precision="estimated",
            messages=total,
            autocompact_buffer=autocompact,
            free_space=free_space,
        ),
    )


class AgyCircuitBreaker:
    """按 Harness 维度的 Antigravity 服务条款熔断器。

    一旦命中 `403 TOS_VIOLATION` 或账号暂停特征即立刻熔断为 `open`，
    阻断一切自动重试与后续后台任务，防止死循环重放加剧风控处罚。
    """

    def __init__(self) -> None:
        self._state: Literal["closed", "open"] = "closed"
        self._tripped_at: str | None = None
        self._reason: str | None = None
        self._error_code: str | None = None
        self._appeal_url: str | None = None
        self._blocked_attempts: int = 0

    @property
    def is_open(self) -> bool:
        """熔断器当前是否处于开启（阻断）状态。"""
        return self._state == "open"

    def trip(
        self,
        *,
        reason: str,
        error_code: str = "HARNESS_TOS_SUSPENDED",
        appeal_url: str = AGY_TOS_APPEAL_URL,
    ) -> CircuitBreakerSnapshot:
        """立即熔断 AGY Harness 并记录原因与官方申诉地址。"""
        if self._state != "open":
            self._state = "open"
            self._tripped_at = utc_now_iso()
            self._reason = reason
            self._error_code = error_code
            self._appeal_url = appeal_url
            logger.error("AGY 熔断器已触发（{}）：{}", error_code, reason)
        return self.snapshot()

    def record_blocked_attempt(self) -> CircuitBreakerSnapshot:
        """记录一次被熔断器前置拦截的调用/重试。"""
        self._blocked_attempts += 1
        return self.snapshot()

    def reset(self) -> None:
        """在用户完成官方申诉与清理后显式复位熔断器。"""
        self._state = "closed"
        self._tripped_at = None
        self._reason = None
        self._error_code = None
        self._appeal_url = None
        self._blocked_attempts = 0

    def snapshot(self) -> CircuitBreakerSnapshot:
        """返回只读熔断器状态快照（供 `/v1/harnesses` 健康态展示）。"""
        return CircuitBreakerSnapshot(
            state=self._state,
            tripped_at=self._tripped_at,
            reason=self._reason,
            error_code=self._error_code,
            appeal_url=self._appeal_url,
            blocked_attempts=self._blocked_attempts,
        )


def _prepare_isolated_gemini_dir(directory: Path) -> None:
    directory.mkdir(parents=True, exist_ok=True)
    settings_file = directory / "settings.json"
    content = json.dumps({"modelProvider": "gemini", "auth": {"type": "gemini-api-key"}}, indent=2) + "\n"
    settings_file.write_text(content, encoding="utf-8")


class AgyHarness(SubprocessHarness):
    """Google Antigravity（官方 `agy` CLI）合规执行适配器。

    仅托管未修改的本机官方 `agy` 二进制，严格执行 `11` 号调研的全部四不红线与防封号护栏。
    """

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
        env_overrides: dict[str, str] = {
            AGY_DISABLE_AUTO_UPDATE_ENV: "true",
        }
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
        settings_path = self._settings_probe_path
        if settings_path is None:
            if self._isolated_gemini_dir is not None:
                settings_path = self._isolated_gemini_dir / "settings.json"
            else:
                settings_path = Path.home() / ".gemini" / "settings.json"
        auth_mode = await asyncio.to_thread(_read_only_agy_auth_mode, settings_path, installed=installed)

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
            await asyncio.to_thread(_prepare_isolated_gemini_dir, self._isolated_gemini_dir)

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `agy --print --input-format stream-json --output-format stream-json` 参数数组。

        严格禁止 `-p=` 命令行传参，默认强制 `--mode accept-edits --sandbox`，绝不剥离官方工具链。
        """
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
        payload = {
            "event": "user",
            "message": {
                "content": prompt_text,
            },
        }
        return (json.dumps(payload, ensure_ascii=False) + "\n").encode("utf-8")

    def format_steer_message(self, item: RunInput, request: HarnessRunRequest) -> bytes | None:
        """将运行中 Steer 指令编码为 `agy` `stream-json` 用户帧。"""
        text = render_run_inputs((item,))
        if not text:
            return None
        return self.format_stdin_message(request, text)

    def _accumulate_usage(
        self,
        usage_map: Mapping[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> HarnessEvent:
        inp = _int_value(usage_map, "input_tokens") or _int_value(usage_map, "prompt_tokens")
        out = _int_value(usage_map, "output_tokens") or _int_value(usage_map, "completion_tokens")
        cache_read = _int_value(usage_map, "cache_read_tokens") or _int_value(usage_map, "cache_read_input_tokens")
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
                model=request.model,
                input_tokens=inp,
                output_tokens=out,
                cached_tokens=cache_read,
                cache_write_tokens=cache_write,
                input_includes_cached=False,
            )
        )
        prev = state.context.tokens if state.context is not None else 0
        snapshot = _estimate_agy_context(usage_map, prev_tokens=prev, window=self._default_context_window)
        state.context = snapshot
        return HarnessEvent(
            event=SessionEventType.CONTEXT_UPDATED,
            session_id=request.session_id,
            harness="agy",
            run_id=request.run_id,
            payload=cast(dict[str, JsonValue], snapshot.model_dump(mode="json")),
        )

    def _classify_agy_error(
        self,
        text: str,
        *,
        status_code: int | None = None,
        fallback_model: str | None = None,
    ) -> DomainError | None:
        safe = self.redact_text(text)
        if detect_tos_violation(safe, status_code=status_code):
            return TosViolationError(
                f"Antigravity 403 TOS_VIOLATION detected: {safe[:240]}",
                details={
                    "harness": "agy",
                    "harness_error_code": "HARNESS_TOS_SUSPENDED",
                    "appeal_url": AGY_TOS_APPEAL_URL,
                    "remediation_steps": list(_TOS_REMEDIATION_STEPS),
                },
            )
        lowered = safe.lower()
        if status_code == 401 or any(
            token in lowered for token in ("unauthenticated", "-32000", "authentication required", "401 unauthorized")
        ):
            return HarnessAuthRequiredError(
                "Antigravity authentication required; run 'agy' or 'agy acp --login' in terminal.",
                harness="agy",
            )
        if status_code == 429 or any(
            token in lowered for token in ("resource_exhausted", "429", "quota exceeded", "rate limit")
        ):
            return HarnessQuotaExceededError(
                "Antigravity quota exceeded or rate limited.",
                harness="agy",
                fallback_model=fallback_model,
            )
        return None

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
            remediation_steps=_TOS_REMEDIATION_STEPS,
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

    def _translate_step_update(
        self,
        frame: Mapping[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        events: list[HarnessEvent] = []
        raw_step = frame.get("step")
        step: Mapping[str, Any] = cast(Mapping[str, Any], raw_step) if isinstance(raw_step, Mapping) else frame
        step_type = str(step.get("type") or frame.get("step_type") or "").lower()

        if step_type in {"text", "assistant_text", "text_delta"}:
            delta = str(step.get("delta") or step.get("text") or step.get("content") or "")
            if delta:
                state.text_chunks.append(delta)
                events.append(
                    HarnessEvent(
                        event=SessionEventType.TEXT_DELTA,
                        session_id=request.session_id,
                        harness="agy",
                        run_id=request.run_id,
                        payload={"delta": delta},
                    )
                )
        elif step_type in {"thinking", "reasoning", "thinking_delta"}:
            delta = str(step.get("delta") or step.get("text") or step.get("content") or "")
            if delta:
                events.append(
                    HarnessEvent(
                        event=SessionEventType.THINKING_DELTA,
                        session_id=request.session_id,
                        harness="agy",
                        run_id=request.run_id,
                        payload={"delta": delta},
                    )
                )
        elif step_type in {"tool_call", "tool_started"}:
            state.tool_calls += 1
            call_id = str(step.get("call_id") or step.get("id") or f"agy_call_{state.tool_calls}")
            tool_name = str(step.get("name") or step.get("tool") or "tool")
            state.record_tool_arguments(call_id, step.get("arguments") or step.get("input"))
            events.append(
                HarnessEvent(
                    event=SessionEventType.TOOL_STARTED,
                    session_id=request.session_id,
                    harness="agy",
                    run_id=request.run_id,
                    payload={"call_id": call_id, "name": tool_name, "display_title": tool_name},
                )
            )
        elif step_type in {"tool_result", "tool_finished"}:
            call_id = str(step.get("call_id") or step.get("id") or "")
            tool_name = str(step.get("name") or step.get("tool") or "tool")
            safe_out = self.redact_output(tool_name, cast(JsonValue, step.get("output") or step.get("content") or ""))
            outcome = "failed" if step.get("is_error") or step.get("status") == "failed" else "ok"
            events.append(
                HarnessEvent(
                    event=SessionEventType.TOOL_FINISHED,
                    session_id=request.session_id,
                    harness="agy",
                    run_id=request.run_id,
                    payload={"call_id": call_id, "name": tool_name, "outcome": outcome, "output": safe_out},
                )
            )

        raw_usage = step.get("usage") or frame.get("usage")
        if isinstance(raw_usage, Mapping):
            events.append(self._accumulate_usage(cast(Mapping[str, Any], raw_usage), request, state))
        return events

    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将 `agy --output-format stream-json` 事件行翻译为统一 `HarnessEvent` 并检测 ToS 违约信号。"""
        conv_id = frame.get("conversation_id") or frame.get("session_id")
        if isinstance(conv_id, str) and conv_id.strip():
            state.harness_ref = conv_id.strip()

        event_name = str(frame.get("event") or frame.get("type") or "").lower()
        if event_name == "step_update":
            return self._translate_step_update(frame, request, state)

        if event_name == "error":
            status_raw = frame.get("status") or frame.get("http_status")
            status_code = status_raw if isinstance(status_raw, int) else None
            msg = f"{frame.get('code', '')} {frame.get('message', '')} {frame.get('error', '')}".strip()
            classified = self._classify_agy_error(msg, status_code=status_code, fallback_model=request.fallback_model)
            state.terminal_error = classified or HarnessProcessError(
                self.redact_text(msg) or "AGY error",
                harness="agy",
            )
            return []

        if event_name == "result":
            state.turn_completed = True
            events: list[HarnessEvent] = []
            raw_usage = frame.get("usage")
            if isinstance(raw_usage, Mapping) and state.requests == 0:
                events.append(self._accumulate_usage(cast(Mapping[str, Any], raw_usage), request, state))
            if frame.get("is_error") or frame.get("status") == "error":
                status_raw = frame.get("http_status")
                status_code = status_raw if isinstance(status_raw, int) else None
                msg = f"{frame.get('error_code', '')} {frame.get('error', '')} {frame.get('message', '')}".strip()
                classified = self._classify_agy_error(
                    msg, status_code=status_code, fallback_model=request.fallback_model
                )
                state.terminal_error = classified or HarnessProcessError(
                    self.redact_text(msg) or "AGY run failed", harness="agy"
                )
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
        return []

    def classify_process_error(
        self,
        returncode: int,
        stderr_text: str,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> DomainError:
        """按 `11` §5.2 护栏 3 精准归类 `403 TOS_VIOLATION` / `401` / `429` 或通用进程失败。"""
        classified = self._classify_agy_error(stderr_text, fallback_model=request.fallback_model)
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
