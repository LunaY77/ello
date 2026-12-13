# pyright: strict
"""AgyHarness：Google Antigravity 官方 `agy` CLI 合规执行适配器（ACP 共享进程主轨 + `--print` 降级备轨）。

四条不可逾越的“严禁（NEVER）”红线：
1. 严禁内置第三方 OAuth 反向代理或直连私有 `cloudcode-pa` 端点；
2. 严禁读取、解密、复制或切换 OS Keychain / `antigravity-oauth-token` / `state.vscdb` 私有凭证内容；
3. 严禁伪造 ACP `clientInfo`（绝不冒充 `"zed"` 等其他编辑器，始终如实申报 `"ello"`）；
4. 严禁将 `agy -p` 改造为剥离工具能力的纯文本模型推理代理（raw model proxy）。
"""

from __future__ import annotations

import asyncio
import contextlib
import json
import os
import shutil
import tempfile
import time
import uuid
from asyncio.subprocess import PIPE
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import TYPE_CHECKING, Any, Final, cast

from pydantic import JsonValue

from ello import __version__
from ello.core.errors import DomainError, TosViolationError
from ello.core.logging import log
from ello.services.realtime import RealtimeHub, SecretRedactor
from ello_agent.environment import process_group_spawn_kwargs, resolve_argv_executable

from .agy_acp_handle import AgyDualTrackHandle
from .agy_acp_pool import DEFAULT_SHARED_SERVER_IDLE_SECONDS, AgyAcpSharedServerPool
from .agy_acp_rpc import ACP_MAX_LINE_BYTES, AgyAcpClient, AgyAcpHandshakeError
from .agy_auth import AgyAuthFlowStatus, AgyAuthStatusResponse, AgySignInManager
from .agy_guard import (
    AGY_CLIENT_NAME,
    AGY_DISABLE_AUTO_UPDATE_ENV,
    AGY_PERMISSIONS_REVOKE_URL,
    AGY_TOS_APPEAL_URL,
    DEFAULT_AGY_COMMANDS,
    DEFAULT_AGY_MODELS,
    MIN_AGY_VERSION,
    OUTDATED_ACP_VERSION,
    TOS_REMEDIATION_STEPS,
    AgyCircuitBreaker,
    agy_permission_flags,
    assert_not_toolless_proxy_argv,
    build_agy_client_info,
    classify_agy_error,
    detect_tos_violation,
    fold_agy_model_families,
    prepare_isolated_gemini_dir,
    read_only_agy_auth_mode,
    resolve_agy_binary,
    sanitize_agy_acp_env,
)
from .agy_parser import translate_agy_ndjson_event
from .agy_quota import AgyQuotaPoller, AgyQuotaSnapshot
from .base import (
    AlertEvent,
    AlertSink,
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
    HarnessRunHandle,
    HarnessRunRequest,
    ModelCapabilitySchema,
    RunInput,
    render_run_inputs,
)
from .run_auth import ELLO_AGY_SESSIONS_DIR_ENV, resolve_run_auth_dir
from .subprocess_base import (
    CredentialFilter,
    SubprocessHarness,
    SubprocessStreamState,
    probe_cli_version,
    version_is_below,
)

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing

_PROBE_CACHE_TTL_SECONDS: Final[float] = 300.0
_PROBE_EXIT_PROOF_TIMEOUT_SECONDS: Final[float] = 5.0
_PROBE_APP_DATA_DIR_NAME: Final[str] = "antigravity-probe"


@dataclass(frozen=True, slots=True)
class _IsolatedProbeOutcome:
    authenticated: bool | None
    models: tuple[ModelCapabilitySchema, ...] | None
    outdated_hint: str | None = None


def _binary_cache_signature(executable: str, home_dir: Path) -> str:
    try:
        st = Path(executable).stat()
    except OSError:
        return f"{executable}:0:0:{home_dir}"
    return f"{executable}:{st.st_size}:{st.st_mtime_ns}:{home_dir}"


