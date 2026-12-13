# pyright: strict
"""POSIX Shell 命令安全规则集：白名单子命令评估、L3 凭据 CLI 拦截、包装器解包与宿主原语判定。"""

from __future__ import annotations

import base64
import os
import re
import shlex
import sys
from collections.abc import Sequence
from pathlib import Path

from .models import PermissionPolicy
from .paths import has_explicit_ntfs_ads_type, has_ntfs_ads_syntax
from .shell_host_rules import is_safe_ello_host_primitive, is_safe_git_command
from .shell_lexer import ENV_ASSIGN_RE, ParsedCommand

_SUB_TOKEN_RE = re.compile(r"[^\s'\"`;|&<>()]+")

_WINDOWS_EXE_SUFFIXES: tuple[str, ...] = (".exe", ".cmd", ".bat", ".com")

WRAPPER_EXECUTABLES: frozenset[str] = frozenset(
    {
        "sh",
        "bash",
        "zsh",
        "dash",
        "fish",
        "ksh",
        "csh",
        "tcsh",
        "cmd",
        "powershell",
        "pwsh",
        "eval",
        "exec",
        "source",
        ".",
        "env",
        "xargs",
        "command",
        "builtin",
        "nohup",
        "sudo",
        "su",
        "doas",
        "time",
        "nice",
        "timeout",
        "stdbuf",
        "ionice",
    }
)


def normalize_executable_name(raw_argv0: str) -> str:
    """提取可执行基名并做跨平台归一化（剥离路径前缀与 Windows `.exe`/`.cmd`/`.bat`/`.com` 后缀及大小写）。"""
    base = raw_argv0.replace("\\", "/").rsplit("/", 1)[-1]
    lower = base.lower()
    for suffix in _WINDOWS_EXE_SUFFIXES:
        if lower.endswith(suffix) and len(lower) > len(suffix):
            return lower[: -len(suffix)]
    if sys.platform == "win32":
        return lower
    return base


_L3_CLI_EXECUTABLES: frozenset[str] = frozenset(
    {
        "tccutil",
        "keepassxc-cli",
        "secret-tool",
        "kwallet-query",
    }
)

_L3_SECURITY_SUBCOMMANDS: frozenset[str] = frozenset(
    {
        "find-generic-password",
        "find-internet-password",
        "dump-keychain",
        "export",
        "delete-generic-password",
        "delete-internet-password",
        "unlock-keychain",
        "show-keychain-info",
    }
)

_L3_VAULT_CLIS: dict[str, frozenset[str]] = {
    "op": frozenset({"item", "read", "inject", "run", "signin", "vault", "document"}),
    "bw": frozenset({"get", "list", "unlock", "export", "encode", "sync"}),
}

_SAFE_READONLY_EXECUTABLES: frozenset[str] = frozenset(
    {
        "ls",
        "pwd",
        "wc",
        "head",
        "tail",
        "cat",
        "nl",
        "stat",
        "file",
        "which",
        "type",
        "dirname",
        "basename",
        "realpath",
        "readlink",
        "uname",
        "id",
        "whoami",
        "echo",
        "printf",
        "true",
        "false",
        "test",
        "[",
        "grep",
        "egrep",
        "fgrep",
        "ag",
        "diff",
        "cmp",
        "comm",
        "uniq",
        "cut",
        "tr",
        "jq",
        "du",
        "df",
        "ps",
        "pytest",
        "pyright",
        "mypy",
        "tsc",
        "vitest",
        "jest",
    }
)

