# pyright: strict
"""Antigravity 客户端内 `agy acp --login` Google 登录流状态机与 URL 安全白名单校验。"""

from __future__ import annotations

import asyncio
import contextlib
import os
import re
import sys
import uuid
from asyncio.subprocess import PIPE
from collections.abc import Awaitable, Callable, Mapping
from datetime import UTC, datetime, timedelta
from typing import Final, Literal
from urllib.parse import parse_qs, urlparse

from pydantic import BaseModel, ConfigDict

from ello.core.logging import log
from ello_agent.environment import (
    WinJobObject,
    attach_process_to_job,
    process_group_spawn_kwargs,
    resolve_argv_executable,
    stop_process_group,
)

from .agy_guard import AGY_DISABLE_AUTO_UPDATE_ENV, resolve_agy_binary

type AgySignInIntent = Literal["sign_in", "change_account"]
type AgySignInPhase = Literal["starting", "waiting", "verifying", "signedIn", "failed", "cancelled", "expired"]

FLOW_DEADLINE_SECONDS: Final[float] = 300.0
_MAX_OAUTH_URL_LEN: Final[int] = 16_384
_EXPECTED_OAUTH_HOST: Final[str] = "accounts.google.com"
_ALLOWED_OAUTH_PATHS: frozenset[str] = frozenset({"/o/oauth2/auth", "/o/oauth2/v2/auth"})
_EXPECTED_REDIRECT_URI: Final[str] = "https://antigravity.google/oauth-callback"
_STATE_PATTERN: re.Pattern[str] = re.compile(r"^\S{1,512}$")
_URL_CANDIDATE_PATTERN: re.Pattern[str] = re.compile(r"https://accounts\.google\.com/[^\s<>'\"`]+")

type PhaseChangeCallback = Callable[[AgyAuthFlowStatus], None]
type SignedInCallback = Callable[[], Awaitable[None]]


class AgyAuthFlowStatus(BaseModel):
    """客户端内 `agy acp --login` 登录流实时状态快照。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    flow_id: str
    intent: AgySignInIntent = "sign_in"
    phase: AgySignInPhase
    url: str | None = None
    opens_host_browser: bool = False
    expires_at: str | None = None
    error: str | None = None


class AgyAuthStatusResponse(BaseModel):
    """`GET /v1/harnesses/agy/auth/status` 响应模型。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    authenticated: bool | None = None
    auth_mode: str = "unknown"
    flow: AgyAuthFlowStatus | None = None


def validate_agy_oauth_url(raw_url: str) -> str | None:
    """严格白名单校验 Google OAuth 授权链接，防止钓鱼或恶意重定向（RFC-1C §2.1）。"""
    candidate = raw_url.strip()
    if not candidate or len(candidate) > _MAX_OAUTH_URL_LEN:
        return None
    if any(ch.isspace() for ch in candidate):
        return None
    parsed = urlparse(candidate)
    if parsed.scheme != "https" or parsed.netloc != _EXPECTED_OAUTH_HOST:
        return None
    if parsed.username or parsed.password or parsed.fragment:
        return None
    if parsed.path not in _ALLOWED_OAUTH_PATHS:
        return None
    query = parse_qs(parsed.query, keep_blank_values=False)
    if query.get("response_type") != ["code"]:
        return None
    if query.get("redirect_uri") != [_EXPECTED_REDIRECT_URI]:
        return None
    states = query.get("state")
    if not states or len(states) != 1 or not _STATE_PATTERN.match(states[0]):
        return None
    return candidate


def extract_valid_oauth_url(line: str) -> str | None:
    """从子进程输出行中提取并校验第一个合法 Google OAuth URL。"""
    for match in _URL_CANDIDATE_PATTERN.finditer(line):
        candidate = match.group(0).rstrip(".,);]")
        validated = validate_agy_oauth_url(candidate)
        if validated is not None:
            return validated
    return None


