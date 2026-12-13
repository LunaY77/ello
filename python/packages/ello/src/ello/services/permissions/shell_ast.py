# pyright: strict
"""POSIX Shell Token/AST 安全分析器：编排词法解析、子命令评估、路径检查与递归嵌套分析。"""

from __future__ import annotations

import asyncio
from collections.abc import Sequence
from pathlib import Path

from .models import (
    PathCheckResult,
    PermissionPolicy,
    RiskLevel,
    ShellAnalysisResult,
    ShellSubcommandInfo,
    max_risk,
)
from .paths import inspect_path_sync
from .shell_lexer import ParsedCommand, ShellParseError, parse_tokens, tokenize_posix
from .shell_rules import (
    WRAPPER_EXECUTABLES,
    evaluate_executable,
    extract_candidate_paths,
    extract_nested_scripts,
    is_l3_shell_command,
    is_safe_ello_host_primitive,
    normalize_executable_name,
    resolve_cwd_for_scan,
)


class ShellCommandAnalyzer:
    """POSIX Shell Token/AST 安全分析器：拦截复合命令、命令替换、重定向与越界路径。"""

    def analyze(
        self,
        command: str,
        *,
        policy: PermissionPolicy | None = None,
        _depth: int = 0,
    ) -> ShellAnalysisResult:
        """同步解析并评估一条 Shell 命令的 AST 安全风险等级。"""
        if not command or not command.strip():
            return ShellAnalysisResult(
                raw_command=command,
                parse_error="Empty command.",
                risk_level=RiskLevel.L2,
                is_safe_l1=False,
                reasons=("Empty command escalates to L2 approval.",),
            )
        if "\x00" in command:
            return ShellAnalysisResult(
                raw_command=command,
                parse_error="Null byte in command.",
                risk_level=RiskLevel.L3,
                is_safe_l1=False,
                reasons=("Null byte in shell command is hard-blocked (L3).",),
            )

        try:
            tokens = tokenize_posix(command)
            parsed_cmds, operators, has_subshell = parse_tokens(tokens)
        except ShellParseError as exc:
            return ShellAnalysisResult(
                raw_command=command,
                parse_error=str(exc),
                risk_level=RiskLevel.L2,
                is_safe_l1=False,
                reasons=(f"Shell parse failure escalates to L2 approval: {exc}",),
            )

        if not parsed_cmds:
            return ShellAnalysisResult(
                raw_command=command,
                parse_error="No executable command found.",
                risk_level=RiskLevel.L2,
                is_safe_l1=False,
                reasons=("Command contains no executable subcommands.",),
            )

        return self._evaluate_ast(command, parsed_cmds, operators, has_subshell, policy, _depth=_depth)

    async def analyze_async(
        self,
        command: str,
        *,
        policy: PermissionPolicy | None = None,
    ) -> ShellAnalysisResult:
        """在异步线程池中执行 Shell AST 与路径 realpath 分析，不阻塞事件循环。"""
        return await asyncio.to_thread(self.analyze, command, policy=policy)

    def _evaluate_ast(
        self,
        raw_command: str,
        parsed_cmds: Sequence[ParsedCommand],
        operators: Sequence[str],
        has_subshell: bool,
        policy: PermissionPolicy | None,
        *,
        _depth: int = 0,
    ) -> ShellAnalysisResult:
        extra_safe: frozenset[str] = policy.extra_safe_commands if policy is not None else frozenset()
        scan_cwd = resolve_cwd_for_scan(policy)
        effective_policy = policy or PermissionPolicy()

        if is_safe_ello_host_primitive(parsed_cmds, operators, has_subshell, effective_policy):
            cmd = parsed_cmds[0]
            return ShellAnalysisResult(
                raw_command=raw_command,
                subcommands=(
                    ShellSubcommandInfo(
                        executable="ello",
                        argv=tuple(cmd.argv),
                        is_safe=True,
                        reason=None,
                    ),
                ),
                operators=(),
                risk_level=RiskLevel.L0,
                is_safe_l1=True,
                is_ello_host_primitive=True,
                reasons=(),
            )

        has_compound = len(parsed_cmds) > 1 or any(op in {"&&", "||", ";", "\n"} for op in operators)
        has_pipe = any(op in {"|", "|&"} for op in operators)
        has_background = any(op == "&" for op in operators)
        has_cmd_sub = any(c.has_cmd_sub for c in parsed_cmds)
        has_var_exp = any(c.has_var_exp for c in parsed_cmds)
        has_proc_sub = any(c.has_proc_sub for c in parsed_cmds)
        has_output_redir = any(r.is_output for c in parsed_cmds for r in c.redirections)
        has_any_redir = any(c.redirections for c in parsed_cmds)
        has_env_override = any(c.env_assignments for c in parsed_cmds)
        has_wrapper_exec = False

        reasons: list[str] = []
        subcommand_infos: list[ShellSubcommandInfo] = []
        referenced_paths: list[str] = []
        highest_risk = RiskLevel.L1

        self._collect_structural_reasons(
            reasons,
            has_subshell=has_subshell,
            has_cmd_sub=has_cmd_sub,
            has_var_exp=has_var_exp,
            has_proc_sub=has_proc_sub,
            has_any_redir=has_any_redir,
            has_background=has_background,
            has_env_override=has_env_override,
        )
        if reasons:
            highest_risk = RiskLevel.L2

        for cmd in parsed_cmds:
            info, cmd_risk, is_wrapper = self._evaluate_subcommand(cmd, extra_safe, reasons)
            subcommand_infos.append(info)
            highest_risk = max_risk(highest_risk, cmd_risk)
            has_wrapper_exec = has_wrapper_exec or is_wrapper
            highest_risk = self._check_command_paths(
                cmd,
                scan_cwd=scan_cwd,
                effective_policy=effective_policy,
                referenced_paths=referenced_paths,
                current_risk=highest_risk,
                reasons=reasons,
            )
            highest_risk = self._check_nested_scripts(
                cmd,
                effective_policy=effective_policy,
                depth=_depth,
                current_risk=highest_risk,
                reasons=reasons,
            )

        is_safe_l1 = highest_risk in {RiskLevel.L0, RiskLevel.L1}
        return ShellAnalysisResult(
            raw_command=raw_command,
            subcommands=tuple(subcommand_infos),
            operators=tuple(operators),
            has_compound=has_compound,
            has_pipe=has_pipe,
            has_subshell=has_subshell,
            has_command_substitution=has_cmd_sub,
            has_variable_expansion=has_var_exp,
            has_process_substitution=has_proc_sub,
            has_output_redirection=has_output_redir,
            has_background=has_background,
            has_env_override=has_env_override,
            has_wrapper_exec=has_wrapper_exec,
            referenced_paths=tuple(dict.fromkeys(referenced_paths)),
            risk_level=highest_risk,
            is_safe_l1=is_safe_l1,
            reasons=tuple(dict.fromkeys(reasons)),
        )

    def _check_command_paths(
        self,
        cmd: ParsedCommand,
        *,
        scan_cwd: Path | None,
        effective_policy: PermissionPolicy,
        referenced_paths: list[str],
        current_risk: RiskLevel,
        reasons: list[str],
    ) -> RiskLevel:
        """提取并检查单条子命令引用的全部路径与重定向目标。"""
        highest = current_risk
        for path_token, is_write in extract_candidate_paths(cmd, scan_cwd):
            referenced_paths.append(path_token)
            check = inspect_path_sync(path_token, effective_policy, is_write=is_write)
            highest = self._apply_path_check(check, highest, reasons)
        return highest

    def _check_nested_scripts(
        self,
        cmd: ParsedCommand,
        *,
        effective_policy: PermissionPolicy,
        depth: int,
        current_risk: RiskLevel,
        reasons: list[str],
    ) -> RiskLevel:
        """递归扫描 eval / sh -c / 包装器内嵌脚本以防 L3 红线被包裹绕过。"""
        if depth >= 5:
            return current_risk
        highest = current_risk
        for nested_script in extract_nested_scripts(cmd):
            nested_res = self.analyze(nested_script, policy=effective_policy, _depth=depth + 1)
            if nested_res.risk_level == RiskLevel.L3:
                highest = RiskLevel.L3
                reasons.extend(nested_res.reasons)
        return highest

    @staticmethod
    def _collect_structural_reasons(
        reasons: list[str],
        *,
        has_subshell: bool,
        has_cmd_sub: bool,
        has_var_exp: bool,
        has_proc_sub: bool,
        has_any_redir: bool,
        has_background: bool,
        has_env_override: bool,
    ) -> None:
        """汇总所有会导致升格 L2 的 Shell 语法结构特征。"""
        if has_subshell:
            reasons.append("Subshell/group execution requires L2 approval.")
        if has_cmd_sub:
            reasons.append("Command substitution ($() or backticks) requires L2 approval.")
        if has_var_exp:
            reasons.append("Shell variable/parameter expansion requires L2 approval.")
        if has_proc_sub:
            reasons.append("Process substitution (<() or >()) requires L2 approval.")
        if has_any_redir:
            reasons.append("Shell I/O redirection requires L2 approval.")
        if has_background:
            reasons.append("Background execution (&) requires L2 approval.")
        if has_env_override:
            reasons.append("Inline environment variable override requires L2 approval.")

    @staticmethod
    def _evaluate_subcommand(
        cmd: ParsedCommand,
        extra_safe: frozenset[str],
        reasons: list[str],
    ) -> tuple[ShellSubcommandInfo, RiskLevel, bool]:
        """评估单条子命令的可执行文件与参数安全等级。"""
        if not cmd.argv:
            reasons.append("Assignment-only or empty subcommand requires L2 approval.")
            return (
                ShellSubcommandInfo(
                    executable=None,
                    argv=(),
                    env_assignments=tuple(cmd.env_assignments),
                    redirections=tuple(cmd.redirections),
                    in_subshell=cmd.in_subshell,
                    is_safe=False,
                    reason="No executable in subcommand.",
                ),
                RiskLevel.L2,
                False,
            )

        exe = normalize_executable_name(cmd.argv[0])
        args = cmd.argv[1:]
        is_wrapper = exe in WRAPPER_EXECUTABLES

        l3_reason = is_l3_shell_command(exe, args)
        if l3_reason is not None:
            reasons.append(l3_reason)
            return (
                ShellSubcommandInfo(
                    executable=exe,
                    argv=tuple(cmd.argv),
                    env_assignments=tuple(cmd.env_assignments),
                    redirections=tuple(cmd.redirections),
                    in_subshell=cmd.in_subshell,
                    is_safe=False,
                    reason=l3_reason,
                ),
                RiskLevel.L3,
                is_wrapper,
            )

        safe, reason = evaluate_executable(exe, args, extra_safe)
        if not safe and reason:
            reasons.append(reason)
        return (
            ShellSubcommandInfo(
                executable=exe,
                argv=tuple(cmd.argv),
                env_assignments=tuple(cmd.env_assignments),
                redirections=tuple(cmd.redirections),
                in_subshell=cmd.in_subshell,
                is_safe=safe,
                reason=reason,
            ),
            RiskLevel.L1 if safe else RiskLevel.L2,
            is_wrapper,
        )

    @staticmethod
    def _apply_path_check(check: PathCheckResult, current: RiskLevel, reasons: list[str]) -> RiskLevel:
        """将路径检查结果合并至当前命令最高风险等级。"""
        if check.risk_level == RiskLevel.L3:
            reasons.append(check.reason)
            return RiskLevel.L3
        if check.risk_level == RiskLevel.L2:
            reasons.append(check.reason)
            return max_risk(current, RiskLevel.L2)
        return current


__all__ = ["ShellCommandAnalyzer"]
