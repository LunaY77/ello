# pyright: strict
"""GitHub 安全红线守卫：路径与 CLI 深度归一化拦截、硬禁自动合并 PR 与直推保护分支、不可变数字 `actor_id` 身份分级。"""

from __future__ import annotations

import posixpath
import re
from collections.abc import Collection, Sequence
from urllib.parse import unquote, urlparse

from ello.core.logging import log

from .errors import GitHubForbiddenOperationError
from .models import GitHubActorLevel

GITHUB_UID_PREFIX = "gh_uid:"
_MAX_URL_DECODE_ROUNDS = 16

# 系统状态类事件不代表外部用户下达指令
SYSTEM_GITHUB_EVENTS: frozenset[str] = frozenset(
    {
        "github.ci_passed",
        "github.ci_failed",
        "github.ci_finished",
        "github.pr_conflicted",
    }
)

# 禁止自动合并或篡改仓库安全边界的 REST 路径匹配（输入均已规范化为前导单斜杠无 dot-segment 路径）
_PR_MERGE_PATH_RE = re.compile(r"^/repos/[^/]+/[^/]+/pulls/\d+/merge$", re.IGNORECASE)
_REPO_DELETE_PATH_RE = re.compile(r"^/repos/[^/]+/[^/]+$", re.IGNORECASE)
_REPO_ADMIN_PATH_RE = re.compile(
    r"^/repos/[^/]+/[^/]+/(branches/[^/]+/protection|rulesets|collaborators|actions/secrets|environments)(/.*)?$",
    re.IGNORECASE,
)
_GIT_REF_UPDATE_RE = re.compile(r"^/repos/[^/]+/[^/]+/git/refs/heads/(.+)$", re.IGNORECASE)
_PROTECTED_BRANCH_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"^(main|master|dev)$", re.IGNORECASE),
    re.compile(r"^release/.+$", re.IGNORECASE),
)
_NUMERIC_ID_RE = re.compile(r"^[1-9][0-9]*$")

# `gh` 全局选项与常见需要参数值的选项
_GH_VALUE_FLAGS: frozenset[str] = frozenset(
    {
        "-R",
        "--repo",
        "--hostname",
        "-H",
        "--header",
        "-f",
        "--raw-field",
        "-F",
        "--field",
        "--input",
        "-q",
        "--jq",
        "-t",
        "--template",
        "-p",
        "--preview",
        "--cache",
    }
)
_GH_BODY_FIELD_FLAGS: frozenset[str] = frozenset({"-f", "--raw-field", "-F", "--field", "--input"})

# `git` 全局前置带参选项与 `git push` 带参选项
_GIT_GLOBAL_VALUE_FLAGS: frozenset[str] = frozenset(
    {"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env"}
)
_GIT_PUSH_VALUE_FLAGS: frozenset[str] = frozenset({"-o", "--push-option", "--repo", "--receive-pack", "--exec"})


def is_protected_branch(branch: str) -> bool:
    """判断分支名是否属于受保护主干或发布分支（`main` / `master` / `dev` / `release/*`）。"""
    normalized = branch.strip().removeprefix("refs/heads/")
    if not normalized:
        return False
    return any(pattern.fullmatch(normalized) for pattern in _PROTECTED_BRANCH_PATTERNS)


def _decode_path_to_fixpoint(raw: str) -> str:
    decoded = raw
    for _ in range(_MAX_URL_DECODE_ROUNDS):
        next_decoded = unquote(decoded)
        if next_decoded == decoded:
            return decoded
        decoded = next_decoded
    raise GitHubForbiddenOperationError(
        "Excessive URL encoding depth in GitHub API path is forbidden.",
        operation="malformed_path",
        details={"path": raw[:200]},
    )


def _strip_api_v3_prefix(normalized: str) -> str:
    current = normalized
    while True:
        lower = current.lower()
        if lower == "/api/v3":
            return "/"
        if lower.startswith("/api/v3/"):
            current = current[len("/api/v3") :]
            continue
        return current


