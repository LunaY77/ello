# pyright: strict
"""异步 `gh` Pull Request 与 CI Checks 查询服务：60s per-worktree TTL 缓存与全场景优雅降级。"""

from __future__ import annotations

import asyncio
import json
import time
from collections import OrderedDict
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any, Literal, cast
from weakref import WeakValueDictionary

from pydantic import BaseModel, ConfigDict, Field

from ello.core.logging import log
from ello.services.workspace._subprocess import (
    SubprocessRunner,
    normalize_utc_iso,
    run_subprocess,
    validate_git_ref_arg,
)
from ello.services.workspace.errors import NotAGitRepositoryError
from ello.services.workspace.git import GitService

DEFAULT_PR_CACHE_TTL_SEC = 60.0
DEFAULT_PR_MAX_CACHE_ENTRIES = 256
DEFAULT_GH_TIMEOUT_SEC = 15.0
GH_PR_JSON_FIELDS = "number,title,state,isDraft,url,headRefName,baseRefName,updatedAt,statusCheckRollup"

type PrStatus = Literal["draft", "open", "merged", "closed"]
type PrCheckStatus = Literal["passed", "failed", "pending", "neutral", "skipped", "cancelled"]
type PrUnavailableReason = Literal["gh_not_authenticated", "offline", "unsupported_provider"]


class PrCheckItem(BaseModel):
    """PR 关联的单条 CI Check 结构化状态。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    name: str = Field(min_length=1)
    status: PrCheckStatus
    url: str | None = None


class PrItem(BaseModel):
    """结构化 Pull Request 视图（纯 string 文案 + UTC ISO 8601 + 全量 4 态）。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    number: int = Field(ge=1)
    title: str
    status: PrStatus
    url: str = Field(min_length=1)
    head_branch: str = ""
    base_branch: str = ""
    updated_at: str = Field(min_length=1)
    checks: list[PrCheckItem] = Field(default_factory=list[PrCheckItem])


class PrListResult(BaseModel):
    """Worktree PR 查询结果；不可用时优雅降级返回 `available=false` 与标准 `reason`，绝不 500。"""

    model_config = ConfigDict(frozen=True, extra="forbid")

    available: bool
    reason: PrUnavailableReason | None = None
    items: list[PrItem] = Field(default_factory=list[PrItem])
    cached: bool = False


@dataclass(frozen=True, slots=True)
class _PrCacheEntry:
    result: PrListResult
    expires_at: float


def _normalize_pr_status(state: str, is_draft: bool) -> PrStatus:
    upper = state.strip().upper()
    if upper == "MERGED":
        return "merged"
    if upper == "CLOSED":
        return "closed"
    if is_draft:
        return "draft"
    return "open"


