# pyright: strict
"""POSIX Shell Token/AST 安全分析器：拆解复合命令、命令替换、重定向与越界路径。"""

from __future__ import annotations

import asyncio
import os
import re
import shlex
import shutil
import sys
from collections.abc import Sequence
from dataclasses import dataclass, field
from pathlib import Path

from .models import (
    PathCheckResult,
    PermissionPolicy,
    RiskLevel,
    ShellAnalysisResult,
    ShellRedirectionInfo,
    ShellSubcommandInfo,
    max_risk,
)
from .paths import inspect_path_sync

_ENV_ASSIGN_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=.*$")
_VAR_EXPANSION_RE = re.compile(r"\$(?:[A-Za-z_][A-Za-z0-9_]*|[0-9?*@#$\-!_]|\{|\()")
_SUB_TOKEN_RE = re.compile(r"[^\s'\"`;|&<>()]+")

_CONTROL_OPERATORS: frozenset[str] = frozenset({"&&", "||", ";", "|", "|&", "&", "\n"})
_OUTPUT_REDIR_OPS: frozenset[str] = frozenset({">", ">>", ">|", "&>", "&>>", "<>", ">&"})
_ALL_REDIR_OPS: frozenset[str] = _OUTPUT_REDIR_OPS | frozenset({"<", "<<", "<<-", "<<<", "<&"})