_DANGEROUS_RG_FLAGS: frozenset[str] = frozenset({"--pre", "--pre-glob"})
_DANGEROUS_FD_FLAGS: frozenset[str] = frozenset({"-x", "-X", "--exec", "--exec-batch"})
_DANGEROUS_FIND_FLAGS: frozenset[str] = frozenset(
    {"-exec", "-execdir", "-ok", "-okdir", "-delete", "-fls", "-fprint", "-fprint0", "-fprintf"}
)
_ATTACHED_PATH_SHORT_FLAGS: frozenset[str] = frozenset({"C", "f", "F", "o", "O", "I", "a"})
_WRAPPER_VALUE_FLAGS: dict[str, frozenset[str]] = {
    "env": frozenset({"-u", "-C", "-P", "-S", "--unset", "--chdir", "--split-string"}),
    "exec": frozenset({"-a"}),
    "sudo": frozenset({"-u", "-g", "-C", "-h", "-p", "-r", "-t", "-T", "-U", "-D", "-R"}),
    "doas": frozenset({"-u", "-C"}),
    "xargs": frozenset({"-I", "-J", "-L", "-n", "-P", "-s", "-d", "-E", "-a"}),
    "timeout": frozenset({"-k", "-s", "--kill-after", "--signal"}),
    "nice": frozenset({"-n"}),
    "stdbuf": frozenset({"-i", "-o", "-e"}),
    "ionice": frozenset({"-c", "-n", "-p", "-P", "-u"}),
}
_WRAPPER_SKIP_ENV_ASSIGN: frozenset[str] = frozenset({"env", "sudo"})


def _is_safe_ruff_command(args: Sequence[str]) -> tuple[bool, str | None]:
    """校验 ruff 调用是否仅执行只读检查而不触发 `--fix` 写文件。"""
    if not args:
        return False, "Bare ruff invocation requires L2 approval."
    sub, rest = args[0], args[1:]
    if sub == "check":
        if any(flag in {"--fix", "--unsafe-fixes", "--fix-only"} for flag in rest):
            return False, "Mutating ruff --fix requires L2 approval."
        return True, None
    if sub == "format" and "--check" in rest:
        return True, None
    if sub in {"--version", "version"}:
        return True, None
    return False, f"ruff subcommand '{sub}' requires L2 approval."


def _is_safe_pkg_runner(exe: str, args: Sequence[str], extra_safe: frozenset[str]) -> tuple[bool, str | None]:
    """评估 uv / cargo / go / pnpm / npm / yarn 等构建与测试工具的安全子命令。"""
    if exe == "uv":
        if len(args) >= 2 and args[0] == "run":
            return evaluate_executable(Path(args[1]).name, args[2:], extra_safe)
        if args and args[0] in {"--version", "version"}:
            return True, None
        if len(args) >= 2 and args[0] == "pip" and args[1] == "list":
            return True, None
        return False, "uv subcommand requires L2 approval."
    if exe == "cargo":
        is_safe = bool(args) and args[0] in {"test", "check", "clippy", "metadata", "--version"}
        return (True, None) if is_safe else (False, "cargo subcommand requires L2 approval.")
    if exe == "go":
        is_safe = bool(args) and args[0] in {"test", "vet", "version", "list"}
        return (True, None) if is_safe else (False, "go subcommand requires L2 approval.")
    if exe in {"pnpm", "npm", "yarn"}:
        is_direct = bool(args) and args[0] in {"test", "list", "--version"}
        is_safe_run = len(args) >= 2 and args[0] == "run" and args[1] in {"test", "lint", "typecheck", "check"}
        return (True, None) if (is_direct or is_safe_run) else (False, f"{exe} subcommand requires L2 approval.")
    return False, f"Command '{exe}' is not in the L1 safe allowlist."


def _evaluate_special_executable(exe: str, args: Sequence[str]) -> tuple[bool, str | None] | None:
    """对需检查危险参数（如 find -exec / rg --pre / sort -o）的常见工具做专项判定。"""
    if exe == "git":
        return is_safe_git_command(args)
    if exe == "find":
        bad = next((a for a in args if a in _DANGEROUS_FIND_FLAGS), None)
        return (False, f"Dangerous find flag '{bad}' requires L2 approval.") if bad else (True, None)
    if exe == "rg":
        bad = next((a for a in args if a.split("=", 1)[0] in _DANGEROUS_RG_FLAGS), None)
        return (
            (False, f"Dangerous ripgrep flag '{bad}' can execute arbitrary programs and requires L2 approval.")
            if bad
            else (True, None)
        )
    if exe == "fd":
        bad = next((a for a in args if a.split("=", 1)[0] in _DANGEROUS_FD_FLAGS), None)
        return (
            (False, f"Dangerous fd flag '{bad}' executes external commands and requires L2 approval.")
            if bad
            else (True, None)
        )
    if exe == "tree":
        bad = next((a for a in args if a == "-o" or a.startswith("-o")), None)
        return (False, "tree with output file flag requires L2 approval.") if bad else (True, None)
    if exe == "date":
        bad = next(
            (a for a in args if a.split("=", 1)[0] in {"-s", "--set"} or (a.startswith("-s") and len(a) > 2)),
            None,
        )
        return (False, "Mutating date --set requires L2 approval.") if bad else (True, None)
    if exe == "sort":
        bad = next((a for a in args if a.startswith("-o") or a == "--output" or a.startswith("--output=")), None)
        return (False, "sort with output file flag requires L2 approval.") if bad else (True, None)
    if exe == "ruff":
        return _is_safe_ruff_command(args)
    if exe == "eslint":
        bad = next((a for a in args if a == "--fix" or a.startswith("--fix-")), None)
        return (False, "Mutating eslint --fix requires L2 approval.") if bad else (True, None)
    return None


