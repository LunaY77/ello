# pyright: strict
"""Git 只读子命令规则与受控 `ello` 宿主原语（L0 自动放行）判定模块。"""

from __future__ import annotations

import os
import shutil
import sys
from collections.abc import Sequence
from pathlib import Path

from .models import PermissionPolicy
from .shell_lexer import ParsedCommand

_SAFE_GIT_GLOBAL_BOOL_FLAGS: frozenset[str] = frozenset(
    {
        "-P",
        "--no-pager",
        "--literal-pathspecs",
        "--glob-pathspecs",
        "--noglob-pathspecs",
        "--icase-pathspecs",
        "--no-optional-locks",
    }
)
_DANGEROUS_GIT_SUBCOMMAND_FLAGS: frozenset[str] = frozenset({"--output", "--ext-diff", "--textconv", "--exec"})
_SAFE_GIT_SUBCOMMANDS: frozenset[str] = frozenset(
    {
        "status",
        "diff",
        "log",
        "show",
        "rev-parse",
        "rev-list",
        "ls-files",
        "ls-tree",
        "grep",
        "blame",
        "shortlog",
        "describe",
        "check-ignore",
        "merge-base",
        "name-rev",
    }
)
_SAFE_GIT_BRANCH_FLAGS: frozenset[str] = frozenset(
    {
        "-a",
        "--all",
        "-r",
        "--remotes",
        "-v",
        "-vv",
        "--verbose",
        "--list",
        "--show-current",
        "--merged",
        "--no-merged",
        "--contains",
        "--no-contains",
    }
)

_SAFE_ELLO_HOST_SUBCOMMANDS: frozenset[str] = frozenset({"memory", "ask", "mail", "swarm", "items", "worktree", "bot"})
_SAFE_ELLO_MEMORY_ACTIONS: frozenset[str] = frozenset({"search", "read", "write", "--help", "-h"})
_SAFE_ELLO_BOT_ACTIONS: frozenset[str] = frozenset({"create", "--help", "-h"})
_DANGEROUS_ELLO_FLAGS: frozenset[str] = frozenset(
    {
        "-o",
        "-f",
        "--output",
        "--file",
        "--config",
        "--env",
        "--exec",
        "--shell",
        "--eval",
        "--cmd",
        "--command",
        "--bridge-url",
        "--token",
        "--run-token",
        "--api-token",
    }
)


def _scan_git_global_flags(args: Sequence[str]) -> tuple[int, bool, str | None]:
    """采用严格白名单扫描 git 子命令前的全局选项，拒绝贴合 `-c...` 及所有非白名单全局选项。"""
    idx = 0
    while idx < len(args) and args[idx].startswith("-"):
        flag = args[idx]
        if flag in {"--version", "--help"}:
            return -1, True, None
        if flag in _SAFE_GIT_GLOBAL_BOOL_FLAGS:
            idx += 1
            continue
        if flag == "-C":
            if idx + 1 >= len(args):
                return idx, False, "Git '-C' option missing path argument."
            idx += 2
            continue
        if flag.startswith("-C") and len(flag) > 2:
            idx += 1
            continue
        return idx, False, f"Git global flag '{flag}' requires L2 approval."
    return idx, True, None


def _check_git_branch_args(rest: Sequence[str]) -> tuple[bool, str | None]:
    for arg in rest:
        if not (arg.startswith("--sort=") or arg.startswith("--format=") or arg in _SAFE_GIT_BRANCH_FLAGS):
            return False, f"Git branch argument '{arg}' may mutate branches and requires L2 approval."
    return True, None


def _check_git_subcommand(sub: str, rest: Sequence[str]) -> tuple[bool, str | None]:
    if sub in _SAFE_GIT_SUBCOMMANDS:
        return True, None
    if sub == "branch":
        return _check_git_branch_args(rest)
    if sub == "tag":
        is_list = not rest or all(arg in {"-l", "--list"} or arg.startswith("--sort=") for arg in rest)
        return (True, None) if is_list else (False, "Mutating git tag command requires L2 approval.")
    if sub == "stash":
        return (True, None) if (rest and rest[0] in {"list", "show"}) else (False, "Mutating git stash requires L2.")
    if sub == "remote":
        is_ro = not rest or rest[0] in {"-v", "--verbose", "show", "get-url"}
        return (True, None) if is_ro else (False, "Mutating git remote command requires L2 approval.")
    return False, f"Git subcommand '{sub}' requires L2 approval."


