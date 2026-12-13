# pyright: strict
"""GitHub 能力层不可变领域模型（认证、身份解析、配额、状态快照、标准事件与 watch-pr）。"""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field, JsonValue, field_validator

from ello.models.enums import (
    GitHubCiStatus,
    GitHubMergeableState,
    GitHubObjectKind,
    GitHubObjectState,
)

type GitHubAuthMode = Literal["gh_cli", "pat", "github_app"]
type GitHubActorLevel = Literal["system", "owner", "member", "other"]
type RepoResolutionStatus = Literal["github", "not_github", "indeterminate"]
type GitHubRemoteProtocol = Literal["scp", "ssh", "git+ssh", "https", "http", "git"]


class _FrozenModel(BaseModel):
    model_config = ConfigDict(frozen=True, extra="forbid")


class GitHubAccountBinding(_FrozenModel):
    """项目级 GitHub 账号绑定（持久化至 `projects.gh_account_json`，不污染全局 `gh` 激活态）。"""

    host: str = Field(default="github.com", min_length=1, max_length=255)
    user: str = Field(min_length=1, max_length=128)

    @field_validator("host", "user")
    @classmethod
    def _strip_non_blank(cls, value: str) -> str:
        cleaned = value.strip()
        if not cleaned or any(ch.isspace() for ch in cleaned):
            raise ValueError("GitHub account host and user must be non-blank without whitespace.")
        return cleaned


class GhAccountInfo(_FrozenModel):
    """本机 `gh auth status` 探测到的单个 GitHub 账号状态。"""

    host: str = Field(min_length=1)
    user: str = Field(min_length=1)
    active: bool = False
    source: str = "keyring"
    scopes: tuple[str, ...] = ()
    token_valid: bool = True
    error: str | None = None


class GhScopeCheck(_FrozenModel):
    """单个必需或可选 GitHub Scope 的检查状态。"""

    scope: str = Field(min_length=1)
    required: bool = True
    present: bool = False


class GhAuthInventory(_FrozenModel):
    """本机 `gh` 认证全景探测结果（妥善容忍部分 host 失效导致的非零退出码）。"""

    gh_installed: bool = True
    accounts: tuple[GhAccountInfo, ...] = ()
    active_host: str | None = None
    active_user: str | None = None
    scope_checks: tuple[GhScopeCheck, ...] = ()
    missing_scopes_by_host: dict[str, tuple[str, ...]] = Field(default_factory=dict)
    refresh_commands: dict[str, str] = Field(default_factory=dict)
    raw_warning: str | None = None


class GitHubRepoIdentity(_FrozenModel):
    """经多协议解析与 OpenSSH 别名无损展开后的规范 GitHub 仓库标识。"""

    host: str = Field(min_length=1)
    owner: str = Field(min_length=1)
    repo: str = Field(min_length=1)
    remote_url: str = Field(min_length=1)
    raw_host: str = Field(min_length=1)
    protocol: GitHubRemoteProtocol
    api_base_url: str = Field(min_length=1)
    aliased: bool = False

    @property
    def full_name(self) -> str:
        """返回规范 `owner/repo` 字符串。"""
        return f"{self.owner}/{self.repo}"


class RepoResolutionResult(_FrozenModel):
    """Git Remote URL 三态解析结果（`indeterminate` 必须可重试，绝不错误缓存为非 GitHub）。"""

    status: RepoResolutionStatus
    identity: GitHubRepoIdentity | None = None
    error: str | None = None


class RateLimitSnapshot(_FrozenModel):
    """按 `(host, account)` 隔离的 GitHub Core REST 配额水位与熔断状态。"""

    host: str = Field(default="github.com", min_length=1)
    account: str = Field(default="default", min_length=1)
    limit: int = Field(default=5000, ge=0)
    remaining: int = Field(default=5000, ge=0)
    used: int = Field(default=0, ge=0)
    reset_at: str | None = None
    retry_after_until: str | None = None
    degraded: bool = False


class GitHubLinkSnapshotView(_FrozenModel):
    """挂载在 `WorkItemLinkView` / `WorkItemView` 上的实时 PR / Issue 只读状态快照。"""

    host: str = Field(default="github.com", min_length=1)
    owner: str = Field(min_length=1)
    repo: str = Field(min_length=1)
    kind: GitHubObjectKind = "pr"
    number: int = Field(ge=1)
    title: str = ""
    url: str = ""
    state: GitHubObjectState = "open"
    mergeable: GitHubMergeableState = "unknown"
    ci_status: GitHubCiStatus = "pending"
    ci_summary: str = ""
    unresolved_threads: int = Field(default=0, ge=0)
    head_sha: str | None = None
    base_branch: str | None = None
    synced_at: str = Field(min_length=1)


class GitHubRepoMappingView(_FrozenModel):
    """前端 Connectors 面板展示的受管项目 SSH Alias → GitHub 规范仓库映射条目。"""

    project_id: str = Field(min_length=1)
    project_name: str = Field(min_length=1)
    raw_host: str = Field(min_length=1)
    resolved_host: str = Field(min_length=1)
    full_name: str = Field(min_length=1)
    aliased: bool = False
    bound_account: GitHubAccountBinding | None = None