def evaluate_executable(exe: str, args: Sequence[str], extra_safe: frozenset[str]) -> tuple[bool, str | None]:
    """评估单条可执行命令是否满足 L1 安全白名单。"""
    if exe in WRAPPER_EXECUTABLES:
        return False, f"Shell wrapper/exec command '{exe}' requires L2 approval."
    if exe in _SAFE_READONLY_EXECUTABLES or exe in extra_safe:
        return True, None
    special = _evaluate_special_executable(exe, args)
    if special is not None:
        return special
    if exe in {"uv", "cargo", "go", "pnpm", "npm", "yarn"}:
        return _is_safe_pkg_runner(exe, args, extra_safe)
    return False, f"Command '{exe}' is not in the L1 safe allowlist."


def is_l3_shell_command(exe: str, args: Sequence[str]) -> str | None:
    """拦截密码管理器、钥匙串与系统隐私数据库 CLI（跨平台归一化 Windows 大小写及 `.exe`/`.cmd`/`.bat`/`.com` 后缀）。"""
    norm_exe = normalize_executable_name(exe)
    sub = args[0].lower() if args else ""
    if norm_exe in _L3_CLI_EXECUTABLES:
        return f"Hard-blocked L3 credential/privacy CLI '{norm_exe}'."
    if norm_exe == "security" and sub in _L3_SECURITY_SUBCOMMANDS:
        return f"Hard-blocked L3 macOS Keychain command 'security {sub}'."
    vault_subs = _L3_VAULT_CLIS.get(norm_exe)
    if vault_subs is not None and sub in vault_subs:
        return f"Hard-blocked L3 password manager CLI '{norm_exe} {sub}'."
    return None


def _looks_like_path(word: str, cwd: Path | None) -> bool:
    """启发式判断命令参数是否指向文件系统路径或敏感目标（兼容 Windows 路径、合法 ADS 与尾部点号）。"""
    if not word or word in {"-", "--"}:
        return False
    lower = word.lower()
    cleaned_base = lower.split(":", 1)[0].rstrip(". ")
    if (
        word.startswith(("/", "~", "./", "../", "\\", ".\\", "..\\"))
        or "/" in word
        or "\\" in word
        or (len(word) >= 2 and word[0].isalpha() and word[1] == ":")
        or word == ".."
        or cleaned_base in {".env", ".envrc", ".git"}
        or cleaned_base.startswith(".env.")
        or cleaned_base.endswith((".pem", ".key", ".p12", ".pfx", ".kdbx", ".keychain", ".keychain-db"))
        or "$ello_home" in lower
        or "${ello_home}" in lower
        or "ello.db" in lower
        or has_explicit_ntfs_ads_type(word)
    ):
        return True
    if not word.startswith("-") and cwd is not None:
        if os.path.lexists(os.path.join(str(cwd), word)):
            return True
        if ":" in word and has_ntfs_ads_syntax(word):
            prefix = word.split(":", 1)[0].rstrip(". ")
            if prefix and os.path.lexists(os.path.join(str(cwd), prefix)):
                return True
    return False