def normalize_github_http_path(path: str) -> str:
    """将 GitHub REST 路径归一化至安全不动点，封死编码、重复斜杠、dot-segment 与 `/api/v3` 绕过。"""
    raw = path.strip()
    if not raw:
        return "/"
    raw = (urlparse(raw).path or "/") if "://" in raw else raw.split("#", 1)[0].split("?", 1)[0]

    decoded = _decode_path_to_fixpoint(raw)
    if "\\" in decoded or any(ord(ch) < 0x20 or ord(ch) == 0x7F for ch in decoded):
        raise GitHubForbiddenOperationError(
            "Control characters, NUL bytes, or backslashes in GitHub API path are forbidden.",
            operation="malformed_path",
        )

    collapsed = re.sub(r"/+", "/", decoded)
    if not collapsed.startswith("/"):
        collapsed = f"/{collapsed}"
    normalized = re.sub(r"/+", "/", posixpath.normpath(collapsed))
    if normalized != "/" and normalized.endswith("/"):
        normalized = normalized.rstrip("/")
    return _strip_api_v3_prefix(normalized)


def assert_github_http_operation_allowed(
    method: str,
    path: str,
    *,
    force: bool = False,
) -> None:
    """校验 GitHub REST API 请求是否触碰安全红线，禁止自动合并 PR、删仓、改权限或直推保护分支。"""
    upper_method = method.strip().upper()
    clean_path = normalize_github_http_path(path)

    if upper_method == "PUT" and _PR_MERGE_PATH_RE.match(clean_path):
        log.warning(
            "GitHub 安全守卫硬阻断 PR 自动合并请求",
            event_name="github_guard_blocked_merge",
            method=upper_method,
            path=clean_path,
        )
        raise GitHubForbiddenOperationError(
            "Automatic PR merge via GitHub API is strictly forbidden; merge requires explicit human confirmation.",
            operation="merge_pr",
            details={"method": upper_method, "path": clean_path},
        )

    if upper_method == "DELETE" and _REPO_DELETE_PATH_RE.match(clean_path):
        raise GitHubForbiddenOperationError(
            "Deleting GitHub repositories via automation is strictly forbidden.",
            operation="delete_repo",
            details={"method": upper_method, "path": clean_path},
        )

    if upper_method in {"PUT", "POST", "PATCH", "DELETE"} and _REPO_ADMIN_PATH_RE.match(clean_path):
        raise GitHubForbiddenOperationError(
            "Modifying repository branch protection, permissions, or secrets is strictly forbidden.",
            operation="modify_repo_security",
            details={"method": upper_method, "path": clean_path},
        )

    ref_match = _GIT_REF_UPDATE_RE.match(clean_path)
    if ref_match is not None and upper_method in {"POST", "PATCH", "PUT", "DELETE"}:
        branch_name = ref_match.group(1)
        if is_protected_branch(branch_name) or force:
            raise GitHubForbiddenOperationError(
                f"Direct or forced mutation of protected branch '{branch_name}' is strictly forbidden.",
                operation="mutate_protected_branch",
                details={"method": upper_method, "path": clean_path, "branch": branch_name, "force": force},
            )


def _extract_gh_positionals(args: Sequence[str], *, value_flags: frozenset[str]) -> list[tuple[int, str]]:
    """跳过前置或穿插的全局/子命令选项，返回 `(原始下标, 位置参数)` 列表。"""
    positionals: list[tuple[int, str]] = []
    idx = 0
    end_of_flags = False
    while idx < len(args):
        tok = args[idx]
        if end_of_flags:
            positionals.append((idx, tok))
            idx += 1
            continue
        if tok == "--":
            end_of_flags = True
            idx += 1
            continue
        if tok.startswith("-"):
            if "=" in tok:
                idx += 1
                continue
            if tok in value_flags and idx + 1 < len(args):
                idx += 2
                continue
            idx += 1
            continue
        positionals.append((idx, tok))
        idx += 1
    return positionals


