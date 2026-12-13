# pyright: strict
"""GitHub 安全红线守卫：硬禁自动合并 PR 与直推保护分支、不可变数字 `actor_id` 身份分级。"""

from __future__ import annotations

import re
from collections.abc import Collection, Sequence

from ello.core.logging import log

from .errors import GitHubForbiddenOperationError
from .models import GitHubActorLevel

GITHUB_UID_PREFIX = "gh_uid:"

# 系统状态类事件不代表外部用户下达指令
SYSTEM_GITHUB_EVENTS: frozenset[str] = frozenset(
    {
        "github.ci_passed",
        "github.ci_failed",
        "github.ci_finished",
        "github.pr_conflicted",
    }
)

# 禁止自动合并或篡改仓库安全边界的 REST 路径匹配
_PR_MERGE_PATH_RE = re.compile(r"^/?repos/[^/]+/[^/]+/pulls/\d+/merge/?$", re.IGNORECASE)
_REPO_DELETE_PATH_RE = re.compile(r"^/?repos/[^/]+/[^/]+/?$", re.IGNORECASE)
_REPO_ADMIN_PATH_RE = re.compile(
    r"^/?repos/[^/]+/[^/]+/(branches/[^/]+/protection|rulesets|collaborators|actions/secrets|environments)(/.*)?$",
    re.IGNORECASE,
)
_GIT_REF_UPDATE_RE = re.compile(r"^/?repos/[^/]+/[^/]+/git/refs/heads/(.+?)/?$", re.IGNORECASE)
_PROTECTED_BRANCH_PATTERNS: tuple[re.Pattern[str], ...] = (
    re.compile(r"^(main|master|dev)$", re.IGNORECASE),
    re.compile(r"^release/.+$", re.IGNORECASE),
)
_NUMERIC_ID_RE = re.compile(r"^[1-9][0-9]*$")


def is_protected_branch(branch: str) -> bool:
    """判断分支名是否属于受保护主干或发布分支（`main` / `master` / `dev` / `release/*`）。"""
    normalized = branch.strip().removeprefix("refs/heads/")
    if not normalized:
        return False
    return any(pattern.fullmatch(normalized) for pattern in _PROTECTED_BRANCH_PATTERNS)


def assert_github_http_operation_allowed(
    method: str,
    path: str,
    *,
    force: bool = False,
) -> None:
    """校验 GitHub REST API 请求是否触碰安全红线，禁止自动合并 PR、删仓、改权限或直推保护分支。"""
    upper_method = method.strip().upper()
    clean_path = path.split("?", 1)[0].strip()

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


def _check_gh_cli_argv(tokens: list[str]) -> None:
    lower_tokens = [tok.lower() for tok in tokens[1:]]
    if len(lower_tokens) >= 2 and lower_tokens[0] == "pr" and lower_tokens[1] == "merge":
        log.warning("GitHub 安全守卫硬阻断 gh pr merge 命令", event_name="github_guard_blocked_cli_merge")
        raise GitHubForbiddenOperationError(
            "Executing 'gh pr merge' via Ello automation is strictly forbidden.",
            operation="gh_pr_merge",
        )
    if len(lower_tokens) >= 2 and lower_tokens[0] == "repo" and lower_tokens[1] == "delete":
        raise GitHubForbiddenOperationError(
            "Executing 'gh repo delete' via Ello automation is strictly forbidden.",
            operation="gh_repo_delete",
        )
    if not lower_tokens or lower_tokens[0] != "api":
        return

    method = "GET"
    endpoint = ""
    idx = 2
    while idx < len(tokens):
        cur = tokens[idx]
        if cur in {"-X", "--method"} and idx + 1 < len(tokens):
            method = tokens[idx + 1]
            idx += 2
            continue
        if not cur.startswith("-") and not endpoint:
            endpoint = cur
        idx += 1
    if endpoint:
        assert_github_http_operation_allowed(method, endpoint)


def _check_git_push_argv(tokens: list[str]) -> None:
    if len(tokens) < 2 or tokens[1].lower() != "push":
        return
    has_force = any(
        tok in {"-f", "--force", "--force-with-lease"} or tok.startswith("--force-with-lease=") for tok in tokens[2:]
    )
    positional = [tok for tok in tokens[2:] if not tok.startswith("-")]
    for refspec in positional[1:]:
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
]