class GitHubConnectorStatusView(_FrozenModel):
    """GitHub 连接器结构化实时自检视图（认证方式、账号、Scope、免配额水位与 SSH 映射）。"""

    ok: bool
    auth_mode: GitHubAuthMode = "gh_cli"
    transport_mode: Literal["polling", "reverse"] = "polling"
    host: str = "github.com"
    active_user: str | None = None
    owner_github_id: str | None = None
    accounts: tuple[GhAccountInfo, ...] = ()
    scope_checks: tuple[GhScopeCheck, ...] = ()
    refresh_commands: dict[str, str] = Field(default_factory=dict)
    rate_limit: RateLimitSnapshot | None = None
    repo_mappings: tuple[GitHubRepoMappingView, ...] = ()
    active_watches: int = Field(default=0, ge=0)
    webhook_path: str | None = None
    error: str | None = None


class GitHubNormalizedEvent(_FrozenModel):
    """ETag 差分轮询器与直连 Webhook 共同产出的同构标准化 GitHub 事件。"""

    event_type: str = Field(min_length=1)
    host: str = Field(default="github.com", min_length=1)
    owner: str = Field(min_length=1)
    repo: str = Field(min_length=1)
    number: int = Field(ge=1)
    subject: str = Field(min_length=1)
    delivery_id: str = Field(min_length=1)
    state_key: str = Field(min_length=1)
    actor_id: str | None = None
    actor_login: str | None = None
    actor_level: GitHubActorLevel = "system"
    title: str = ""
    body: str = ""
    url: str = ""
    base_branch: str | None = None
    head_sha: str | None = None
    occurred_at: str = Field(min_length=1)
    source: Literal["poller", "webhook"] = "poller"
    extra: dict[str, JsonValue] = Field(default_factory=dict)

    def to_workflow_payload(self) -> dict[str, JsonValue]:
        """转换为 `WorkflowEngine.trigger_event` / `OnceWaitService.dispatch_event` 消费的标准字典载荷。"""
        payload: dict[str, JsonValue] = {
            "source": "github",
            "transport": self.source,
            "event_type": self.event_type,
            "host": self.host,
            "repo": f"{self.owner}/{self.repo}",
            "subject": self.subject,
            "number": self.number,
            "delivery_id": self.delivery_id,
            "state_key": self.state_key,
            "actor_level": self.actor_level,
            "occurred_at": self.occurred_at,
            "title": self.title,
            "body": self.body,
            "url": self.url,
        }
        if self.actor_id is not None:
            payload["actor_id"] = self.actor_id
        if self.actor_login is not None:
            payload["actor_login"] = self.actor_login
        if self.base_branch is not None:
            payload["base_branch"] = self.base_branch
        if self.head_sha is not None:
            payload["head_sha"] = self.head_sha
        if self.extra:
            payload["extra"] = dict(self.extra)
        return payload


class WatchPrInput(_FrozenModel):
    """注册 `watch-pr` 一次性 PR 监听编排原语的严格输入参数。"""

    subject: str = Field(min_length=3, max_length=256)
    bot_id: str = Field(min_length=1, max_length=128)
    session_id: str | None = Field(default=None, max_length=128)
    work_item_id: str | None = Field(default=None, max_length=128)
    timeout_seconds: int = Field(default=7200, ge=30, le=7 * 86400)
    max_fix: int = Field(default=2, ge=0, le=10)
    fix_attempt: int = Field(default=1, ge=1, le=10)
    host: str = Field(default="github.com", min_length=1, max_length=255)
    prompt: str | None = Field(default=None, max_length=8000)


class WatchPrView(_FrozenModel):
    """`watch-pr` 注册成功后的只读句柄视图。"""

    wait_id: str = Field(min_length=1)
    host: str = Field(min_length=1)
    repo: str = Field(min_length=1)
    number: int = Field(ge=1)
    subject: str = Field(min_length=1)
    owner_bot_id: str = Field(min_length=1)
    owner_session_id: str | None = None
    work_item_id: str | None = None
    events: tuple[str, ...]
    deadline_at: str = Field(min_length=1)
    fix_attempt: int = Field(ge=1)
    max_fix: int = Field(ge=0)
    state: str = Field(min_length=1)


__all__ = [
    "GhAccountInfo",
    "GhAuthInventory",
    "GhScopeCheck",
    "GitHubAccountBinding",
    "GitHubActorLevel",
    "GitHubAuthMode",
    "GitHubConnectorStatusView",
    "GitHubLinkSnapshotView",
    "GitHubNormalizedEvent",
    "GitHubRemoteProtocol",
    "GitHubRepoIdentity",
    "GitHubRepoMappingView",
    "RateLimitSnapshot",
    "RepoResolutionResult",
    "RepoResolutionStatus",
    "WatchPrInput",
    "WatchPrView",
]
