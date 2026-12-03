# pyright: strict
"""`vercel-labs/agent-browser`（Apache-2.0）CLI/CDP 异步驱动封装。"""

from __future__ import annotations

import json
from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Any, cast

from ello.core.logging import log
from ello.services.realtime.redaction import SecretRedactor
from ello_agent.secrets import ResolvedSecret

from .driver_runner import (
    AsyncSubprocessCommandRunner,
    CommandRunner,
    DriverBatchStepOutput,
    DriverOutput,
    SubprocessResult,
    extract_signals,
    parse_json_payload,
    sanitize_str_tuple,
    sanitize_text,
    str_tuple,
)
from .models import BrowserActionEffects, BrowserActionRequest

_DEFAULT_BINARY = "agent-browser"


def _target_selector(req: BrowserActionRequest) -> str:
    return (req.ref or req.selector or "").strip()


class AgentBrowserDriver:
    """直接复用 `vercel-labs/agent-browser` 统一驱动桌面 `--cdp` 与无头 `--profile`。"""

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

    def _clean(self, text: str, *, tool: str, extra_secrets: Sequence[str]) -> str:
        return sanitize_text(text, tool=tool, redactor=self._redactor, extra_secrets=extra_secrets)

    def _clean_tuple(self, raw: object, *, tool: str, extra_secrets: Sequence[str]) -> tuple[str, ...]:
        return sanitize_str_tuple(str_tuple(raw), tool=tool, redactor=self._redactor, extra_secrets=extra_secrets)

    def _parse_single_result(
        self,
        res: SubprocessResult,
        *,
        tool: str,
        extra_secrets: Sequence[str],
    ) -> DriverOutput:
        parsed = parse_json_payload(res.stdout)
        if parsed is None:
            clean_stdout = self._clean(res.stdout.strip(), tool=tool, extra_secrets=extra_secrets)
            clean_stderr = self._clean(res.stderr.strip(), tool=tool, extra_secrets=extra_secrets)
            ok = res.returncode == 0
            return DriverOutput(
                ok=ok,
                output=clean_stdout,
                snapshot=clean_stdout if ok and tool == "browser_snapshot" else None,
                error_code=None if ok else "DRIVER_NONZERO_EXIT",
                error_message=None if ok else (clean_stderr or f"agent-browser exited with code {res.returncode}"),
            )

        raw_snapshot = parsed.get("snapshot") or parsed.get("delta")
        error_msg = parsed.get("error") or parsed.get("error_message")
        raw_output = str(parsed.get("output") or parsed.get("text") or parsed.get("content") or "")
        return DriverOutput(
            ok=bool(parsed.get("ok", res.returncode == 0)),
            output=self._clean(raw_output, tool=tool, extra_secrets=extra_secrets),
            url=self._clean(str(parsed.get("url") or ""), tool=tool, extra_secrets=extra_secrets),
            title=self._clean(str(parsed.get("title") or ""), tool=tool, extra_secrets=extra_secrets),
            navigated=bool(parsed.get("navigated", False)),
            snapshot=self._clean(str(raw_snapshot), tool=tool, extra_secrets=extra_secrets)
            if raw_snapshot is not None
            else None,
            console_errors=self._clean_tuple(
                parsed.get("console_errors") or parsed.get("consoleErrors"), tool=tool, extra_secrets=extra_secrets
            ),
            dialogs=self._clean_tuple(
                parsed.get("dialogs") or parsed.get("popups"), tool=tool, extra_secrets=extra_secrets
            ),
            downloads=self._clean_tuple(parsed.get("downloads"), tool=tool, extra_secrets=extra_secrets),
            new_tab_ids=str_tuple(parsed.get("new_tab_ids") or parsed.get("newTabs")),
            blocked_print=bool(parsed.get("blocked_print") or parsed.get("blockedPrint") or False),
            signals=extract_signals(parsed),
            error_code=str(parsed["error_code"]) if parsed.get("error_code") else None,
            error_message=self._clean(str(error_msg), tool=tool, extra_secrets=extra_secrets) if error_msg else None,
        )

    def _parse_batch_entry(
        self,
        idx: int,
        entry: Mapping[str, Any],
        *,
        extra_secrets: Sequence[str],
    ) -> DriverBatchStepOutput:
        raw_snap = entry.get("snapshot") or entry.get("delta")
        err_msg = entry.get("error") or entry.get("error_message")
        tool = "browser_batch"
        return DriverBatchStepOutput(
            index=int(entry.get("index", idx)),
            ok=bool(entry.get("ok", True)),
            output=self._clean(
                str(entry.get("output") or entry.get("text") or ""), tool=tool, extra_secrets=extra_secrets
            ),
            url=self._clean(str(entry.get("url") or ""), tool=tool, extra_secrets=extra_secrets),
            title=self._clean(str(entry.get("title") or ""), tool=tool, extra_secrets=extra_secrets),
            navigated=bool(entry.get("navigated", False)),
            snapshot=self._clean(str(raw_snap), tool=tool, extra_secrets=extra_secrets)
            if raw_snap is not None
            else None,
            console_errors=self._clean_tuple(
                entry.get("console_errors") or entry.get("consoleErrors"), tool=tool, extra_secrets=extra_secrets
            ),
            dialogs=self._clean_tuple(
                entry.get("dialogs") or entry.get("popups"), tool=tool, extra_secrets=extra_secrets
            ),
            downloads=self._clean_tuple(entry.get("downloads"), tool=tool, extra_secrets=extra_secrets),
            blocked_print=bool(entry.get("blocked_print") or entry.get("blockedPrint") or False),
            signals=extract_signals(entry),
            error_code=str(entry["error_code"]) if entry.get("error_code") else None,
            error_message=self._clean(str(err_msg), tool=tool, extra_secrets=extra_secrets) if err_msg else None,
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

        log.debug(
            "执行 agent-browser 动作",
            event_name="browser_driver_action",
            action=req.action,
            mode="cdp" if cdp_ws_url else "headless",
            has_secret=resolved_secret is not None,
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
        parsed = parse_json_payload(res.stdout)

        if parsed is not None and isinstance(parsed.get("results"), list):
            raw_list = cast(list[object], parsed["results"])
            return [
                self._parse_batch_entry(idx, cast(Mapping[str, Any], item), extra_secrets=extra_secrets)
                for idx, item in enumerate(raw_list)
                if isinstance(item, Mapping)
            ]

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
