# pyright: strict
"""`vercel-labs/agent-browser`（Apache-2.0）CLI/CDP 异步驱动封装与进程组隔离执行器。"""

from __future__ import annotations

import asyncio
import json
import os
import signal
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Any, Protocol, cast

from loguru import logger
from pydantic import BaseModel, ConfigDict, Field, JsonValue

from ello.realtime.redaction import SecretRedactor, redact_tool_output
from ello_agent.secrets import ResolvedSecret

from .errors import BrowserDriverError
from .models import BrowserActionEffects, BrowserActionRequest
from .snapshot import normalize_password_masks

_DEFAULT_BINARY = "agent-browser"
_SIGKILL_GRACE_SEC = 2.0


class SubprocessResult(BaseModel):
    """子进程执行原始输出（用于可注入测试替身与真实执行器统一契约）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    returncode: int
    stdout: str = ""
    stderr: str = ""
    pid: int | None = None


class CommandRunner(Protocol):
    """可注入异步子进程命令执行协议（离线单测可替换为内存替身）。"""

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        """异步执行子进程命令并返回退出码与标准输出/错误。"""
        ...

    async def close(self) -> None:
        """优雅终止本执行器托管的全部活跃子进程组（绝不使用 pkill/killall）。"""
        ...


class DriverOutput(BaseModel):
    """驱动层解析并脱敏后的单步动作结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    ok: bool
    output: str = ""
    url: str = ""
    title: str = ""
    navigated: bool = False
    snapshot: str | None = None
    console_errors: tuple[str, ...] = ()
    dialogs: tuple[str, ...] = ()
    downloads: tuple[str, ...] = ()
    new_tab_ids: tuple[str, ...] = ()
    blocked_print: bool = False
    signals: dict[str, JsonValue] = Field(default_factory=dict)
    error_code: str | None = None
    error_message: str | None = None


