# pyright: strict
"""GitHub 连接器适配器子包（由 `register_builtin_adapters` 自动发现注册）。"""

from __future__ import annotations

from .adapter import (
    GITHUB_KIND,
    GitHubAdapter,
    GitHubAdapterConfig,
    GitHubAdapterFactory,
    bind_github_adapter_runtime,
    register_adapter,
)
from .poller import (
    L1_ACTIVE_CI_INTERVAL_SEC,
    L1_IDLE_CI_INTERVAL_SEC,
    L1_IDLE_DOWNGRADE_AFTER_SEC,
    L2_WORK_ITEM_INTERVAL_SEC,
    WEBHOOK_RECONCILE_INTERVAL_SEC,
    GitHubEventPoller,
)
from .webhook import (
    GitHubWebhookHandler,
    WebhookProcessResult,
    compute_github_signature_256,
    normalize_github_webhook_payload,
    verify_github_webhook_signature,
)

__all__ = [
    "GITHUB_KIND",
    "L1_ACTIVE_CI_INTERVAL_SEC",
    "L1_IDLE_CI_INTERVAL_SEC",
    "L1_IDLE_DOWNGRADE_AFTER_SEC",
    "L2_WORK_ITEM_INTERVAL_SEC",
    "WEBHOOK_RECONCILE_INTERVAL_SEC",
    "GitHubAdapter",
    "GitHubAdapterConfig",
    "GitHubAdapterFactory",
    "GitHubEventPoller",
    "GitHubWebhookHandler",
    "WebhookProcessResult",
    "bind_github_adapter_runtime",
    "compute_github_signature_256",
    "normalize_github_webhook_payload",
    "register_adapter",
    "verify_github_webhook_signature",
]