def extract_agy_login_answer(pasted: str) -> str:
    """校验用户回填的授权码或回调 URL（单行无控制字符，返回可安全写入 stdin 的值）。"""
    cleaned = pasted.strip()
    if not cleaned:
        raise ValueError("授权码或回调链接不能为空。")
    if "\n" in cleaned or "\r" in cleaned or any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in cleaned):
        raise ValueError("授权码包含非法换行或控制字符。")
    if cleaned.startswith(("http://", "https://")):
        parsed = urlparse(cleaned)
        if parsed.scheme != "https" or f"{parsed.scheme}://{parsed.netloc}{parsed.path}" != _EXPECTED_REDIRECT_URI:
            raise ValueError("回调链接域名不合法，必须为 https://antigravity.google/oauth-callback。")
        query = parse_qs(parsed.query, keep_blank_values=False)
        codes = query.get("code")
        if not codes or not codes[0].strip():
            raise ValueError("回调链接缺少有效的 code 查询参数。")
        return cleaned
    if any(ch.isspace() for ch in cleaned):
        raise ValueError("裸授权码不得包含空白字符。")
    return cleaned


def detect_opens_host_browser(env: Mapping[str, str] | None = None) -> bool:
    """判断本机 `agy acp --login` 是否会自动拉起宿主系统浏览器。"""
    effective = env if env is not None else os.environ
    if any(effective.get(key) for key in ("SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY")):
        return False
    if sys.platform in {"darwin", "win32"}:
        return True
    return bool(effective.get("DISPLAY") or effective.get("WAYLAND_DISPLAY"))


def classify_sign_in_failure(output: str) -> str:
    """将 `agy acp --login` 失败输出映射为清晰中文诊断文案。"""
    lowered = output.lower()
    if "subscription_required" in lowered:
        return "当前 Google 账号没有有效的 Antigravity 订阅，请确认订阅状态后重试。"
    if "onboarding failed" in lowered or "ineligible" in lowered:
        return "当前 Google 账号暂不符合 Antigravity 准入条件。"
    if "invalid_grant" in lowered:
        return "授权码无效或已过期，请重新发起 Google 登录。"
    if "access_denied" in lowered or "cancelled" in lowered or "canceled" in lowered:
        return "Google 授权已被取消。"
    tail = output.strip().splitlines()[-1] if output.strip() else "未知错误"
    return f"Antigravity 登录失败：{tail[:240]}"