def _parse_gh_api_flag_step(api_args: Sequence[str], idx: int) -> tuple[int, str | None, bool, bool]:
    """解析 `gh api` 单个选项参数，返回 `(步进长度, 显式方法, 是否携带请求体字段, 是否 force=true)`。"""
    cur = api_args[idx]
    if cur in {"-X", "--method"} and idx + 1 < len(api_args):
        return 2, api_args[idx + 1].strip().upper(), False, False
    if cur.startswith("--method="):
        return 1, cur.split("=", 1)[1].strip().upper(), False, False
    if len(cur) > 2 and cur.startswith("-X"):
        return 1, cur[2:].strip().upper(), False, False
    if cur in _GH_BODY_FIELD_FLAGS and idx + 1 < len(api_args):
        val = api_args[idx + 1].strip().lower()
        return 2, None, True, val in {"force=true", "force=1"}
    if cur.startswith(("--raw-field=", "--field=", "--input=")) or (len(cur) > 2 and cur[:2] in {"-f", "-F"}):
        val = cur.split("=", 1)[1].strip().lower() if "=" in cur else cur[2:].strip().lower()
        return 1, None, True, val in {"force=true", "force=1"}
    if "=" in cur:
        return 1, None, False, False
    step = 2 if (cur in _GH_VALUE_FLAGS and idx + 1 < len(api_args)) else 1
    return step, None, False, False


def _check_gh_api_args(api_args: Sequence[str]) -> None:
    explicit_method: str | None = None
    has_body_field = False
    force_flag = False
    endpoint = ""
    idx = 0
    end_of_flags = False

    while idx < len(api_args):
        cur = api_args[idx]
        if end_of_flags or not cur.startswith("-"):
            endpoint = endpoint or cur
            idx += 1
            continue
        if cur == "--":
            end_of_flags = True
            idx += 1
            continue
        step, method_opt, body_opt, force_opt = _parse_gh_api_flag_step(api_args, idx)
        if method_opt is not None:
            explicit_method = method_opt
        has_body_field = has_body_field or body_opt
        force_flag = force_flag or force_opt
        idx += step

    if endpoint:
        effective_method = explicit_method or ("POST" if has_body_field else "GET")
        assert_github_http_operation_allowed(effective_method, endpoint, force=force_flag)


def _check_gh_cli_argv(tokens: list[str]) -> None:
    args = tokens[1:]
    positionals = _extract_gh_positionals(args, value_flags=_GH_VALUE_FLAGS)
    if not positionals:
        return
    subcmd_idx, raw_subcmd = positionals[0]
    subcmd = raw_subcmd.lower()
    sub_positionals = [tok.lower() for _, tok in positionals[1:]]

    if subcmd == "pr" and sub_positionals and sub_positionals[0] == "merge":
        log.warning("GitHub 安全守卫硬阻断 gh pr merge 命令", event_name="github_guard_blocked_cli_merge")
        raise GitHubForbiddenOperationError(
            "Executing 'gh pr merge' via Ello automation is strictly forbidden.",
            operation="gh_pr_merge",
        )
    if subcmd == "repo" and sub_positionals and sub_positionals[0] == "delete":
        raise GitHubForbiddenOperationError(
            "Executing 'gh repo delete' via Ello automation is strictly forbidden.",
            operation="gh_repo_delete",
        )
    if subcmd == "api":
        _check_gh_api_args(args[subcmd_idx + 1 :])


def _find_git_subcommand(tokens: list[str]) -> tuple[str | None, list[str]]:
    """跳过 `git` 全局前置选项（`-C` / `-c` / `--git-dir` 等），返回 `(子命令, 子命令后续参数)`。"""
    idx = 1
    while idx < len(tokens):
        tok = tokens[idx]
        if tok == "--":
            if idx + 1 < len(tokens):
                return tokens[idx + 1].lower(), tokens[idx + 2 :]
            return None, []
        if tok.startswith("-"):
            if "=" in tok:
                idx += 1
                continue
            if tok in _GIT_GLOBAL_VALUE_FLAGS and idx + 1 < len(tokens):
                idx += 2
                continue
            idx += 1
            continue
        return tok.lower(), tokens[idx + 1 :]
    return None, []