class DriverBatchStepOutput(BaseModel):
    """驱动层 `batch` 命令解析后的单步结果。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    index: int
    ok: bool
    output: str = ""
    url: str = ""
    title: str = ""
    navigated: bool = False
    snapshot: str | None = None
    console_errors: tuple[str, ...] = ()
    dialogs: tuple[str, ...] = ()
    downloads: tuple[str, ...] = ()
    blocked_print: bool = False
    signals: dict[str, JsonValue] = Field(default_factory=dict)
    error_code: str | None = None
    error_message: str | None = None


def _signal_process_or_group(proc: asyncio.subprocess.Process, sig: int) -> bool:
    if os.name == "posix":
        try:
            pgid = os.getpgid(proc.pid)
            os.killpg(pgid, sig)
        except ProcessLookupError:
            return False
        else:
            return True
    try:
        if sig == signal.SIGTERM:
            proc.terminate()
        else:
            proc.kill()
    except ProcessLookupError:
        return False
    else:
        return True


async def _terminate_process_group(proc: asyncio.subprocess.Process, *, grace_sec: float = _SIGKILL_GRACE_SEC) -> None:
    """按精确 PID/PGID 优雅终止子进程组（SIGTERM → 超时升级 SIGKILL），严禁 pkill/killall。"""
    if proc.returncode is not None:
        return
    if not _signal_process_or_group(proc, signal.SIGTERM):
        return

    try:
        await asyncio.wait_for(proc.wait(), timeout=grace_sec)
    except TimeoutError:
        pass
    else:
        return

    if not _signal_process_or_group(proc, signal.SIGKILL):
        return
    await proc.wait()


class AsyncSubprocessCommandRunner:
    """基于 `asyncio.create_subprocess_exec` + 独立进程组（`start_new_session=True`）的安全命令执行器。"""

    def __init__(self) -> None:
        self._active: dict[int, asyncio.subprocess.Process] = {}

    @property
    def active_process_count(self) -> int:
        """当前运行中的托管子进程数量。"""
        return len(self._active)

    async def run(
        self,
        argv: Sequence[str],
        *,
        stdin_data: bytes | None = None,
        env: Mapping[str, str] | None = None,
        cwd: Path | None = None,
        timeout: float = 30.0,
    ) -> SubprocessResult:
        """在独立进程组中执行 `argv`（严禁 shell=True），超时或取消时按精确 PGID 清理。"""
        if not argv:
            raise ValueError("argv must not be empty")
        merged_env: dict[str, str] | None = None
        if env is not None:
            merged_env = dict(os.environ)
            merged_env.update(env)

        proc = await asyncio.create_subprocess_exec(
            *argv,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            env=merged_env,
            cwd=str(cwd) if cwd is not None else None,
            start_new_session=(os.name == "posix"),
        )
        self._active[proc.pid] = proc
        try:
            stdout_bytes, stderr_bytes = await asyncio.wait_for(
                proc.communicate(input=stdin_data),
                timeout=timeout,
            )
            return SubprocessResult(
                returncode=proc.returncode if proc.returncode is not None else 1,
                stdout=stdout_bytes.decode("utf-8", errors="replace"),
                stderr=stderr_bytes.decode("utf-8", errors="replace"),
                pid=proc.pid,
            )
        except TimeoutError as exc:
            await _terminate_process_group(proc)
            raise BrowserDriverError(
                f"agent-browser command timed out after {timeout:.1f}s.",
                details={"timeout_sec": timeout},
            ) from exc
        except asyncio.CancelledError:
            await _terminate_process_group(proc)
            raise
        finally:
            self._active.pop(proc.pid, None)

    async def close(self) -> None:
        """有序终止本执行器托管的全部活跃子进程组。"""
        procs = list(self._active.values())
        self._active.clear()
        if procs:
            await asyncio.gather(*(_terminate_process_group(p) for p in procs), return_exceptions=True)


def _str_tuple(raw: object) -> tuple[str, ...]:
    if isinstance(raw, list):
        return tuple(str(item) for item in cast(list[object], raw) if item is not None)
    return ()


def _parse_json_payload(stdout: str) -> dict[str, Any] | None:
    stripped = stdout.strip()
    if not stripped:
        return None
    try:
        loaded = json.loads(stripped)
    except json.JSONDecodeError:
        return None
    if isinstance(loaded, dict):
        return cast(dict[str, Any], loaded)
    return None


def _sanitize_text(
    text: str,
    *,
    tool: str,
    redactor: SecretRedactor | None,
    extra_secrets: Sequence[str],
) -> str:
    meta: dict[str, object] | None = {"extra_secrets": list(extra_secrets)} if extra_secrets else None
    cleaned = redact_tool_output(tool, text, meta, redactor=redactor)
    return normalize_password_masks(cleaned)


def _sanitize_str_tuple(
    items: Sequence[str],
    *,
    tool: str,
    redactor: SecretRedactor | None,
    extra_secrets: Sequence[str],
) -> tuple[str, ...]:
    return tuple(_sanitize_text(item, tool=tool, redactor=redactor, extra_secrets=extra_secrets) for item in items)


def _extract_signals(parsed: Mapping[str, Any]) -> dict[str, JsonValue]:
    raw_signals = parsed.get("signals")
    signals: dict[str, JsonValue] = (
        dict(cast(Mapping[str, JsonValue], raw_signals)) if isinstance(raw_signals, Mapping) else {}
    )
    for key in (
        "passkey_request",
        "passkeyRequest",
        "file_chooser_opened",
        "fileChooserOpened",
        "permission_prompt",
        "permissionPrompt",
        "blocked_print",
        "blockedPrint",
        "external_protocol",
        "client_cert_prompt",
        "manual_takeover",
        "password_manager_dialog",
        "handoff_category",
    ):
        val = parsed.get(key)
        if val and isinstance(val, (str, int, float, bool)):
            signals[key] = val
    return signals


def _target_selector(req: BrowserActionRequest) -> str:
    return (req.ref or req.selector or "").strip()


class AgentBrowserDriver:
    """直接复用 `vercel-labs/agent-browser`（Apache-2.0）统一驱动桌面 `--cdp` 与无头 `--profile`。"""

    def __init__(
        self,
        *,
        binary: str = _DEFAULT_BINARY,
        runner: CommandRunner | None = None,
        redactor: SecretRedactor | None = None,
        default_timeout_sec: float = 30.0,
    ) -> None:
        if not binary.strip():
            raise ValueError("agent-browser binary path must not be empty")
        self._binary = binary
        self._runner: CommandRunner = runner if runner is not None else AsyncSubprocessCommandRunner()
        self._redactor = redactor
        self._default_timeout_sec = default_timeout_sec

    @property
    def binary(self) -> str:
        """配置的 `agent-browser` 二进制路径或命令名。"""
        return self._binary

    @property
    def runner(self) -> CommandRunner:
        """底层异步子进程命令执行器。"""
        return self._runner

    def build_base_argv(
        self,
        *,
        cdp_ws_url: str | None = None,
        profile_dir: Path | None = None,
        pin_tab: bool = False,
        headless: bool = False,
    ) -> list[str]:
        """构造 `agent-browser` 公共命令行参数（桌面走 `--cdp`，无头池走 `--profile --headless`）。"""
        argv = [self._binary]
        if cdp_ws_url:
            argv.extend(["--cdp", cdp_ws_url])
            if pin_tab:
                argv.append("--pin-tab")
        else:
            if headless:
                argv.append("--headless")
            if profile_dir is not None:
                argv.extend(["--profile", str(profile_dir)])
        argv.append("--json")
        return argv

    @staticmethod
    def _build_snapshot_subcommand(req: BrowserActionRequest, target: str) -> list[str]:
        cmd = ["snapshot"]
        if req.interactive_only:
            cmd.append("-i")
        if req.compact:
            cmd.append("-c")
        if req.delta:
            cmd.append("--delta")
        if target:
            cmd.extend(["--selector", target])
        return cmd

    @staticmethod
    def _build_secret_aware_text_cmd(
        action: str,
        target: str,
        value: str | None,
        resolved_secret: ResolvedSecret | None,
    ) -> tuple[list[str], bytes | None]:
        if resolved_secret is not None:
            # 明文凭据绝不进入进程 argv，仅通过 stdin 管道在最终执行点投递
            return [action, target, "--value-stdin"], resolved_secret.reveal().encode("utf-8")
        return [action, target, value or ""], None

    def _build_action_subcommand(
        self,
        req: BrowserActionRequest,
        *,
        resolved_secret: ResolvedSecret | None = None,
    ) -> tuple[list[str], bytes | None]:
        """将领域动作映射为 `agent-browser` 子命令；敏感 `ResolvedSecret` 严禁写入 argv，仅经 stdin 透传。"""
        action = req.action
        target = _target_selector(req)

        if action in {"fill", "type"}:
            return self._build_secret_aware_text_cmd(action, target, req.value, resolved_secret)
        if action == "snapshot":
            return self._build_snapshot_subcommand(req, target), None
        if action == "goto":
            if req.url is None:
                raise ValueError("'goto' action requires non-empty 'url'.")
            return ["open", req.url], None
        if action == "screenshot":
            cmd = ["screenshot"]
            if bool(req.extra_args.get("annotate", False)):
                cmd.append("--annotate")
            return cmd, None

        simple_map: dict[str, list[str]] = {
            "click": ["click", target],
            "hover": ["hover", target],
            "select": ["select", target, req.value or ""],
            "press": ["press", req.key or req.value or "Enter"],
            "scroll": ["scroll", str(req.extra_args.get("direction", "down")), str(req.extra_args.get("amount", 400))],
            "wait": ["wait", target or str(req.extra_args.get("ms", 500))],
            "upload": ["upload", target, req.value or ""],
            "dialog": ["dialog", req.value or "accept"],
            "eval": ["eval", req.value or ""],
            "read": ["read"],
        }
        return simple_map[action], None

    def _parse_single_result(
        self,
        res: SubprocessResult,
        *,
        tool: str,
        extra_secrets: Sequence[str],
    ) -> DriverOutput:
        parsed = _parse_json_payload(res.stdout)
        if parsed is not None:
            ok = bool(parsed.get("ok", res.returncode == 0))
            raw_output = str(parsed.get("output") or parsed.get("text") or parsed.get("content") or "")
            raw_snapshot = parsed.get("snapshot") or parsed.get("delta")
            snapshot_str = (
                _sanitize_text(str(raw_snapshot), tool=tool, redactor=self._redactor, extra_secrets=extra_secrets)
                if raw_snapshot is not None
                else None
            )
            url = _sanitize_text(
                str(parsed.get("url") or ""),
                tool=tool,
                redactor=self._redactor,
                extra_secrets=extra_secrets,
            )
            title = _sanitize_text(
                str(parsed.get("title") or ""),
                tool=tool,
                redactor=self._redactor,
                extra_secrets=extra_secrets,
            )
            error_msg = parsed.get("error") or parsed.get("error_message")
            clean_error = (
                _sanitize_text(str(error_msg), tool=tool, redactor=self._redactor, extra_secrets=extra_secrets)
                if error_msg
                else None
            )
            return DriverOutput(
                ok=ok,
                output=_sanitize_text(raw_output, tool=tool, redactor=self._redactor, extra_secrets=extra_secrets),
                url=url,
                title=title,
                navigated=bool(parsed.get("navigated", False)),
                snapshot=snapshot_str,
                console_errors=_sanitize_str_tuple(
                    _str_tuple(parsed.get("console_errors") or parsed.get("consoleErrors")),
                    tool=tool,
                    redactor=self._redactor,
                    extra_secrets=extra_secrets,
                ),
                dialogs=_sanitize_str_tuple(
                    _str_tuple(parsed.get("dialogs") or parsed.get("popups")),
                    tool=tool,
                    redactor=self._redactor,
                    extra_secrets=extra_secrets,
                ),
                downloads=_sanitize_str_tuple(
                    _str_tuple(parsed.get("downloads")),
                    tool=tool,
                    redactor=self._redactor,
                    extra_secrets=extra_secrets,
                ),
                new_tab_ids=_str_tuple(parsed.get("new_tab_ids") or parsed.get("newTabs")),
                blocked_print=bool(parsed.get("blocked_print") or parsed.get("blockedPrint") or False),
                signals=_extract_signals(parsed),
                error_code=str(parsed["error_code"]) if parsed.get("error_code") else None,
                error_message=clean_error,
            )

        clean_stdout = _sanitize_text(
            res.stdout.strip(), tool=tool, redactor=self._redactor, extra_secrets=extra_secrets
        )
        clean_stderr = _sanitize_text(
            res.stderr.strip(), tool=tool, redactor=self._redactor, extra_secrets=extra_secrets
        )
        ok = res.returncode == 0
        return DriverOutput(
            ok=ok,
            output=clean_stdout,
            snapshot=clean_stdout if ok and tool == "browser_snapshot" else None,
            error_code=None if ok else "DRIVER_NONZERO_EXIT",
            error_message=None if ok else (clean_stderr or f"agent-browser exited with code {res.returncode}"),
        )

    async def execute_action(
        self,
        req: BrowserActionRequest,
        *,
        cdp_ws_url: str | None = None,
        profile_dir: Path | None = None,
        headless: bool = False,
        resolved_secret: ResolvedSecret | None = None,
        pin_tab: bool = True,
    ) -> DriverOutput:
        """执行单步 `agent-browser` CLI/CDP 命令并对全部输出强制脱敏。"""
        base = self.build_base_argv(
            cdp_ws_url=cdp_ws_url,
            profile_dir=profile_dir,
            pin_tab=pin_tab,
            headless=headless,
        )
        subcmd, stdin_bytes = self._build_action_subcommand(req, resolved_secret=resolved_secret)
        argv = [*base, *subcmd]
        if req.expect_url:
            argv.extend(["--expect-url", req.expect_url])
        timeout = max(req.timeout_ms / 1000.0, 1.0)
        extra_secrets: tuple[str, ...] = (resolved_secret.reveal(),) if resolved_secret is not None else ()

        logger.debug(
            "执行 agent-browser 动作 action={} mode={} has_secret={}",
            req.action,
            "cdp" if cdp_ws_url else "headless",
            resolved_secret is not None,
        )
        res = await self._runner.run(argv, stdin_data=stdin_bytes, timeout=timeout)
        tool_name = "browser_snapshot" if req.action == "snapshot" else "browser_act"
        return self._parse_single_result(res, tool=tool_name, extra_secrets=extra_secrets)

    async def execute_snapshot(
        self,
        *,
        cdp_ws_url: str | None = None,
        profile_dir: Path | None = None,
        headless: bool = False,
        delta: bool = True,
        interactive_only: bool = True,
        compact: bool = True,
        selector: str | None = None,
        timeout_sec: float | None = None,
    ) -> DriverOutput:
        """调用 `agent-browser snapshot -i -c [--delta]` 获取紧凑无障碍树快照。"""
        req = BrowserActionRequest(
            action="snapshot",
            delta=delta,
            interactive_only=interactive_only,
            compact=compact,
            selector=selector,
            timeout_ms=int((timeout_sec or self._default_timeout_sec) * 1000),
        )
        return await self.execute_action(
            req,
            cdp_ws_url=cdp_ws_url,
            profile_dir=profile_dir,
            headless=headless,
        )

    async def execute_batch(
        self,
        steps: Sequence[BrowserActionRequest],
        *,
        bail: bool = True,
        expect_url: str | None = None,
        cdp_ws_url: str | None = None,
        profile_dir: Path | None = None,
        headless: bool = False,
        resolved_secrets: Mapping[int, ResolvedSecret] | None = None,
    ) -> list[DriverBatchStepOutput]:
        """单轮调用 `agent-browser batch [--bail] --json`，经 stdin JSON 一次执行多步动作。"""
        base = self.build_base_argv(
            cdp_ws_url=cdp_ws_url,
            profile_dir=profile_dir,
            pin_tab=True,
            headless=headless,
        )
        argv = [*base, "batch"]
        if bail:
            argv.append("--bail")
        if expect_url:
            argv.extend(["--expect-url", expect_url])

        secret_map = resolved_secrets or {}
        extra_secrets: list[str] = [sec.reveal() for sec in secret_map.values()]
        wire_steps: list[list[str]] = []
        max_timeout = 0.0
        for idx, step in enumerate(steps):
            max_timeout += step.timeout_ms / 1000.0
            sec = secret_map.get(idx)
            if step.action in {"fill", "type"} and sec is not None:
                wire_steps.append([step.action, _target_selector(step), sec.reveal()])
            else:
                subcmd, _ = self._build_action_subcommand(step, resolved_secret=None)
                wire_steps.append(subcmd)

        stdin_payload = json.dumps(wire_steps, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
        timeout = min(max(max_timeout, self._default_timeout_sec), 180.0)
        res = await self._runner.run(argv, stdin_data=stdin_payload, timeout=timeout)
        parsed = _parse_json_payload(res.stdout)

        if parsed is not None and isinstance(parsed.get("results"), list):
            outputs: list[DriverBatchStepOutput] = []
            raw_list = cast(list[object], parsed["results"])
            for idx, item in enumerate(raw_list):
                if not isinstance(item, Mapping):
                    continue
                entry = cast(Mapping[str, Any], item)
                raw_snap = entry.get("snapshot") or entry.get("delta")
                err_msg = entry.get("error") or entry.get("error_message")
                outputs.append(
                    DriverBatchStepOutput(
                        index=int(entry.get("index", idx)),
                        ok=bool(entry.get("ok", True)),
                        output=_sanitize_text(
                            str(entry.get("output") or entry.get("text") or ""),
                            tool="browser_batch",
                            redactor=self._redactor,
                            extra_secrets=extra_secrets,
                        ),
                        url=_sanitize_text(
                            str(entry.get("url") or ""),
                            tool="browser_batch",
                            redactor=self._redactor,
                            extra_secrets=extra_secrets,
                        ),
                        title=_sanitize_text(
                            str(entry.get("title") or ""),
                            tool="browser_batch",
                            redactor=self._redactor,
                            extra_secrets=extra_secrets,
                        ),
                        navigated=bool(entry.get("navigated", False)),
                        snapshot=(
                            _sanitize_text(
                                str(raw_snap),
                                tool="browser_batch",
                                redactor=self._redactor,
                                extra_secrets=extra_secrets,
                            )
                            if raw_snap is not None
                            else None
                        ),
                        console_errors=_sanitize_str_tuple(
                            _str_tuple(entry.get("console_errors") or entry.get("consoleErrors")),
                            tool="browser_batch",
                            redactor=self._redactor,
                            extra_secrets=extra_secrets,
                        ),
                        dialogs=_sanitize_str_tuple(
                            _str_tuple(entry.get("dialogs") or entry.get("popups")),
                            tool="browser_batch",
                            redactor=self._redactor,
                            extra_secrets=extra_secrets,
                        ),
                        downloads=_sanitize_str_tuple(
                            _str_tuple(entry.get("downloads")),
                            tool="browser_batch",
                            redactor=self._redactor,
                            extra_secrets=extra_secrets,
                        ),
                        blocked_print=bool(entry.get("blocked_print") or entry.get("blockedPrint") or False),
                        signals=_extract_signals(entry),
                        error_code=str(entry["error_code"]) if entry.get("error_code") else None,
                        error_message=(
                            _sanitize_text(
                                str(err_msg),
                                tool="browser_batch",
                                redactor=self._redactor,
                                extra_secrets=extra_secrets,
                            )
                            if err_msg
                            else None
                        ),
                    )
                )
            return outputs

        # 若驱动未返回逐项数组，构造结构化汇总条目
        single = self._parse_single_result(res, tool="browser_batch", extra_secrets=extra_secrets)
        return [
            DriverBatchStepOutput(
                index=0,
                ok=single.ok,
                output=single.output,
                url=single.url,
                title=single.title,
                navigated=single.navigated,
                snapshot=single.snapshot,
                console_errors=single.console_errors,
                dialogs=single.dialogs,
                downloads=single.downloads,
                blocked_print=single.blocked_print,
                signals=single.signals,
                error_code=single.error_code,
                error_message=single.error_message,
            )
        ]

    async def close(self) -> None:
        """优雅关闭底层命令执行器的所有托管进程组。"""
        await self._runner.close()


def driver_output_to_effects(output: DriverOutput) -> BrowserActionEffects:
    """将驱动层输出转换为标准 `BrowserActionEffects` 副作用模型。"""
    return BrowserActionEffects(
        url=output.url,
        title=output.title,
        navigated=output.navigated,
        new_tab_ids=output.new_tab_ids,
        console_errors=output.console_errors,
        dialogs=output.dialogs,
        downloads=output.downloads,
        blocked_print=output.blocked_print,
        delta_snapshot=output.snapshot,
    )


__all__ = [
    "AgentBrowserDriver",
    "AsyncSubprocessCommandRunner",
    "CommandRunner",
    "DriverBatchStepOutput",
    "DriverOutput",
    "SubprocessResult",
    "driver_output_to_effects",
]
