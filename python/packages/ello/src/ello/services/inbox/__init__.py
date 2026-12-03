# pyright: strict
"""统一收件箱服务公共导出（7 类人工介入、防篡改哈希与混合挂起/续跑）。"""

from __future__ import annotations

from .errors import (
    InboxAlreadyResolvedError,
    InboxHashMismatchError,
    InboxInvalidPayloadError,
    InboxInvalidResolutionError,
    InboxServiceError,
)
from .hashing import canonical_json_bytes, compute_args_hash, verify_args_hash
from .models import (
    BrowserHandoffInboxPayload,
    BrowserHandoffReason,
    BrowserHandoffResolution,
    BrowserWriteInboxPayload,
    BrowserWriteResolution,
    ChoiceInboxPayload,
    ChoiceOption,
    ChoiceResolution,
    CmdInboxPayload,
    CmdResolution,
    ComputerForegroundInboxPayload,
    ComputerForegroundResolution,
    DurableResumeEvent,
    FailInboxPayload,
    FailResolution,
    InboxItemView,
    InboxPage,
    InboxPayload,
    InboxResolution,
    InboxResolutionOutcome,
    InboxResolutionResult,
    MemoryCandidateInboxPayload,
    MemoryCandidateResolution,
    ResumeMode,
)
from .ports import ApprovalTraceObserver, DurableResumePort, SlotReleasePort
from .repository import InboxRepository
from .service import InboxService
from .validation import validate_and_normalize_resolution, validate_inbox_payload

__all__ = [
    "ApprovalTraceObserver",
    "BrowserHandoffInboxPayload",
    "BrowserHandoffReason",
    "BrowserHandoffResolution",
    "BrowserWriteInboxPayload",
    "BrowserWriteResolution",
    "ChoiceInboxPayload",
    "ChoiceOption",
    "ChoiceResolution",
    "CmdInboxPayload",
    "CmdResolution",
    "ComputerForegroundInboxPayload",
    "ComputerForegroundResolution",
    "DurableResumeEvent",
    "DurableResumePort",
    "FailInboxPayload",
    "FailResolution",
    "InboxAlreadyResolvedError",
    "InboxHashMismatchError",
    "InboxInvalidPayloadError",
    "InboxInvalidResolutionError",
    "InboxItemView",
    "InboxPage",
    "InboxPayload",
    "InboxRepository",
    "InboxResolution",
    "InboxResolutionOutcome",
    "InboxResolutionResult",
    "InboxService",
    "InboxServiceError",
    "MemoryCandidateInboxPayload",
    "MemoryCandidateResolution",
    "ResumeMode",
    "SlotReleasePort",
    "canonical_json_bytes",
    "compute_args_hash",
    "validate_and_normalize_resolution",
    "validate_inbox_payload",
    "verify_args_hash",
]