def _is_git_object_revspec(arg: str, cwd: Path | None) -> bool:
    """识别只读 `git` 参数中的 `<rev>:<path>` 对象引用（如 `origin/main:README.md`），避免误报为 NTFS ADS。"""
    if (
        arg.startswith("-")
        or "\\" in arg
        or ":" not in arg
        or ".." in arg
        or (len(arg) >= 2 and arg[0].isalpha() and arg[1] == ":")
        or has_explicit_ntfs_ads_type(arg)
    ):
        return False
    rev, obj_path = arg.split(":", 1)
    if not rev or not obj_path or obj_path.startswith(":"):
        return False
    if cwd is not None and os.path.lexists(os.path.join(str(cwd), rev)):
        return False
    rev_lower = rev.lower()
    rev_base = rev_lower.rsplit("/", 1)[-1].rstrip(". ")
    obj_lower = obj_path.lower()
    obj_base = obj_lower.rsplit("/", 1)[-1].rstrip(". ")
    return not (
        rev_base in {".env", ".envrc", ".git"}
        or rev_base.startswith(".env.")
        or "/.git/" in f"/{rev_lower}/"
        or "/.ssh/" in f"/{rev_lower}/"
        or "ello.db" in rev_lower
        or "ello.db" in obj_lower
        or obj_base in {".env", ".envrc"}
        or obj_base.startswith(".env.")
        or obj_base.endswith((".pem", ".key", ".p12", ".pfx", ".kdbx", ".keychain", ".keychain-db"))
    )


def _extract_arg_path_value(arg: str, cwd: Path | None) -> str | None:
    """提取参数中的路径部分，兼容 `--opt=path` 与紧贴短参 `-C/path`、`-f/path`。"""
    if arg.startswith("--") and "=" in arg:
        val = arg.split("=", 1)[1]
        return val if _looks_like_path(val, cwd) else None
    if len(arg) > 2 and arg[0] == "-" and not arg.startswith("--") and arg[1] in _ATTACHED_PATH_SHORT_FLAGS:
        attached = arg[2:]
        if _looks_like_path(attached, cwd):
            return attached
    return arg if _looks_like_path(arg, cwd) else None


def extract_candidate_paths(cmd: ParsedCommand, cwd: Path | None) -> list[tuple[str, bool]]:
    """提取子命令参数、重定向目标与内嵌替换片段中待校验的路径列表 `(path, is_write)`。"""
    candidates: list[tuple[str, bool]] = [
        (redir.target, redir.is_output)
        for redir in cmd.redirections
        if redir.operator not in {">&", "<&"} or not redir.target.isdigit()
    ]
    is_git_cmd = bool(cmd.argv) and normalize_executable_name(cmd.argv[0]) == "git"
    for arg in cmd.argv[1:]:
        if is_git_cmd and _is_git_object_revspec(arg, cwd):
            continue
        extracted = _extract_arg_path_value(arg, cwd)
        if extracted is not None:
            candidates.append((extracted, False))
    for snippet in cmd.embedded_snippets:
        candidates.extend((piece, False) for piece in _SUB_TOKEN_RE.findall(snippet) if _looks_like_path(piece, cwd))
    return candidates


def resolve_cwd_for_scan(policy: PermissionPolicy | None) -> Path | None:
    """解析路径存在性启发扫描使用的真实基准目录。"""
    if policy is None:
        return None
    if policy.cwd is not None:
        return Path(os.path.realpath(os.path.expanduser(str(policy.cwd))))
    if policy.allowed_roots:
        return Path(os.path.realpath(os.path.expanduser(str(policy.allowed_roots[0]))))
    return None


def _extract_env_split_string(args: Sequence[str], idx: int) -> tuple[str | None, int]:
    """提取 `env -S` 拆分字符串脚本参数。"""
    arg = args[idx]
    if arg == "-S" and idx + 1 < len(args):
        return args[idx + 1], idx + 2
    if arg.startswith("-S") and len(arg) > 2:
        return arg[2:], idx + 1
    if arg.startswith("--split-string="):
        return arg.split("=", 1)[1], idx + 1
    return None, idx


def _unwrap_wrapper_argv(exe: str, args: Sequence[str]) -> tuple[list[str], list[str]]:
    """剥离包装器前置选项与环境变量赋值，返回 `(wrapped_argv, extra_script_strings)`。"""
    value_flags = _WRAPPER_VALUE_FLAGS.get(exe, frozenset())
    skip_env = exe in _WRAPPER_SKIP_ENV_ASSIGN
    extra_scripts: list[str] = []
    idx = 0
    total = len(args)

    while idx < total:
        arg = args[idx]
        if arg == "--":
            idx += 1
            break
        if arg.startswith("-") and arg != "-":
            split_val, next_idx = _extract_env_split_string(args, idx) if exe == "env" else (None, idx)
            if split_val is not None:
                extra_scripts.append(split_val)
                idx = next_idx
                continue
            idx += 2 if arg in value_flags and idx + 1 < total else 1
            continue
        if skip_env and ENV_ASSIGN_RE.match(arg):
            idx += 1
            continue
        break

    if exe == "timeout" and idx < total and not args[idx].startswith("-"):
        idx += 1
    return list(args[idx:]), extra_scripts