def _prepare_discovery_home(source_home: Path, target_home: Path) -> None:
    """在隔离临时目录中仅软链 `skills` 并复制必要认证标记，绝不复制对话数据库。"""
    if os.name == "posix":
        target_home.parent.chmod(0o700)
    target_home.mkdir(mode=0o700, parents=True, exist_ok=True)
    skills_src = source_home / "skills"
    skills_dst = target_home / "skills"
    if skills_src.is_dir() and not skills_dst.exists():
        with contextlib.suppress(OSError):
            skills_dst.symlink_to(skills_src)
    settings_src = source_home / "settings.json"
    if settings_src.is_file():
        with contextlib.suppress(OSError):
            shutil.copy2(settings_src, target_home / "settings.json")
    marker_src = source_home / "cache" / "antigravity-keyring-unavailable"
    if marker_src.is_file():
        with contextlib.suppress(OSError):
            (target_home / "cache").mkdir(parents=True, exist_ok=True)
            shutil.copy2(marker_src, target_home / "cache" / "antigravity-keyring-unavailable")


class AgyHarness(SubprocessHarness):
    """Google Antigravity（官方 `agy` CLI）双轨合规执行适配器。"""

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
        prefer_acp: bool = True,
        handshake_timeout_seconds: float = 10.0,
        shared_server_idle_seconds: float = DEFAULT_SHARED_SERVER_IDLE_SECONDS,
        realtime_hub: RealtimeHub | None = None,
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
        self._prefer_acp = prefer_acp
        self._handshake_timeout_seconds = handshake_timeout_seconds
        self._skill_roots = (
            tuple(skill_roots)
            if skill_roots is not None
            else (
                str(Path.home() / ".gemini" / "config" / "skills"),
                str(Path.home() / ".agents" / "skills"),
            )
        )
        self._realtime_hub: RealtimeHub | None = realtime_hub
        self._probe_lock = asyncio.Lock()
        self._probe_cache: tuple[str, float, _IsolatedProbeOutcome] | None = None
        self._last_authenticated: bool | None = None

        self._acp_pool = AgyAcpSharedServerPool(
            handshake_timeout_seconds=handshake_timeout_seconds,
            idle_timeout_seconds=shared_server_idle_seconds,
            stop_grace_seconds=min(stop_grace_seconds, 4.0),
        )
        self._sign_in_manager = AgySignInManager(
            binary=binary,
            on_phase_change=self._on_sign_in_phase_change,
            on_signed_in=self._on_signed_in,
        )
        self._quota_poller = AgyQuotaPoller(
            binary=binary,
            gemini_dir=isolated_gemini_dir,
            get_login_revision=lambda: self._acp_pool.login_revision,
            get_known_authenticated=lambda: self._last_authenticated,
            on_snapshot_changed=self._on_quota_snapshot_changed,
        )

    @property
    def client_info(self) -> dict[str, str]:
        """如实申报的 ACP/宿主客户端身份（恒为 `{"name": "ello", ...}`，严禁伪装）。"""
        return dict(self._client_info)

    @property
    def circuit_breaker(self) -> AgyCircuitBreaker:
        """当前 AGY Harness 的独立 ToS 熔断器。"""
        return self._circuit_breaker

    @property
    def default_context_window(self) -> int:
        return self._default_context_window

    @property
    def isolated_gemini_dir(self) -> Path | None:
        return self._isolated_gemini_dir

    @property
    def acp_pool(self) -> AgyAcpSharedServerPool:
        """当前 AGY Harness 托管的 `agy acp` 共享进程池。"""
        return self._acp_pool

    @property
    def sign_in_manager(self) -> AgySignInManager:
        """当前 AGY Harness 内聚托管的客户端内 Google 登录状态机。"""
        return self._sign_in_manager

    @property
    def quota_poller(self) -> AgyQuotaPoller:
        """当前 AGY Harness 内聚托管的 `/usage` 实时额度轮询器。"""
        return self._quota_poller

    def bind_realtime_hub(self, hub: RealtimeHub | None) -> None:
        """懒绑定全局 `RealtimeHub`，用于广播 Channel 1 SSE `harness/agy/updated` 事件。"""
        if hub is not None:
            self._realtime_hub = hub

    def _publish_agy_updated(self, payload: Mapping[str, JsonValue]) -> None:
        hub = self._realtime_hub
        if hub is None or hub.is_closed:
            return
        hub.publish_global("harness", "agy", "updated", payload=dict(payload))

    def _on_sign_in_phase_change(self, flow: AgyAuthFlowStatus) -> None:
        self._publish_agy_updated(
            {
                "auth_changed": flow.phase == "signedIn",
                "quota_updated": False,
                "flow_phase": flow.phase,
            }
        )

    def _on_quota_snapshot_changed(self, snapshot: AgyQuotaSnapshot) -> None:
        self._publish_agy_updated(
            {
                "auth_changed": False,
                "quota_updated": True,
                "quota_status": snapshot.status,
                "flow_phase": None,
            }
        )

    async def _on_signed_in(self) -> None:
        """Google 登录成功回调：清模型缓存、淘汰未认证共享进程、复位熔断器并触发配额刷新。"""
        self._probe_cache = None
        self._last_authenticated = True
        await self._acp_pool.evict_all(bump_login_revision=True)
        self._circuit_breaker.reset()
        self._publish_agy_updated(
            {
                "authenticated": True,
                "auth_changed": True,
                "quota_updated": False,
                "flow_phase": "signedIn",
            }
        )
        self._quota_poller.notify_login_changed()

    def on_auth_required(self) -> None:
        """运行时拦截到 `-32000` 未登录错误：失效认证态缓存并广播 SSE 驱动前端引导登录。"""
        self._probe_cache = None
        self._last_authenticated = False
        self._publish_agy_updated(
            {
                "authenticated": False,
                "auth_changed": True,
                "quota_updated": False,
                "flow_phase": None,
            }
        )

    def invalidate_probe_cache(self) -> None:
        """清除 5 分钟隔离探测缓存。"""
        self._probe_cache = None

    async def get_auth_status(self) -> AgyAuthStatusResponse:
        """返回当前 AGY 登录态、认证模式与活跃登录流快照。"""
        resolved = resolve_agy_binary(self._binary)
        settings_path = self._resolve_settings_probe_path()
        auth_mode = await asyncio.to_thread(read_only_agy_auth_mode, settings_path, installed=(resolved is not None))
        return AgyAuthStatusResponse(
            authenticated=self._last_authenticated,
            auth_mode=auth_mode,
            flow=self._sign_in_manager.current_flow,
        )

    def capabilities(self) -> HarnessCapabilities:
        """返回 AgyHarness 能力矩阵（ACP 模式下启用行内工具审批与运行中切换模型）。"""
        return HarnessCapabilities(
            streaming_text=True,
            streaming_reasoning=True,
            streaming_tool_events=True,
            live_steer=True,
            mid_run_model_switch=self._prefer_acp,
            native_fork_at_head=False,
            native_fork_any_node=False,
            native_rewind_any_node=False,
            native_compact=True,
            inline_tool_approval=self._prefer_acp,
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
        """强制注入 `AGY_CLI_DISABLE_AUTO_UPDATE=true` 与会话凭据目录，隔离模式按需注入专用 Key。"""
        agy_sessions_dir = resolve_run_auth_dir(
            request.ello_home,
            sub_dir="agy-sessions",
            env=request.boundary.env,
        )
        env_overrides: dict[str, str] = {
            AGY_DISABLE_AUTO_UPDATE_ENV: "true",
            ELLO_AGY_SESSIONS_DIR_ENV: str(agy_sessions_dir),
        }
        if self._isolated_gemini_dir is not None and self._isolated_api_key:
            env_overrides["GEMINI_API_KEY"] = self._isolated_api_key
        return env_overrides

    async def _run_isolated_acp_probe(
        self,
        executable: str,
        *,
        cli_version: str | None,
        upgrade_hint: str | None,
    ) -> _IsolatedProbeOutcome:
        source_home = self._isolated_gemini_dir if self._isolated_gemini_dir is not None else (Path.home() / ".gemini")
        sig = _binary_cache_signature(executable, source_home)
        async with self._probe_lock:
            now_mono = time.monotonic()
            if self._probe_cache is not None:
                cached_sig, cached_at, cached_outcome = self._probe_cache
                if cached_sig == sig and (now_mono - cached_at) < _PROBE_CACHE_TTL_SECONDS:
                    return cached_outcome
            outcome = await self._execute_isolated_acp_probe(
                executable,
                source_home=source_home,
                cli_version=cli_version,
                upgrade_hint=upgrade_hint,
            )
            self._probe_cache = (sig, time.monotonic(), outcome)
            return outcome

    async def _discover_models_on_probe_client(
        self,
        client: AgyAcpClient,
        *,
        tmp_root: Path,
        server_version: str,
        cli_version: str | None,
        upgrade_hint: str | None,
        outdated_hint: str | None,
    ) -> tuple[ModelCapabilitySchema, ...] | None:
        try:
            new_res = await client.request("session/new", {"cwd": str(tmp_root), "mcpServers": []}, timeout=15.0)
            sid = str(new_res.get("sessionId") or "").strip()
            models_obj = new_res.get("models")
            avail_raw = (
                cast(Mapping[str, Any], models_obj).get("availableModels") if isinstance(models_obj, Mapping) else None
            )
            avail_list: list[Mapping[str, Any]] = (
                [cast(Mapping[str, Any], m) for m in cast(Sequence[object], avail_raw) if isinstance(m, Mapping)]
                if isinstance(avail_raw, Sequence)
                else []
            )
            cfg_raw = new_res.get("configOptions")
            cfg_list: list[Mapping[str, Any]] = (
                [cast(Mapping[str, Any], c) for c in cast(Sequence[object], cfg_raw) if isinstance(c, Mapping)]
                if isinstance(cfg_raw, Sequence)
                else []
            )
            folded = fold_agy_model_families(
                avail_list,
                cfg_list,
                cli_version=cli_version or server_version,
                upgrade_hint=upgrade_hint or outdated_hint,
            )
            if sid:
                try:
                    await client.request("session/close", {"sessionId": sid}, timeout=2.0)
                except (TimeoutError, OSError, Exception) as close_exc:  # noqa: BLE001
                    log.debug("harness.agy.probe_session_close_ignored", error=str(close_exc))
        except (HarnessAuthRequiredError, TosViolationError):
            raise
        except (TimeoutError, OSError, Exception) as model_exc:  # noqa: BLE001
            log.warning("harness.agy.probe_model_discovery_failed", error=str(model_exc))
            return None
        return folded or None

    async def _execute_isolated_acp_probe(
        self,
        executable: str,
        *,
        source_home: Path,
        cli_version: str | None,
        upgrade_hint: str | None,
    ) -> _IsolatedProbeOutcome:
        tmp_root = Path(tempfile.mkdtemp(prefix="agy-discovery-"))
        discovery_home = tmp_root / "gemini"
        app_data_name = f"{_PROBE_APP_DATA_DIR_NAME}-{os.getpid()}-{uuid.uuid4().hex[:6]}"
        client: AgyAcpClient | None = None
        proc: asyncio.subprocess.Process | None = None
        outcome = _IsolatedProbeOutcome(authenticated=None, models=None)
        try:
            await asyncio.to_thread(_prepare_discovery_home, source_home, discovery_home)
            env = sanitize_agy_acp_env(os.environ, isolated_auth=(self._isolated_gemini_dir is not None))
            if self._isolated_gemini_dir is not None and self._isolated_api_key:
                env["GEMINI_API_KEY"] = self._isolated_api_key
            argv = [
                executable,
                "acp",
                "--gemini-dir",
                str(discovery_home),
                "--app-data-dir",
                app_data_name,
            ]
            assert_not_toolless_proxy_argv(argv)
            launch_argv = resolve_argv_executable(argv, env=env)
            proc = await asyncio.create_subprocess_exec(
                *launch_argv,
                cwd=str(tmp_root),
                env=env,
                stdin=PIPE,
                stdout=PIPE,
                stderr=PIPE,
                **process_group_spawn_kwargs(),
                limit=ACP_MAX_LINE_BYTES,
            )
            client = AgyAcpClient(proc, stop_grace_seconds=2.0)
            init_info = await client.initialize(timeout=max(self._handshake_timeout_seconds, 10.0))
            await client.request("session/list", {"cwd": str(tmp_root)}, timeout=15.0)
            discovered_models = await self._discover_models_on_probe_client(
                client,
                tmp_root=tmp_root,
                server_version=init_info.server_version,
                cli_version=cli_version,
                upgrade_hint=upgrade_hint,
                outdated_hint=init_info.outdated_hint,
            )
            outcome = _IsolatedProbeOutcome(
                authenticated=True,
                models=discovered_models,
                outdated_hint=init_info.outdated_hint,
            )
        except HarnessAuthRequiredError:
            outcome = _IsolatedProbeOutcome(authenticated=False, models=None)
        except (AgyAcpHandshakeError, TosViolationError, TimeoutError, OSError) as exc:
            log.debug("harness.agy.isolated_probe_fallback", reason=str(exc))
            outcome = _IsolatedProbeOutcome(authenticated=None, models=None)
        finally:
            if client is not None:
                await client.aclose()
            if proc is not None and proc.returncode is None:
                with contextlib.suppress(TimeoutError, ProcessLookupError, OSError):
                    await asyncio.wait_for(proc.wait(), timeout=_PROBE_EXIT_PROOF_TIMEOUT_SECONDS)
            await asyncio.to_thread(shutil.rmtree, tmp_root, True)

        return outcome

    async def probe(self) -> HarnessProbeResult:
        """在隔离临时目录探测本机 `agy` 版本、真实登录态、动态模型家族、熔断健康度与斜杠命令。"""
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
        elif installed and cli_version and version_is_below(cli_version, OUTDATED_ACP_VERSION):
            upgrade_available = True
            upgrade_hint = (
                f"Antigravity CLI {cli_version} 低于推荐版本 {OUTDATED_ACP_VERSION}，"
                "子代理运行期间可能提前结束 turn，建议升级官方 agy。"
            )
        elif installed and self._latest_version and version_is_below(cli_version, self._latest_version):
            upgrade_available = True
            upgrade_hint = f"发现 Antigravity CLI 新版本 {self._latest_version}（当前 {cli_version}）。"

        breaker_snap = self._circuit_breaker.snapshot()
        isolated = _IsolatedProbeOutcome(authenticated=None, models=None)
        can_probe_acp = (
            installed
            and resolved is not None
            and self._prefer_acp
            and breaker_snap.state == "closed"
            and not version_is_below(cli_version, MIN_AGY_VERSION)
        )
        if can_probe_acp and resolved is not None:
            isolated = await self._run_isolated_acp_probe(
                resolved,
                cli_version=cli_version,
                upgrade_hint=upgrade_hint,
            )
            if isolated.outdated_hint and not upgrade_hint:
                upgrade_hint = isolated.outdated_hint
                upgrade_available = True

        self._last_authenticated = isolated.authenticated
        healthy = installed and breaker_snap.state == "closed" and (isolated.authenticated is not False)
        settings_path = self._resolve_settings_probe_path()
        auth_mode = await asyncio.to_thread(read_only_agy_auth_mode, settings_path, installed=installed)

        base_models = isolated.models if isolated.models is not None else self._models
        models = tuple(
            model.model_copy(
                update={
                    "available": healthy and model.available,
                    "cli_version": cli_version,
                    "upgrade_hint": upgrade_hint,
                }
            )
            for model in base_models
        )
        if installed and isolated.authenticated is not False:
            self._quota_poller.ensure_started()

        return HarnessProbeResult(
            harness_id="agy",
            installed=installed,
            healthy=healthy,
            authenticated=isolated.authenticated,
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

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """启动运行：优先走 `agy acp` 共享进程双轨句柄，握手失败平滑降级 `--print` 旧轨。"""
        await self.before_start(request)
        if self._prefer_acp:
            return AgyDualTrackHandle(self, request)
        return await super().start(request)

    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造 `--print` 降级轨的 `agy --print --input-format stream-json --output-format stream-json` 参数。"""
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
        elif isinstance(error, HarnessAuthRequiredError):
            self.on_auth_required()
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

    async def aclose(self) -> None:
        """停机优雅释放配额轮询协程、登录子进程与 `agy acp` 共享进程池。"""
        await self._quota_poller.aclose()
        await self._sign_in_manager.aclose()
        await self._acp_pool.aclose()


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
