# pyright: strict
"""POSIX Shell 词法扫描与简单命令解析器：提取操作符、重定向、引号、子 Shell 与替换片段。"""

from __future__ import annotations

import re
import sys
from collections.abc import Sequence
from dataclasses import dataclass, field

from ello.core.errors import DomainError, DomainErrorCode

from .models import ShellRedirectionInfo

ENV_ASSIGN_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=.*$")
_VAR_EXPANSION_RE = re.compile(r"\$(?:[A-Za-z_][A-Za-z0-9_]*|[0-9?*@#$\-!_]|\{|\()")

_CONTROL_OPERATORS: frozenset[str] = frozenset({"&&", "||", ";", "|", "|&", "&", "\n"})
_OUTPUT_REDIR_OPS: frozenset[str] = frozenset({">", ">>", ">|", "&>", "&>>", "<>", ">&"})
_ALL_REDIR_OPS: frozenset[str] = _OUTPUT_REDIR_OPS | frozenset({"<", "<<", "<<-", "<<<", "<&"})


class ShellParseError(DomainError):
    """Shell 词法或语法解析失败（一律保守升格为 L2 审批）。"""

    code: DomainErrorCode = DomainErrorCode.INVALID_REQUEST
    http_status = 400
    retryable = False
    default_message = "Failed to parse shell command."


def _str_list() -> list[str]:
    return []


def _redir_list() -> list[ShellRedirectionInfo]:
    return []


def _cmd_list() -> list[ParsedCommand]:
    return []


@dataclass(slots=True)
class ShellToken:
    """POSIX Shell 词法单元。"""

    kind: str  # WORD | OP | REDIR | LPAREN | RPAREN
    value: str
    fd: str | None = None
    has_cmd_sub: bool = False
    has_var_exp: bool = False
    has_proc_sub: bool = False
    embedded_snippets: list[str] = field(default_factory=_str_list)


@dataclass(slots=True)
class ParsedCommand:
    """单条解析后的 POSIX 简单命令。"""

    env_assignments: list[str] = field(default_factory=_str_list)
    argv: list[str] = field(default_factory=_str_list)
    redirections: list[ShellRedirectionInfo] = field(default_factory=_redir_list)
    in_subshell: bool = False
    has_cmd_sub: bool = False
    has_var_exp: bool = False
    has_proc_sub: bool = False
    embedded_snippets: list[str] = field(default_factory=_str_list)


def _skip_quoted_in_paren(src: str, idx: int, quote: str, *, win_mode: bool = False) -> int:
    """在括号扫描内跳过单/双引号段，返回闭合引号后索引。"""
    length = len(src)
    idx += 1
    while idx < length:
        ch = src[idx]
        if quote == '"' and ch == "\\" and idx + 1 < length and (not win_mode or src[idx + 1] == '"'):
            idx += 2
            continue
        if ch == quote:
            return idx + 1
        idx += 1
    raise ShellParseError("Unclosed quote inside command/process substitution.")


def _scan_balanced_paren(src: str, start: int, *, win_mode: bool = False) -> tuple[str, int]:
    """扫描 `$(...)`、`(...)` 或 `<(...)` 的成对括号内部文本并返回右括号后索引。"""
    depth = 1
    idx = start
    length = len(src)
    while idx < length and depth > 0:
        ch = src[idx]
        if not win_mode and ch == "\\" and idx + 1 < length:
            idx += 2
            continue
        if ch in {"'", '"'}:
            idx = _skip_quoted_in_paren(src, idx, ch, win_mode=win_mode)
            continue
        if ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
            if depth == 0:
                return src[start:idx], idx + 1
        idx += 1
    raise ShellParseError("Unclosed command/process substitution parenthesis.")


def _scan_backticks(src: str, start: int, *, win_mode: bool = False) -> tuple[str, int]:
    """扫描反引号命令替换 `` `...` `` 内部文本并返回闭合反引号后索引。"""
    idx = start
    length = len(src)
    buf: list[str] = []
    while idx < length:
        ch = src[idx]
        if not win_mode and ch == "\\" and idx + 1 < length:
            buf.append(src[idx + 1])
            idx += 2
            continue
        if ch == "`":
            return "".join(buf), idx + 1
        buf.append(ch)
        idx += 1
    raise ShellParseError("Unclosed backtick command substitution.")


