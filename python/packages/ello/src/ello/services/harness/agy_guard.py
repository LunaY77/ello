# pyright: strict
"""Antigravity (AGY) 合规护栏、ToS 熔断器、参数校验与用量上下文辅助模块。"""

from __future__ import annotations

import json
import os
import re
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Any, Final, Literal, cast

from ello import __version__
from ello.core.errors import DomainError, TosViolationError
from ello.core.logging import log

from .base import (
    AuthMode,
    CircuitBreakerSnapshot,
    ContextBreakdown,
    ContextSnapshot,
    HarnessAuthRequiredError,
    HarnessQuotaExceededError,
    ModelCapabilitySchema,
    PermissionMode,
    SlashCommandSpec,
    utc_now_iso,
)
from .subprocess_exec import resolve_executable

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

TOS_REMEDIATION_STEPS: tuple[str, ...] = (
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


def _auth_mode_from_settings_file(settings_path: Path) -> AuthMode | None:
    try:
        raw: object = json.loads(settings_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return None
    if not isinstance(raw, Mapping):
        return None
    cfg = cast(Mapping[str, Any], raw)
    provider = str(cfg.get("modelProvider") or "").lower()
    auth_raw = cfg.get("auth")
    auth_type = (
        str(cast(Mapping[str, Any], auth_raw).get("type") or "").lower() if isinstance(auth_raw, Mapping) else ""
    )
    if provider == "gemini" or auth_type == "gemini-api-key":
        return "api_key"
    if auth_type in {"agent-platform", "oauth-business"}:
        return "enterprise_adc"
    if auth_type == "oauth-personal":
        return "personal_subscription"
    return None


def read_only_agy_auth_mode(settings_path: Path | None, *, installed: bool) -> AuthMode:
    """只读检查 `settings.json` 与环境变量存在性判定认证模式，绝不读取 Keychain 或 Token 内容。"""
    if settings_path is not None and settings_path.is_file():
        detected = _auth_mode_from_settings_file(settings_path)
        if detected is not None:
            return detected
    if os.environ.get("AGY_ADC_AUTH", "").lower() == "true":
        return "enterprise_adc"
    if os.environ.get("GEMINI_API_KEY"):
        return "api_key"
    return "personal_subscription" if installed else "unknown"


def int_value(mapping: Mapping[str, Any], key: str) -> int:
    """提取非负整型字段值，非法或缺失时返回 0。"""
    val = mapping.get(key)
    return val if isinstance(val, int) and not isinstance(val, bool) and val >= 0 else 0


def estimate_agy_context(
    usage_map: Mapping[str, Any],
    *,
    prev_tokens: int,
    window: int,
) -> ContextSnapshot:
    """估算 AGY 当前上下文窗口水位。"""
    inp = int_value(usage_map, "input_tokens") or int_value(usage_map, "prompt_tokens")
    cache_read = int_value(usage_map, "cache_read_tokens") or int_value(usage_map, "cache_read_input_tokens")
    cache_write = int_value(usage_map, "cache_creation_input_tokens") or int_value(usage_map, "cache_write_tokens")
    out = int_value(usage_map, "output_tokens") or int_value(usage_map, "completion_tokens")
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


def prepare_isolated_gemini_dir(directory: Path) -> None:
    """准备隔离模式下的 Gemini API Key 配置目录。"""
    directory.mkdir(parents=True, exist_ok=True)
    settings_file = directory / "settings.json"
    content = json.dumps({"modelProvider": "gemini", "auth": {"type": "gemini-api-key"}}, indent=2) + "\n"
    settings_file.write_text(content, encoding="utf-8")


def classify_agy_error(
    safe_text: str,
    *,
    status_code: int | None = None,
    fallback_model: str | None = None,
) -> DomainError | None:
    """按防封号护栏精准归类 `403 TOS_VIOLATION` / `401` / `429` 错误。"""
    if detect_tos_violation(safe_text, status_code=status_code):
        return TosViolationError(
            f"Antigravity 403 TOS_VIOLATION detected: {safe_text[:240]}",
            details={
                "harness": "agy",
                "harness_error_code": "HARNESS_TOS_SUSPENDED",
                "appeal_url": AGY_TOS_APPEAL_URL,
                "remediation_steps": list(TOS_REMEDIATION_STEPS),
            },
        )
    lowered = safe_text.lower()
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
            log.error("harness.agy.circuit_breaker_tripped", error_code=error_code, reason=reason)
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


__all__ = [
    "AGY_CLIENT_NAME",
    "AGY_DISABLE_AUTO_UPDATE_ENV",
    "AGY_PERMISSIONS_REVOKE_URL",
    "AGY_TOS_APPEAL_URL",
    "DEFAULT_AGY_COMMANDS",
    "DEFAULT_AGY_MODELS",
    "MIN_AGY_VERSION",
    "TOS_REMEDIATION_STEPS",
    "AgyCircuitBreaker",
    "agy_permission_flags",
    "assert_not_toolless_proxy_argv",
    "build_agy_client_info",
    "classify_agy_error",
    "detect_tos_violation",
    "estimate_agy_context",
    "int_value",
    "prepare_isolated_gemini_dir",
    "read_only_agy_auth_mode",
    "resolve_agy_binary",
]
