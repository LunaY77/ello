# pyright: strict
"""GitHub 统一能力门面（`GitHubService`）：聚合认证、SSH 别名解析、ETag 304 客户端、快照仓储与 `watch-pr`。"""

from __future__ import annotations

import json
from collections.abc import Collection
from typing import Any, cast

from sqlalchemy import select

from ello.core.database import Database
from ello.core.logging import log
from ello.models import ProjectRow
from ello.models.enums import GitHubCiStatus, GitHubMergeableState, GitHubObjectState
from ello.services.connectors.secrets import SecretStore
from ello.services.realtime.hub import RealtimeHub

from .auth import GhAuthService
from .errors import GitHubAuthError, GitHubValidationError
from .identity import GitHubIdentityResolver, parse_github_ref
from .models import (
    GitHubAccountBinding,
    GitHubAuthMode,
    GitHubConnectorStatusView,
    GitHubLinkSnapshotView,
    GitHubNormalizedEvent,
    GitHubRepoMappingView,
    RateLimitSnapshot,
    WatchPrInput,
    WatchPrView,
)
from .rate_limit import GitHubRateLimitTracker
from .revalidation import GitHubRevalidatingClient, RevalidatedResponse
from .snapshot_repository import (
    GitHubSnapshotRepository,
    SnapshotUpsertInput,
    diff_snapshot_to_events,
)
from .watch_pr import GitHubWatchPrService, OnceWaitPort


def parse_project_gh_account(raw: str | None) -> GitHubAccountBinding | None:
    """安全反序列化 `projects.gh_account_json` 为强类型 `GitHubAccountBinding`。"""
    if not raw or not raw.strip():
        return None
    try:
        parsed: object = json.loads(raw)
    except ValueError:
        return None
    if not isinstance(parsed, dict):
        return None
    try:
        return GitHubAccountBinding.model_validate(parsed)
    except ValueError:
        return None


def _derive_pr_state(pr_data: dict[str, Any]) -> GitHubObjectState:
    if pr_data.get("merged_at") or pr_data.get("merged") is True:
        return "merged"
    raw_state = str(pr_data.get("state") or "open").strip().lower()
    if raw_state == "closed":
        return "closed"
    if pr_data.get("draft") is True:
        return "draft"
    return "open"


def _derive_mergeable(pr_data: dict[str, Any]) -> GitHubMergeableState:
    mergeable_state = str(pr_data.get("mergeable_state") or "").strip().lower()
    if mergeable_state == "dirty":
        return "conflicted"
    mergeable_flag = pr_data.get("mergeable")
    if mergeable_flag is False:
        return "conflicted"
    if mergeable_flag is True:
        return "mergeable"
    return "unknown"


def summarize_check_runs(check_runs: list[dict[str, Any]]) -> tuple[GitHubCiStatus, str]:
    """根据 GitHub Check Runs 列表计算归一化 CI 状态与简洁摘要（如 `4/4 passed`）。"""
    if not check_runs:
        return "neutral", "0 checks"
    total = len(check_runs)
    passed = 0
    failed = 0
    pending = 0
    for run in check_runs:
        status = str(run.get("status") or "").strip().lower()
        conclusion = str(run.get("conclusion") or "").strip().lower()
        if status != "completed":
            pending += 1
            continue
        if conclusion in {"success", "neutral", "skipped"}:
            passed += 1
        else:
            failed += 1
    if failed > 0:
        return "failed", f"{failed} failed ({passed}/{total} passed)"
    if pending > 0:
        return "pending", f"{passed}/{total} passed ({pending} running)"
    return "passed", f"{passed}/{total} passed"


def count_unresolved_review_threads(reviews: list[dict[str, Any]]) -> int:
    """统计最近状态仍为 `CHANGES_REQUESTED` 的审阅者数量作为未解决审阅线索。"""
    latest_by_user: dict[str, str] = {}
    for review in reviews:
        user_raw = review.get("user")
        state = str(review.get("state") or "").strip().upper()
        if not isinstance(user_raw, dict) or state not in {"APPROVED", "CHANGES_REQUESTED", "DISMISSED"}:
            continue
        user = cast(dict[str, Any], user_raw)
        uid = user.get("id")
        key = str(uid) if uid is not None else str(user.get("login") or "")
        if key:
            latest_by_user[key] = state
    return sum(1 for state in latest_by_user.values() if state == "CHANGES_REQUESTED")


