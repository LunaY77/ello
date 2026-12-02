# pyright: strict
"""Ello v2 原生 Swarm 协同与 SQLite 持久化 Bot Mailbox 服务包。"""

from __future__ import annotations

from .errors import (
    StaleDispatchError,
    SwarmError,
    SwarmInvalidStateError,
    SwarmScopeError,
    SwarmTargetNotFoundError,
)
from .mailbox import (
    DEFAULT_HOT_WAIT_TIMEOUT_SECONDS,
    DEFAULT_MAX_PENDING_WAITERS,
    MailboxService,
)
from .models import (
    BotMessageView,
    MailAskResult,
    MailAskStatus,
    MailSendResult,
    MailWakeMode,
    PeerResolutionScope,
    ResolvedPeerTarget,
    SwarmDispatchView,
    SwarmSpawnResult,
    SwarmSpawnSpec,
    SwarmStatusSnapshot,
    SwarmTaskView,
    parse_json_object,
    row_to_dispatch_view,
    row_to_message_view,
    row_to_task_view,
)
from .routing import ScopedBotRouter
from .service import SwarmService

__all__ = [
    "DEFAULT_HOT_WAIT_TIMEOUT_SECONDS",
    "DEFAULT_MAX_PENDING_WAITERS",
    "BotMessageView",
    "MailAskResult",
    "MailAskStatus",
    "MailSendResult",
    "MailWakeMode",
    "MailboxService",
    "PeerResolutionScope",
    "ResolvedPeerTarget",
    "ScopedBotRouter",
    "StaleDispatchError",
    "SwarmDispatchView",
    "SwarmError",
    "SwarmInvalidStateError",
    "SwarmScopeError",
    "SwarmService",
    "SwarmSpawnResult",
    "SwarmSpawnSpec",
    "SwarmStatusSnapshot",
    "SwarmTargetNotFoundError",
    "SwarmTaskView",
    "parse_json_object",
    "row_to_dispatch_view",
    "row_to_message_view",
    "row_to_task_view",
]