def _parse_git_push_args(push_args: Sequence[str]) -> tuple[list[str], bool, bool]:
    """解析 `git push` 选项与位置参数，返回 `(positionals, has_force, has_explicit_repo_flag)`。"""
    has_force = False
    has_explicit_repo_flag = False
    positional: list[str] = []
    idx = 0
    end_of_flags = False

    while idx < len(push_args):
        tok = push_args[idx]
        if end_of_flags or not tok.startswith("-"):
            positional.append(tok)
            idx += 1
            continue
        if tok == "--":
            end_of_flags = True
            idx += 1
            continue
        if tok in {"-f", "--force", "--force-with-lease"} or tok.startswith("--force-with-lease="):
            has_force = True
            idx += 1
            continue
        if tok == "--repo" and idx + 1 < len(push_args):
            has_explicit_repo_flag = True
            idx += 2
            continue
        if tok.startswith("--repo="):
            has_explicit_repo_flag = True
            idx += 1
            continue
        idx += 2 if ("=" not in tok and tok in _GIT_PUSH_VALUE_FLAGS and idx + 1 < len(push_args)) else 1
    return positional, has_force, has_explicit_repo_flag


def _check_git_push_argv(tokens: list[str]) -> None:
    subcmd, push_args = _find_git_subcommand(tokens)
    if subcmd != "push":
        return

    positional, has_force, has_explicit_repo_flag = _parse_git_push_args(push_args)
    refspecs = positional if has_explicit_repo_flag else positional[1:]
    for refspec in refspecs:
        target_branch = refspec.split(":", 1)[-1].lstrip("+")
        if is_protected_branch(target_branch):
            raise GitHubForbiddenOperationError(
                f"Direct push to protected branch '{target_branch}' is strictly forbidden.",
                operation="git_push_protected_branch",
                details={"branch": target_branch, "force": has_force},
            )


def assert_github_cli_argv_allowed(argv: Sequence[str]) -> None:
    """校验外部 `gh` / `git` 子进程参数数组，硬阻断 `gh pr merge` 及向保护分支直推/强推。"""
    tokens = [tok.strip() for tok in argv if tok.strip()]
    if not tokens:
        return
    exe = tokens[0].rsplit("/", 1)[-1].lower()
    if exe == "gh":
        _check_gh_cli_argv(tokens)
    elif exe == "git":
        _check_git_push_argv(tokens)


def format_github_actor_id(numeric_id: int | str | None) -> str | None:
    """将 GitHub 不可变数字 `user.id` 格式化为规范鉴权标识 `gh_uid:<numeric_id>`。"""
    if numeric_id is None:
        return None
    if isinstance(numeric_id, bool):
        return None
    if isinstance(numeric_id, int):
        return f"{GITHUB_UID_PREFIX}{numeric_id}" if numeric_id > 0 else None
    cleaned = numeric_id.strip()
    if cleaned.startswith(GITHUB_UID_PREFIX):
        cleaned = cleaned[len(GITHUB_UID_PREFIX) :]
    if _NUMERIC_ID_RE.fullmatch(cleaned):
        return f"{GITHUB_UID_PREFIX}{cleaned}"
    return None


def classify_github_actor_level(
    *,
    event_type: str,
    actor_id: str | None,
    owner_github_id: str | None = None,
    whitelist_peer_ids: Collection[str] = (),
) -> GitHubActorLevel:
    """严格按不可变数字 `gh_uid:<id>`（绝不按可变 login）判定事件身份级别。"""
    if event_type in SYSTEM_GITHUB_EVENTS:
        return "system"

    normalized_actor = format_github_actor_id(actor_id)
    if normalized_actor is None:
        return "other"

    normalized_owner = format_github_actor_id(owner_github_id)
    if normalized_owner is not None and normalized_actor == normalized_owner:
        return "owner"

    normalized_whitelist = {uid for raw in whitelist_peer_ids if (uid := format_github_actor_id(raw)) is not None}
    if normalized_actor in normalized_whitelist:
        return "member"

    return "other"


__all__ = [
    "GITHUB_UID_PREFIX",
    "SYSTEM_GITHUB_EVENTS",
    "assert_github_cli_argv_allowed",
    "assert_github_http_operation_allowed",
    "classify_github_actor_level",
    "format_github_actor_id",
    "is_protected_branch",
    "normalize_github_http_path",
]
