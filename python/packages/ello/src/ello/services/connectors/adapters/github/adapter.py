# pyright: strict
"""GitHub 可插拔连接器适配器：零配置 `gh_cli` / `pat` / `github_app` 三模认证、分级 ETag 轮询与直连 Webhook。"""

from __future__ import annotations

import json
import time
from collections.abc import Awaitable, Callable, Collection
from dataclasses import dataclass
from datetime import timedelta
from typing import Literal, cast

from pydantic import BaseModel, ConfigDict, Field

from ello.core.logging import log
from ello.models import ConnectorConnectionState
from ello.services.github.auth import GhAuthService
from ello.services.github.errors import GitHubAuthError
from ello.services.github.guards import assert_github_http_operation_allowed, format_github_actor_id
from ello.services.github.identity import parse_github_ref
from ello.services.github.models import (
    GitHubAccountBinding,
    GitHubAuthMode,
    GitHubConnectorStatusView,
    GitHubNormalizedEvent,
)
from ello.services.github.revalidation import GitHubRevalidatingClient
from ello.services.github.service import GitHubService
from ello.services.sessions.idempotency import IdempotencyKeyRepository

from ...errors import DeliveryError
from ...models import extract_encrypt_key_ref
from ...protocol import (
    AdapterHealth,
    AdapterProbeResult,
    AdapterRegistry,
    ConnectorConfig,
    ConnectorContext,
    DeliveryReceipt,
    OutboundPayload,
    utc_now_iso,
)
from ...secrets import SecretStore
from .poller import GitHubEventPoller
from .webhook import EventDispatchCallback, GitHubWebhookHandler, WebhookProcessResult

GITHUB_KIND = "github"


class GitHubAdapterConfig(BaseModel):
    """GitHub 连接器非敏感扩展配置（存放在 `connectors.config_json` 中）。"""

    model_config = ConfigDict(frozen=True, extra="ignore")

    auth_mode: GitHubAuthMode = "gh_cli"
    host: str = Field(default="github.com", min_length=1, max_length=255)
    account_user: str | None = Field(default=None, max_length=128)
    installation_id: str | None = Field(default=None, max_length=64)
    owner_github_id: str | None = Field(default=None, max_length=64)
    require_workflow_scope: bool = False
    enable_channel_mentions: bool = False
    chunk_chars: int = Field(default=60000, ge=256, le=65000)


@dataclass(slots=True)
class _GitHubRuntimeBinding:
    """运行期由装配层注入的共享能力句柄（未绑定时适配器仍可独立完成 `probe` 与测试）。"""

    github_service: GitHubService | None = None
    idempotency_repo: IdempotencyKeyRepository | None = None
    on_event: EventDispatchCallback | None = None
    whitelist_lookup: Callable[[str], Awaitable[Collection[str]]] | None = None


_RUNTIME_BINDING = _GitHubRuntimeBinding()


def bind_github_adapter_runtime(
    *,
    github_service: GitHubService | None,
    idempotency_repo: IdempotencyKeyRepository | None = None,
    on_event: EventDispatchCallback | None = None,
    whitelist_lookup: Callable[[str], Awaitable[Collection[str]]] | None = None,
) -> None:
    """在应用装配阶段将 `GitHubService` 与事件分发回调注入 GitHub 适配器工厂。"""
    _RUNTIME_BINDING.github_service = github_service
    _RUNTIME_BINDING.idempotency_repo = idempotency_repo
    _RUNTIME_BINDING.on_event = on_event
    _RUNTIME_BINDING.whitelist_lookup = whitelist_lookup