def _extract_shell_dash_c(args: Sequence[str]) -> list[str]:
    """从 `sh/bash/zsh/su -c <script>` 提取内嵌命令文本。"""
    scripts: list[str] = []
    for idx, arg in enumerate(args):
        if arg.startswith("--command="):
            scripts.append(arg.split("=", 1)[1])
            continue
        is_c_flag = arg in {"-c", "--command"} or (arg.startswith("-") and not arg.startswith("--") and "c" in arg[1:])
        if is_c_flag and idx + 1 < len(args):
            scripts.append(args[idx + 1])
    return scripts


def _extract_cmd_nested_scripts(args: Sequence[str]) -> list[str]:
    """从 `cmd.exe /c <script>` 或 `/k <script>` 提取内嵌 Windows 命令文本。"""
    scripts: list[str] = []
    for idx, arg in enumerate(args):
        lower = arg.lower()
        if lower in {"/c", "/k"}:
            if idx + 1 < len(args):
                remainder = args[idx + 1 :]
                scripts.append(remainder[0] if len(remainder) == 1 else " ".join(remainder))
            break
        if lower.startswith(("/c", "/k")) and len(arg) > 2:
            tail = [arg[2:], *args[idx + 1 :]]
            scripts.append(" ".join(tail))
            break
    return scripts


def _decode_powershell_encoded_command(payload: str) -> str | None:
    """尝试按 UTF-16LE 解码 PowerShell `-EncodedCommand` Base64 载荷以便递归检测 L3 红线。"""
    try:
        raw = base64.b64decode(payload, validate=False)
        decoded = raw.decode("utf-16-le", errors="ignore").strip()
    except (ValueError, UnicodeError):
        return None
    return decoded or None


_PWSH_VALUE_FLAG_SPECS: tuple[tuple[str, str], ...] = (
    ("ex", "executionpolicy"),
    ("w", "windowstyle"),
    ("wo", "workingdirectory"),
    ("inp", "inputformat"),
    ("o", "outputformat"),
    ("v", "version"),
    ("con", "configurationname"),
    ("configurationf", "configurationfile"),
    ("se", "settingsfile"),
    ("cu", "custompipename"),
    ("ps", "psconsolefile"),
    ("encodeda", "encodedarguments"),
)
_PWSH_VALUE_FLAG_ALIASES: frozenset[str] = frozenset({"ep", "wd", "if", "of", "ea"})


def _split_powershell_flag(arg: str) -> tuple[str, str | None] | None:
    """解析 PowerShell 命令行选项名（兼容 `-`/`--`/`/` 前缀及 `=`/`:` 内联值），非选项返回 None。"""
    if arg in {"-", "--", "/"}:
        return None
    if arg.startswith("--"):
        body = arg[2:]
    elif arg.startswith("-") or (arg.startswith("/") and "/" not in arg[1:]):
        body = arg[1:]
    else:
        return None
    if not body:
        return None
    eq_pos = body.find("=")
    colon_pos = body.find(":")
    sep_positions = [pos for pos in (eq_pos, colon_pos) if pos != -1]
    if sep_positions:
        sep_idx = min(sep_positions)
        name = body[:sep_idx].lower()
        inline_val: str | None = body[sep_idx + 1 :]
    else:
        name = body.lower()
        inline_val = None
    if not name or not (name[0].isalpha() or name == "?"):
        return None
    return name, inline_val


def _is_pwsh_command_flag(name: str) -> bool:
    """判断选项名是否为 PowerShell `-Command` 及其合法前缀缩写（排除 `-ConfigurationName` 等无关开关）。"""
    return name == "cmd" or (bool(name) and "command".startswith(name))