class AgySignInManager:
    """单实例 5 分钟超时 `agy acp --login` 登录流管理器。"""

    def __init__(
        self,
        *,
        binary: str = "agy",
        deadline_seconds: float = FLOW_DEADLINE_SECONDS,
        on_phase_change: PhaseChangeCallback | None = None,
        on_signed_in: SignedInCallback | None = None,
    ) -> None:
        self._binary = binary
        self._deadline_seconds = deadline_seconds
        self._on_phase_change = on_phase_change
        self._on_signed_in = on_signed_in
        self._lock = asyncio.Lock()
        self._flow: AgyAuthFlowStatus | None = None
        self._proc: asyncio.subprocess.Process | None = None
        self._job: WinJobObject | None = None
        self._output_lines: list[str] = []
        self._watcher_task: asyncio.Task[None] | None = None
        self._deadline_task: asyncio.Task[None] | None = None

    @property
    def current_flow(self) -> AgyAuthFlowStatus | None:
        return self._flow

    def set_callbacks(
        self,
        *,
        on_phase_change: PhaseChangeCallback | None = None,
        on_signed_in: SignedInCallback | None = None,
    ) -> None:
        self._on_phase_change = on_phase_change
        self._on_signed_in = on_signed_in

    def _update_flow(self, flow: AgyAuthFlowStatus) -> AgyAuthFlowStatus:
        self._flow = flow
        if self._on_phase_change is not None:
            self._on_phase_change(flow)
        return flow

    def _build_login_env(self) -> dict[str, str]:
        env = dict(os.environ)
        env.pop("AGY_ADC_AUTH", None)
        env[AGY_DISABLE_AUTO_UPDATE_ENV] = "true"
        return env

    async def start(self, intent: AgySignInIntent = "sign_in") -> AgyAuthFlowStatus:
        """启动新的 `agy acp --login` 登录流（若已有活跃流则先优雅取消）。"""
        async with self._lock:
            await self._cancel_active_locked(mark_cancelled=False)
            flow_id = f"agy_login_{uuid.uuid4().hex[:12]}"
            env = self._build_login_env()
            opens_browser = detect_opens_host_browser(env)
            expires_at = (
                (datetime.now(UTC) + timedelta(seconds=self._deadline_seconds))
                .isoformat(timespec="milliseconds")
                .replace("+00:00", "Z")
            )
            executable = resolve_agy_binary(self._binary, env=env) or self._binary
            launch_argv = resolve_argv_executable((executable, "acp", "--login"), env=env)
            self._output_lines = []

            try:
                proc = await asyncio.create_subprocess_exec(
                    *launch_argv,
                    env=env,
                    stdin=PIPE,
                    stdout=PIPE,
                    stderr=PIPE,
                    **process_group_spawn_kwargs(),
                )
            except OSError as exc:
                return self._update_flow(
                    AgyAuthFlowStatus(
                        flow_id=flow_id,
                        intent=intent,
                        phase="failed",
                        opens_host_browser=opens_browser,
                        expires_at=expires_at,
                        error=f"无法启动 agy acp --login：{exc}",
                    )
                )

            self._proc = proc
            self._job = attach_process_to_job(proc.pid)
            status = self._update_flow(
                AgyAuthFlowStatus(
                    flow_id=flow_id,
                    intent=intent,
                    phase="starting",
                    opens_host_browser=opens_browser,
                    expires_at=expires_at,
                )
            )
            self._watcher_task = asyncio.create_task(self._watch_process(flow_id, proc), name=f"agy-login-{flow_id}")
            self._deadline_task = asyncio.create_task(self._enforce_deadline(flow_id), name=f"agy-login-ttl-{flow_id}")
            log.info("harness.agy.sign_in_started", flow_id=flow_id, intent=intent, pid=proc.pid)
            return status

    async def complete(self, flow_id: str, code_or_url: str) -> AgyAuthFlowStatus:
        """校验用户回填的授权码或回调 URL 并写入 `agy acp --login` stdin。"""
        answer = extract_agy_login_answer(code_or_url)
        async with self._lock:
            flow = self._flow
            proc = self._proc
            if flow is None or flow.flow_id != flow_id:
                raise ValueError("登录流程不存在或已失效，请重新发起登录。")
            if flow.phase not in {"starting", "waiting"} or proc is None or proc.returncode is not None:
                raise ValueError(f"当前登录状态（{flow.phase}）不可提交授权码。")
            stdin = proc.stdin
            if stdin is None:
                raise ValueError("登录子进程 stdin 不可用。")
            try:
                stdin.write(f"{answer}\n".encode())
                await stdin.drain()
                stdin.close()
            except OSError as exc:
                return self._update_flow(flow.model_copy(update={"phase": "failed", "error": f"写入授权码失败：{exc}"}))
            return self._update_flow(flow.model_copy(update={"phase": "verifying", "error": None}))

    async def cancel(self, flow_id: str | None = None) -> AgyAuthFlowStatus | None:
        """取消指定（或当前活跃）登录流并终止子进程。"""
        async with self._lock:
            if flow_id is not None and (self._flow is None or self._flow.flow_id != flow_id):
                return self._flow
            await self._cancel_active_locked(mark_cancelled=True)
            return self._flow

    async def _cancel_active_locked(self, *, mark_cancelled: bool) -> None:
        if self._deadline_task is not None and not self._deadline_task.done():
            self._deadline_task.cancel()
        self._deadline_task = None

        proc = self._proc
        job = self._job
        self._proc = None
        self._job = None
        if proc is not None and proc.returncode is None:
            with contextlib.suppress(ProcessLookupError, OSError):
                await stop_process_group(proc.pid, 2.0, job_handle=job)
            with contextlib.suppress(ProcessLookupError, OSError, TimeoutError):
                await asyncio.wait_for(proc.wait(), timeout=2.0)
        if job is not None:
            job.close()

        watcher = self._watcher_task
        self._watcher_task = None
        if watcher is not None and not watcher.done():
            watcher.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await watcher

        if mark_cancelled and self._flow is not None and self._flow.phase in {"starting", "waiting", "verifying"}:
            self._update_flow(self._flow.model_copy(update={"phase": "cancelled", "error": None}))

    async def _enforce_deadline(self, flow_id: str) -> None:
        try:
            await asyncio.sleep(self._deadline_seconds)
        except asyncio.CancelledError:
            return
        async with self._lock:
            if self._flow is None or self._flow.flow_id != flow_id:
                return
            if self._flow.phase not in {"starting", "waiting", "verifying"}:
                return
            proc = self._proc
            job = self._job
            self._proc = None
            self._job = None
            if proc is not None and proc.returncode is None:
                with contextlib.suppress(ProcessLookupError, OSError):
                    await stop_process_group(proc.pid, 2.0, job_handle=job)
                with contextlib.suppress(ProcessLookupError, OSError, TimeoutError):
                    await asyncio.wait_for(proc.wait(), timeout=2.0)
            if job is not None:
                job.close()
            self._update_flow(
                self._flow.model_copy(
                    update={"phase": "expired", "error": "登录已超过 5 分钟超时，请重新发起 Google 登录。"}
                )
            )
            log.warning("harness.agy.sign_in_expired", flow_id=flow_id)

    async def _read_stream(self, flow_id: str, stream: asyncio.StreamReader | None) -> None:
        if stream is None:
            return
        while raw_line := await stream.readline():
            line = raw_line.decode("utf-8", errors="replace").strip()
            if not line:
                continue
            if len(self._output_lines) < 200:
                self._output_lines.append(line)
            oauth_url = extract_valid_oauth_url(line)
            if oauth_url is None:
                continue
            async with self._lock:
                if self._flow is not None and self._flow.flow_id == flow_id and self._flow.phase == "starting":
                    self._update_flow(self._flow.model_copy(update={"phase": "waiting", "url": oauth_url}))
                    log.info("harness.agy.sign_in_url_ready", flow_id=flow_id)

    async def _watch_process(self, flow_id: str, proc: asyncio.subprocess.Process) -> None:
        try:
            await asyncio.gather(
                self._read_stream(flow_id, proc.stdout),
                self._read_stream(flow_id, proc.stderr),
            )
            returncode = await proc.wait()
        except asyncio.CancelledError:
            return

        should_notify_signed_in = False
        async with self._lock:
            if self._deadline_task is not None and not self._deadline_task.done():
                self._deadline_task.cancel()
            self._deadline_task = None
            if self._proc is proc:
                self._proc = None
                if self._job is not None:
                    self._job.close()
                    self._job = None
            if self._flow is None or self._flow.flow_id != flow_id:
                return
            if self._flow.phase in {"cancelled", "expired"}:
                return
            if returncode == 0:
                self._update_flow(self._flow.model_copy(update={"phase": "signedIn", "error": None}))
                should_notify_signed_in = True
                log.info("harness.agy.sign_in_succeeded", flow_id=flow_id)
            else:
                reason = classify_sign_in_failure("\n".join(self._output_lines))
                self._update_flow(self._flow.model_copy(update={"phase": "failed", "error": reason}))
                log.warning("harness.agy.sign_in_failed", flow_id=flow_id, exit_code=returncode)

        if should_notify_signed_in and self._on_signed_in is not None:
            try:
                await self._on_signed_in()
            except Exception as exc:  # noqa: BLE001
                log.warning("harness.agy.post_sign_in_hook_error", error=str(exc))

    async def aclose(self) -> None:
        """停机时优雅取消并回收所有登录子进程。"""
        async with self._lock:
            await self._cancel_active_locked(mark_cancelled=False)


__all__ = [
    "FLOW_DEADLINE_SECONDS",
    "AgyAuthFlowStatus",
    "AgyAuthStatusResponse",
    "AgySignInIntent",
    "AgySignInManager",
    "AgySignInPhase",
    "classify_sign_in_failure",
    "detect_opens_host_browser",
    "extract_agy_login_answer",
    "extract_valid_oauth_url",
    "validate_agy_oauth_url",
]