class GitHubService:
    """Ello GitHub 能力层统一门面（不依赖 connectors/router，保持严格单向依赖）。"""

    def __init__(
        self,
        db: Database,
        *,
        realtime: RealtimeHub | None = None,
        once_waits: OnceWaitPort | None = None,
        auth: GhAuthService | None = None,
        identity: GitHubIdentityResolver | None = None,
        rate_limits: GitHubRateLimitTracker | None = None,
        client: GitHubRevalidatingClient | None = None,
    ) -> None:
        self._db = db
        self._realtime = realtime
        self._auth = auth or GhAuthService()
        self._identity = identity or GitHubIdentityResolver()
        self._rate_limits = rate_limits or GitHubRateLimitTracker()
        self._client = client or GitHubRevalidatingClient(rate_limits=self._rate_limits)
        self._snapshots = GitHubSnapshotRepository(db, realtime=realtime)
        if once_waits is None:
            from ello.services.workflows.once_wait import OnceWaitService

            resolved_waits: OnceWaitPort = cast(OnceWaitPort, OnceWaitService(db))
        else:
            resolved_waits = once_waits
        self._watch_pr = GitHubWatchPrService(resolved_waits)

    @property
    def auth(self) -> GhAuthService:
        """认证探测与多账号短期 Token 缓存服务。"""
        return self._auth

    @property
    def identity(self) -> GitHubIdentityResolver:
        """Git Remote 多协议解析与 OpenSSH 别名展开器。"""
        return self._identity

    @property
    def rate_limits(self) -> GitHubRateLimitTracker:
        """按 `(host, account)` 隔离的配额水位追踪器。"""
        return self._rate_limits

    @property
    def client(self) -> GitHubRevalidatingClient:
        """支持 `ETag / If-None-Match` 304 免配额的异步 REST 客户端。"""
        return self._client

    @property
    def snapshots(self) -> GitHubSnapshotRepository:
        """`github_object_snapshots` SQLite 持久化与差分仓储。"""
        return self._snapshots

    @property
    def watch_pr_service(self) -> GitHubWatchPrService:
        """`watch-pr` 编排原语服务。"""
        return self._watch_pr

    async def aclose(self) -> None:
        """释放底层 HTTP 连接池并清空临时缓存。"""
        await self._client.aclose()

    async def resolve_project_account(self, project_id: str | None) -> GitHubAccountBinding | None:
        """读取指定受管 Project 绑定的独立 GitHub 账号配置（Worktree 自动继承）。"""
        if not project_id:
            return None
        async with self._db.read_session() as session:
            row = await session.get(ProjectRow, project_id)
            if row is None:
                return None
            return parse_project_gh_account(row.gh_account_json)

    async def list_project_repo_mappings(self) -> list[GitHubRepoMappingView]:
        """扫描全部未归档受管 Project，展开 SSH Alias 并返回识别出的 GitHub 仓库映射列表。"""
        async with self._db.read_session() as session:
            rows = list(
                (
                    await session.execute(
                        select(ProjectRow)
                        .where(ProjectRow.archived_at.is_(None))
                        .order_by(ProjectRow.updated_at.desc())
                    )
                )
                .scalars()
                .all()
            )
        mappings: list[GitHubRepoMappingView] = []
        for row in rows:
            if not row.repo_remote:
                continue
            resolved = await self._identity.resolve_remote(row.repo_remote)
            if resolved.status != "github" or resolved.identity is None:
                continue
            mappings.append(
                GitHubRepoMappingView(
                    project_id=row.id,
                    project_name=row.name,
                    raw_host=resolved.identity.raw_host,
                    resolved_host=resolved.identity.host,
                    full_name=resolved.identity.full_name,
                    aliased=resolved.identity.aliased,
                    bound_account=parse_project_gh_account(row.gh_account_json),
                )
            )
        return mappings

    async def build_status(
        self,
        *,
        auth_mode: GitHubAuthMode = "gh_cli",
        transport_mode: str | None = None,
        host: str = "github.com",
        account_binding: GitHubAccountBinding | None = None,
        secrets: SecretStore | None = None,
        secret_ref: str | None = None,
        app_id: str | None = None,
        installation_id: str | None = None,
        owner_github_id: str | None = None,
        connector_id: str | None = None,
        require_workflow_scope: bool = False,
    ) -> GitHubConnectorStatusView:
        """执行非破坏性全量诊断：本机 `gh` 账号、Scope 检查、免配额 `GET /rate_limit` 水位与 SSH 仓库映射。"""
        eff_transport = "reverse" if transport_mode == "reverse" else "polling"
        inventory = await self._auth.probe_gh_inventory(require_workflow_scope=require_workflow_scope)
        active_watches = len(await self._watch_pr.list_active_watches())
        repo_mappings = await self.list_project_repo_mappings()
        webhook_path = f"/v1/connectors/{connector_id}/webhooks/github" if connector_id else None

        rate_limit: RateLimitSnapshot | None = None
        active_user = account_binding.user if account_binding is not None else inventory.active_user
        effective_host = account_binding.host if account_binding is not None else (inventory.active_host or host)
        error_msg: str | None = None
        ok = False

        try:
            token, account_label = await self._auth.resolve_token(
                auth_mode=auth_mode,
                host=effective_host,
                account_binding=account_binding,
                secrets=secrets,
                secret_ref=secret_ref,
                app_id=app_id,
                installation_id=installation_id,
            )
            rate_limit = await self._client.fetch_rate_limit(
                host=effective_host,
                account=account_label,
                token=token,
            )
            ok = True
        except GitHubAuthError as exc:
            error_msg = exc.message
        except Exception as exc:  # noqa: BLE001  # 诊断接口聚合网络异常，绝不 500
            error_msg = f"{type(exc).__name__}: {exc}"

        return GitHubConnectorStatusView(
            ok=ok,
            auth_mode=auth_mode,
            transport_mode=eff_transport,
            host=effective_host,
            active_user=active_user,
            owner_github_id=owner_github_id,
            accounts=inventory.accounts,
            scope_checks=inventory.scope_checks,
            refresh_commands=inventory.refresh_commands,
            rate_limit=rate_limit,
            repo_mappings=tuple(repo_mappings),
            active_watches=active_watches,
            webhook_path=webhook_path,
            error=error_msg,
        )

    async def sync_pr_snapshot(
        self,
        *,
        host: str = "github.com",
        owner: str,
        repo: str,
        number: int,
        token: str,
        account: str = "default",
        bypass_cache: bool = False,
        include_reviews: bool = True,
        owner_github_id: str | None = None,
        whitelist_peer_ids: Collection[str] = (),
    ) -> tuple[GitHubLinkSnapshotView, list[GitHubNormalizedEvent], RevalidatedResponse]:
        """以 `ETag / If-None-Match` 同步单个 PR 状态与 CI 汇总，持久化快照并返回差分事件。"""
        pr_resp = await self._client.get_json(
            host=host,
            account=account,
            token=token,
            endpoint=f"/repos/{owner}/{repo}/pulls/{number}",
            bypass_cache=bypass_cache,
        )
        pr_raw: object = pr_resp.data
        pr_data = cast(dict[str, Any], pr_raw) if isinstance(pr_raw, dict) else {}

        head_raw = pr_data.get("head")
        head_sha = str(cast(dict[str, Any], head_raw).get("sha") or "") if isinstance(head_raw, dict) else ""
        base_raw = pr_data.get("base")
        base_branch = str(cast(dict[str, Any], base_raw).get("ref") or "") if isinstance(base_raw, dict) else None

        ci_status: GitHubCiStatus | None = None
        ci_summary: str | None = None
        if head_sha:
            try:
                checks_resp = await self._client.get_json(
                    host=host,
                    account=account,
                    token=token,
                    endpoint=f"/repos/{owner}/{repo}/commits/{head_sha}/check-runs",
                    bypass_cache=bypass_cache,
                )
                checks_raw: object = checks_resp.data
                checks_data = cast(dict[str, Any], checks_raw) if isinstance(checks_raw, dict) else {}
                raw_runs = checks_data.get("check_runs")
                if isinstance(raw_runs, list):
                    ci_status, ci_summary = summarize_check_runs(
                        [cast(dict[str, Any], item) for item in cast(list[object], raw_runs) if isinstance(item, dict)]
                    )
            except Exception as exc:  # noqa: BLE001  # 仅局部降级并保留既有快照，严禁静默覆写
                log.warning(
                    "同步 GitHub PR check-runs 失败，保留既有 CI 快照状态",
                    event_name="github_pr_check_runs_sync_failed",
                    host=host,
                    repo=f"{owner}/{repo}",
                    number=number,
                    head_sha=head_sha,
                    error=str(exc),
                )

        unresolved_threads: int | None = None
        if include_reviews:
            try:
                reviews_resp = await self._client.get_json(
                    host=host,
                    account=account,
                    token=token,
                    endpoint=f"/repos/{owner}/{repo}/pulls/{number}/reviews",
                    bypass_cache=bypass_cache,
                )
                reviews_raw: object = reviews_resp.data
                if isinstance(reviews_raw, list):
                    unresolved_threads = count_unresolved_review_threads(
                        [
                            cast(dict[str, Any], item)
                            for item in cast(list[object], reviews_raw)
                            if isinstance(item, dict)
                        ]
                    )
            except Exception as exc:  # noqa: BLE001  # 仅局部降级并保留既有审阅计数，严禁静默归零
                log.warning(
                    "同步 GitHub PR reviews 失败，保留既有审阅线索计数",
                    event_name="github_pr_reviews_sync_failed",
                    host=host,
                    repo=f"{owner}/{repo}",
                    number=number,
                    error=str(exc),
                )

        derived_mergeable = _derive_mergeable(pr_data)
        upsert_in = SnapshotUpsertInput(
            host=host,
            owner=owner,
            repo=repo,
            kind="pr",
            number=number,
            title=str(pr_data.get("title") or ""),
            url=str(pr_data.get("html_url") or f"https://{host}/{owner}/{repo}/pull/{number}"),
            state=_derive_pr_state(pr_data),
            mergeable=derived_mergeable if derived_mergeable != "unknown" else None,
            ci_status=ci_status,
            ci_summary=ci_summary,
            unresolved_threads=unresolved_threads,
            head_sha=head_sha or None,
            base_branch=base_branch,
            etag=pr_resp.etag,
        )
        previous, current = await self._snapshots.upsert_snapshot(upsert_in)
        events = diff_snapshot_to_events(
            previous,
            current,
            source="poller",
            owner_github_id=owner_github_id,
            whitelist_peer_ids=whitelist_peer_ids,
        )
        log.debug(
            "完成 GitHub PR 快照条件同步",
            event_name="github_pr_snapshot_synced",
            repo=f"{owner}/{repo}",
            number=number,
            not_modified=pr_resp.not_modified,
            spend=pr_resp.spend,
            events=len(events),
        )
        return current, events, pr_resp

    async def view_pr(
        self,
        ref: str,
        *,
        host: str = "github.com",
        account_binding: GitHubAccountBinding | None = None,
        bypass_cache: bool = False,
    ) -> tuple[GitHubLinkSnapshotView, RevalidatedResponse]:
        """按 `owner/repo#123` 或 PR URL 通过本机 `gh` Token 与 ETag 304 同步并返回最新 PR 快照。"""
        parsed = parse_github_ref(ref, default_host=host, default_kind="pr")
        if parsed is None:
            raise GitHubValidationError(
                f"Invalid GitHub PR reference '{ref}'.",
                details={"ref": ref},
            )
        ref_host, owner, repo, _kind, number = parsed
        token, account = await self._auth.resolve_token(
            auth_mode="gh_cli",
            host=ref_host,
            account_binding=account_binding,
        )
        snapshot, _events, resp = await self.sync_pr_snapshot(
            host=ref_host,
            owner=owner,
            repo=repo,
            number=number,
            token=token,
            account=account,
            bypass_cache=bypass_cache,
        )
        return snapshot, resp

    async def watch_pr(self, payload: WatchPrInput) -> WatchPrView:
        """注册 `watch-pr` 一次性监听（委托 `GitHubWatchPrService`）。"""
        return await self._watch_pr.watch_pr(payload)


__all__ = [
    "GitHubService",
    "count_unresolved_review_threads",
    "parse_project_gh_account",
    "summarize_check_runs",
]