def _is_pwsh_encoded_command_flag(name: str) -> bool:
    """判断选项名是否为 PowerShell `-EncodedCommand` 及其合法前缀缩写（排除 `-ExecutionPolicy` 等）。"""
    return name == "ec" or (bool(name) and "encodedcommand".startswith(name))


def _is_pwsh_file_flag(name: str) -> bool:
    """判断选项名是否为 PowerShell `-File` 及其合法前缀缩写。"""
    return bool(name) and "file".startswith(name)


def _is_pwsh_value_flag(name: str) -> bool:
    """判断选项名是否为消费后继单值的 PowerShell 选项，避免与 `-Interactive`/`-Sta` 等布尔开关混淆。"""
    if name in _PWSH_VALUE_FLAG_ALIASES:
        return True
    return any(
        name.startswith(min_prefix) and canonical.startswith(name) for min_prefix, canonical in _PWSH_VALUE_FLAG_SPECS
    )


def _join_powershell_tail(args: Sequence[str]) -> str:
    """拼接 PowerShell 剩余命令行实参为待递归分析的脚本文本。"""
    return args[0] if len(args) == 1 else " ".join(args)


def _extract_pwsh_explicit_script(
    flag_name: str,
    inline_val: str | None,
    tail: Sequence[str],
) -> tuple[bool, str | None]:
    """匹配 `-Command`/`-EncodedCommand`/`-File` 显式脚本开关，返回 `(should_stop, extracted_script)`。"""
    if _is_pwsh_command_flag(flag_name):
        if inline_val is not None:
            return True, inline_val or None
        return True, _join_powershell_tail(tail) if tail else None
    if _is_pwsh_encoded_command_flag(flag_name):
        payload = inline_val if inline_val is not None else (tail[0] if tail else None)
        return True, _decode_powershell_encoded_command(payload) if payload else None
    if _is_pwsh_file_flag(flag_name):
        return True, None
    return False, None


def _extract_powershell_nested_scripts(args: Sequence[str]) -> list[str]:
    """从 `powershell.exe` / `pwsh` 提取 `-Command`/`-EncodedCommand`（含前缀缩写）及隐式位置脚本参数。"""
    idx = 0
    total = len(args)

    while idx < total:
        arg = args[idx]
        if arg == "--":
            return [_join_powershell_tail(args[idx + 1 :])] if idx + 1 < total else []

        parsed_flag = _split_powershell_flag(arg)
        if parsed_flag is None:
            return [_join_powershell_tail(args[idx:])]

        flag_name, inline_val = parsed_flag
        should_stop, extracted = _extract_pwsh_explicit_script(flag_name, inline_val, args[idx + 1 :])
        if should_stop:
            return [extracted] if extracted else []

        idx += 2 if (inline_val is None and _is_pwsh_value_flag(flag_name) and idx + 1 < total) else 1

    return []


def extract_nested_scripts(cmd: ParsedCommand) -> list[str]:
    """提取 `eval`、`sh/bash -c`、`cmd /c`、`powershell/pwsh -Command` 及包装器内嵌的真实目标命令。"""
    nested = list(cmd.embedded_snippets)
    if not cmd.argv:
        return nested
    exe = normalize_executable_name(cmd.argv[0])
    args = cmd.argv[1:]
    if exe == "eval" and args:
        nested.append(" ".join(args))
        return nested
    if exe in {"sh", "bash", "zsh", "dash", "fish", "ksh", "su"}:
        nested.extend(_extract_shell_dash_c(args))
        return nested
    if exe == "cmd":
        nested.extend(_extract_cmd_nested_scripts(args))
        return nested
    if exe in {"powershell", "pwsh"}:
        nested.extend(_extract_powershell_nested_scripts(args))
        return nested
    if exe in WRAPPER_EXECUTABLES:
        wrapped_argv, extra_scripts = _unwrap_wrapper_argv(exe, args)
        nested.extend(extra_scripts)
        if wrapped_argv:
            nested.append(shlex.join(wrapped_argv))
    return nested


__all__ = [
    "WRAPPER_EXECUTABLES",
    "evaluate_executable",
    "extract_candidate_paths",
    "extract_nested_scripts",
    "is_l3_shell_command",
    "is_safe_ello_host_primitive",
    "normalize_executable_name",
    "resolve_cwd_for_scan",
]
