# pyright: strict
"""工作区 `.gitignore` 规则解析、本地匹配与异步 `git check-ignore` 批量判定。"""

from __future__ import annotations

import asyncio
import os
import re
import shutil
from collections.abc import Sequence
from dataclasses import dataclass
from pathlib import Path

from ello.core.logging import log
from ello.services.workspace._paths import strip_windows_extended_prefix

DEFAULT_GIT_IGNORE_TIMEOUT_SECONDS = 10.0


@dataclass(frozen=True, slots=True)
class _IgnoreRule:
    base_rel: str
    negated: bool
    dir_only: bool
    anchored: bool
    regex: re.Pattern[str]


def is_within_root(root_real: str, target_real: str) -> bool:
    """校验规范路径 `target_real` 是否严格位于 `root_real` 之内（剥离 `\\\\?\\` 前缀且兼容 Windows 盘符大小写）。"""
    root_norm = os.path.normcase(strip_windows_extended_prefix(root_real))
    target_norm = os.path.normcase(strip_windows_extended_prefix(target_real))
    try:
        return os.path.commonpath([root_norm, target_norm]) == root_norm
    except ValueError:
        return False


def _has_git_marker(root_real: Path) -> bool:
    return any((candidate / ".git").exists() for candidate in (root_real, *root_real.parents))


def _consume_glob_token(pattern: str, idx: int) -> tuple[str, int]:
    length = len(pattern)
    char = pattern[idx]
    if char == "*":
        if idx + 1 < length and pattern[idx + 1] == "*":
            if idx + 2 < length and pattern[idx + 2] == "/":
                return ("(?:.*/)?", idx + 3)
            return (".*", idx + 2)
        return ("[^/]*", idx + 1)
    if char == "?":
        return ("[^/]", idx + 1)
    if char == "[":
        end = pattern.find("]", idx + 1)
        if end != -1:
            content = pattern[idx + 1 : end]
            if content.startswith("!"):
                content = "^" + content[1:]
            return (f"[{content}]", end + 1)
    return (re.escape(char), idx + 1)


def _compile_gitignore_glob(pattern: str) -> re.Pattern[str]:
    parts: list[str] = ["^"]
    idx = 0
    length = len(pattern)
    while idx < length:
        token, idx = _consume_glob_token(pattern, idx)
        parts.append(token)
    parts.append("$")
    return re.compile("".join(parts))


def _parse_gitignore_line(raw_line: str, base_rel: str) -> _IgnoreRule | None:
    line = raw_line.rstrip("\r\n")
    if not line or line.lstrip().startswith("#"):
        return None
    if line.startswith((r"\#", r"\!")):
        line = line[1:]
    negated = line.startswith("!")
    if negated:
        line = line[1:]
    if not line:
        return None
    dir_only = line.endswith("/")
    if dir_only:
        line = line.rstrip("/")
    if not line:
        return None
    anchored = line.startswith("/") or "/" in line
    pattern = line.lstrip("/")
    return _IgnoreRule(
        base_rel=base_rel,
        negated=negated,
        dir_only=dir_only,
        anchored=anchored,
        regex=_compile_gitignore_glob(pattern),
    )


def _read_gitignore_file(root_real: Path, rel_prefix: str) -> list[_IgnoreRule]:
    ignore_file = (root_real / rel_prefix / ".gitignore") if rel_prefix else (root_real / ".gitignore")
    try:
        if not ignore_file.is_file():
            return []
        if not is_within_root(str(root_real), os.path.realpath(str(ignore_file))):
            return []
        content = ignore_file.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return []
    rules: list[_IgnoreRule] = []
    for line in content.splitlines():
        parsed = _parse_gitignore_line(line, rel_prefix)
        if parsed is not None:
            rules.append(parsed)
    return rules


def _load_gitignore_rules_for_dir(root_real: Path, rel_dir: str) -> list[_IgnoreRule]:
    dir_chain: list[str] = [""]
    if rel_dir:
        prefix = ""
        for part in rel_dir.split("/"):
            prefix = f"{prefix}/{part}" if prefix else part
            dir_chain.append(prefix)

    rules: list[_IgnoreRule] = []
    for rel_prefix in dir_chain:
        rules.extend(_read_gitignore_file(root_real, rel_prefix))
    return rules