def _scan_double_quote(src: str, start: int, tok: ShellToken, out: list[str], *, win_mode: bool = False) -> int:
    """扫描双引号段，识别内部的命令替换与变量展开。"""
    idx = start
    length = len(src)
    while idx < length:
        ch = src[idx]
        if ch == '"':
            return idx + 1
        if ch == "\\" and idx + 1 < length:
            nxt = src[idx + 1]
            if win_mode:
                if nxt == '"':
                    out.append('"')
                    idx += 2
                else:
                    out.append("\\")
                    idx += 1
                continue
            if nxt != "\n":
                out.append(nxt if nxt in {'"', "\\", "$", "`"} else ch + nxt)
            idx += 2
            continue
        if ch == "`":
            snippet, idx = _scan_backticks(src, idx + 1, win_mode=win_mode)
            tok.has_cmd_sub = True
            tok.embedded_snippets.append(snippet)
            out.append(f"`{snippet}`")
            continue
        if ch == "$" and idx + 1 < length and src[idx + 1] == "(":
            snippet, idx = _scan_balanced_paren(src, idx + 2, win_mode=win_mode)
            tok.has_cmd_sub = True
            tok.embedded_snippets.append(snippet)
            out.append(f"$({snippet})")
            continue
        if ch == "$" and _VAR_EXPANSION_RE.match(src, idx):
            tok.has_var_exp = True
        out.append(ch)
        idx += 1
    raise ShellParseError("Unclosed double quote.")


def _scan_single_quote(src: str, start: int, out: list[str]) -> int:
    """扫描单引号字面量段（内部不发生任何展开）。"""
    end = src.find("'", start)
    if end == -1:
        raise ShellParseError("Unclosed single quote.")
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


def _scan_dollar_in_word(src: str, idx: int, tok: ShellToken, out: list[str], *, win_mode: bool = False) -> int:
    """处理词元中的 `$` 开头结构（`$(...)`、`$ '...'`、`$VAR`）。"""
    nxt = src[idx + 1] if idx + 1 < len(src) else ""
    if nxt == "(":
        snippet, next_idx = _scan_balanced_paren(src, idx + 2, win_mode=win_mode)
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


def _scan_special_word_char(src: str, idx: int, tok: ShellToken, out: list[str], *, win_mode: bool = False) -> int:
    """处理词元内的引号、转义、反引号与 `$` 特殊字符，返回下一位置索引。"""
    ch = src[idx]
    if ch == "'":
        return _scan_single_quote(src, idx + 1, out)
    if ch == '"':
        return _scan_double_quote(src, idx + 1, tok, out, win_mode=win_mode)
    if ch == "\\":
        # Windows PowerShell / cmd 将反斜杠视为路径分隔符而非转义符，必须按字面保留以防路径逃逸检测被绕过。
        if win_mode:
            out.append("\\")
            return idx + 1
        if idx + 1 >= len(src):
            raise ShellParseError("Trailing escape backslash.")
        if src[idx + 1] != "\n":
            out.append(src[idx + 1])
        return idx + 2
    if ch == "`":
        snippet, next_idx = _scan_backticks(src, idx + 1, win_mode=win_mode)
        tok.has_cmd_sub = True
        tok.embedded_snippets.append(snippet)
        out.append(f"`{snippet}`")
        return next_idx
    if ch == "$":
        return _scan_dollar_in_word(src, idx, tok, out, win_mode=win_mode)
    out.append(ch)
    return idx + 1


def _scan_word(src: str, start: int, *, win_mode: bool = False) -> tuple[ShellToken, int]:
    """扫描单个 Shell 词元，同时追踪引号、替换与变量展开。"""
    idx = start
    length = len(src)
    out: list[str] = []
    tok = ShellToken(kind="WORD", value="")

    while idx < length:
        ch = src[idx]
        if ch in {" ", "\t", "\r"}:
            break
        if ch in {"<", ">"} and idx + 1 < length and src[idx + 1] == "(":
            snippet, idx = _scan_balanced_paren(src, idx + 2, win_mode=win_mode)
            tok.has_proc_sub = True
            tok.embedded_snippets.append(snippet)
            out.append(f"{ch}({snippet})")
            continue
        if _match_operator(src, idx) is not None:
            break
        idx = _scan_special_word_char(src, idx, tok, out, win_mode=win_mode)

    tok.value = "".join(out)
    return tok, idx


