# pyright: strict
"""外部 CLI Harness 公共子进程基类。

统一收口：
- 强制经 `stdin` 管道发送提示词（严格禁止 `-p=` / `--prompt=` 命令行参数泄漏）；
- `asyncio.create_subprocess_exec` + `start_new_session=True` 独立进程组管理与 `SIGTERM -> SIGKILL` 清理；
- 显式生命周期状态机（`pending -> starting -> streaming -> closing`）；
- `CredentialFilter` 环境变量清洗与 `redact_tool_output` 输出脱敏钩子；
- 有界 4KB `stderr` 环形缓冲、可选 `.raw.jsonl` 调试归档与 Per-Harness 并发错峰门禁。
"""

from __future__ import annotations

import os
from abc import ABC, abstractmethod
from collections.abc import Mapping, Sequence
from typing import TYPE_CHECKING, Any

from pydantic import JsonValue

from ello.core.errors import DomainError
from ello.services.realtime import SecretRedactor, redact_tool_output
from ello.tracing.context import W3CTraceContext, inject_trace_env

from .base import (
    DEFAULT_DENIED_ENV_NAMES,
    RUN_SCOPED_ENV_NAMES,
    CredentialFilter,
    HarnessConcurrencyGate,
    HarnessEvent,
    HarnessFullAccessForbiddenError,
    HarnessId,
    HarnessProcessError,
    HarnessRunHandle,
    HarnessRunRequest,
    RunInput,
    build_run_scoped_env,
    prepend_ello_bin_to_path,
    render_run_inputs,
    resolve_w3c_trace_context,
)
from .subprocess_exec import (
    DEFAULT_STOP_GRACE_SECONDS,
    STDERR_RING_LIMIT_BYTES,
    STDOUT_STREAM_LIMIT_BYTES,
    BoundedStderrBuffer,
    SubprocessStreamState,
    assert_no_prompt_cli_args,
    parse_semver_tuple,
    probe_cli_version,
    resolve_executable,
    version_is_below,
)
from .subprocess_handle import SubprocessRunHandle

if TYPE_CHECKING:
    from ello.tracing.pipeline import Tracing


DEFAULT_SUBPROCESS_TIMEOUT_SECONDS: float = 1800.0