class GitHubAdapter:
    """GitHub 事件与研发编排连接器适配器（实现 `ConnectorAdapter` 协议）。"""

    kind: str = GITHUB_KIND

    def __init__(
        self,
        config: ConnectorConfig,
        secrets: SecretStore,
        *,
        github_service: GitHubService | None = None,
        idempotency_repo: IdempotencyKeyRepository | None = None,
        on_event: EventDispatchCallback | None = None,
        whitelist_lookup: Callable[[str], Awaitable[Collection[str]]] | None = None,
    ) -> None:
        self._connector_config = config
        self._secrets = secrets
        self._adapter_config = GitHubAdapterConfig.model_validate(config.config)
        self._github_service = github_service if github_service is not None else _RUNTIME_BINDING.github_service
        self._idempotency_repo = idempotency_repo if idempotency_repo is not None else _RUNTIME_BINDING.idempotency_repo
        self._on_event = on_event if on_event is not None else _RUNTIME_BINDING.on_event
        self._whitelist_lookup = whitelist_lookup if whitelist_lookup is not None else _RUNTIME_BINDING.whitelist_lookup

        self.chunk_limit: int = self._adapter_config.chunk_chars
        self.dedupe_window: timedelta | None = timedelta(hours=24)

        self._ctx: ConnectorContext | None = None
        self._state: ConnectorConnectionState = "disconnected"
        self._last_error: str | None = None
        self._poller: GitHubEventPoller | None = None
        self._standalone_auth: GhAuthService | None = None
        self._standalone_client: GitHubRevalidatingClient | None = None
        self._webhook_handler = GitHubWebhookHandler(
            snapshots=self._github_service.snapshots if self._github_service is not None else None,
            idempotency_repo=self._idempotency_repo,
            on_event=self._dispatch_github_event,
            record_seen_state_key=self._record_webhook_state_key,
        )

    @property
    def poller(self) -> GitHubEventPoller | None:
        """当前运行中的 ETag 条件轮询器（未启动或无 `GitHubService` 时为 `None`）。"""
        return self._poller

    @property
    def adapter_config(self) -> GitHubAdapterConfig:
        """解析后的 GitHub 适配器非敏感配置。"""
        return self._adapter_config

    def _effective_host(self) -> str:
        endpoint = (self._connector_config.endpoint or "").strip()
        if endpoint:
            cleaned = endpoint.removeprefix("https://").removeprefix("http://").rstrip("/")
            if cleaned:
                return cleaned
        return self._adapter_config.host.strip() or "github.com"

    def _account_binding(self) -> GitHubAccountBinding | None:
        if self._adapter_config.account_user:
            return GitHubAccountBinding(host=self._effective_host(), user=self._adapter_config.account_user)
        return None

    def _auth_service(self) -> GhAuthService:
        if self._github_service is not None:
            return self._github_service.auth
        if self._standalone_auth is None:
            self._standalone_auth = GhAuthService()
        return self._standalone_auth

    def _revalidating_client(self) -> GitHubRevalidatingClient:
        if self._github_service is not None:
            return self._github_service.client
        if self._standalone_client is None:
            self._standalone_client = GitHubRevalidatingClient()
        return self._standalone_client

    def _record_webhook_state_key(self, state_key: str) -> None:
        if self._poller is not None:
            self._poller.record_seen_state_key(state_key)

    async def _dispatch_github_event(self, event: GitHubNormalizedEvent) -> None:
        if self._on_event is not None:
            await self._on_event(event)

    async def _resolve_token_for_host(self, host: str) -> tuple[str, str]:
        return await self._auth_service().resolve_token(
            auth_mode=self._adapter_config.auth_mode,
            host=host or self._effective_host(),
            account_binding=self._account_binding(),
            secrets=self._secrets,
            secret_ref=self._connector_config.secret_ref,
            app_id=self._connector_config.app_id,
            installation_id=self._adapter_config.installation_id,
        )

    async def build_status_view(self) -> GitHubConnectorStatusView:
        """返回结构化 GitHub 连接器诊断视图（账号、Scope、免配额水位与 SSH 仓库映射）。"""
        owner_gid = format_github_actor_id(
            self._adapter_config.owner_github_id or cast(str | None, self._connector_config.config.get("owner_peer_id"))
        )
        if self._github_service is not None:
            return await self._github_service.build_status(
                auth_mode=self._adapter_config.auth_mode,
                transport_mode=self._connector_config.transport_mode,
                host=self._effective_host(),
                account_binding=self._account_binding(),
                secrets=self._secrets,
                secret_ref=self._connector_config.secret_ref,
                app_id=self._connector_config.app_id,
                installation_id=self._adapter_config.installation_id,
                owner_github_id=owner_gid,
                connector_id=self._connector_config.connector_id,
                require_workflow_scope=self._adapter_config.require_workflow_scope,
            )

        inventory = await self._auth_service().probe_gh_inventory(
            require_workflow_scope=self._adapter_config.require_workflow_scope
        )
        eff_host = inventory.active_host or self._effective_host()
        eff_transport: Literal["polling", "reverse"] = (
            "reverse" if self._connector_config.transport_mode == "reverse" else "polling"
        )
        try:
            token, account_label = await self._resolve_token_for_host(eff_host)
            rl = await self._revalidating_client().fetch_rate_limit(host=eff_host, account=account_label, token=token)
            return GitHubConnectorStatusView(
                ok=True,
                auth_mode=self._adapter_config.auth_mode,
                transport_mode=eff_transport,
                host=eff_host,
                active_user=self._adapter_config.account_user or inventory.active_user,
                owner_github_id=owner_gid,
                accounts=inventory.accounts,
                scope_checks=inventory.scope_checks,
                refresh_commands=inventory.refresh_commands,
                rate_limit=rl,
                webhook_path=f"/v1/connectors/{self._connector_config.connector_id}/webhooks/github",
            )
        except Exception as exc:  # noqa: BLE001  # 诊断接口收敛所有异常，避免 500
            return GitHubConnectorStatusView(
                ok=False,
                auth_mode=self._adapter_config.auth_mode,
                transport_mode=eff_transport,
                host=eff_host,
                active_user=self._adapter_config.account_user or inventory.active_user,
                owner_github_id=owner_gid,
                accounts=inventory.accounts,
                scope_checks=inventory.scope_checks,
                refresh_commands=inventory.refresh_commands,
                webhook_path=f"/v1/connectors/{self._connector_config.connector_id}/webhooks/github",
                error=str(exc),
            )

    async def connect(self, ctx: ConnectorContext) -> None:
        """零配置校验凭据并启动按需分级 ETag 条件轮询器（Webhook 模式自动降为 5 分钟兜底对账）。"""
        self._ctx = ctx
        self._state = "connecting"
        self._last_error = None

        status_view = await self.build_status_view()
        if not status_view.ok:
            self._state = "error"
            self._last_error = status_view.error or "github_auth_unavailable"
            await ctx.on_state_change("error", self._last_error)
            raise GitHubAuthError(self._last_error)

        if self._github_service is not None:
            eff_transport: Literal["polling", "reverse"] = (
                "reverse" if ctx.config.transport_mode == "reverse" else "polling"
            )
            owner_gid = format_github_actor_id(
                self._adapter_config.owner_github_id or cast(str | None, ctx.config.config.get("owner_peer_id"))
            )

            async def _whitelist_ids() -> Collection[str]:
                if self._whitelist_lookup is None:
                    return ()
                return await self._whitelist_lookup(ctx.connector_id)

            self._poller = GitHubEventPoller(
                github_service=self._github_service,
                token_provider=self._resolve_token_for_host,
                on_event=self._dispatch_github_event,
                transport_mode=eff_transport,
                owner_github_id=owner_gid,
                whitelist_provider=_whitelist_ids,
            )
            self._github_service.watch_pr_service.set_targets_changed_callback(self._poller.wake)
            self._poller.start(name=f"github-poller:{ctx.connector_id}")

        self._state = "connected"
        await ctx.on_state_change("connected", None)
        log.info(
            "GitHub 连接器已建立连接",
            event_name="github_connector_connected",
            connector_id=ctx.connector_id,
            auth_mode=self._adapter_config.auth_mode,
            transport_mode=ctx.config.transport_mode or "polling",
            active_user=status_view.active_user,
        )

    async def disconnect(self) -> None:
        """幂等停止轮询循环并释放底层异步 HTTP 连接池。"""
        if self._poller is not None:
            if self._github_service is not None:
                self._github_service.watch_pr_service.set_targets_changed_callback(None)
            await self._poller.stop()
            self._poller = None
        if self._standalone_client is not None:
            await self._standalone_client.aclose()
            self._standalone_client = None
        self._state = "disconnected"

    async def health(self) -> AdapterHealth:
        """返回 GitHub 连接器当前实时健康状态。"""
        transport = self._connector_config.transport_mode or "polling"
        return AdapterHealth(
            state=self._state,
            ready=(self._state == "connected"),
            detail=f"auth_mode={self._adapter_config.auth_mode} transport={transport}",
            last_error=self._last_error,
            checked_at=utc_now_iso(),
        )

    async def send(self, peer_id: str, payload: OutboundPayload) -> DeliveryReceipt:
        """向指定 `owner/repo#number` 发表普通评论（受安全红线硬约束，严禁自动 merge）。"""
        parsed = parse_github_ref(peer_id, default_host=self._effective_host(), default_kind="pr")
        if parsed is None:
            raise DeliveryError(
                "rejected",
                retryable=False,
                message=f"Invalid GitHub comment target '{peer_id}'; expected 'owner/repo#number'.",
            )
        host, owner, repo, _kind, number = parsed
        endpoint = f"/repos/{owner}/{repo}/issues/{number}/comments"
        assert_github_http_operation_allowed("POST", endpoint)

        try:
            token, account = await self._resolve_token_for_host(host)
            data = await self._revalidating_client().post_issue_comment(
                host=host,
                account=account,
                token=token,
                owner=owner,
                repo=repo,
                number=number,
                body=payload.text,
            )
        except Exception as exc:
            raise DeliveryError(
                "unknown",
                retryable=True,
                message=f"GitHub comment delivery failed: {exc}",
            ) from exc

        comment_id = str(data.get("id") or "") or None
        return DeliveryReceipt(
            external_message_id=comment_id,
            delivered_at=utc_now_iso(),
            metadata={"subject": f"{owner}/{repo}#{number}"},
        )

    async def probe(self) -> AdapterProbeResult:
        """执行非破坏性零配置 `gh` 探测、Scope 校验、免配额水位查询与 SSH 仓库映射诊断。"""
        started = time.monotonic()
        status_view = await self.build_status_view()
        latency_ms = int((time.monotonic() - started) * 1000)

        capabilities: list[str] = [
            f"auth:{status_view.auth_mode}",
            f"transport:{status_view.transport_mode}",
            "etag_304",
            "watch_pr",
        ]
        if status_view.active_user:
            capabilities.append(f"user:{status_view.active_user}")
        capabilities.extend(f"scope:{check.scope}" for check in status_view.scope_checks if check.present)
        if status_view.rate_limit is not None:
            capabilities.append(f"quota:{status_view.rate_limit.remaining}/{status_view.rate_limit.limit}")

        detail_json = json.dumps(status_view.model_dump(mode="json"), ensure_ascii=False)
        return AdapterProbeResult(
            ok=status_view.ok,
            kind=GITHUB_KIND,
            latency_ms=latency_ms,
            detail=detail_json,
            error=status_view.error,
            capabilities=tuple(capabilities),
        )

    async def handle_webhook(
        self,
        *,
        raw_body: bytes,
        github_event: str,
        delivery_id: str,
        signature_256: str | None,
        whitelist_peer_ids: Collection[str] = (),
    ) -> WebhookProcessResult:
        """处理发往本连接器的直连 GitHub Webhook（HMAC-SHA256 验签 + Delivery 幂等）。"""
        encrypt_ref = extract_encrypt_key_ref(dict(self._connector_config.config))
        webhook_secret = await self._secrets.resolve(encrypt_ref) if encrypt_ref else None
        if not webhook_secret and self._adapter_config.auth_mode == "gh_cli" and self._connector_config.secret_ref:
            webhook_secret = await self._secrets.resolve(self._connector_config.secret_ref)

        owner_gid = format_github_actor_id(
            self._adapter_config.owner_github_id or cast(str | None, self._connector_config.config.get("owner_peer_id"))
        )
        handler = GitHubWebhookHandler(
            snapshots=self._github_service.snapshots if self._github_service is not None else None,
            idempotency_repo=self._idempotency_repo,
            on_event=self._dispatch_github_event,
            on_inbound=self._ctx.on_inbound if self._ctx is not None else None,
            record_seen_state_key=self._record_webhook_state_key,
        )
        return await handler.handle_webhook(
            connector_id=self._connector_config.connector_id,
            raw_body=raw_body,
            github_event=github_event,
            delivery_id=delivery_id,
            signature_256=signature_256,
            webhook_secret=webhook_secret,
            owner_github_id=owner_gid,
            whitelist_peer_ids=whitelist_peer_ids,
            enable_channel_mentions=self._adapter_config.enable_channel_mentions,
        )


class GitHubAdapterFactory:
    """GitHub 适配器工厂（向 `AdapterRegistry` 注册 `kind='github'`）。"""

    kind: str = GITHUB_KIND

    def create(self, config: ConnectorConfig, secrets: SecretStore) -> GitHubAdapter:
        """构造新的 `GitHubAdapter` 实例。"""
        return GitHubAdapter(config, secrets)


def register_adapter(registry: AdapterRegistry) -> None:
    """向 `AdapterRegistry` 注册内置 GitHub 连接器适配器。"""
    registry.register(GitHubAdapterFactory(), replace=True)


__all__ = [
    "GITHUB_KIND",
    "GitHubAdapter",
    "GitHubAdapterConfig",
    "GitHubAdapterFactory",
    "bind_github_adapter_runtime",
    "register_adapter",
]