def _try_scan_fd_redir(command: str, idx: int) -> tuple[ShellToken, int] | None:
    """尝试匹配带文件描述符前缀的重定向词元（如 `2>&1`）。"""
    length = len(command)
    digit_end = idx
    while digit_end < length and command[digit_end].isdigit():
        digit_end += 1
    if digit_end >= length or command[digit_end] not in {"<", ">"}:
        return None
    matched = _match_operator(command, digit_end)
    if matched is None or matched[0] != "REDIR":
        return None
    token = ShellToken(kind="REDIR", value=matched[1], fd=command[idx:digit_end])
    return token, digit_end + len(matched[1])


def tokenize_posix(command: str, *, preserve_win_backslash: bool | None = None) -> list[ShellToken]:
    """将 Shell 命令串扫描为结构化 Token 流（Windows 下默认保留反斜杠路径分隔符语义）。"""
    win_mode = (sys.platform == "win32") if preserve_win_backslash is None else preserve_win_backslash
    tokens: list[ShellToken] = []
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
            tok, idx = _scan_word(command, idx, win_mode=win_mode)
            tokens.append(tok)
            continue
        if ch.isdigit():
            fd_redir = _try_scan_fd_redir(command, idx)
            if fd_redir is not None:
                tokens.append(fd_redir[0])
                idx = fd_redir[1]
                continue
        matched = _match_operator(command, idx)
        if matched is not None:
            tokens.append(ShellToken(kind=matched[0], value=matched[1]))
            idx += len(matched[1])
            continue
        tok, idx = _scan_word(command, idx, win_mode=win_mode)
        tokens.append(tok)

    return tokens


def _merge_word_flags(cmd: ParsedCommand, tok: ShellToken) -> None:
    """将词元的替换、展开和嵌入片段标记合并到所属命令。"""
    if tok.has_cmd_sub:
        cmd.has_cmd_sub = True
    if tok.has_var_exp:
        cmd.has_var_exp = True
    if tok.has_proc_sub:
        cmd.has_proc_sub = True
    if tok.embedded_snippets:
        cmd.embedded_snippets.extend(tok.embedded_snippets)


def _append_word_to_command(current: ParsedCommand, tok: ShellToken) -> bool:
    """将普通词元追加到当前命令，返回是否进入花括号子组。"""
    _merge_word_flags(current, tok)
    if not current.argv and ENV_ASSIGN_RE.match(tok.value):
        current.env_assignments.append(tok.value)
        return False
    is_group = tok.value in {"{", "}"} and not current.argv
    if is_group:
        current.in_subshell = True
    current.argv.append(tok.value)
    return is_group


def _consume_redirection(current: ParsedCommand, tokens: Sequence[ShellToken], idx: int) -> int:
    """消费重定向操作符及其目标词元，返回下一个 Token 索引。"""
    tok = tokens[idx]
    if idx + 1 >= len(tokens) or tokens[idx + 1].kind != "WORD":
        raise ShellParseError(f"Redirection '{tok.value}' missing target word.")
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
    commands: list[ParsedCommand] = field(default_factory=_cmd_list)
    operators: list[str] = field(default_factory=_str_list)
    subshell_depth: int = 0
    has_subshell: bool = False
    current: ParsedCommand | None = None

    def flush_command(self) -> None:
        if self.current is not None:
            self.commands.append(self.current)
            self.current = None

    def ensure_command(self) -> ParsedCommand:
        if self.current is None:
            self.current = ParsedCommand(in_subshell=self.subshell_depth > 0)
        return self.current


def parse_tokens(tokens: Sequence[ShellToken]) -> tuple[list[ParsedCommand], list[str], bool]:
    """将 Token 流解析为简单命令列表、连接操作符与是否出现子 Shell。"""
    state = _ParserState()
    idx = 0
    total = len(tokens)
    while idx < total:
        tok = tokens[idx]
        if tok.kind in {"LPAREN", "RPAREN"}:
            state.subshell_depth += 1 if tok.kind == "LPAREN" else -1
            if state.subshell_depth < 0:
                raise ShellParseError("Unmatched closing parenthesis ')'.")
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
        raise ShellParseError("Unclosed subshell parenthesis '('.")
    state.flush_command()
    return state.commands, state.operators, state.has_subshell


__all__ = [
    "ENV_ASSIGN_RE",
    "ParsedCommand",
    "ShellParseError",
    "ShellToken",
    "parse_tokens",
    "tokenize_posix",
]
