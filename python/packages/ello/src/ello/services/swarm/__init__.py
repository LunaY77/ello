# pyright: strict
"""原生 Swarm 协同与 SQLite 持久化 Bot Mailbox 服务包。"""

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
from .repository import (
    TERMINAL_DISPATCH_STATUSES,
    TERMINAL_SWARM_TASK_STATUSES,
    BotMessageRepository,
    FencedTaskUpdateOutcome,
    SwarmDispatchRepository,
    SwarmPeerDirectory,
    SwarmTaskRepository,
)
from .routing import ScopedBotRouter
from .service import SwarmService

__all__ = [
    "DEFAULT_HOT_WAIT_TIMEOUT_SECONDS",
    "DEFAULT_MAX_PENDING_WAITERS",
    "TERMINAL_DISPATCH_STATUSES",
    "TERMINAL_SWARM_TASK_STATUSES",
    "BotMessageRepository",
    "BotMessageView",
    "FencedTaskUpdateOutcome",
    "MailAskResult",
    "MailAskStatus",
    "MailSendResult",
    "MailWakeMode",
    "MailboxService",
    "PeerResolutionScope",
    "ResolvedPeerTarget",
    "ScopedBotRouter",
    "StaleDispatchError",
    "SwarmDispatchRepository",
    "SwarmDispatchView",
    "SwarmError",
    "SwarmInvalidStateError",
    "SwarmPeerDirectory",
    "SwarmScopeError",
    "SwarmService",
    "SwarmSpawnResult",
    "SwarmSpawnSpec",
    "SwarmStatusSnapshot",
    "SwarmTargetNotFoundError",
    "SwarmTaskRepository",
    "SwarmTaskView",
    "parse_json_object",
    "row_to_dispatch_view",
    "row_to_message_view",
    "row_to_task_view",
]