def is_safe_git_command(args: Sequence[str]) -> tuple[bool, str | None]:
    """校验 git 子命令与参数是否属于只读安全集合。"""
    idx, ok, err = _scan_git_global_flags(args)
    if not ok:
        return False, err
    if idx == -1:
        return True, None
    if idx >= len(args):
        return False, "Bare git invocation requires L2 approval."
    sub = args[idx]
    rest = args[idx + 1 :]
    dangerous = next((a for a in rest if a.split("=", 1)[0] in _DANGEROUS_GIT_SUBCOMMAND_FLAGS), None)
    if dangerous is not None:
        return False, f"Git flag '{dangerous}' may write files or execute external commands and requires L2 approval."
    return _check_git_subcommand(sub, rest)


def _trusted_host_ello_paths(policy: PermissionPolicy | None) -> frozenset[str]:
    """收集当前受信任的宿主 `ello` 可执行文件真实路径集合（兼容 Windows `.exe`/`.cmd` 与大小写归一化）。"""
    candidates: set[str] = set()
    bin_names = ("ello", "ello.exe", "ello.cmd") if sys.platform == "win32" else ("ello",)
    py_dir = Path(sys.executable).resolve().parent
    for name in bin_names:
        candidates.add(os.path.normcase(os.path.realpath(str(py_dir / name))))
    which_ello = shutil.which("ello")
    if which_ello:
        candidates.add(os.path.normcase(os.path.realpath(which_ello)))
    if policy is not None and policy.ello_home is not None:
        home_bin_dir = policy.ello_home / "run" / "bin"
        for name in bin_names:
            candidates.add(os.path.normcase(os.path.realpath(str(home_bin_dir / name))))
    return frozenset(candidates)


def _is_controlled_ello_executable(raw_argv0: str, policy: PermissionPolicy | None) -> bool:
    """校验 argv[0] 是否指向受控的本机 `ello` 宿主原语入口。"""
    allowed_names = {"ello", "ello.exe", "ello.cmd"} if sys.platform == "win32" else {"ello"}
    normalized_bare = raw_argv0.lower() if sys.platform == "win32" else raw_argv0
    if normalized_bare in allowed_names:
        return True
    if not raw_argv0 or ("/" not in raw_argv0 and "\\" not in raw_argv0):
        return False
    candidate = Path(raw_argv0)
    candidate_name = candidate.name.lower() if sys.platform == "win32" else candidate.name
    if not candidate.is_absolute() or candidate_name not in allowed_names:
        return False
    return os.path.normcase(os.path.realpath(raw_argv0)) in _trusted_host_ello_paths(policy)


def _has_dangerous_ello_flag(args: Sequence[str]) -> bool:
    """检查 `ello` 宿主原语参数中是否包含禁止的凭据覆盖或文件写入选项。"""
    for arg in args:
        flag_name = arg.split("=", 1)[0]
        if flag_name in _DANGEROUS_ELLO_FLAGS:
            return True
        if len(arg) > 2 and arg[0] == "-" and not arg.startswith("--") and arg[1] in {"o", "f"}:
            return True
    return False


def is_safe_ello_host_primitive(
    parsed_cmds: Sequence[ParsedCommand],
    operators: Sequence[str],
    has_subshell: bool,
    policy: PermissionPolicy | None,
) -> bool:
    """判定命令是否为严格受控的单一 `ello memory|ask|mail|swarm` 宿主原语（L0 自动放行）。"""
    if len(parsed_cmds) != 1 or operators or has_subshell:
        return False
    cmd = parsed_cmds[0]
    if (
        cmd.in_subshell
        or cmd.env_assignments
        or cmd.redirections
        or cmd.has_cmd_sub
        or cmd.has_var_exp
        or cmd.has_proc_sub
        or cmd.embedded_snippets
    ):
        return False
    if len(cmd.argv) < 2 or not _is_controlled_ello_executable(cmd.argv[0], policy):
        return False
    subcommand = cmd.argv[1]
    if subcommand not in _SAFE_ELLO_HOST_SUBCOMMANDS:
        return False
    rest = cmd.argv[2:]
    if subcommand == "memory" and (not rest or rest[0] not in _SAFE_ELLO_MEMORY_ACTIONS):
        return False
    if subcommand == "bot" and (not rest or rest[0] not in _SAFE_ELLO_BOT_ACTIONS):
        return False
    return not _has_dangerous_ello_flag(rest)


__all__ = [
    "is_safe_ello_host_primitive",
    "is_safe_git_command",
]