_WRAPPER_EXECUTABLES: frozenset[str] = frozenset(
    {
        "sh",
        "bash",
        "zsh",
        "dash",
        "fish",
        "ksh",
        "csh",
        "tcsh",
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

_DANGEROUS_GIT_SUBCOMMAND_FLAGS: frozenset[str] = frozenset(
    {
        "--output",
        "--ext-diff",
        "--textconv",
        "--exec",
    }
)

_DANGEROUS_RG_FLAGS: frozenset[str] = frozenset({"--pre", "--pre-glob"})

_DANGEROUS_FD_FLAGS: frozenset[str] = frozenset({"-x", "-X", "--exec", "--exec-batch"})

_DANGEROUS_FIND_FLAGS: frozenset[str] = frozenset(
    {
        "-exec",
        "-execdir",
        "-ok",
        "-okdir",
        "-delete",
        "-fls",
        "-fprint",
        "-fprint0",
        "-fprintf",
    }
)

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

_SAFE_ELLO_HOST_SUBCOMMANDS: frozenset[str] = frozenset({"memory", "ask", "mail", "swarm"})
_SAFE_ELLO_MEMORY_ACTIONS: frozenset[str] = frozenset({"search", "read", "write", "--help", "-h"})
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


class _ShellParseError(Exception):
    """Shell 词法或语法解析失败（一律保守升格为 L2 审批）。"""


def _str_list() -> list[str]:
    return []


def _redir_list() -> list[ShellRedirectionInfo]:
    return []


def _cmd_list() -> list[_ParsedCommand]:
    return []


@dataclass(slots=True)
class _Token:
    kind: str  # WORD | OP | REDIR | LPAREN | RPAREN
    value: str
    fd: str | None = None
    has_cmd_sub: bool = False
    has_var_exp: bool = False
    has_proc_sub: bool = False
    embedded_snippets: list[str] = field(default_factory=_str_list)


@dataclass(slots=True)
class _ParsedCommand:
    env_assignments: list[str] = field(default_factory=_str_list)
    argv: list[str] = field(default_factory=_str_list)
    redirections: list[ShellRedirectionInfo] = field(default_factory=_redir_list)
    in_subshell: bool = False
    has_cmd_sub: bool = False
    has_var_exp: bool = False
    has_proc_sub: bool = False
    embedded_snippets: list[str] = field(default_factory=_str_list)


def _skip_quoted_in_paren(src: str, idx: int, quote: str) -> int:
    """在括号扫描内跳过单/双引号段，返回闭合引号后索引。"""
    length = len(src)
    idx += 1
    while idx < length:
        ch = src[idx]
        if quote == '"' and ch == "\\" and idx + 1 < length:
            idx += 2
            continue
        if ch == quote:
            return idx + 1
        idx += 1
    raise _ShellParseError("Unclosed quote inside command/process substitution.")


def _scan_balanced_paren(src: str, start: int) -> tuple[str, int]:
    """扫描 `$(...)`、`(...)` 或 `<(...)` 的成对括号内部文本并返回右括号后索引。"""
    depth = 1
    idx = start
    length = len(src)
    while idx < length and depth > 0:
        ch = src[idx]
        if ch == "\\" and idx + 1 < length:
            idx += 2
            continue
        if ch in {"'", '"'}:
            idx = _skip_quoted_in_paren(src, idx, ch)
            continue
        if ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
            if depth == 0:
                return src[start:idx], idx + 1
        idx += 1
    raise _ShellParseError("Unclosed command/process substitution parenthesis.")


def _scan_backticks(src: str, start: int) -> tuple[str, int]:
    """扫描反引号命令替换 `` `...` `` 内部文本并返回闭合反引号后索引。"""
    idx = start
    length = len(src)
    buf: list[str] = []
    while idx < length:
        ch = src[idx]
        if ch == "\\" and idx + 1 < length:
            buf.append(src[idx + 1])
            idx += 2
            continue
        if ch == "`":
            return "".join(buf), idx + 1
        buf.append(ch)
        idx += 1
    raise _ShellParseError("Unclosed backtick command substitution.")


def _scan_double_quote(src: str, start: int, tok: _Token, out: list[str]) -> int:
    """扫描双引号段，识别内部的命令替换与变量展开。"""
    idx = start
    length = len(src)
    while idx < length:
        ch = src[idx]
        if ch == '"':
            return idx + 1
        if ch == "\\" and idx + 1 < length:
            nxt = src[idx + 1]
            if nxt == "\n":
                idx += 2
                continue
            out.append(nxt if nxt in {'"', "\\", "$", "`"} else ch + nxt)
            idx += 2
            continue
        if ch == "`":
            snippet, idx = _scan_backticks(src, idx + 1)
            tok.has_cmd_sub = True
            tok.embedded_snippets.append(snippet)
            out.append(f"`{snippet}`")
            continue
        if ch == "$" and idx + 1 < length and src[idx + 1] == "(":
            snippet, idx = _scan_balanced_paren(src, idx + 2)
            tok.has_cmd_sub = True
            tok.embedded_snippets.append(snippet)
            out.append(f"$({snippet})")
            continue
        if ch == "$" and _VAR_EXPANSION_RE.match(src, idx):
            tok.has_var_exp = True
        out.append(ch)
        idx += 1
    raise _ShellParseError("Unclosed double quote.")


def _scan_single_quote(src: str, start: int, out: list[str]) -> int:
    """扫描单引号字面量段（内部不发生任何展开）。"""
    end = src.find("'", start)
    if end == -1:
        raise _ShellParseError("Unclosed single quote.")
    out.append(src[start:end])
    return end + 1


def _match_operator(src: str, idx: int) -> tuple[str, str] | None:
    """按最长前缀匹配控制或重定向操作符，返回 `(token_kind, op)`。"""
    for size in (3, 2, 1):
        cand = src[idx : idx + size]
        if len(cand) < size:
            continue
        if cand in _ALL_REDIR_OPS:
            return ("REDIR", cand)
        if cand in _CONTROL_OPERATORS:
            return ("OP", cand)
    if src[idx] == "(":
        return ("LPAREN", "(")
    if src[idx] == ")":
        return ("RPAREN", ")")
    return None


def _scan_dollar_in_word(src: str, idx: int, tok: _Token, out: list[str]) -> int:
    """处理词元中的 `$` 开头结构（`$(...)`、`$ '...'`、`$VAR`）。"""
    nxt = src[idx + 1] if idx + 1 < len(src) else ""
    if nxt == "(":
        snippet, next_idx = _scan_balanced_paren(src, idx + 2)
        tok.has_cmd_sub = True
        tok.embedded_snippets.append(snippet)
        out.append(f"$({snippet})")
        return next_idx
    if nxt == "'":
        tok.has_var_exp = True
        return _scan_single_quote(src, idx + 2, out)
    if _VAR_EXPANSION_RE.match(src, idx):
        tok.has_var_exp = True
    out.append("$")
    return idx + 1


def _scan_special_word_char(src: str, idx: int, tok: _Token, out: list[str]) -> int:
    """处理词元内的引号、转义、反引号与 `$` 特殊字符，返回下一位置索引。"""
    ch = src[idx]
    if ch == "'":
        return _scan_single_quote(src, idx + 1, out)
    if ch == '"':
        return _scan_double_quote(src, idx + 1, tok, out)
    if ch == "\\":
        if idx + 1 >= len(src):
            raise _ShellParseError("Trailing escape backslash.")
        if src[idx + 1] != "\n":
            out.append(src[idx + 1])
        return idx + 2
    if ch == "`":
        snippet, next_idx = _scan_backticks(src, idx + 1)
        tok.has_cmd_sub = True
        tok.embedded_snippets.append(snippet)
        out.append(f"`{snippet}`")
        return next_idx
    if ch == "$":
        return _scan_dollar_in_word(src, idx, tok, out)
    out.append(ch)
    return idx + 1


def _scan_word(src: str, start: int) -> tuple[_Token, int]:
    """扫描单个 Shell 词元，同时追踪引号、替换与变量展开。"""
    idx = start
    length = len(src)
    out: list[str] = []
    tok = _Token(kind="WORD", value="")

    while idx < length:
        ch = src[idx]
        if ch in {" ", "\t", "\r"}:
            break
        if ch in {"<", ">"} and idx + 1 < length and src[idx + 1] == "(":
            snippet, idx = _scan_balanced_paren(src, idx + 2)
            tok.has_proc_sub = True
            tok.embedded_snippets.append(snippet)
            out.append(f"{ch}({snippet})")
            continue
        if _match_operator(src, idx) is not None:
            break
        idx = _scan_special_word_char(src, idx, tok, out)

    tok.value = "".join(out)
    return tok, idx


def _tokenize_posix(command: str) -> list[_Token]:
    """将 POSIX Shell 命令串扫描为结构化 Token 流。"""
    tokens: list[_Token] = []
    idx = 0
    length = len(command)

    while idx < length:
        ch = command[idx]
        if ch in {" ", "\t", "\r"}:
            idx += 1
            continue
        if ch == "#" and (idx == 0 or command[idx - 1] in {" ", "\t", "\r", "\n", ";", "|", "&", "("}):
            nl = command.find("\n", idx)
            idx = length if nl == -1 else nl
            continue
        if ch in {"<", ">"} and idx + 1 < length and command[idx + 1] == "(":
            tok, idx = _scan_word(command, idx)
            tokens.append(tok)
            continue
        if ch.isdigit():
            digit_end = idx
            while digit_end < length and command[digit_end].isdigit():
                digit_end += 1
            if digit_end < length and command[digit_end] in {"<", ">"}:
                matched = _match_operator(command, digit_end)
                if matched is not None and matched[0] == "REDIR":
                    tokens.append(_Token(kind="REDIR", value=matched[1], fd=command[idx:digit_end]))
                    idx = digit_end + len(matched[1])
                    continue
        matched = _match_operator(command, idx)
        if matched is not None:
            tokens.append(_Token(kind=matched[0], value=matched[1]))
            idx += len(matched[1])
            continue
        tok, idx = _scan_word(command, idx)
        tokens.append(tok)

    return tokens


def _append_word_to_command(current: _ParsedCommand, tok: _Token) -> bool:
    """将普通词元追加到当前命令，返回是否进入花括号子组。"""
    _merge_word_flags(current, tok)
    if not current.argv and _ENV_ASSIGN_RE.match(tok.value):
        current.env_assignments.append(tok.value)
        return False
    is_group = tok.value in {"{", "}"} and not current.argv
    if is_group:
        current.in_subshell = True
    current.argv.append(tok.value)
    return is_group


def _consume_redirection(current: _ParsedCommand, tokens: Sequence[_Token], idx: int) -> int:
    tok = tokens[idx]
    if idx + 1 >= len(tokens) or tokens[idx + 1].kind != "WORD":
        raise _ShellParseError(f"Redirection '{tok.value}' missing target word.")
    target_tok = tokens[idx + 1]
    _merge_word_flags(current, target_tok)
    current.redirections.append(
        ShellRedirectionInfo(
            operator=tok.value,
            fd=tok.fd,
            target=target_tok.value,
            is_output=tok.value in _OUTPUT_REDIR_OPS,
        )
    )
    return idx + 2


@dataclass(slots=True)
class _ParserState:
    commands: list[_ParsedCommand] = field(default_factory=_cmd_list)
    operators: list[str] = field(default_factory=_str_list)
    subshell_depth: int = 0
    has_subshell: bool = False
    current: _ParsedCommand | None = None

    def flush_command(self) -> None:
        if self.current is not None:
            self.commands.append(self.current)
            self.current = None

    def ensure_command(self) -> _ParsedCommand:
        if self.current is None:
            self.current = _ParsedCommand(in_subshell=self.subshell_depth > 0)
        return self.current


def _parse_tokens(tokens: Sequence[_Token]) -> tuple[list[_ParsedCommand], list[str], bool]:
    """将 Token 流解析为简单命令列表、连接操作符与是否出现子 Shell。"""
    state = _ParserState()
    idx = 0
    total = len(tokens)
    while idx < total:
        tok = tokens[idx]
        if tok.kind in {"LPAREN", "RPAREN"}:
            state.subshell_depth += 1 if tok.kind == "LPAREN" else -1
            if state.subshell_depth < 0:
                raise _ShellParseError("Unmatched closing parenthesis ')'.")
            state.has_subshell = True
            idx += 1
        elif tok.kind == "OP":
            state.flush_command()
            if tok.value != "\n" or (state.commands and idx + 1 < total):
                state.operators.append(tok.value)
            idx += 1
        elif tok.kind == "REDIR":
            idx = _consume_redirection(state.ensure_command(), tokens, idx)
        else:
            if _append_word_to_command(state.ensure_command(), tok):
                state.has_subshell = True
            idx += 1

    if state.subshell_depth != 0:
        raise _ShellParseError("Unclosed subshell parenthesis '('.")
    state.flush_command()
    return state.commands, state.operators, state.has_subshell


def _merge_word_flags(cmd: _ParsedCommand, tok: _Token) -> None:
    if tok.has_cmd_sub:
        cmd.has_cmd_sub = True
    if tok.has_var_exp:
        cmd.has_var_exp = True
    if tok.has_proc_sub:
        cmd.has_proc_sub = True
    if tok.embedded_snippets:
        cmd.embedded_snippets.extend(tok.embedded_snippets)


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


def _has_dangerous_git_subcommand_flag(rest: Sequence[str]) -> str | None:
    for arg in rest:
        flag_name = arg.split("=", 1)[0]
        if flag_name in _DANGEROUS_GIT_SUBCOMMAND_FLAGS:
            return f"Git flag '{arg}' may write files or execute external commands and requires L2 approval."
    return None


def _is_safe_git_command(args: Sequence[str]) -> tuple[bool, str | None]:
    idx, ok, err = _scan_git_global_flags(args)
    if not ok:
        return False, err
    if idx == -1:
        return True, None
    if idx >= len(args):
        return False, "Bare git invocation requires L2 approval."
    sub = args[idx]
    rest = args[idx + 1 :]
    dangerous_flag = _has_dangerous_git_subcommand_flag(rest)
    if dangerous_flag is not None:
        return False, dangerous_flag
    if sub in _SAFE_GIT_SUBCOMMANDS:
        return True, None
    if sub == "branch":
        return _is_safe_git_branch(rest)
    if sub == "tag":
        is_list = not rest or all(arg in {"-l", "--list"} or arg.startswith("--sort=") for arg in rest)
        return (True, None) if is_list else (False, "Mutating git tag command requires L2 approval.")
    if sub == "stash":
        return (True, None) if (rest and rest[0] in {"list", "show"}) else (False, "Mutating git stash requires L2.")
    if sub == "remote":
        is_ro = not rest or rest[0] in {"-v", "--verbose", "show", "get-url"}
        return (True, None) if is_ro else (False, "Mutating git remote command requires L2 approval.")
    return False, f"Git subcommand '{sub}' requires L2 approval."


def _is_safe_git_branch(rest: Sequence[str]) -> tuple[bool, str | None]:
    for arg in rest:
        if arg.startswith("--sort=") or arg.startswith("--format=") or arg in _SAFE_GIT_BRANCH_FLAGS:
            continue
        return False, f"Git branch argument '{arg}' may mutate branches and requires L2 approval."
    return True, None


def _is_safe_find_command(args: Sequence[str]) -> tuple[bool, str | None]:
    for arg in args:
        if arg in _DANGEROUS_FIND_FLAGS:
            return False, f"Dangerous find flag '{arg}' requires L2 approval."
    return True, None


def _is_safe_rg_command(args: Sequence[str]) -> tuple[bool, str | None]:
    for arg in args:
        flag_name = arg.split("=", 1)[0]
        if flag_name in _DANGEROUS_RG_FLAGS:
            return False, f"Dangerous ripgrep flag '{arg}' can execute arbitrary programs and requires L2 approval."
    return True, None


def _is_safe_fd_command(args: Sequence[str]) -> tuple[bool, str | None]:
    for arg in args:
        flag_name = arg.split("=", 1)[0]
        if flag_name in _DANGEROUS_FD_FLAGS:
            return False, f"Dangerous fd flag '{arg}' executes external commands and requires L2 approval."
    return True, None


def _is_safe_tree_command(args: Sequence[str]) -> tuple[bool, str | None]:
    for arg in args:
        if arg == "-o" or arg.startswith("-o"):
            return False, "tree with output file flag requires L2 approval."
    return True, None


def _is_safe_date_command(args: Sequence[str]) -> tuple[bool, str | None]:
    for arg in args:
        flag_name = arg.split("=", 1)[0]
        if flag_name in {"-s", "--set"} or (arg.startswith("-s") and len(arg) > 2):
            return False, "Mutating date --set requires L2 approval."
    return True, None


def _is_safe_sort_command(args: Sequence[str]) -> tuple[bool, str | None]:
    for arg in args:
        if arg == "-o" or arg.startswith("-o") or arg == "--output" or arg.startswith("--output="):
            return False, "sort with output file flag requires L2 approval."
    return True, None


def _is_safe_ruff_command(args: Sequence[str]) -> tuple[bool, str | None]:
    if not args:
        return False, "Bare ruff invocation requires L2 approval."
    sub = args[0]
    rest = args[1:]
    if sub == "check":
        if any(flag in {"--fix", "--unsafe-fixes", "--fix-only"} for flag in rest):
            return False, "Mutating ruff --fix requires L2 approval."
        return True, None
    if sub == "format" and "--check" in rest:
        return True, None
    if sub in {"--version", "version"}:
        return True, None
    return False, f"ruff subcommand '{sub}' requires L2 approval."


def _is_safe_uv_command(args: Sequence[str], extra_safe: frozenset[str]) -> tuple[bool, str | None]:
    if len(args) >= 2 and args[0] == "run":
        return _evaluate_executable(Path(args[1]).name, args[2:], extra_safe)
    if args and args[0] in {"--version", "version"}:
        return True, None
    if len(args) >= 2 and args[0] == "pip" and args[1] == "list":
        return True, None
    return False, "uv subcommand requires L2 approval."


def _is_safe_pkg_runner(exe: str, args: Sequence[str], extra_safe: frozenset[str]) -> tuple[bool, str | None]:
    if exe == "uv":
        return _is_safe_uv_command(args, extra_safe)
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


def _is_safe_eslint_command(args: Sequence[str]) -> tuple[bool, str | None]:
    if any(flag == "--fix" or flag.startswith("--fix-") for flag in args):
        return False, "Mutating eslint --fix requires L2 approval."
    return True, None


def _evaluate_special_executable(exe: str, args: Sequence[str]) -> tuple[bool, str | None] | None:
    if exe == "git":
        return _is_safe_git_command(args)
    if exe == "find":
        return _is_safe_find_command(args)
    if exe == "rg":
        return _is_safe_rg_command(args)
    if exe == "fd":
        return _is_safe_fd_command(args)
    if exe == "tree":
        return _is_safe_tree_command(args)
    if exe == "date":
        return _is_safe_date_command(args)
    if exe == "sort":
        return _is_safe_sort_command(args)
    if exe == "ruff":
        return _is_safe_ruff_command(args)
    if exe == "eslint":
        return _is_safe_eslint_command(args)
    return None


def _evaluate_executable(exe: str, args: Sequence[str], extra_safe: frozenset[str]) -> tuple[bool, str | None]:
    if exe in _WRAPPER_EXECUTABLES:
        return False, f"Shell wrapper/exec command '{exe}' requires L2 approval."
    if exe in _SAFE_READONLY_EXECUTABLES or exe in extra_safe:
        return True, None
    special = _evaluate_special_executable(exe, args)
    if special is not None:
        return special
    if exe in {"uv", "cargo", "go", "pnpm", "npm", "yarn"}:
        return _is_safe_pkg_runner(exe, args, extra_safe)
    return False, f"Command '{exe}' is not in the L1 safe allowlist."


def _is_l3_shell_command(exe: str, args: Sequence[str]) -> str | None:
    if exe in _L3_CLI_EXECUTABLES:
        return f"Hard-blocked L3 credential/privacy CLI '{exe}'."
    if exe == "security" and args and args[0] in _L3_SECURITY_SUBCOMMANDS:
        return f"Hard-blocked L3 macOS Keychain command 'security {args[0]}'."
    vault_subs = _L3_VAULT_CLIS.get(exe)
    if vault_subs is not None and args and args[0] in vault_subs:
        return f"Hard-blocked L3 password manager CLI '{exe} {args[0]}'."
    return None


def _looks_like_path(word: str, cwd: Path | None) -> bool:
    if not word or word in {"-", "--"}:
        return False
    lower = word.lower()
    if (
        word.startswith(("/", "~", "./", "../"))
        or "/" in word
        or word == ".."
        or lower in {".env", ".envrc", ".git"}
        or lower.startswith(".env.")
        or "$ello_home" in lower
        or "${ello_home}" in lower
        or "ello.db" in lower
    ):
        return True
    if not word.startswith("-") and cwd is not None:
        return os.path.lexists(os.path.join(str(cwd), word))
    return False


_ATTACHED_PATH_SHORT_FLAGS: frozenset[str] = frozenset({"C", "f", "F", "o", "O", "I", "a"})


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


def _extract_candidate_paths(cmd: _ParsedCommand, cwd: Path | None) -> list[tuple[str, bool]]:
    """提取子命令参数、重定向目标与内嵌替换片段中待校验的路径列表 `(path, is_write)`。"""
    candidates: list[tuple[str, bool]] = [
        (redir.target, redir.is_output)
        for redir in cmd.redirections
        if redir.operator not in {">&", "<&"} or not redir.target.isdigit()
    ]
    for arg in cmd.argv[1:]:
        extracted = _extract_arg_path_value(arg, cwd)
        if extracted is not None:
            candidates.append((extracted, False))
    for snippet in cmd.embedded_snippets:
        candidates.extend((piece, False) for piece in _SUB_TOKEN_RE.findall(snippet) if _looks_like_path(piece, cwd))
    return candidates


def _resolve_cwd_for_scan(policy: PermissionPolicy | None) -> Path | None:
    if policy is None:
        return None
    if policy.cwd is not None:
        return Path(os.path.realpath(os.path.expanduser(str(policy.cwd))))
    if policy.allowed_roots:
        return Path(os.path.realpath(os.path.expanduser(str(policy.allowed_roots[0]))))
    return None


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


def _extract_env_split_string(args: Sequence[str], idx: int) -> tuple[str | None, int]:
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
            if exe == "env":
                split_val, next_idx = _extract_env_split_string(args, idx)
                if split_val is not None:
                    extra_scripts.append(split_val)
                    idx = next_idx
                    continue
            idx += 2 if arg in value_flags and idx + 1 < total else 1
            continue
        if skip_env and _ENV_ASSIGN_RE.match(arg):
            idx += 1
            continue
        break

    # timeout <duration> <command...> 跳过紧随选项后的时长参数
    if exe == "timeout" and idx < total and not args[idx].startswith("-"):
        idx += 1
    return list(args[idx:]), extra_scripts


def _extract_shell_dash_c(args: Sequence[str]) -> list[str]:
    scripts: list[str] = []
    for idx, arg in enumerate(args):
        if arg.startswith("--command="):
            scripts.append(arg.split("=", 1)[1])
            continue
        is_c_flag = arg in {"-c", "--command"} or (arg.startswith("-") and not arg.startswith("--") and "c" in arg[1:])
        if is_c_flag and idx + 1 < len(args):
            scripts.append(args[idx + 1])
    return scripts


def _extract_nested_scripts(cmd: _ParsedCommand) -> list[str]:
    """提取 `eval`、`sh -c`、命令替换及 `exec/env/sudo/su/doas/command/nohup/xargs` 包装的真实目标命令。"""
    nested = list(cmd.embedded_snippets)
    if not cmd.argv:
        return nested
    exe = Path(cmd.argv[0]).name
    args = cmd.argv[1:]
    if exe == "eval" and args:
        nested.append(" ".join(args))
        return nested
    if exe in {"sh", "bash", "zsh", "dash", "fish", "ksh", "su"}:
        nested.extend(_extract_shell_dash_c(args))
        return nested
    if exe in _WRAPPER_EXECUTABLES:
        wrapped_argv, extra_scripts = _unwrap_wrapper_argv(exe, args)
        nested.extend(extra_scripts)
        if wrapped_argv:
            nested.append(shlex.join(wrapped_argv))
    return nested


def _trusted_host_ello_paths(policy: PermissionPolicy | None) -> frozenset[str]:
    candidates: set[str] = set()
    py_bin_ello = Path(sys.executable).resolve().parent / "ello"
    candidates.add(os.path.realpath(str(py_bin_ello)))
    which_ello = shutil.which("ello")
    if which_ello:
        candidates.add(os.path.realpath(which_ello))
    if policy is not None and policy.ello_home is not None:
        home_bin_ello = policy.ello_home / "run" / "bin" / "ello"
        candidates.add(os.path.realpath(str(home_bin_ello)))
    return frozenset(candidates)


def _is_controlled_ello_executable(raw_argv0: str, policy: PermissionPolicy | None) -> bool:
    if raw_argv0 == "ello":
        return True
    if not raw_argv0 or "/" not in raw_argv0:
        return False
    candidate = Path(raw_argv0)
    if not candidate.is_absolute() or candidate.name != "ello":
        return False
    return os.path.realpath(raw_argv0) in _trusted_host_ello_paths(policy)


def _has_dangerous_ello_flag(args: Sequence[str]) -> bool:
    for arg in args:
        flag_name = arg.split("=", 1)[0]
        if flag_name in _DANGEROUS_ELLO_FLAGS:
            return True
        if len(arg) > 2 and arg[0] == "-" and not arg.startswith("--") and arg[1] in {"o", "f"}:
            return True
    return False


def _is_safe_ello_host_primitive(
    parsed_cmds: Sequence[_ParsedCommand],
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
    return not _has_dangerous_ello_flag(rest)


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
            tokens = _tokenize_posix(command)
            parsed_cmds, operators, has_subshell = _parse_tokens(tokens)
        except _ShellParseError as exc:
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
        parsed_cmds: Sequence[_ParsedCommand],
        operators: Sequence[str],
        has_subshell: bool,
        policy: PermissionPolicy | None,
        *,
        _depth: int = 0,
    ) -> ShellAnalysisResult:
        extra_safe: frozenset[str] = policy.extra_safe_commands if policy is not None else frozenset()
        scan_cwd = _resolve_cwd_for_scan(policy)
        effective_policy = policy or PermissionPolicy()

        if _is_safe_ello_host_primitive(parsed_cmds, operators, has_subshell, effective_policy):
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
            if is_wrapper:
                has_wrapper_exec = True

            for path_token, is_write in _extract_candidate_paths(cmd, scan_cwd):
                referenced_paths.append(path_token)
                check = inspect_path_sync(path_token, effective_policy, is_write=is_write)
                highest_risk = self._apply_path_check(check, highest_risk, reasons)

            if _depth < 5:
                for nested_script in _extract_nested_scripts(cmd):
                    nested_res = self.analyze(nested_script, policy=effective_policy, _depth=_depth + 1)
                    if nested_res.risk_level == RiskLevel.L3:
                        highest_risk = RiskLevel.L3
                        reasons.extend(nested_res.reasons)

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
        cmd: _ParsedCommand,
        extra_safe: frozenset[str],
        reasons: list[str],
    ) -> tuple[ShellSubcommandInfo, RiskLevel, bool]:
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

        exe = Path(cmd.argv[0]).name
        args = cmd.argv[1:]
        is_wrapper = exe in _WRAPPER_EXECUTABLES

        l3_reason = _is_l3_shell_command(exe, args)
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

        safe, reason = _evaluate_executable(exe, args, extra_safe)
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
        if check.risk_level == RiskLevel.L3:
            reasons.append(check.reason)
            return RiskLevel.L3
        if check.risk_level == RiskLevel.L2:
            reasons.append(check.reason)
            return max_risk(current, RiskLevel.L2)
        return current


__all__ = ["ShellCommandAnalyzer"]