def _normalize_check_status(raw: dict[str, Any]) -> PrCheckStatus:
    conclusion = str(raw.get("conclusion") or "").strip().upper()
    state = str(raw.get("state") or "").strip().upper()
    status = str(raw.get("status") or "").strip().upper()

    terminal = conclusion or state
    if terminal in ("SUCCESS", "PASS"):
        return "passed"
    if terminal in ("FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "FAIL"):
        return "failed"
    if terminal == "SKIPPED":
        return "skipped"
    if terminal in ("NEUTRAL", "STALE"):
        return "neutral"
    if terminal == "CANCELLED":
        return "cancelled"
    if status == "COMPLETED":
        return "passed"
    return "pending"


def _parse_checks(raw_rollup: Any) -> list[PrCheckItem]:
    if not isinstance(raw_rollup, list):
        return []
    checks: list[PrCheckItem] = []
    for entry_obj in cast(list[Any], raw_rollup):
        if not isinstance(entry_obj, dict):
            continue
        entry = cast(dict[str, Any], entry_obj)
        raw_name = entry.get("name") or entry.get("context") or entry.get("workflowName")
        name = str(raw_name).strip() if raw_name else "check"
        raw_url = entry.get("detailsUrl") or entry.get("targetUrl")
        url = str(raw_url).strip() if isinstance(raw_url, str) and raw_url.strip() else None
        checks.append(
            PrCheckItem(
                name=name or "check",
                status=_normalize_check_status(entry),
                url=url,
            )
        )
    return checks


def _parse_pr_item(raw: dict[str, Any]) -> PrItem | None:
    number_raw = raw.get("number")
    url_raw = raw.get("url")
    if not isinstance(number_raw, int) or number_raw < 1:
        return None
    if not isinstance(url_raw, str) or not url_raw.strip():
        return None
    title = str(raw.get("title") or "")
    state = str(raw.get("state") or "OPEN")
    is_draft = bool(raw.get("isDraft", False))
    head_branch = str(raw.get("headRefName") or "")
    base_branch = str(raw.get("baseRefName") or "")
    updated_at = normalize_utc_iso(str(raw.get("updatedAt") or ""))
    checks = _parse_checks(raw.get("statusCheckRollup"))
    return PrItem(
        number=number_raw,
        title=title,
        status=_normalize_pr_status(state, is_draft),
        url=url_raw.strip(),
        head_branch=head_branch,
        base_branch=base_branch,
        updated_at=updated_at,
        checks=checks,
    )


def _classify_gh_error(stderr: str) -> PrUnavailableReason:
    lower = stderr.lower()
    auth_tokens = (
        "not logged into",
        "gh auth login",
        "authentication",
        "bad credentials",
        "no oauth token",
        "http 401",
        "http 403",
        "token",
        "unauthorized",
    )
    if any(token in lower for token in auth_tokens):
        return "gh_not_authenticated"
    unsupported_tokens = (
        "none of the git remotes",
        "not a git repository",
        "could not determine base repository",
        "unsupported",
        "no git remotes",
    )
    if any(token in lower for token in unsupported_tokens):
        return "unsupported_provider"
    return "offline"


def _parse_gh_json_items(raw_json: Any, *, expect_list: bool) -> list[PrItem]:
    if not expect_list:
        if not isinstance(raw_json, dict):
            return []
        parsed = _parse_pr_item(cast(dict[str, Any], raw_json))
        return [parsed] if parsed is not None else []
    if not isinstance(raw_json, list):
        return []
    items: list[PrItem] = []
    for entry_obj in cast(list[Any], raw_json):
        if not isinstance(entry_obj, dict):
            continue
        parsed = _parse_pr_item(cast(dict[str, Any], entry_obj))
        if parsed is not None:
            items.append(parsed)
    return items


class PrService:
    """封装异步 `gh pr list/view` 与 60s per-worktree TTL 缓存，全场景优雅降级。"""

    def __init__(
        self,
        git_service: GitService,
        *,
        cache_ttl_sec: float = DEFAULT_PR_CACHE_TTL_SEC,
        max_cache_entries: int = DEFAULT_PR_MAX_CACHE_ENTRIES,
        timeout_sec: float = DEFAULT_GH_TIMEOUT_SEC,
        runner: SubprocessRunner | None = None,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        if cache_ttl_sec <= 0:
            raise ValueError("cache_ttl_sec must be > 0")
        if max_cache_entries < 1:
            raise ValueError("max_cache_entries must be >= 1")
        if timeout_sec <= 0:
            raise ValueError("timeout_sec must be > 0")
        self._git = git_service
        self._cache_ttl_sec = cache_ttl_sec
        self._max_cache_entries = max_cache_entries
        self._timeout_sec = timeout_sec
        self._runner: SubprocessRunner = runner or run_subprocess
        self._clock = clock
        self._cache: OrderedDict[tuple[str, str], _PrCacheEntry] = OrderedDict()
        self._key_locks: WeakValueDictionary[tuple[str, str], asyncio.Lock] = WeakValueDictionary()

    def _get_lock(self, key: tuple[str, str]) -> asyncio.Lock:
        lock = self._key_locks.get(key)
        if lock is None:
            lock = asyncio.Lock()
            self._key_locks[key] = lock
        return lock

    def _read_cache(self, key: tuple[str, str]) -> PrListResult | None:
        entry = self._cache.get(key)
        if entry is None:
            return None
        if self._clock() >= entry.expires_at:
            self._cache.pop(key, None)
            return None
        self._cache.move_to_end(key)
        return entry.result.model_copy(update={"cached": True})

    def _write_cache(self, key: tuple[str, str], result: PrListResult) -> None:
        self._cache[key] = _PrCacheEntry(
            result=result.model_copy(update={"cached": False}),
            expires_at=self._clock() + self._cache_ttl_sec,
        )
        self._cache.move_to_end(key)
        while len(self._cache) > self._max_cache_entries:
            self._cache.popitem(last=False)

    def invalidate(self, worktree_id: str) -> None:
        """清除指定 Worktree 的全部 PR 缓存条目。"""
        to_remove = [key for key in self._cache if key[0] == worktree_id]
        for key in to_remove:
            self._cache.pop(key, None)

    def clear_cache(self) -> None:
        """清空全部 PR TTL 缓存。"""
        self._cache.clear()

    async def list_prs(
        self,
        worktree_id: str,
        *,
        repo_path: str | None = None,
        refresh: bool = False,
    ) -> PrListResult:
        """查询指定 Worktree 关联的 GitHub PR 与 CI Checks，命中 60s TTL 缓存直接返回。"""
        norm_rel = "" if repo_path is None else repo_path.strip().replace("\\", "/").strip("/")
        cache_key = (worktree_id, norm_rel)
        if not refresh:
            cached = self._read_cache(cache_key)
            if cached is not None:
                return cached

        async with self._get_lock(cache_key):
            if not refresh:
                cached = self._read_cache(cache_key)
                if cached is not None:
                    return cached

            result = await self._fetch_prs(worktree_id, repo_path=repo_path)
            self._write_cache(cache_key, result)
            return result

    async def view_pr(
        self,
        worktree_id: str,
        pr_ref: str | int,
        *,
        repo_path: str | None = None,
    ) -> PrListResult:
        """通过 `gh pr view` 查询单个 PR 与 CI Checks 状态，异常时优雅降级。"""
        ref_str = str(pr_ref) if isinstance(pr_ref, int) else validate_git_ref_arg(pr_ref, label="pr_ref")
        try:
            repo_dir, _norm_rel, _branch, _remote, provider = await self._git.get_worktree_repo_context(
                worktree_id,
                repo_path=repo_path,
            )
        except NotAGitRepositoryError:
            return PrListResult(available=False, reason="unsupported_provider", items=[], cached=False)

        if provider != "github":
            return PrListResult(available=False, reason="unsupported_provider", items=[], cached=False)

        argv = ["gh", "pr", "view", ref_str, "--json", GH_PR_JSON_FIELDS]
        return await self._exec_gh_and_parse(argv, cwd=repo_dir, expect_list=False)

    async def _fetch_prs(self, worktree_id: str, *, repo_path: str | None) -> PrListResult:
        try:
            repo_dir, _norm_rel, branch, _remote, provider = await self._git.get_worktree_repo_context(
                worktree_id,
                repo_path=repo_path,
            )
        except NotAGitRepositoryError:
            return PrListResult(available=False, reason="unsupported_provider", items=[], cached=False)

        if provider != "github":
            return PrListResult(available=False, reason="unsupported_provider", items=[], cached=False)

        argv = ["gh", "pr", "list", "--state", "all", "--limit", "20"]
        if branch:
            argv.extend(["--head", branch])
        argv.extend(["--json", GH_PR_JSON_FIELDS])
        return await self._exec_gh_and_parse(argv, cwd=repo_dir, expect_list=True)

    async def _exec_gh_and_parse(
        self,
        argv: list[str],
        *,
        cwd: str,
        expect_list: bool,
    ) -> PrListResult:
        try:
            res = await self._runner(argv, cwd=cwd, timeout=self._timeout_sec)
        except FileNotFoundError:
            log.info("本机未安装 gh CLI，PR 查询降级返回 gh_not_authenticated", event_name="workspace_pr_gh_missing")
            return PrListResult(available=False, reason="gh_not_authenticated", items=[], cached=False)
        except TimeoutError:
            log.warning("gh CLI 查询超时，降级返回 offline", event_name="workspace_pr_gh_timeout")
            return PrListResult(available=False, reason="offline", items=[], cached=False)
        except OSError as exc:
            log.warning(
                "gh CLI 启动失败，降级返回 gh_not_authenticated",
                event_name="workspace_pr_gh_spawn_failed",
                error=str(exc),
            )
            return PrListResult(available=False, reason="gh_not_authenticated", items=[], cached=False)

        if res.returncode != 0:
            reason = _classify_gh_error(res.stderr_text or res.stdout_text)
            log.info(
                "gh CLI 返回非零退出码",
                event_name="workspace_pr_gh_nonzero",
                returncode=res.returncode,
                reason=reason,
            )
            return PrListResult(available=False, reason=reason, items=[], cached=False)

        try:
            raw_json = json.loads(res.stdout_text or ("[]" if expect_list else "{}"))
        except json.JSONDecodeError:
            log.warning("gh CLI 输出非合法 JSON，降级返回 offline", event_name="workspace_pr_gh_invalid_json")
            return PrListResult(available=False, reason="offline", items=[], cached=False)

        items = _parse_gh_json_items(raw_json, expect_list=expect_list)
        return PrListResult(available=True, reason=None, items=items, cached=False)


__all__ = [
    "DEFAULT_GH_TIMEOUT_SEC",
    "DEFAULT_PR_CACHE_TTL_SEC",
    "DEFAULT_PR_MAX_CACHE_ENTRIES",
    "GH_PR_JSON_FIELDS",
    "PrCheckItem",
    "PrCheckStatus",
    "PrItem",
    "PrListResult",
    "PrService",
    "PrStatus",
    "PrUnavailableReason",
]