def _match_rule(rule: _IgnoreRule, rel_posix: str, *, is_dir: bool) -> bool:
    if rule.dir_only and not is_dir:
        return False
    if rule.base_rel:
        prefix = f"{rule.base_rel}/"
        if not rel_posix.startswith(prefix):
            return False
        sub_path = rel_posix[len(prefix) :]
    else:
        sub_path = rel_posix

    if rule.anchored:
        return rule.regex.match(sub_path) is not None
    basename = sub_path.rsplit("/", 1)[-1]
    return rule.regex.match(basename) is not None or rule.regex.match(sub_path) is not None


def _eval_rules(rules: Sequence[_IgnoreRule], rel_posix: str, *, is_dir: bool) -> bool:
    is_ignored = False
    for rule in rules:
        if _match_rule(rule, rel_posix, is_dir=is_dir):
            is_ignored = not rule.negated
    return is_ignored


def match_local_gitignore(
    root_real: Path,
    candidates: Sequence[tuple[str, bool]],
) -> set[str]:
    """在无 Git 仓库环境中使用纯 Python `.gitignore` 规则集判定被忽略路径。"""
    if not candidates:
        return set()
    rules_cache: dict[str, list[_IgnoreRule]] = {}
    ignored: set[str] = set()
    for rel_posix, is_dir in candidates:
        parent_rel = rel_posix.rsplit("/", 1)[0] if "/" in rel_posix else ""
        rules = rules_cache.get(parent_rel)
        if rules is None:
            rules = _load_gitignore_rules_for_dir(root_real, parent_rel)
            rules_cache[parent_rel] = rules
        if _eval_rules(rules, rel_posix, is_dir=is_dir):
            ignored.add(rel_posix)
    return ignored


async def compute_ignored_paths(
    root_real: Path,
    candidates: Sequence[tuple[str, bool]],
    *,
    timeout_seconds: float = DEFAULT_GIT_IGNORE_TIMEOUT_SECONDS,
) -> set[str]:
    """批量判定候选相对路径集合中受 `.gitignore` 忽略的路径集合。"""
    if not candidates:
        return set()

    git_bin = shutil.which("git")
    has_git = await asyncio.to_thread(_has_git_marker, root_real)
    if git_bin is None or not has_git:
        return await asyncio.to_thread(match_local_gitignore, root_real, candidates)

    payload = ("\x00".join(rel for rel, _ in candidates) + "\x00").encode("utf-8")
    proc: asyncio.subprocess.Process | None = None
    try:
        proc = await asyncio.create_subprocess_exec(
            git_bin,
            "-C",
            str(root_real),
            "check-ignore",
            "--stdin",
            "-z",
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        stdout, stderr = await asyncio.wait_for(proc.communicate(payload), timeout=timeout_seconds)
    except (TimeoutError, OSError) as exc:
        log.warning(
            "git check-ignore 执行异常，转用本地规则匹配",
            event_name="workspace_gitignore_fallback",
            root=str(root_real),
            error=str(exc),
        )
        if proc is not None and proc.returncode is None:
            proc.kill()
            await proc.wait()
        return await asyncio.to_thread(match_local_gitignore, root_real, candidates)

    if proc.returncode not in (0, 1):
        err_text = stderr.decode("utf-8", errors="replace").strip()
        log.debug(
            "git check-ignore 返回非预期退出码，转用本地规则匹配",
            event_name="workspace_gitignore_nonzero",
            returncode=proc.returncode,
            stderr=err_text,
        )
        return await asyncio.to_thread(match_local_gitignore, root_real, candidates)

    ignored: set[str] = set()
    for raw_item in stdout.split(b"\x00"):
        decoded = raw_item.decode("utf-8", errors="replace").rstrip("/")
        if decoded:
            ignored.add(decoded)
    return ignored


__all__ = [
    "DEFAULT_GIT_IGNORE_TIMEOUT_SECONDS",
    "compute_ignored_paths",
    "is_within_root",
    "match_local_gitignore",
]