class SubprocessHarness(ABC):
    """外部 CLI Harness 抽象基类（Claude / Codex / Agy 共用）。

    子类仅需专注协议钩子：
    - `build_argv(request)`：生成不含提示词的参数数组；
    - `format_stdin_message(request, prompt_text)`：生成写入 `stdin` 的首轮载荷；
    - `translate_ndjson_event(frame, request, state)`：将原生 JSON 行翻译为统一 `HarnessEvent`；
    - `handle_control_request(frame, request, state)`：将交互审批回调桥接至 `ApprovalBridge`。
    """

    id: HarnessId

    def __init__(
        self,
        *,
        binary: str,
        credential_filter: CredentialFilter | None = None,
        redactor: SecretRedactor | None = None,
        concurrency_gate: HarnessConcurrencyGate | None = None,
        stop_grace_seconds: float = DEFAULT_STOP_GRACE_SECONDS,
        default_timeout_seconds: float | None = DEFAULT_SUBPROCESS_TIMEOUT_SECONDS,
        extra_env_pass: Sequence[str] = (),
        tracing: Tracing | None = None,
    ) -> None:
        self._binary = binary
        self._credential_filter = credential_filter or CredentialFilter()
        self._redactor = self._credential_filter.build_redactor(redactor)
        self._concurrency_gate = concurrency_gate or HarnessConcurrencyGate(self.id)
        self._stop_grace_seconds = stop_grace_seconds
        self._default_timeout_seconds = default_timeout_seconds
        self._extra_env_pass = tuple(extra_env_pass)
        self._tracing = tracing

    @property
    def tracing(self) -> Tracing | None:
        """可选绑定的 Tracing 管线（未配置时为 None，零开销降级）。"""
        return self._tracing

    @property
    def binary(self) -> str:
        """当前配置的 CLI 可执行文件名或路径。"""
        return self._binary

    @property
    def concurrency_gate(self) -> HarnessConcurrencyGate:
        """当前 Harness 的并发与启动错峰门禁。"""
        return self._concurrency_gate

    @property
    def redactor(self) -> SecretRedactor:
        """当前 Harness 绑定的统一输出脱敏器。"""
        return self._redactor

    @property
    def stop_grace_seconds(self) -> float:
        """优雅终止进程组时的 `SIGTERM -> SIGKILL` 宽限秒数。"""
        return self._stop_grace_seconds

    @property
    def default_timeout_seconds(self) -> float | None:
        """单次子进程运行的默认超时上限（秒）。"""
        return self._default_timeout_seconds

    def enforce_permission_baseline(self, request: HarnessRunRequest) -> None:
        """校验宿主安全基线：未显式开启 `allow_full_access` 时拒绝 `full_access` 模式。"""
        if request.permission_mode == "full_access" and not request.boundary.allow_full_access:
            raise HarnessFullAccessForbiddenError(harness=self.id)

    def injects_system_prompt_via_argv(self) -> bool:
        """子类是否已通过 CLI 原生参数（如 `--append-system-prompt`）注入系统上下文。"""
        return False

    def compose_initial_prompt(self, request: HarnessRunRequest) -> str:
        """构造写入子进程首轮 `stdin` 的提示词；未走 argv 注入系统提示词的引擎在首轮自动前置上下文包。"""
        parts: list[str] = []
        system_prompt = request.agent_spec.prompt.strip()
        if system_prompt and not self.injects_system_prompt_via_argv() and not request.harness_ref:
            parts.append(f"<bot-context>\n{system_prompt}\n</bot-context>")
        if request.handoff_pack is not None and request.handoff_pack.summary_markdown:
            parts.append(request.handoff_pack.summary_markdown)
        user_text = render_run_inputs(request.inputs)
        if user_text:
            parts.append(user_text)
        return "\n\n".join(parts)

    def resolve_binary(self, env: Mapping[str, str] | None = None) -> str:
        """解析待启动的可执行文件路径；找不到时保留原名交由 exec 报告。"""
        return resolve_executable(self._binary, env=env) or self._binary

    def build_env(
        self,
        request: HarnessRunRequest,
        *,
        active_trace: W3CTraceContext | None = None,
    ) -> dict[str, str]:
        """构造经过 `CredentialFilter` 清洗的子进程环境，并经 `inject_trace_env()` 注入 W3C 追踪变量。"""
        base_env = dict(request.boundary.env) if request.boundary.env else dict(os.environ)
        resolved_trace = resolve_w3c_trace_context(request, active_override=active_trace)
        overrides: dict[str, str] = inject_trace_env(build_run_scoped_env(request), resolved_trace)
        overrides.update(self.extra_env(request))
        sanitized = self._credential_filter.sanitize(
            base_env,
            extra_pass=self._extra_env_pass,
            explicit_overrides=overrides,
        )
        sanitized["PATH"] = prepend_ello_bin_to_path(sanitized.get("PATH"))
        return sanitized

    def redactor_for_request(self, request: HarnessRunRequest) -> SecretRedactor:
        """构造包含当前 Run 临时 `run_token` 的输出脱敏器，防止临时令牌泄漏到日志或事件。"""
        if not request.run_token:
            return self._redactor
        return self._credential_filter.build_redactor(self._redactor, extra_secrets=(request.run_token,))

    def extra_env(self, request: HarnessRunRequest) -> Mapping[str, str]:
        """子类附加的受控环境变量覆盖（如 `AGY_CLI_DISABLE_AUTO_UPDATE=true`）。"""
        return {}

    def keep_stdin_open_for_turn(self, request: HarnessRunRequest) -> bool:
        """首轮提示词写入后是否保持 `stdin` 开启以接收交互审批回复或运行中 Steer。"""
        return True

    def format_steer_message(self, item: RunInput, request: HarnessRunRequest) -> bytes | None:
        """将运行中 Steer 输入编码为写入子进程 `stdin` 的字节帧；不支持时返回 None。"""
        return None

    def cli_resume_command(self, harness_ref: str | None) -> str | None:
        """根据外部 CLI 原生会话 ID 构造 `Continue in terminal` 接力命令。"""
        return None

    def transport_mode(self) -> str:
        """当前适配器使用的传输模式标识。"""
        return "stream_json"

    def redact_output(
        self,
        tool: str,
        content: JsonValue | Mapping[str, JsonValue],
        meta: Mapping[str, object] | None = None,
    ) -> JsonValue:
        """统一工具输出脱敏钩子，委托 `ello.services.realtime.redact_tool_output` 执行清洗。"""
        return redact_tool_output(tool, content, meta, redactor=self._redactor)

    def redact_text(self, text: str) -> str:
        """对纯文本输出或错误尾部执行敏感凭据脱敏。"""
        return self._redactor.redact_text(text)

    async def before_start(self, request: HarnessRunRequest) -> None:
        """启动子进程前的前置守卫钩子（如 AGY 熔断器前置校验）。"""
        self.enforce_permission_baseline(request)

    async def on_run_error(
        self,
        error: BaseException,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> BaseException:
        """运行发生结构化错误时的后置钩子（例如 AGY 触发熔断并推送高优 Inbox 告警）。"""
        return error

    def classify_process_error(
        self,
        returncode: int,
        stderr_text: str,
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> DomainError:
        """将子进程非零退出码与 stderr 文本分类为结构化异常（含单 Run 令牌脱敏）。"""
        safe_stderr = self.redactor_for_request(request).redact_text(stderr_text).strip()
        summary = safe_stderr.splitlines()[-1] if safe_stderr else f"exit code {returncode}"
        return HarnessProcessError(
            f"{self.id} subprocess failed (exit={returncode}): {summary}",
            harness=self.id,
            details={"exit_code": returncode, "stderr_tail": safe_stderr[-512:]},
        )

    @abstractmethod
    def build_argv(self, request: HarnessRunRequest, *, executable: str) -> list[str]:
        """构造不含提示词的子进程参数数组。"""

    @abstractmethod
    def format_stdin_message(self, request: HarnessRunRequest, prompt_text: str) -> bytes:
        """构造经 `stdin` 管道发送的首轮提示词字节载荷。"""

    @abstractmethod
    def translate_ndjson_event(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> list[HarnessEvent]:
        """将单行原生 NDJSON 帧翻译为零条或多条规范化 `HarnessEvent`。"""

    async def handle_control_request(
        self,
        frame: dict[str, Any],
        request: HarnessRunRequest,
        state: SubprocessStreamState,
    ) -> bytes | None:
        """处理子进程发出的交互式审批/控制请求，返回需回写给 `stdin` 的字节帧。"""
        return None

    async def start(self, request: HarnessRunRequest) -> HarnessRunHandle:
        """校验前置门禁并启动托管子进程运行，立即返回显式状态机句柄。"""
        await self.before_start(request)
        return SubprocessRunHandle(self, request)


__all__ = [
    "DEFAULT_DENIED_ENV_NAMES",
    "DEFAULT_STOP_GRACE_SECONDS",
    "DEFAULT_SUBPROCESS_TIMEOUT_SECONDS",
    "RUN_SCOPED_ENV_NAMES",
    "STDERR_RING_LIMIT_BYTES",
    "STDOUT_STREAM_LIMIT_BYTES",
    "BoundedStderrBuffer",
    "CredentialFilter",
    "SubprocessHarness",
    "SubprocessRunHandle",
    "SubprocessStreamState",
    "assert_no_prompt_cli_args",
    "parse_semver_tuple",
    "probe_cli_version",
    "resolve_executable",
    "version_is_below",
]
